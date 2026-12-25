package fixture

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func widgetDefinitionSpec() map[string]any {
	schema := map[string]any{
		"type": "object", "required": []string{"spec"},
		"properties": map[string]any{
			"spec": map[string]any{
				"type": "object", "required": []string{"replicas"},
				"properties": map[string]any{
					"replicas": map[string]any{"type": "integer", "format": "int32", "minimum": 0, "description": "Desired replica count"},
					"private":  map[string]any{"type": "string"},
				},
			},
			"status": map[string]any{"type": "object", "x-kubernetes-preserve-unknown-fields": true},
		},
	}
	versions := []any{}
	for _, version := range []string{"v1", "v1beta1"} {
		versions = append(versions, map[string]any{
			"name": version, "served": true, "storage": version == "v1",
			"schema":       map[string]any{"openAPIV3Schema": schema},
			"subresources": map[string]any{"status": map[string]any{}},
		})
	}
	return map[string]any{
		"group": "example.test", "scope": "Namespaced",
		"names":    map[string]any{"kind": "Widget", "plural": "widgets", "singular": "widget"},
		"versions": versions,
	}
}

type widgetRequest struct {
	metav1.TypeMeta
	Metadata metav1.ObjectMeta `json:"metadata"`
	Spec     struct {
		Replicas *int32  `json:"replicas"`
		Private  *string `json:"private,omitempty"`
	} `json:"spec"`
	Status json.RawMessage `json:"status,omitempty"`
}

func (f *FakeK8sServer) handleWidgetWrite(w http.ResponseWriter, r *http.Request, item *apiFixtureResource, version, ns, name string) {
	var obj widgetRequest
	var options metav1.DeleteOptions
	var body any = &obj
	switch r.Method {
	case http.MethodPost:
		if name != "" {
			apiFixtureStatus(w, http.StatusMethodNotAllowed)
			return
		}
	case http.MethodPut, http.MethodDelete:
		if name == "" {
			apiFixtureStatus(w, http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodDelete {
			body = &options
		}
	default:
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024))
	decoder.DisallowUnknownFields()
	if len(validation.IsDNS1123Label(ns)) != 0 || decoder.Decode(body) != nil || decoder.Decode(new(any)) != io.EOF {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	dryRun := append(r.URL.Query()["dryRun"], options.DryRun...)
	for _, value := range dryRun {
		if value != metav1.DryRunAll {
			apiFixtureStatus(w, http.StatusBadRequest)
			return
		}
	}
	create := r.Method == http.MethodPost
	if create {
		name = obj.Metadata.Name
	}
	if r.Method != http.MethodDelete && (obj.Kind != "Widget" || obj.APIVersion != "example.test/"+version ||
		obj.Metadata.Name != name || obj.Metadata.Namespace != ns || len(validation.IsDNS1123Subdomain(name)) != 0 ||
		obj.Spec.Replicas == nil || *obj.Spec.Replicas < 0 ||
		create && (obj.Metadata.UID != "" || obj.Metadata.ResourceVersion != "")) {
		apiFixtureStatus(w, http.StatusUnprocessableEntity)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	index := slices.IndexFunc(item.items, func(raw map[string]any) bool {
		meta := raw["metadata"].(map[string]any)
		return meta["namespace"] == ns && meta["name"] == name
	})
	if index < 0 && !create {
		apiFixtureStatus(w, http.StatusNotFound)
		return
	}
	if index >= 0 && create {
		apiFixtureStatus(w, http.StatusConflict)
		return
	}
	var current map[string]any
	if !create {
		current = item.items[index]["metadata"].(map[string]any)
		uid, rv := obj.Metadata.UID, obj.Metadata.ResourceVersion
		if r.Method == http.MethodDelete {
			p := options.Preconditions
			if p == nil || p.UID == nil || p.ResourceVersion == nil {
				apiFixtureStatus(w, http.StatusBadRequest)
				return
			}
			uid, rv = *p.UID, *p.ResourceVersion
		}
		if string(uid) != current["uid"] || rv != current["resourceVersion"] {
			apiFixtureStatus(w, http.StatusConflict)
			return
		}
	}
	next := item.revision + 1
	commit := len(dryRun) == 0
	if commit {
		item.revision = next
		item.rv = fmt.Sprintf("widget-snapshot-%d", next)
		item.mutated = true // Don't inject the synthetic watch update into edited state.
	}
	if r.Method == http.MethodDelete {
		if commit {
			item.items = slices.Delete(item.items, index, index+1)
		}
		apiFixtureJSON(w, metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusSuccess})
		return
	}

	obj.APIVersion = "example.test/v1"
	var raw map[string]any
	b, _ := json.Marshal(obj)
	_ = json.Unmarshal(b, &raw)
	meta := raw["metadata"].(map[string]any)
	meta["resourceVersion"] = fmt.Sprintf("widget-object-%d", next)
	if create {
		meta["uid"] = fmt.Sprintf("widget-uid-%d", next)
		meta["creationTimestamp"] = time.Now().UTC().Format(time.RFC3339)
		raw["status"] = map[string]any{"phase": "Pending"}
		if commit {
			item.items = append(item.items, raw)
		}
	} else {
		meta["creationTimestamp"] = current["creationTimestamp"]
		raw["status"] = item.items[index]["status"]
		if commit {
			item.items[index] = raw
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if create {
		w.WriteHeader(http.StatusCreated)
	}
	obj.APIVersion = "example.test/" + version
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind": obj.Kind, "apiVersion": obj.APIVersion, "metadata": meta, "spec": raw["spec"], "status": raw["status"],
	})
}
