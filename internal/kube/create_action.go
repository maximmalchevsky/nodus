package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes/scheme"

	"nodus/internal/security"
)

const MaxActionManifestSize = 128 * 1024

type createDescriptor struct {
	version, kind string
	fields        []string
}

func createActionDescriptor(resource string) (createDescriptor, bool) {
	switch resource {
	case "deployments":
		return createDescriptor{"apps/v1", "Deployment", []string{"spec"}}, true
	case "statefulsets":
		return createDescriptor{"apps/v1", "StatefulSet", []string{"spec"}}, true
	case "services":
		return createDescriptor{"v1", "Service", []string{"spec"}}, true
	case "configmaps":
		return createDescriptor{"v1", "ConfigMap", []string{"data", "binaryData", "immutable"}}, true
	default:
		return createDescriptor{}, false
	}
}

type ActionManifest struct {
	intent WorkloadIntent
	desc   createDescriptor
	body   []byte
}

func (m *ActionManifest) Kind() string { return m.desc.kind }

// IntentJSON returns a detached copy of the canonical JSON for preview binding.
func (m *ActionManifest) IntentJSON() json.RawMessage { return bytes.Clone(m.body) }

func PrepareActionManifest(i WorkloadIntent, input string) (*ActionManifest, error) {
	desc, ok := createActionDescriptor(i.Resource)
	if !ok || (i.Action != "create" && i.Action != "edit") || i.Replicas != nil || len(validation.IsDNS1123Label(i.Namespace)) != 0 || len(validation.IsDNS1123Subdomain(i.Name)) != 0 {
		return nil, workloadInvalid("Unsupported manifest operation or target")
	}
	if len(input) > MaxActionManifestSize {
		return nil, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Resource manifest exceeds 128 KiB")
	}
	var node yamlv3.Node
	reader := yamlv3.NewDecoder(strings.NewReader(input))
	if reader.Decode(&node) != nil || len(node.Content) != 1 || node.Content[0].Kind != yamlv3.MappingNode || reader.Decode(new(yamlv3.Node)) != io.EOF || !safeActionYAML(&node, 0) {
		return nil, workloadInvalid("Provide one YAML object without aliases, anchors or duplicate keys")
	}
	var object map[string]any
	if node.Decode(&object) != nil || !matchesCreateTarget(object, i, desc) {
		return nil, workloadInvalid("Manifest apiVersion, kind, namespace and name must match the selected target")
	}
	for key := range object {
		if key != "apiVersion" && key != "kind" && key != "metadata" && !allowedCreateField(desc, key) {
			return nil, workloadInvalid("Manifest contains a top-level field outside the write allowlist")
		}
	}
	meta := object["metadata"].(map[string]any)
	for key, value := range meta {
		switch key {
		case "name", "namespace":
		case "labels", "annotations":
			if !validManifestMetadata(value, i.Action == "edit") {
				return nil, workloadInvalid("Labels and annotations must contain string values")
			}
		default:
			return nil, workloadInvalid("Manifest metadata may contain only name, namespace, labels and annotations")
		}
	}
	body, err := json.Marshal(object)
	if err != nil {
		return nil, workloadInvalid("Invalid Kubernetes object")
	}
	return &ActionManifest{intent: i, desc: desc, body: body}, nil
}

func safeActionYAML(n *yamlv3.Node, depth int) bool {
	if depth > 64 || n.Anchor != "" || n.Kind == yamlv3.AliasNode || n.Style&yamlv3.TaggedStyle != 0 || n.Tag == "!!merge" {
		return false
	}
	if n.Kind == yamlv3.MappingNode {
		keys := make(map[string]bool, len(n.Content)/2)
		for k := 0; k < len(n.Content); k += 2 {
			key := n.Content[k]
			if key.Kind != yamlv3.ScalarNode || key.Tag != "!!str" || keys[key.Value] {
				return false
			}
			keys[key.Value] = true
		}
	}
	for _, child := range n.Content {
		if !safeActionYAML(child, depth+1) {
			return false
		}
	}
	return true
}

func allowedCreateField(desc createDescriptor, key string) bool {
	for _, field := range desc.fields {
		if field == key {
			return true
		}
	}
	return false
}

func decodeActionObject(data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	return object, nil
}

func matchesCreateTarget(object map[string]any, i WorkloadIntent, desc createDescriptor) bool {
	meta, ok := object["metadata"].(map[string]any)
	return ok && object["apiVersion"] == desc.version && object["kind"] == desc.kind && meta["name"] == i.Name && meta["namespace"] == i.Namespace
}

func isStringObject(value any) bool { return validManifestMetadata(value, false) }

func validManifestMetadata(value any, allowNullValues bool) bool {
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for _, v := range object {
		if allowNullValues && v == nil {
			continue
		}
		if _, ok := v.(string); !ok {
			return false
		}
	}
	return true
}

func (c *K8sClient) CreateResource(ctx context.Context, m *ActionManifest, dryRun bool) (map[string]any, error) {
	if m == nil || m.intent.Action != "create" {
		return nil, workloadInvalid("A create manifest is required")
	}
	transport, err := c.manifestRESTClient(m)
	if err != nil {
		return nil, err
	}
	options := metav1.CreateOptions{FieldValidation: metav1.FieldValidationStrict}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := transport.Post().Namespace(m.intent.Namespace).Resource(m.intent.Resource).VersionedParams(&options, scheme.ParameterCodec).SetHeader("Content-Type", "application/json").SetHeader("Accept", "application/json").Body(m.body).MaxRetries(0).Do(ctx)
	if err := result.Error(); err != nil {
		if apierrors.IsAlreadyExists(err) || apierrors.IsConflict(err) {
			return nil, security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "An object with this name already exists; request a fresh preview")
		}
		if dryRun || apierrors.IsBadRequest(err) || apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || apierrors.IsNotFound(err) || apierrors.IsTooManyRequests(err) || apierrors.IsMethodNotSupported(err) {
			return nil, err
		}
		return nil, security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload before trying another action")
	}
	if !dryRun {
		return nil, nil
	}
	data, err := result.Raw()
	if err != nil {
		return nil, err
	}
	if len(data) > 4*MaxActionManifestSize {
		return nil, security.NewAPIError(http.StatusBadGateway, security.ErrCodeLimitExceeded, "Create preview is too large")
	}
	object, err := decodeActionObject(data)
	if err != nil || !matchesCreateTarget(object, m.intent, m.desc) {
		return nil, security.NewAPIError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes did not return the proposed object")
	}
	return projectActionManifest(object, m), nil
}

// Show only writable fields, never server metadata or status.
func projectActionManifest(object map[string]any, m *ActionManifest) map[string]any {
	meta := object["metadata"].(map[string]any)
	shownMeta := map[string]any{"name": m.intent.Name, "namespace": m.intent.Namespace}
	for _, key := range []string{"labels", "annotations"} {
		if value, ok := meta[key]; ok && isStringObject(value) {
			shownMeta[key] = value
		}
	}
	preview := map[string]any{"apiVersion": m.desc.version, "kind": m.desc.kind, "metadata": shownMeta}
	for _, key := range m.desc.fields {
		if value, ok := object[key]; ok {
			preview[key] = value
		}
	}
	return preview
}
