package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCustomSchemaViaMainDispatch(t *testing.T) {
	t.Run("validation-rejects-extra-params-and-bad-targets", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()
		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		for _, req := range []map[string]any{
			{"action": "customSchema", "kubeconfig": kc, "resource": "example.test/v1/widgets", "namespace": "apps"},
			{"action": "customSchema", "kubeconfig": kc, "resource": "example.test/v1/widgets", "name": "one"},
			{"action": "customSchema", "kubeconfig": kc, "resource": "example.test/v1/widgets", "uid": "u-1"},
			{"action": "customSchema", "kubeconfig": kc, "resource": "example.test/v1/widgets", "container": "c"},
			{"action": "customSchema", "kubeconfig": kc, "resource": "apiextensions.k8s.io/v1/customresourcedefinitions"},
			{"action": "customSchema", "kubeconfig": kc, "resource": "apps/v1/deployments"},
		} {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("flattens-requested-version-without-leaking-raw-schema", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api":
				_ = json.NewEncoder(w).Encode(metav1.APIVersions{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIVersions"}, Versions: []string{"v1"}})
			case "/api/v1":
				_ = json.NewEncoder(w).Encode(metav1.APIResourceList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"}, GroupVersion: "v1"})
			case "/apis":
				_ = json.NewEncoder(w).Encode(metav1.APIGroupList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIGroupList"},
					Groups: []metav1.APIGroup{{
						Name: "example.test",
						Versions: []metav1.GroupVersionForDiscovery{
							{GroupVersion: "example.test/v1", Version: "v1"},
							{GroupVersion: "example.test/v1beta1", Version: "v1beta1"},
						},
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "example.test/v1", Version: "v1"},
					}},
				})
			case "/apis/example.test/v1":
				_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
					TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
					GroupVersion: "example.test/v1",
					APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}},
				})
			case "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/widgets.example.test":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"apiVersion": "apiextensions.k8s.io/v1",
					"kind":       "CustomResourceDefinition",
					"metadata":   map[string]any{"name": "widgets.example.test", "uid": "crd-1", "resourceVersion": "7"},
					"spec": map[string]any{
						"group": "example.test",
						"scope": "Namespaced",
						"names": map[string]any{"plural": "widgets", "kind": "Widget"},
						"versions": []any{
							map[string]any{
								"name":    "v1",
								"served":  true,
								"storage": true,
								"schema": map[string]any{
									"openAPIV3Schema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"spec": map[string]any{
												"type":     "object",
												"required": []any{"replicas"},
												"properties": map[string]any{
													"replicas": map[string]any{
														"type":        "integer",
														"default":     42,
														"example":     "CANARY_EXAMPLE",
														"description": "CANARY_DESCRIPTION",
													},
													"mode": map[string]any{
														"type":    "string",
														"enum":    []any{"CANARY_ENUM"},
														"pattern": "CANARY_PATTERN",
													},
													"weight": map[string]any{
														"x-kubernetes-int-or-string": true,
													},
													"hosts": map[string]any{
														"type": "array",
														"items": map[string]any{
															"type":    "string",
															"default": "CANARY_ITEM_DEFAULT",
														},
													},
													"routes": map[string]any{
														"type": "array",
														"items": map[string]any{
															"type":     "object",
															"required": []any{"path"},
															"properties": map[string]any{
																"path": map[string]any{"type": "string"},
															},
														},
													},
												},
											},
										},
									},
								},
							},
							map[string]any{
								"name":    "v1beta1",
								"served":  false,
								"storage": false,
								"schema": map[string]any{
									"openAPIV3Schema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"legacyOnly": map[string]any{"type": "string"},
										},
									},
								},
							},
						},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "customSchema",
			"kubeconfig": kc,
			"resource":   "example.test/v1/widgets",
		}), 5*time.Second)

		for _, canary := range []string{"CANARY_EXAMPLE", "CANARY_DESCRIPTION", "CANARY_ENUM", "CANARY_PATTERN", "CANARY_ITEM_DEFAULT", "legacyOnly", "openAPIV3Schema", "null"} {
			if strings.Contains(raw, canary) {
				t.Fatalf("leaked %q in customSchema response: %s", canary, raw)
			}
		}

		var got CustomSchemaResponse
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		cs := got.CustomSchema
		if cs.Kind != "Widget" || !cs.Namespaced || cs.Truncated || len(cs.Versions) != 2 {
			t.Fatalf("unexpected customSchema header: %+v", cs)
		}
		if cs.Versions[0] != (SchemaVersion{Name: "v1", Served: true, Storage: true}) ||
			cs.Versions[1] != (SchemaVersion{Name: "v1beta1", Served: false, Storage: false}) {
			t.Fatalf("unexpected versions: %+v", cs.Versions)
		}

		want := map[string]SchemaField{
			"spec":               {Path: "spec", Type: "object", Required: false},
			"spec.hosts":         {Path: "spec.hosts", Type: "array", Required: false},
			"spec.hosts[]":       {Path: "spec.hosts[]", Type: "string", Required: false},
			"spec.mode":          {Path: "spec.mode", Type: "string", Required: false},
			"spec.replicas":      {Path: "spec.replicas", Type: "integer", Required: true},
			"spec.routes":        {Path: "spec.routes", Type: "array", Required: false},
			"spec.routes[]":      {Path: "spec.routes[]", Type: "object", Required: false},
			"spec.routes[].path": {Path: "spec.routes[].path", Type: "string", Required: true},
			"spec.weight":        {Path: "spec.weight", Type: "integer | string", Required: false},
		}
		if len(cs.Fields) != len(want) {
			t.Fatalf("expected %d fields, got %d: %+v", len(want), len(cs.Fields), cs.Fields)
		}
		for _, f := range cs.Fields {
			if w, ok := want[f.Path]; !ok || f != w {
				t.Fatalf("unexpected field %+v (want %+v)", f, w)
			}
		}
	})

	t.Run("missing-forbidden-and-mismatch", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mode   string
			expect string
		}{
			{name: "crd-missing", mode: "missing", expect: errNotFound},
			{name: "crd-forbidden", mode: "forbidden", expect: errForbidden},
			{name: "kind-mismatch", mode: "mismatch", expect: errChanged},
			{name: "unserved-version", mode: "unserved", expect: errNotFound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/api":
						_ = json.NewEncoder(w).Encode(metav1.APIVersions{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIVersions"}, Versions: []string{"v1"}})
					case "/api/v1":
						_ = json.NewEncoder(w).Encode(metav1.APIResourceList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"}, GroupVersion: "v1"})
					case "/apis":
						_ = json.NewEncoder(w).Encode(metav1.APIGroupList{
							TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIGroupList"},
							Groups: []metav1.APIGroup{{
								Name:             "example.test",
								Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "example.test/v1", Version: "v1"}},
								PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "example.test/v1", Version: "v1"},
							}},
						})
					case "/apis/example.test/v1":
						_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
							TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
							GroupVersion: "example.test/v1",
							APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"list"}}},
						})
					case "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/widgets.example.test":
						switch tc.mode {
						case "missing":
							w.WriteHeader(http.StatusNotFound)
						case "forbidden":
							w.WriteHeader(http.StatusForbidden)
						case "mismatch":
							_ = json.NewEncoder(w).Encode(map[string]any{
								"apiVersion": "apiextensions.k8s.io/v1",
								"kind":       "CustomResourceDefinition",
								"metadata":   map[string]any{"name": "widgets.example.test", "uid": "crd-1", "resourceVersion": "1"},
								"spec": map[string]any{
									"group":    "example.test",
									"scope":    "Cluster",
									"names":    map[string]any{"plural": "widgets", "kind": "Widget"},
									"versions": []any{map[string]any{"name": "v1", "served": true, "storage": true}},
								},
							})
						case "unserved":
							_ = json.NewEncoder(w).Encode(map[string]any{
								"apiVersion": "apiextensions.k8s.io/v1",
								"kind":       "CustomResourceDefinition",
								"metadata":   map[string]any{"name": "widgets.example.test", "uid": "crd-1", "resourceVersion": "1"},
								"spec": map[string]any{
									"group":    "example.test",
									"scope":    "Namespaced",
									"names":    map[string]any{"plural": "widgets", "kind": "Widget"},
									"versions": []any{map[string]any{"name": "v1", "served": false, "storage": true}},
								},
							})
						}
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()

				kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
				resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
					"action":     "customSchema",
					"kubeconfig": kc,
					"resource":   "example.test/v1/widgets",
				}), 5*time.Second)
				assertErrorCode(t, resp, tc.expect)
			})
		}
	})
}

func TestFlattenOpenAPISchemaBounds(t *testing.T) {
	t.Run("truncates-deep-nesting", func(t *testing.T) {
		node := map[string]any{"type": "string"}
		for i := maxSchemaDepth + 2; i >= 0; i-- {
			node = map[string]any{
				"type":       "object",
				"properties": map[string]any{fmt.Sprintf("l%d", i): node},
			}
		}
		raw, _ := json.Marshal(node)
		fields, truncated, errCode := flattenOpenAPISchema(raw)
		if errCode != "" || !truncated || len(fields) != maxSchemaDepth {
			t.Fatalf("expected depth truncation at %d, got len=%d truncated=%v err=%q", maxSchemaDepth, len(fields), truncated, errCode)
		}
	})

	t.Run("truncates-field-count", func(t *testing.T) {
		props := map[string]any{}
		for i := range maxSchemaFields + 20 {
			props[fmt.Sprintf("f%04d", i)] = map[string]any{"type": "string"}
		}
		raw, _ := json.Marshal(map[string]any{"type": "object", "properties": props})
		fields, truncated, errCode := flattenOpenAPISchema(raw)
		if errCode != "" || !truncated || len(fields) != maxSchemaFields {
			t.Fatalf("expected count truncation at %d, got len=%d truncated=%v err=%q", maxSchemaFields, len(fields), truncated, errCode)
		}
	})

	t.Run("rejects-oversized-schema-bytes", func(t *testing.T) {
		raw := json.RawMessage(`{"type":"object","description":"` + strings.Repeat("a", maxSchemaBytes) + `"}`)
		_, _, errCode := flattenOpenAPISchema(raw)
		if errCode != errTooLarge {
			t.Fatalf("expected %q, got %q", errTooLarge, errCode)
		}
	})

	t.Run("skipped-unsupported-oversized-or-malformed-properties-set-truncated", func(t *testing.T) {
		cases := []struct {
			name   string
			schema map[string]any
			want   []SchemaField
		}{
			{
				name: "unsupported-property-name",
				schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"bad/name": map[string]any{"type": "string"},
						"good":     map[string]any{"type": "integer"},
					},
				},
				want: []SchemaField{{Path: "good", Type: "integer", Required: false}},
			},
			{
				name: "oversized-property-name",
				schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						strings.Repeat("x", maxSchemaPropBytes+1): map[string]any{"type": "string"},
						"ok": map[string]any{"type": "boolean"},
					},
				},
				want: []SchemaField{{Path: "ok", Type: "boolean", Required: false}},
			},
			{
				name: "malformed-property-value",
				schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"broken": "not-an-object",
						"valid":  map[string]any{"type": "string"},
					},
				},
				want: []SchemaField{{Path: "valid", Type: "string", Required: false}},
			},
			{
				name: "malformed-nested-properties",
				schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"spec": map[string]any{
							"type":       "object",
							"properties": []any{"bad"},
						},
					},
				},
				want: []SchemaField{{Path: "spec", Type: "object", Required: false}},
			},
			{
				name: "malformed-items-tuple-array",
				schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"spec": map[string]any{
							"type":  "array",
							"items": []any{map[string]any{"type": "string"}},
						},
					},
				},
				want: []SchemaField{{Path: "spec", Type: "array", Required: false}},
			},
			{
				name: "malformed-root-properties",
				schema: map[string]any{
					"type":       "object",
					"properties": "not-a-map",
				},
				want: []SchemaField{},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw, _ := json.Marshal(tc.schema)
				fields, truncated, errCode := flattenOpenAPISchema(raw)
				if errCode != "" || !truncated {
					t.Fatalf("expected truncated=true err='', got truncated=%v err=%q fields=%+v", truncated, errCode, fields)
				}
				if len(fields) != len(tc.want) {
					t.Fatalf("expected %d fields (%+v), got %d (%+v)", len(tc.want), tc.want, len(fields), fields)
				}
				for i := range tc.want {
					if fields[i] != tc.want[i] {
						t.Fatalf("field[%d] = %+v, want %+v", i, fields[i], tc.want[i])
					}
				}
			})
		}
	})

	t.Run("literal-dots-do-not-collide-with-nested-paths", func(t *testing.T) {
		schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"x.y": map[string]any{"type": "boolean"},
				"spec": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"a": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"b": map[string]any{"type": "integer"},
							},
						},
						"a.b": map[string]any{"type": "string"},
						"list": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"k.v": map[string]any{"type": "number"},
								},
							},
						},
					},
				},
			},
		}
		raw, _ := json.Marshal(schema)
		fields, truncated, errCode := flattenOpenAPISchema(raw)
		if errCode != "" || truncated {
			t.Fatalf("unexpected err=%q truncated=%v fields=%+v", errCode, truncated, fields)
		}
		want := map[string]SchemaField{
			`["x.y"]`:            {Path: `["x.y"]`, Type: "boolean", Required: false},
			`spec`:               {Path: `spec`, Type: "object", Required: false},
			`spec.a`:             {Path: `spec.a`, Type: "object", Required: false},
			`spec.a.b`:           {Path: `spec.a.b`, Type: "integer", Required: false},
			`spec["a.b"]`:        {Path: `spec["a.b"]`, Type: "string", Required: false},
			`spec.list`:          {Path: `spec.list`, Type: "array", Required: false},
			`spec.list[]`:        {Path: `spec.list[]`, Type: "object", Required: false},
			`spec.list[]["k.v"]`: {Path: `spec.list[]["k.v"]`, Type: "number", Required: false},
		}
		if len(fields) != len(want) {
			t.Fatalf("expected %d distinct fields, got %d: %+v", len(want), len(fields), fields)
		}
		seen := map[string]bool{}
		for _, f := range fields {
			if seen[f.Path] {
				t.Fatalf("duplicate flattened path %q", f.Path)
			}
			seen[f.Path] = true
			if w, ok := want[f.Path]; !ok || f != w {
				t.Fatalf("unexpected field %+v (want %+v)", f, w)
			}
		}
	})
}
