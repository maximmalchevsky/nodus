package kube

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	"nodus/internal/security"
)

func (c *K8sClient) manifestRESTClient(m *ActionManifest) (rest.Interface, error) {
	client, err := c.resourceActionsClient()
	if err != nil {
		return nil, err
	}
	if m.desc.version == "v1" {
		return client.CoreV1().RESTClient(), nil
	}
	return client.AppsV1().RESTClient(), nil
}

func readEditableResource(ctx context.Context, client rest.Interface, m *ActionManifest) (map[string]any, WorkloadVersion, error) {
	result := client.Get().Namespace(m.intent.Namespace).Resource(m.intent.Resource).Name(m.intent.Name).SetHeader("Accept", "application/json").MaxRetries(0).Do(ctx)
	return editableResourceFromResult(result, m)
}

func editableResourceFromResult(result rest.Result, m *ActionManifest) (map[string]any, WorkloadVersion, error) {
	var version WorkloadVersion
	body, err := result.Raw()
	if err != nil {
		return nil, version, err
	}
	if len(body) > 4*MaxActionManifestSize {
		return nil, version, security.NewAPIError(http.StatusBadGateway, security.ErrCodeLimitExceeded, "Resource is too large for the edit preview")
	}
	object, err := decodeActionObject(body)
	if err != nil || !matchesCreateTarget(object, m.intent, m.desc) {
		return nil, version, security.NewAPIError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Unexpected resource returned by Kubernetes")
	}
	meta := object["metadata"].(map[string]any)
	version.UID, _ = meta["uid"].(string)
	version.ResourceVersion, _ = meta["resourceVersion"].(string)
	if version.UID == "" || version.ResourceVersion == "" {
		return nil, version, security.NewAPIError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Resource UID or version is missing")
	}
	return object, version, nil
}

// mergeEditableObject preserves keys the user did not mention. Null removes a
// key, while scalars and arrays replace their value. Never mutates the snapshot.
func mergeEditableObject(current any, change map[string]any) map[string]any {
	existing, _ := current.(map[string]any)
	out := maps.Clone(existing)
	if out == nil {
		out = make(map[string]any)
	}
	for k, v := range change {
		if v == nil {
			delete(out, k)
			continue
		}
		if nested, ok := v.(map[string]any); ok {
			out[k] = mergeEditableObject(out[k], nested)
		} else {
			out[k] = v
		}
	}
	return out
}

func buildResourceEditPatch(m *ActionManifest, current map[string]any, version WorkloadVersion) ([]byte, error) {
	change, err := decodeActionObject(m.body)
	if err != nil {
		return nil, workloadInvalid("Invalid edit manifest")
	}
	operations := []workloadPatchOp{{"test", "/metadata/uid", version.UID}, {"test", "/metadata/resourceVersion", version.ResourceVersion}}
	currentMeta := current["metadata"].(map[string]any)
	editMeta := change["metadata"].(map[string]any)
	for _, key := range []string{"labels", "annotations"} {
		if patch, ok := editMeta[key].(map[string]any); ok {
			merged := mergeEditableObject(currentMeta[key], patch)
			if len(merged) == 0 && currentMeta[key] == nil {
				continue
			}
			if !reflect.DeepEqual(currentMeta[key], merged) {
				operations = append(operations, workloadPatchOp{"add", "/metadata/" + key, merged})
			}
		}
	}
	for _, key := range m.desc.fields {
		patch, mentioned := change[key]
		if !mentioned {
			continue
		}
		switch key {
		case "spec":
			if _, ok := patch.(map[string]any); !ok {
				return nil, workloadInvalid("Edit spec must be a mapping")
			}
		case "data", "binaryData":
			if patch != nil && !validManifestMetadata(patch, true) {
				return nil, workloadInvalid("ConfigMap values must be strings or null")
			}
		case "immutable":
			if _, ok := patch.(bool); patch != nil && !ok {
				return nil, workloadInvalid("ConfigMap immutable must be a boolean or null")
			}
		}
		previous, exists := current[key]
		if patch == nil {
			if exists {
				operations = append(operations, workloadPatchOp{"remove", "/" + key, nil})
			}
			continue
		}
		if nested, ok := patch.(map[string]any); ok {
			patch = mergeEditableObject(previous, nested)
		}
		if !reflect.DeepEqual(previous, patch) {
			operations = append(operations, workloadPatchOp{"add", "/" + key, patch})
		}
	}
	if len(operations) == 2 {
		return nil, workloadInvalid("The manifest does not change any editable fields")
	}
	return json.Marshal(operations)
}

func editResourcePatch(ctx context.Context, client rest.Interface, m *ActionManifest, body []byte, dryRun bool) rest.Result {
	options := metav1.PatchOptions{FieldValidation: metav1.FieldValidationStrict}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	return client.Patch(types.JSONPatchType).Namespace(m.intent.Namespace).Resource(m.intent.Resource).Name(m.intent.Name).VersionedParams(&options, scheme.ParameterCodec).SetHeader("Accept", "application/json").Body(body).MaxRetries(0).Do(ctx)
}

func (c *K8sClient) PreviewResourceEdit(ctx context.Context, m *ActionManifest) (WorkloadPreview, error) {
	return c.PreviewResourceEditWithVersion(ctx, m, "", "")
}

func (c *K8sClient) PreviewResourceEditWithVersion(ctx context.Context, m *ActionManifest, expectedUID, expectedResourceVersion string) (WorkloadPreview, error) {
	var out WorkloadPreview
	if m == nil || m.intent.Action != "edit" {
		return out, workloadInvalid("An edit manifest is required")
	}
	client, err := c.manifestRESTClient(m)
	if err != nil {
		return out, err
	}
	before, version, err := readEditableResource(ctx, client, m)
	if err != nil {
		return out, err
	}
	if expectedUID != "" && expectedUID != version.UID {
		return out, workloadConflict()
	}
	if expectedResourceVersion != "" && expectedResourceVersion != version.ResourceVersion {
		return out, workloadConflict()
	}
	body, err := buildResourceEditPatch(m, before, version)
	if err != nil {
		return out, err
	}
	result := editResourcePatch(ctx, client, m, body, true)
	after, afterVersion, err := editableResourceFromResult(result, m)
	if err != nil {
		return out, classifyResourceEditError(ctx, client, m, version, err, true)
	}
	if afterVersion.UID != version.UID {
		return out, workloadConflict()
	}
	return WorkloadPreview{Version: version, Before: projectActionManifest(before, m), After: projectActionManifest(after, m), Effect: "Update the fields shown in the preview"}, nil
}

func (c *K8sClient) CommitResourceEdit(ctx context.Context, m *ActionManifest, version WorkloadVersion) error {
	if m == nil || m.intent.Action != "edit" {
		return workloadInvalid("An edit manifest is required")
	}
	if version.UID == "" || version.ResourceVersion == "" {
		return workloadConflict()
	}
	client, err := c.manifestRESTClient(m)
	if err != nil {
		return err
	}
	current, currentVersion, err := readEditableResource(ctx, client, m)
	if apierrors.IsNotFound(err) {
		return workloadConflict()
	}
	if err != nil {
		return err
	}
	if currentVersion != version {
		return workloadConflict()
	}
	body, err := buildResourceEditPatch(m, current, version)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := editResourcePatch(ctx, client, m, body, false).Error(); err != nil {
		return classifyResourceEditError(ctx, client, m, version, err, false)
	}
	return nil
}

func classifyResourceEditError(ctx context.Context, client rest.Interface, m *ActionManifest, version WorkloadVersion, err error, dryRun bool) error {
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return workloadConflict()
	}
	if apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) {
		_, latest, readErr := readEditableResource(ctx, client, m)
		if apierrors.IsNotFound(readErr) || readErr == nil && latest != version {
			return workloadConflict()
		}
		return err
	}
	if dryRun || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || apierrors.IsTooManyRequests(err) || apierrors.IsMethodNotSupported(err) {
		return err
	}
	return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the resource before taking another action")
}
