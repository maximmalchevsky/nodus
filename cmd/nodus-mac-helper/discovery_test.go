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

	"nodus/internal/kube"
)

func mustMarshalDiscoveryJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return string(b)
}

func TestValidDiscoveryRequest(t *testing.T) {
	valid := []Request{
		{Action: "discovery"},
		{Action: "discovery", Context: "ctx"},
		{Action: "customResources", Resource: "example.test/v1/widgets"},
		{Action: "customResources", Context: "ctx", Resource: "example.test/v1/widgets", Namespace: "apps"},
		{Action: "customResources", Resource: "argoproj.io/v1alpha1/applications"},
		{Action: "customResources", Resource: "kustomize.toolkit.fluxcd.io/v1beta2/kustomizations", Namespace: "flux-system"},
		{Action: "customSchema", Resource: "example.test/v1/widgets"},
		{Action: "customSchema", Context: "ctx", Resource: "argoproj.io/v1alpha1/applications"},
	}
	for _, req := range valid {
		if !validDiscoveryRequest(req) {
			t.Errorf("expected valid request: %+v", req)
		}
	}

	invalid := []Request{
		// Wrong/other actions.
		{Action: ""},
		{Action: "pods"},
		{Action: "contexts"},
		{Action: "genericYAML", Resource: "example.test/v1/widgets"},
		// Unexpected fields on discovery.
		{Action: "discovery", Resource: "example.test/v1/widgets"},
		{Action: "discovery", Namespace: "apps"},
		{Action: "discovery", Name: "one"},
		{Action: "discovery", UID: "u-1"},
		{Action: "discovery", Container: "c"},
		// Unexpected fields or invalid namespace on customResources.
		{Action: "customResources", Resource: "example.test/v1/widgets", Name: "one"},
		{Action: "customResources", Resource: "example.test/v1/widgets", UID: "u-1"},
		{Action: "customResources", Resource: "example.test/v1/widgets", Container: "c"},
		{Action: "customResources", Resource: "example.test/v1/widgets", Namespace: "*"},
		{Action: "customResources", Resource: "example.test/v1/widgets", Namespace: "_cluster"},
		{Action: "customResources", Resource: "example.test/v1/widgets", Namespace: "BAD/NS"},
		// Unexpected fields on customSchema (namespace forbidden).
		{Action: "customSchema", Resource: "example.test/v1/widgets", Namespace: "apps"},
		{Action: "customSchema", Resource: "example.test/v1/widgets", Namespace: "_cluster"},
		{Action: "customSchema", Resource: "example.test/v1/widgets", Name: "one"},
		{Action: "customSchema", Resource: "example.test/v1/widgets", UID: "u-1"},
		{Action: "customSchema", Resource: "example.test/v1/widgets", Container: "c"},
		{Action: "customSchema", Resource: "apps/v1/deployments"},
		{Action: "customSchema", Resource: "apiextensions.k8s.io/v1/customresourcedefinitions"},
		{Action: "customSchema", Resource: "example.test/v1/widgets/status"},
		// Malformed target strings.
		{Action: "customResources", Resource: ""},
		{Action: "customResources", Resource: "widgets"},
		{Action: "customResources", Resource: "v1/widgets"},
		{Action: "customResources", Resource: "/v1/widgets"},
		{Action: "customResources", Resource: "_core/v1/pods"},
		{Action: "customResources", Resource: "example.test/v1/widgets/status"},
		{Action: "customResources", Resource: "example.test/v1/widgets/"},
		{Action: "customResources", Resource: " example.test/v1/widgets"},
		{Action: "customResources", Resource: "example.test/v1/widgets "},
		{Action: "customResources", Resource: "example.test/v1/widgets?x=1"},
		{Action: "customResources", Resource: "example.test/v1/widgets#frag"},
		{Action: "customResources", Resource: "example.test/v1/widgets%2fstatus"},
		{Action: "customResources", Resource: "example.test/v1/../secrets"},
		{Action: "customResources", Resource: "example..test/v1/widgets"},
		{Action: "customResources", Resource: ".example.test/v1/widgets"},
		{Action: "customResources", Resource: "example.test./v1/widgets"},
		{Action: "customResources", Resource: "EXAMPLE.TEST/v1/widgets"},
		{Action: "customResources", Resource: "example.test/V1/widgets"},
		{Action: "customResources", Resource: "example.test/1v/widgets"},
		{Action: "customResources", Resource: "example.test/v1/Widgets"},
		{Action: "customResources", Resource: "example.test/v1/widgets.sub"},
		// Built-in, reserved, and canonical groups/resources.
		{Action: "customResources", Resource: "apps/v1/deployments"},
		{Action: "customResources", Resource: "batch/v1/jobs"},
		{Action: "customResources", Resource: "autoscaling/v2/horizontalpodautoscalers"},
		{Action: "customResources", Resource: "policy/v1/poddisruptionbudgets"},
		{Action: "customResources", Resource: "extensions/v1beta1/ingresses"},
		{Action: "customResources", Resource: "apiextensions.k8s.io/v1/customresourcedefinitions"},
		{Action: "customResources", Resource: "networking.k8s.io/v1/ingresses"},
		{Action: "customResources", Resource: "networking.k8s.io/v1/ingressclasses"},
		{Action: "customResources", Resource: "rbac.authorization.k8s.io/v1/clusterroles"},
		{Action: "customResources", Resource: "authentication.k8s.io/v1/tokenreviews"},
		{Action: "customResources", Resource: "authorization.k8s.io/v1/selfsubjectaccessreviews"},
		{Action: "customResources", Resource: "certificates.k8s.io/v1/certificatesigningrequests"},
		{Action: "customResources", Resource: "storage.k8s.io/v1/storageclasses"},
		{Action: "customResources", Resource: "coordination.k8s.io/v1/leases"},
		{Action: "customResources", Resource: "discovery.k8s.io/v1/endpointslices"},
		{Action: "customResources", Resource: "events.k8s.io/v1/events"},
		{Action: "customResources", Resource: "node.k8s.io/v1/runtimeclasses"},
		{Action: "customResources", Resource: "scheduling.k8s.io/v1/priorityclasses"},
		{Action: "customResources", Resource: "admissionregistration.k8s.io/v1/validatingwebhookconfigurations"},
		{Action: "customResources", Resource: "apiregistration.k8s.io/v1/apiservices"},
		{Action: "customResources", Resource: "flowcontrol.apiserver.k8s.io/v1/flowschemas"},
		{Action: "customResources", Resource: "metrics.k8s.io/v1beta1/pods"},
		{Action: "customResources", Resource: "custom.metrics.k8s.io/v1beta1/pods"},
		{Action: "customResources", Resource: "external.metrics.k8s.io/v1beta1/metrics"},
		{Action: "customResources", Resource: "k8s.io/v1/widgets"},
		{Action: "customResources", Resource: "kubernetes.io/v1/widgets"},
	}
	for _, req := range invalid {
		if validDiscoveryRequest(req) {
			t.Errorf("expected invalid request: %+v", req)
		}
	}
}

func TestHandleDiscoveryViaMainDispatch(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			_ = json.NewEncoder(w).Encode(metav1.APIVersions{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIVersions"},
				Versions: []string{"v1"},
			})
		case "/api/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
					{Name: "pods/exec", Kind: "PodExecOptions", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
				},
			})
		case "/apis":
			_ = json.NewEncoder(w).Encode(metav1.APIGroupList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIGroupList"},
				Groups: []metav1.APIGroup{
					{
						Name:             "example.test",
						Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "example.test/v1", Version: "v1"}},
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "example.test/v1", Version: "v1"},
					},
					{
						Name:             "rbac.authorization.k8s.io",
						Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "rbac.authorization.k8s.io/v1", Version: "v1"}},
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "rbac.authorization.k8s.io/v1", Version: "v1"},
					},
					{
						Name:             "denied.test",
						Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "denied.test/v1", Version: "v1"}},
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "denied.test/v1", Version: "v1"},
					},
					{
						Name:             "broken.test",
						Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "broken.test/v1", Version: "v1"}},
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "broken.test/v1", Version: "v1"},
					},
				},
			})
		case "/apis/example.test/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
				GroupVersion: "example.test/v1",
				APIResources: []metav1.APIResource{
					{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
					{Name: "widgets/status", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
					{Name: "writeonly", Kind: "WriteOnly", Namespaced: true, Verbs: metav1.Verbs{"create"}},
				},
			})
		case "/apis/rbac.authorization.k8s.io/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
				GroupVersion: "rbac.authorization.k8s.io/v1",
				APIResources: []metav1.APIResource{
					{Name: "roles", Kind: "Role", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
				},
			})
		case "/apis/denied.test/v1":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "v1",
				"kind":       "Status",
				"status":     "Failure",
				"code":       403,
				"message":    "CANARY_FORBIDDEN_RAW_DETAIL",
			})
		case "/apis/broken.test/v1":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("CANARY_INTERNAL_RAW_DETAIL"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

	// Invalid request rejected in decodeRequest before network or config parsing.
	badResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "discovery",
		"kubeconfig": kc,
		"namespace":  "default",
	}), 5*time.Second)
	assertErrorCode(t, badResp, errInvalidRequest)
	if hits.Load() != 0 {
		t.Fatalf("expected 0 hits on invalid request, got %d", hits.Load())
	}

	// Missing kubeconfig returns invalidConfig.
	missingKCResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action": "discovery",
	}), 5*time.Second)
	assertErrorCode(t, missingKCResp, errInvalidConfig)

	// Valid request flows through handleIO -> handleRequest -> handleDiscovery.
	_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "discovery",
		"kubeconfig": kc,
	}), 5*time.Second)
	for _, canary := range []string{"CANARY_FORBIDDEN_RAW_DETAIL", "CANARY_INTERNAL_RAW_DETAIL", "null"} {
		if strings.Contains(raw, canary) {
			t.Fatalf("leaked %q in discovery response: %s", canary, raw)
		}
	}

	var got DiscoveryActionResponse
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Discovery.Partial || len(got.Discovery.Failures) != 2 {
		t.Fatalf("expected partial discovery with 2 failures, got %+v", got.Discovery)
	}
	if len(got.Discovery.Resources) != 3 {
		t.Fatalf("expected 3 listable resources (pods, widgets, roles), got %+v", got.Discovery.Resources)
	}

	browsable := map[string]bool{}
	for _, r := range got.Discovery.Resources {
		browsable[r.Group+"/"+r.Version+"/"+r.Resource] = r.Browsable
	}
	if !browsable["example.test/v1/widgets"] {
		t.Fatalf("expected example.test/v1/widgets browsable=true, got %+v", browsable)
	}
	if browsable["/v1/pods"] {
		t.Fatalf("expected core pods browsable=false, got %+v", browsable)
	}
	if browsable["rbac.authorization.k8s.io/v1/roles"] {
		t.Fatalf("expected reserved rbac roles browsable=false, got %+v", browsable)
	}
	if !strings.Contains(raw, `"browsable":false`) || !strings.Contains(raw, `"browsable":true`) {
		t.Fatalf("expected explicit browsable bools on wire: %s", raw)
	}

	for _, f := range got.Discovery.Failures {
		switch f.Group {
		case "denied.test":
			if f.Code != "FORBIDDEN" || f.Message != "Forbidden: insufficient permissions" {
				t.Fatalf("unexpected denied failure: %+v", f)
			}
		case "broken.test":
			if f.Code != "INTERNAL" || f.Message != "API group could not be discovered" {
				t.Fatalf("unexpected broken failure: %+v", f)
			}
		default:
			t.Fatalf("unexpected failure group: %+v", f)
		}
	}
}

func TestSanitizeDiscoveryResponseDropsRawCodesAndBadKeys(t *testing.T) {
	in := &kube.DiscoveryResponse{
		Partial: true,
		Resources: []kube.DiscoveredResource{
			{ResourceTarget: kube.ResourceTarget{Group: "example.test", Version: "v1", Resource: "widgets"}, Kind: "Widget", Namespaced: true, Verbs: []string{"list"}},
			{ResourceTarget: kube.ResourceTarget{Group: "example.test", Version: "v1", Resource: "nolist"}, Kind: "NoList", Namespaced: true, Verbs: []string{"get"}},
			{ResourceTarget: kube.ResourceTarget{Group: "apps", Version: "v1", Resource: "deployments"}, Kind: "Deployment", Namespaced: true, Verbs: []string{"list"}, CanonicalResource: "deployments"},
		},
		Failures: []kube.DiscoveryFailure{
			{Group: "evil.test", Version: "v1", Code: "RAW_CODE_CANARY", Message: "RAW_MSG_CANARY"},
			{Group: "../bad", Version: "v1", Code: "FORBIDDEN", Message: "bad"},
			{Group: "ok.test", Version: "v1/bad", Code: "FORBIDDEN", Message: "bad"},
		},
	}
	out := sanitizeDiscoveryResponse(in)
	raw := mustMarshalDiscoveryJSON(t, out)
	for _, canary := range []string{"RAW_CODE_CANARY", "RAW_MSG_CANARY", "../bad", "v1/bad", "null"} {
		if strings.Contains(raw, canary) {
			t.Fatalf("leaked %q in sanitized discovery: %s", canary, raw)
		}
	}
	if !out.Resources[0].Browsable || out.Resources[1].Browsable || out.Resources[2].Browsable {
		t.Fatalf("unexpected browsable flags: %+v", out.Resources)
	}
	if len(out.Failures) != 1 || out.Failures[0].Code != "UNREACHABLE" || out.Failures[0].Message != "API group could not be discovered" {
		t.Fatalf("unexpected sanitized failures: %+v", out.Failures)
	}
}

func TestHandleDiscoveryFullFailure(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("CANARY_403_BODY"))
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
	resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "discovery",
		"kubeconfig": kc,
	}), 5*time.Second)
	assertErrorCode(t, resp, errForbidden)
}

func TestHandleCustomResourcesViaMainDispatch(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
		}
		if strings.Contains(r.URL.Path, "getonly") || strings.Contains(r.URL.Path, "missing") {
			t.Errorf("unexpected request to disallowed/missing path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			_ = json.NewEncoder(w).Encode(metav1.APIVersions{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIVersions"},
				Versions: []string{"v1"},
			})
		case "/api/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{},
			})
		case "/apis":
			_ = json.NewEncoder(w).Encode(metav1.APIGroupList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIGroupList"},
				Groups: []metav1.APIGroup{
					{
						Name:             "example.test",
						Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "example.test/v1", Version: "v1"}},
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "example.test/v1", Version: "v1"},
					},
				},
			})
		case "/apis/example.test/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
				GroupVersion: "example.test/v1",
				APIResources: []metav1.APIResource{
					{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
					{Name: "globalwidgets", Kind: "GlobalWidget", Namespaced: false, Verbs: metav1.Verbs{"list"}},
					{Name: "getonly", Kind: "GetOnly", Namespaced: true, Verbs: metav1.Verbs{"get"}},
				},
			})
		case "/apis/example.test/v1/widgets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "example.test/v1",
				"kind":       "WidgetList",
				"metadata":   map[string]any{"resourceVersion": "10"},
				"items": []any{
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata": map[string]any{
							"uid":               "w-2",
							"name":              "zeta",
							"namespace":         "prod",
							"creationTimestamp": "2026-01-02T03:04:05Z",
						},
					},
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata": map[string]any{
							"uid":               "w-1",
							"name":              "alpha",
							"namespace":         "apps",
							"creationTimestamp": "2026-01-02T03:04:05Z",
							"labels":            map[string]any{"CANARY_LABEL_KEY": "CANARY_LABEL_VAL"},
							"annotations":       map[string]any{"note": "CANARY_ANNOTATION"},
							"managedFields":     []any{map[string]any{"manager": "CANARY_MANAGER"}},
						},
						"spec":   map[string]any{"secret": "CANARY_SPEC"},
						"status": map[string]any{"token": "CANARY_STATUS"},
					},
					// Duplicate UID must be dropped.
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata":   map[string]any{"uid": "w-1", "name": "dup", "namespace": "apps"},
					},
					// Missing UID must be dropped.
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata":   map[string]any{"name": "no-uid", "namespace": "apps"},
					},
					// Invalid UID must be dropped.
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata":   map[string]any{"uid": "bad/uid with space", "name": "bad-uid", "namespace": "apps"},
					},
				},
			})
		case "/apis/example.test/v1/namespaces/apps/widgets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "example.test/v1",
				"kind":       "WidgetList",
				"metadata":   map[string]any{"resourceVersion": "11"},
				"items": []any{
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata": map[string]any{
							"uid":       "w-2",
							"name":      "beta",
							"namespace": "apps",
						},
					},
				},
			})
		case "/apis/example.test/v1/globalwidgets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "example.test/v1",
				"kind":       "GlobalWidgetList",
				"metadata":   map[string]any{"resourceVersion": "12"},
				"items": []any{
					map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "GlobalWidget",
						"metadata": map[string]any{
							"uid":               "gw-1",
							"name":              "cluster-one",
							"creationTimestamp": "2026-02-03T04:05:06.789Z",
						},
						"spec": map[string]any{"password": "CANARY_GLOBAL_SPEC"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

	// Namespaced all-namespaces list strips custom fields, drops invalid/dup UIDs, sorts stably.
	_, allRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1/widgets",
	}), 5*time.Second)
	for _, canary := range []string{"CANARY_LABEL_KEY", "CANARY_LABEL_VAL", "CANARY_ANNOTATION", "CANARY_MANAGER", "CANARY_SPEC", "CANARY_STATUS", "no-uid", "bad-uid", "null"} {
		if strings.Contains(allRaw, canary) {
			t.Fatalf("leaked %q in customResources response: %s", canary, allRaw)
		}
	}
	var gotAll CustomResourcesResponse
	if err := json.Unmarshal([]byte(allRaw), &gotAll); err != nil {
		t.Fatal(err)
	}
	if gotAll.CustomResources.Kind != "Widget" || !gotAll.CustomResources.Namespaced || !gotAll.CustomResources.Truncated {
		t.Fatalf("expected truncated=true due to skipped invalid/duplicate UID rows, got %+v", gotAll.CustomResources)
	}
	if len(gotAll.CustomResources.Items) != 2 {
		t.Fatalf("expected 2 unique valid items, got %+v", gotAll.CustomResources.Items)
	}
	wantTS := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Unix()
	if gotAll.CustomResources.Items[0] != (CustomResourceItem{UID: "w-1", Name: "alpha", Namespace: "apps", CreatedAt: wantTS}) ||
		gotAll.CustomResources.Items[1] != (CustomResourceItem{UID: "w-2", Name: "zeta", Namespace: "prod", CreatedAt: wantTS}) {
		t.Fatalf("unexpected sorted items: %+v", gotAll.CustomResources.Items)
	}

	// Namespaced single-namespace list succeeds and sets createdAt to 0 when omitted.
	_, nsRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1/widgets",
		"namespace":  "apps",
	}), 5*time.Second)
	var gotNS CustomResourcesResponse
	if err := json.Unmarshal([]byte(nsRaw), &gotNS); err != nil {
		t.Fatal(err)
	}
	if len(gotNS.CustomResources.Items) != 1 || gotNS.CustomResources.Items[0].UID != "w-2" || gotNS.CustomResources.Items[0].CreatedAt != 0 || gotNS.CustomResources.Truncated {
		t.Fatalf("unexpected namespaced response: %+v", gotNS)
	}

	// Cluster-scoped resource rejects namespace, succeeds when omitted.
	clusterErr, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1/globalwidgets",
		"namespace":  "apps",
	}), 5*time.Second)
	assertErrorCode(t, clusterErr, errInvalidRequest)

	_, clusterRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1/globalwidgets",
	}), 5*time.Second)
	if strings.Contains(clusterRaw, "CANARY_GLOBAL_SPEC") {
		t.Fatalf("leaked spec in cluster-scoped response: %s", clusterRaw)
	}
	var gotCluster CustomResourcesResponse
	if err := json.Unmarshal([]byte(clusterRaw), &gotCluster); err != nil {
		t.Fatal(err)
	}
	wantGlobalTS := time.Date(2026, 2, 3, 4, 5, 6, 789000000, time.UTC).Unix()
	if gotCluster.CustomResources.Namespaced || gotCluster.CustomResources.Truncated || len(gotCluster.CustomResources.Items) != 1 ||
		gotCluster.CustomResources.Items[0].Namespace != "" || gotCluster.CustomResources.Items[0].CreatedAt != wantGlobalTS {
		t.Fatalf("unexpected cluster response: %+v", gotCluster)
	}

	// Resource without list verb and missing resource both return notFound.
	getOnlyErr, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1/getonly",
	}), 5*time.Second)
	assertErrorCode(t, getOnlyErr, errNotFound)

	missingErr, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1/missing",
	}), 5*time.Second)
	assertErrorCode(t, missingErr, errNotFound)
}

func TestHandleCustomResourcesPaginationAndTruncation(t *testing.T) {
	t.Run("truncates-at-maxListItems", func(t *testing.T) {
		var pageCalls atomic.Int32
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
			case "/apis/example.test/v1/widgets":
				p := int(pageCalls.Add(1))
				items := make([]any, 0, 500)
				for i := range 500 {
					items = append(items, map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "Widget",
						"metadata": map[string]any{
							"uid":       fmt.Sprintf("u-%d-%d", p, i),
							"name":      fmt.Sprintf("w-%d-%d", p, i),
							"namespace": "apps",
						},
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"apiVersion": "example.test/v1",
					"kind":       "WidgetList",
					"metadata": map[string]any{
						"resourceVersion": "50",
						"continue":        fmt.Sprintf("tok-%d", p),
					},
					"items": items,
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "customResources",
			"kubeconfig": kc,
			"resource":   "example.test/v1/widgets",
		}), 5*time.Second)
		var got CustomResourcesResponse
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.CustomResources.Items) != maxListItems || !got.CustomResources.Truncated {
			t.Fatalf("expected %d truncated items, got len=%d truncated=%v", maxListItems, len(got.CustomResources.Items), got.CustomResources.Truncated)
		}
		if pageCalls.Load() != 4 {
			t.Fatalf("expected 4 page calls, got %d", pageCalls.Load())
		}
	})

	t.Run("truncates-on-repeated-continue-token", func(t *testing.T) {
		var pageCalls atomic.Int32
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
			case "/apis/example.test/v1/widgets":
				pageCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"apiVersion": "example.test/v1",
					"kind":       "WidgetList",
					"metadata": map[string]any{
						"resourceVersion": "50",
						"continue":        "stuck-token",
					},
					"items": []any{
						map[string]any{
							"apiVersion": "example.test/v1",
							"kind":       "Widget",
							"metadata":   map[string]any{"uid": "u-1", "name": "w-1", "namespace": "apps"},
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
			"action":     "customResources",
			"kubeconfig": kc,
			"resource":   "example.test/v1/widgets",
		}), 5*time.Second)
		var got CustomResourcesResponse
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		if !got.CustomResources.Truncated || pageCalls.Load() != 2 {
			t.Fatalf("expected truncation after 2 calls on stuck token, got truncated=%v calls=%d", got.CustomResources.Truncated, pageCalls.Load())
		}
	})

	t.Run("skipped-rows-set-truncated-and-continue-paging", func(t *testing.T) {
		var pageCalls atomic.Int32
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
			case "/apis/example.test/v1/widgets":
				p := pageCalls.Add(1)
				switch r.URL.Query().Get("continue") {
				case "":
					if p != 1 {
						t.Errorf("expected first call with empty continue, got call %d", p)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "WidgetList",
						"metadata":   map[string]any{"resourceVersion": "60", "continue": "page-2"},
						"items": []any{
							// Invalid UID on page 1 must set truncated without halting pagination.
							map[string]any{
								"apiVersion": "example.test/v1",
								"kind":       "Widget",
								"metadata":   map[string]any{"uid": "bad uid", "name": "skip-1", "namespace": "apps"},
							},
							map[string]any{
								"apiVersion": "example.test/v1",
								"kind":       "Widget",
								"metadata":   map[string]any{"uid": "u-1", "name": "w-1", "namespace": "apps"},
							},
						},
					})
				case "page-2":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "WidgetList",
						"metadata":   map[string]any{"resourceVersion": "60", "continue": "page-3"},
						"items": []any{
							// Duplicate UID across pages must set truncated without halting pagination.
							map[string]any{
								"apiVersion": "example.test/v1",
								"kind":       "Widget",
								"metadata":   map[string]any{"uid": "u-1", "name": "dup-1", "namespace": "apps"},
							},
							map[string]any{
								"apiVersion": "example.test/v1",
								"kind":       "Widget",
								"metadata":   map[string]any{"uid": "u-2", "name": "w-2", "namespace": "apps"},
							},
						},
					})
				case "page-3":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"apiVersion": "example.test/v1",
						"kind":       "WidgetList",
						"metadata":   map[string]any{"resourceVersion": "60"},
						"items": []any{
							map[string]any{
								"apiVersion": "example.test/v1",
								"kind":       "Widget",
								"metadata":   map[string]any{"uid": "u-3", "name": "w-3", "namespace": "apps"},
							},
						},
					})
				default:
					t.Errorf("unexpected continue token %q", r.URL.Query().Get("continue"))
					http.NotFound(w, r)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "customResources",
			"kubeconfig": kc,
			"resource":   "example.test/v1/widgets",
		}), 5*time.Second)
		var got CustomResourcesResponse
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		if pageCalls.Load() != 3 {
			t.Fatalf("expected all 3 pages fetched, got %d", pageCalls.Load())
		}
		if !got.CustomResources.Truncated {
			t.Fatalf("expected truncated=true when rows were skipped, got %+v", got.CustomResources)
		}
		if len(got.CustomResources.Items) != 3 ||
			got.CustomResources.Items[0].UID != "u-1" ||
			got.CustomResources.Items[1].UID != "u-2" ||
			got.CustomResources.Items[2].UID != "u-3" {
			t.Fatalf("expected items [u-1 u-2 u-3], got %+v", got.CustomResources.Items)
		}
	})
}

func TestHandleCustomResourcesNonPreferredServedVersion(t *testing.T) {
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
				"metadata":   map[string]any{"name": "widgets.example.test", "uid": "crd-1", "resourceVersion": "1"},
				"spec": map[string]any{
					"group": "example.test",
					"scope": "Namespaced",
					"names": map[string]any{"plural": "widgets", "kind": "Widget"},
					"versions": []any{
						map[string]any{"name": "v1", "served": true, "storage": true},
						map[string]any{"name": "v1beta1", "served": true, "storage": false},
					},
				},
			})
		case "/apis/example.test/v1beta1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
				GroupVersion: "example.test/v1beta1",
				APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}},
			})
		case "/apis/example.test/v1beta1/widgets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "example.test/v1beta1",
				"kind":       "WidgetList",
				"metadata":   map[string]any{"resourceVersion": "20"},
				"items": []any{
					map[string]any{
						"apiVersion": "example.test/v1beta1",
						"kind":       "Widget",
						"metadata":   map[string]any{"uid": "wb-1", "name": "legacy", "namespace": "apps"},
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
		"action":     "customResources",
		"kubeconfig": kc,
		"resource":   "example.test/v1beta1/widgets",
	}), 5*time.Second)
	var got CustomResourcesResponse
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.CustomResources.Target.Version != "v1beta1" || len(got.CustomResources.Items) != 1 || got.CustomResources.Items[0].UID != "wb-1" {
		t.Fatalf("unexpected non-preferred response: %+v", got)
	}
}
