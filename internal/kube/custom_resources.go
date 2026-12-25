package kube

import (
	"context"
	"encoding/json"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/security"
)

var definitionsTarget = ResourceTarget{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}

type CustomVersion struct {
	Name    string          `json:"name"`
	Served  bool            `json:"served"`
	Storage bool            `json:"storage"`
	Schema  json.RawMessage `json:"schema,omitempty"`
}

type CustomDefinition struct {
	Group           string          `json:"group"`
	Resource        string          `json:"resource"`
	Kind            string          `json:"kind"`
	Namespaced      bool            `json:"namespaced"`
	Versions        []CustomVersion `json:"versions"`
	UID             string          `json:"-"`
	ResourceVersion string          `json:"-"`
}

// Only the definition endpoint reads schemas. Do not fetch or expose an
// instance's spec, annotations or arbitrary status fields for navigation.
func (c *K8sClient) CustomDefinition(ctx context.Context, name string) (*CustomDefinition, error) {
	plural, group, ok := strings.Cut(name, ".")
	if !ok || len(validation.IsDNS1123Label(plural)) != 0 || len(validation.IsDNS1123Subdomain(group)) != 0 {
		return nil, workloadInvalid("Invalid custom resource definition name")
	}
	raw, _, err := c.genericGET(ctx, definitionsTarget, "_cluster", name, "application/json", nil)
	if err != nil {
		return nil, err
	}
	var obj struct {
		APIVersion string
		Kind       string
		Metadata   struct {
			Name, UID, ResourceVersion string
			DeletionTimestamp          *string
		}
		Spec struct {
			Group, Scope string
			Names        struct{ Plural, Kind string }
			Versions     []struct {
				Name            string
				Served, Storage bool
				Schema          struct{ OpenAPIV3Schema json.RawMessage }
			}
		}
	}
	if json.Unmarshal(raw, &obj) != nil || obj.APIVersion != apiVersion(definitionsTarget) || obj.Kind != "CustomResourceDefinition" ||
		obj.Metadata.Name != name || obj.Spec.Group != group || obj.Spec.Names.Plural != plural || obj.Spec.Names.Kind == "" ||
		(obj.Spec.Scope != "Namespaced" && obj.Spec.Scope != "Cluster") || len(obj.Spec.Versions) == 0 {
		return nil, badPayload()
	}
	if obj.Metadata.DeletionTimestamp != nil {
		return nil, security.NewAPIError(409, security.ErrCodeResourceChanged, "Resource definition is being deleted")
	}
	out := &CustomDefinition{Group: group, Resource: plural, Kind: obj.Spec.Names.Kind, Namespaced: obj.Spec.Scope == "Namespaced", UID: obj.Metadata.UID, ResourceVersion: obj.Metadata.ResourceVersion}
	for _, v := range obj.Spec.Versions {
		if len(validation.IsDNS1035Label(v.Name)) != 0 {
			return nil, badPayload()
		}
		out.Versions = append(out.Versions, CustomVersion{v.Name, v.Served, v.Storage, v.Schema.OpenAPIV3Schema})
	}
	return out, nil
}

// A non-preferred version or a mutation must correspond both to a served CRD
// version and to the API server's exact group/version discovery document.
func (c *K8sClient) resolveCustom(ctx context.Context, t ResourceTarget, verb string) (DiscoveredResource, *CustomDefinition, error) {
	var d DiscoveredResource
	if err := ValidateGenericTarget(t); err != nil {
		return d, nil, err
	}
	if len(validation.IsDNS1123Label(t.Resource)) != 0 || !strings.Contains(t.Group, ".") || t.Group == definitionsTarget.Group || len(validation.IsDNS1035Label(t.Version)) != 0 {
		return d, nil, workloadInvalid("Expected a custom resource instance")
	}
	def, err := c.CustomDefinition(ctx, t.Resource+"."+t.Group)
	if err != nil {
		return d, nil, err
	}
	for _, v := range def.Versions {
		if !v.Served || v.Name != t.Version {
			continue
		}
		raw, _, err := c.genericReadPath(ctx, "/apis/"+apiVersion(t), "application/json", nil)
		if err != nil {
			return d, nil, err
		}
		var list metav1.APIResourceList
		if json.Unmarshal(raw, &list) != nil || list.GroupVersion != apiVersion(t) || list.Kind != "APIResourceList" {
			return d, nil, badPayload()
		}
		for _, r := range list.APIResources {
			if r.Name == t.Resource && r.Kind == def.Kind && r.Namespaced == def.Namespaced {
				d = DiscoveredResource{ResourceTarget: t, Kind: r.Kind, Namespaced: r.Namespaced, Verbs: r.Verbs}
				if hasVerb(d, verb) && hasVerb(d, "list") {
					return d, def, nil
				}
				return d, nil, workloadInvalid("Operation not supported by this API version")
			}
		}
	}
	return d, nil, security.NewAPIError(404, "RESOURCE_TYPE_UNAVAILABLE", "This custom resource version is not served")
}

func projectStatus(obj map[string]any) map[string]any {
	status, _ := obj["status"].(map[string]any)
	out := map[string]any{}
	if phase, ok := status["phase"].(string); ok {
		out["phase"] = phase
	}
	if generation, ok := status["observedGeneration"].(float64); ok {
		out["observedGeneration"] = generation
	}
	rows, _ := status["conditions"].([]any)
	var conditions []map[string]any
	for _, row := range rows {
		condition, ok := row.(map[string]any)
		if !ok {
			continue
		}
		clean := map[string]any{}
		for _, key := range []string{"type", "status", "reason", "message", "lastTransitionTime"} {
			if val, ok := condition[key].(string); ok {
				clean[key] = val
			}
		}
		if generation, ok := condition["observedGeneration"].(float64); ok {
			clean["observedGeneration"] = generation
		}
		if clean["type"] != nil {
			conditions = append(conditions, clean)
		}
	}
	if len(conditions) > 0 {
		out["conditions"] = conditions
	}
	return out
}
