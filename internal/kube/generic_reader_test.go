package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"nodus/internal/security"
)

var widgetTarget = ResourceTarget{Group: "example.test", Version: "v1", Resource: "widgets"}

func widgetDescriptor() DiscoveredResource {
	return DiscoveredResource{ResourceTarget: widgetTarget, Kind: "Widget", Namespaced: true, Verbs: []string{"get", "list", "watch"}}
}
func widgetObject() map[string]any {
	return map[string]any{"apiVersion": "example.test/v1", "kind": "Widget", "metadata": map[string]any{"name": "one", "namespace": "apps", "uid": "one-uid", "resourceVersion": "object-rv", "annotations": map[string]any{"last-applied": "hidden-body"}, "managedFields": []any{"hidden-body"}}, "spec": map[string]any{"private": "hidden-body"}, "status": map[string]any{"phase": "Ready"}}
}
func genericTestClient(t *testing.T, h http.HandlerFunc) *K8sClient {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &K8sClient{restConfig: &rest.Config{Host: s.URL}, discovery: discoveryCache{data: &DiscoveryResponse{Resources: []DiscoveredResource{widgetDescriptor()}, FetchedAt: time.Now()}, attempted: time.Now()}}
}
func statusCode(t *testing.T, err error, want int) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error")
	}
	got := security.SanitizeK8sError(err)
	if got.Status != want {
		t.Fatalf("status %d, want %d: %s", got.Status, want, got.Message)
	}
}
func TestGenericCanonicalAndPathBoundary(t *testing.T) {
	var calls atomic.Int32
	c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	for key, d := range CanonicalDescriptors {
		for _, version := range []string{d.Version, "v999"} {
			target := ResourceTarget{d.Group, version, key}
			_, err := c.ResolveGeneric(context.Background(), target, "list", "", false)
			statusCode(t, err, 400)
		}
	}
	for _, resource := range []string{"pods/exec", "../secrets", "widgets%2fstatus", "widgets?host=other", "widgets#x"} {
		_, err := c.ResolveGeneric(context.Background(), ResourceTarget{"example.test", "v1", resource}, "list", "apps", false)
		statusCode(t, err, 400)
	}
	_, err := c.GetGeneric(context.Background(), widgetTarget, "apps", "../secrets")
	statusCode(t, err, 400)
	_, err = c.ResolveGeneric(context.Background(), widgetTarget, "list", "_cluster", false)
	statusCode(t, err, 400)
	if calls.Load() != 0 {
		t.Fatal("invalid target reached upstream")
	}
}
func TestGenericMetadataAndExplicitYAML(t *testing.T) {
	var requests atomic.Int32
	c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" {
			t.Error("mutation request")
		}
		w.Header().Set("Content-Type", "application/json")
		obj := widgetObject()
		obj["spec"].(map[string]any)["sequence"] = int64(9007199254740993)
		obj["status"] = map[string]any{"phase": "Ready", "sensitive": "hidden-body", "conditions": []any{map[string]any{"type": "Available", "status": "True", "extra": "hidden-body"}}}
		json.NewEncoder(w).Encode(obj)
	})
	got, err := c.GetGeneric(context.Background(), widgetTarget, "apps", "one")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), "Available") || got.Item.Status["phase"] != "Ready" {
		t.Fatal("missing projected status")
	}
	if strings.Contains(string(b), "hidden-body") || strings.Contains(string(b), "spec") || strings.Contains(string(b), "annotations") {
		t.Fatal("raw data leaked in metadata response")
	}
	y, err := c.GetGenericYAML(context.Background(), widgetTarget, "apps", "one")
	if err != nil || !strings.Contains(string(y), "hidden-body") {
		t.Fatalf("explicit YAML unavailable: %v", err)
	}
	if !strings.Contains(string(y), "9007199254740993") {
		t.Fatalf("lost int64 precision: %s", y)
	}
	if strings.Contains(string(y), "managedFields") {
		t.Fatal("managedFields retained")
	}
	if requests.Load() != 2 {
		t.Fatal("unexpected automatic reads")
	}
}
func TestGenericRejectsWrongObjectIdentity(t *testing.T) {
	for _, field := range []string{"kind", "apiVersion", "name", "namespace"} {
		t.Run(field, func(t *testing.T) {
			obj := widgetObject()
			if field == "name" || field == "namespace" {
				obj["metadata"].(map[string]any)[field] = "other"
			} else {
				obj[field] = "Secret"
			}
			c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(obj) })
			_, err := c.GetGenericYAML(context.Background(), widgetTarget, "apps", "one")
			statusCode(t, err, 502)
		})
	}
}
func TestGenericTableAndJSONFallback(t *testing.T) {
	for _, mode := range []string{"table", "list", "406", "missing-identity", "forbidden"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Query().Get("limit") != "500" {
					t.Error("page limit missing")
				}
				if mode == "forbidden" {
					w.WriteHeader(403)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				tableRequest := strings.Contains(r.Header.Get("Accept"), "as=Table")
				if mode == "406" && tableRequest {
					w.WriteHeader(406)
					return
				}
				if tableRequest && (mode == "table" || mode == "missing-identity") {
					row := map[string]any{"cells": []any{"one", float64(3)}}
					if mode == "table" {
						row["object"] = widgetObject()
					}
					json.NewEncoder(w).Encode(map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "Table", "metadata": map[string]any{"resourceVersion": "opaque-rv", "continue": "next-token"}, "columnDefinitions": []any{map[string]any{"name": "Name", "type": "string", "format": "name"}, map[string]any{"name": "Replicas", "type": "integer"}}, "rows": []any{row}})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"apiVersion": "example.test/v1", "kind": "WidgetList", "metadata": map[string]any{"resourceVersion": "opaque-rv"}, "items": []any{widgetObject()}})
			})
			out, err := c.ListGeneric(context.Background(), widgetTarget, "apps", "table", "")
			if mode == "forbidden" {
				statusCode(t, err, 403)
				if calls.Load() != 1 {
					t.Fatal("403 masked by fallback")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(out)
			if strings.Contains(string(b), "hidden-body") {
				t.Fatal("Table row object leaked")
			}
			if out.ResourceVersion != "opaque-rv" || len(out.Rows) != 1 || out.Rows[0].Metadata["name"] != "one" {
				t.Fatal("identity/RV lost")
			}
			if mode == "table" {
				if out.View != "table" || out.Rows[0].Cells[1] != float64(3) || out.Continue != "next-token" {
					t.Fatal("native Table lost")
				}
			} else if out.View != "metadata" || len(out.Columns) != 0 {
				t.Fatal("fallback not metadata")
			}
		})
	}
}
func TestGenericTableLimitsAndMalformed(t *testing.T) {
	for _, mode := range []string{"cell", "columns", "shape", "oversized-body"} {
		t.Run(mode, func(t *testing.T) {
			c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if mode == "oversized-body" {
					w.Write([]byte(strings.Repeat("x", genericPageLimit+1)))
					return
				}
				cols := []any{map[string]any{"name": "Test", "type": "string"}}
				cells := []any{"normal"}
				if mode == "cell" {
					cells[0] = strings.Repeat("x", 64*1024+1)
				}
				if mode == "columns" {
					for len(cols) < 65 {
						cols = append(cols, cols[0])
						cells = append(cells, "x")
					}
				}
				if mode == "shape" {
					cells = []any{}
				}
				json.NewEncoder(w).Encode(map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "Table", "metadata": map[string]any{"resourceVersion": "1"}, "columnDefinitions": cols, "rows": []any{map[string]any{"cells": cells, "object": widgetObject()}}})
			})
			_, err := c.ListGeneric(context.Background(), widgetTarget, "apps", "table", "")
			statusCode(t, err, 502)
		})
	}
}
func TestGenericClusterScopeAndUnsupportedVerb(t *testing.T) {
	c := genericTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected upstream request") })
	c.discovery.data.Resources[0].Namespaced = false
	c.discovery.data.Resources[0].Verbs = []string{"list"}
	_, err := c.ResolveGeneric(context.Background(), widgetTarget, "list", "apps", false)
	statusCode(t, err, 400)
	_, err = c.ResolveGeneric(context.Background(), widgetTarget, "get", "_cluster", true)
	statusCode(t, err, 400)
	if _, err = c.ResolveGeneric(context.Background(), widgetTarget, "list", "_cluster", false); err != nil {
		t.Fatal(err)
	}
}
