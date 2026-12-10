package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nodus/internal/security"
)

func TestRemovedCachedTypeIsNotReadAgain(t *testing.T) {
	var resourceCalls atomic.Int32
	c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "APIVersions", "versions": []string{"v1"}})
		case "/api/v1":
			json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "APIResourceList", "groupVersion": "v1", "resources": []any{}})
		case "/apis":
			json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "APIGroupList", "groups": []any{}})
		default:
			resourceCalls.Add(1)
			w.WriteHeader(404)
		}
	})
	c.discovery.attempted = time.Now().Add(-6 * time.Second)
	_, err := c.ListGeneric(context.Background(), widgetTarget, "apps", "table", "")
	if err == nil || security.SanitizeK8sError(err).Code != "RESOURCE_TYPE_UNAVAILABLE" {
		t.Fatalf("removed type not invalidated: %v", err)
	}
	_, err = c.ListGeneric(context.Background(), widgetTarget, "apps", "table", "")
	if err == nil || resourceCalls.Load() != 1 {
		t.Fatal("stale target queried again")
	}
}
func TestGenericYAMLLimitAndNestedOwnerProjection(t *testing.T) {
	obj := widgetObject()
	obj["metadata"].(map[string]any)["ownerReferences"] = []any{map[string]any{"apiVersion": "example.test/v1", "kind": "Widget", "name": "owner", "uid": "owner-uid", "spec": map[string]any{"private": "nested-hidden"}}}
	obj["spec"] = map[string]any{"private": strings.Repeat("x", genericYAMLLimit+1)}
	c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(obj) })
	metadata, err := c.GetGeneric(context.Background(), widgetTarget, "apps", "one")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(metadata)
	if strings.Contains(string(b), "nested-hidden") {
		t.Fatal("nested metadata leaked")
	}
	_, err = c.GetGenericYAML(context.Background(), widgetTarget, "apps", "one")
	if err == nil || security.SanitizeK8sError(err).Code != security.ErrCodeLimitExceeded {
		t.Fatal("YAML limit not enforced")
	}
}
