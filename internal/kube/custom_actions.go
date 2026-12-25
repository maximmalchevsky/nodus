package kube

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	yamlv3 "go.yaml.in/yaml/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"nodus/internal/security"
)

type CustomIntent struct {
	Action          string `json:"action"`
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	YAML            string `json:"yaml"`
}

type CustomChange struct {
	Before            string
	After             string
	DefinitionUID     string
	DefinitionVersion string
}

func customConflict() error {
	return security.NewAPIError(409, security.ErrCodeResourceChanged, "Resource or definition changed. Reload and request a new preview.")
}

func (i CustomIntent) manifest(d DiscoveredResource) (*unstructured.Unstructured, error) {
	if len(i.YAML) > MaxActionManifestSize {
		return nil, security.NewAPIError(413, security.ErrCodeLimitExceeded, "Resource manifest exceeds 128 KiB")
	}
	var doc yamlv3.Node
	decoder := yamlv3.NewDecoder(strings.NewReader(i.YAML))
	if decoder.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yamlv3.MappingNode || decoder.Decode(new(yamlv3.Node)) != io.EOF || !safeActionYAML(&doc, 0) {
		return nil, workloadInvalid("Provide one YAML object without duplicate keys, aliases or anchors")
	}
	raw, err := yaml.YAMLToJSONStrict([]byte(i.YAML))
	var obj unstructured.Unstructured
	if err != nil || obj.UnmarshalJSON(raw) != nil || obj.GetAPIVersion() != apiVersion(d.ResourceTarget) || obj.GetKind() != d.Kind || obj.GetName() != i.Name ||
		(d.Namespaced && obj.GetNamespace() != i.Namespace) || (!d.Namespaced && obj.GetNamespace() != "") {
		return nil, workloadInvalid("Manifest apiVersion, kind, name and namespace must match the target")
	}
	if string(obj.GetUID()) != i.UID || obj.GetResourceVersion() != i.ResourceVersion {
		return nil, customConflict()
	}
	meta := obj.Object["metadata"].(map[string]any)
	for _, key := range []string{"generateName", "managedFields", "deletionTimestamp", "deletionGracePeriodSeconds"} {
		if _, ok := meta[key]; ok {
			return nil, workloadInvalid("Remove generated or deletion metadata")
		}
	}
	if i.Action == "create" {
		if _, ok := obj.Object["status"]; ok {
			return nil, workloadInvalid("Omit status when creating a resource")
		}
	}
	return &obj, nil
}

func customYAML(obj *unstructured.Unstructured) (string, error) {
	obj.SetManagedFields(nil)
	data, err := json.Marshal(obj.Object)
	if err != nil {
		return "", badPayload()
	}
	out, err := yaml.JSONToYAML(data)
	if err != nil {
		return "", badPayload()
	}
	if len(out) > genericYAMLLimit {
		return "", tooLarge()
	}
	return string(out), nil
}

// Preview and commit use the same path. Both re-check the live definition,
// supported verb and resource identity. The API server owns schema validation.
func (c *K8sClient) ApplyCustom(ctx context.Context, t ResourceTarget, i CustomIntent, preview *CustomChange) (CustomChange, error) {
	var result CustomChange
	verb := map[string]string{"create": "create", "edit": "update", "delete": "delete"}[i.Action]
	if verb == "" || len(validation.IsDNS1123Subdomain(i.Name)) != 0 || len(i.UID) > 128 || len(i.ResourceVersion) > 1024 ||
		(i.Action == "create" && (i.UID != "" || i.ResourceVersion != "")) || (i.Action != "create" && (i.UID == "" || i.ResourceVersion == "")) ||
		(i.Action == "delete" && i.YAML != "") {
		return result, workloadInvalid("Invalid custom resource action or identity")
	}
	d, def, err := c.resolveCustom(ctx, t, verb)
	if err != nil {
		return result, err
	}
	if (d.Namespaced && len(validation.IsDNS1123Label(i.Namespace)) != 0) || (!d.Namespaced && i.Namespace != "_cluster") {
		return result, workloadInvalid("Invalid custom resource namespace")
	}
	if def.UID == "" || def.ResourceVersion == "" || (preview != nil && (preview.DefinitionUID != def.UID || preview.DefinitionVersion != def.ResourceVersion)) {
		return result, customConflict()
	}
	result.DefinitionUID, result.DefinitionVersion = def.UID, def.ResourceVersion
	var obj *unstructured.Unstructured
	if i.Action != "delete" {
		obj, err = i.manifest(d)
		if err != nil {
			return result, err
		}
	}
	client, err := c.dynamicResource(t, d.Namespaced, i.Namespace)
	if err != nil {
		return result, err
	}
	if i.Action != "create" {
		current, err := client.Get(ctx, i.Name, metav1.GetOptions{})
		if err != nil {
			return result, err
		}
		if current.GetAPIVersion() != apiVersion(t) || current.GetKind() != d.Kind || current.GetName() != i.Name ||
			(d.Namespaced && current.GetNamespace() != i.Namespace) || (!d.Namespaced && current.GetNamespace() != "") ||
			string(current.GetUID()) != i.UID || current.GetResourceVersion() != i.ResourceVersion || current.GetDeletionTimestamp() != nil {
			return result, customConflict()
		}
		if i.Action == "edit" {
			// Do not allow arbitrary changes to controller-owned status.
			delete(obj.Object, "status")
			if status, ok := current.Object["status"]; ok {
				obj.Object["status"] = status
			}
		}
		if preview == nil {
			result.Before, err = customYAML(current)
			if err != nil {
				return result, err
			}
		}
	}
	var dryRun []string
	if preview == nil {
		dryRun = []string{metav1.DryRunAll}
	}
	var admitted *unstructured.Unstructured
	switch i.Action {
	case "create":
		admitted, err = client.Create(ctx, obj, metav1.CreateOptions{DryRun: dryRun, FieldValidation: metav1.FieldValidationStrict})
	case "edit":
		admitted, err = client.Update(ctx, obj, metav1.UpdateOptions{DryRun: dryRun, FieldValidation: metav1.FieldValidationStrict})
	case "delete":
		uid := types.UID(i.UID)
		err = client.Delete(ctx, i.Name, metav1.DeleteOptions{DryRun: dryRun, Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &i.ResourceVersion}})
	}
	if err != nil {
		return result, err
	}
	if preview == nil && admitted != nil {
		if admitted.GetName() != i.Name || admitted.GetKind() != d.Kind || admitted.GetAPIVersion() != apiVersion(t) || admitted.GetNamespace() != obj.GetNamespace() {
			return result, badPayload()
		}
		result.After, err = customYAML(admitted)
	}
	return result, err
}

func (c *K8sClient) dynamicResource(t ResourceTarget, namespaced bool, namespace string) (dynamic.ResourceInterface, error) {
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 20 * time.Second
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	dyn, err := dynamic.NewForConfigAndClient(cfg, hc)
	if err != nil {
		return nil, err
	}
	base := dyn.Resource(schema.GroupVersionResource{Group: t.Group, Version: t.Version, Resource: t.Resource})
	var client dynamic.ResourceInterface = base
	if namespaced {
		client = base.Namespace(namespace)
	}
	return client, nil
}
