package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
)

func TestDiscoveryPartialPreferredFilterAndCache(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIVersions", "apiVersion": "v1", "versions": []string{"v1"}})
		case "/api/v1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "v1", "resources": []any{map[string]any{"name": "secrets", "kind": "Secret", "namespaced": true, "verbs": []string{"get", "list", "watch"}}, map[string]any{"name": "pods/exec", "kind": "PodExecOptions", "verbs": []string{"get", "list"}}}})
		case "/apis":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIGroupList", "apiVersion": "v1", "groups": []any{map[string]any{"name": "example.test", "versions": []any{map[string]any{"groupVersion": "example.test/v1", "version": "v1"}}, "preferredVersion": map[string]any{"groupVersion": "example.test/v1", "version": "v1"}}, map[string]any{"name": "broken.test", "versions": []any{map[string]any{"groupVersion": "broken.test/v1", "version": "v1"}}, "preferredVersion": map[string]any{"groupVersion": "broken.test/v1", "version": "v1"}}}})
		case "/apis/example.test/v1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "example.test/v1", "resources": []any{map[string]any{"name": "widgets", "kind": "Widget", "namespaced": true, "verbs": []string{"get", "list", "watch"}}, map[string]any{"name": "widgets/status", "kind": "Widget", "verbs": []string{"get", "list"}}, map[string]any{"name": "reviews", "kind": "Review", "verbs": []string{"create"}}}})
		case "/apis/broken.test/v1":
			w.WriteHeader(503)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := &K8sClient{restConfig: &rest.Config{Host: server.URL}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := c.Discover(context.Background(), false)
			if err != nil {
				t.Error(err)
				return
			}
			if !out.Partial || len(out.Failures) != 1 || len(out.Resources) != 2 {
				t.Errorf("invalid partial discovery: %#v", out)
			}
		}()
	}
	wg.Wait()
	before := calls.Load()
	out, err := c.Discover(context.Background(), true)
	if err != nil || calls.Load() != before {
		t.Fatal("manual refresh bypassed coalescing/min interval")
	}
	if out.Resources[0].CanonicalResource == "" && out.Resources[1].CanonicalResource == "" {
		t.Fatal("canonical resource not linked")
	}
	_, err = c.ResolveGeneric(context.Background(), ResourceTarget{"broken.test", "v1", "things"}, "list", "apps", false)
	statusCode(t, err, 503)
	_, err = c.ResolveGeneric(context.Background(), ResourceTarget{"example.test", "v1", "missing"}, "list", "apps", false)
	statusCode(t, err, 404)
	c.discovery.mu.Lock()
	c.discovery.attempted = time.Now().Add(-6 * time.Second)
	c.discovery.mu.Unlock()
	if _, err = c.Discover(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if calls.Load() <= before {
		t.Fatal("explicit refresh never occurred")
	}
}
func TestDiscoveryFailureIsNotEmptyCatalog(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer s.Close()
	c := &K8sClient{restConfig: &rest.Config{Host: s.URL}}
	out, err := c.Discover(context.Background(), false)
	if out != nil || err == nil {
		t.Fatal("discovery403 looked empty")
	}
	statusCode(t, err, 403)
}
func TestGenericWatchProjectionAndBookmark(t *testing.T) {
	d := widgetDescriptor()
	u := &unstructured.Unstructured{Object: widgetObject()}
	obj, err := GenericEventObject(d, u, "apps", false)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(obj)
	if strings.Contains(string(b), "hidden-body") {
		t.Fatal("watch leaked raw body")
	}
	bookmark := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"resourceVersion": "opaque-bookmark"}, "spec": map[string]any{"private": "hidden-body"}}}
	out, err := GenericEventObject(d, bookmark, "apps", true)
	if err != nil || len(out.Metadata) != 1 || out.Metadata["resourceVersion"] != "opaque-bookmark" {
		t.Fatal("bookmark projection")
	}
	u.SetKind("Secret")
	if _, err = GenericEventObject(d, u, "apps", false); err == nil {
		t.Fatal("GVK spoof accepted")
	}
}
