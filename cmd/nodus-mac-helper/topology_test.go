package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"nodus/internal/kube"
)

func boolPtr(v bool) *bool { return &v }

func callTopology(t *testing.T, ctx context.Context, kc []byte, req Request) (any, string) {
	t.Helper()
	parsed, err := kube.ParseAndValidate(kc, kube.SourceUpload, nil)
	if err != nil {
		t.Fatalf("parse kubeconfig: %v", err)
	}
	resp := runTopology(ctx, parsed, req)
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal topology response: %v", err)
	}
	return resp, string(b)
}

func TestTopologyValidation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
	invalid := []Request{
		{Action: "topology", Kubeconfig: kc},
		{Action: "topology", Kubeconfig: kc, Namespace: ""},
		{Action: "topology", Kubeconfig: kc, Namespace: "*"},
		{Action: "topology", Kubeconfig: kc, Namespace: "_cluster"},
		{Action: "topology", Kubeconfig: kc, Namespace: "BAD/NS"},
		{Action: "topology", Kubeconfig: kc, Namespace: "apps", Resource: "pods"},
		{Action: "topology", Kubeconfig: kc, Namespace: "apps", Name: "api"},
		{Action: "topology", Kubeconfig: kc, Namespace: "apps", UID: "u-1"},
		{Action: "topology", Kubeconfig: kc, Namespace: "apps", Container: "app"},
	}
	for _, req := range invalid {
		resp, _ := callTopology(t, context.Background(), kc, req)
		errResp, ok := resp.(ErrorResponse)
		if !ok || errResp.Error != errInvalidRequest {
			t.Fatalf("expected invalidRequest for %+v, got %+v", req, resp)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP hits on invalid requests, got %d", hits.Load())
	}
}

func TestTopologySyntheticGraphDeterminismAndGetOnly(t *testing.T) {
	const ns = "apps"
	ctrlTrue := true
	ctrlFalse := false
	pathType := networkingv1.PathTypePrefix

	var listHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET only, got %s %s", r.Method, r.URL.Path)
		}
		listHits.Add(1)
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/apps/deployments":
			writeJSON(w, http.StatusOK, appsv1.DeploymentList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
				Items: []appsv1.Deployment{
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace:   ns,
							Name:        "web",
							UID:         "dep-1",
							Annotations: map[string]string{"secret": "CANARY_TOPO_DEP_ANN"},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "isolated-dep",
							UID:       "dep-iso",
						},
					},
				},
			})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			writeJSON(w, http.StatusOK, appsv1.ReplicaSetList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"},
				Items: []appsv1.ReplicaSet{
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-rs",
							UID:       "rs-1",
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "apps/v1",
								Kind:       "Deployment",
								Name:       "web",
								UID:        "dep-1",
								Controller: &ctrlTrue,
							}},
						},
					},
				},
			})
		case "/api/v1/namespaces/apps/pods":
			writeJSON(w, http.StatusOK, corev1.PodList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
				Items: []corev1.Pod{
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-pod-ready",
							UID:       "pod-r",
							Labels:    map[string]string{"app": "web"},
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "apps/v1",
								Kind:       "ReplicaSet",
								Name:       "web-rs",
								UID:        "rs-1",
								Controller: &ctrlTrue,
							}},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name:  "web",
								Env:   []corev1.EnvVar{{Name: "TOKEN", Value: "CANARY_TOPO_POD_ENV"}},
								Image: "example.invalid/web:1",
							}},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-pod-notready",
							UID:       "pod-nr",
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "apps/v1",
								Kind:       "ReplicaSet",
								Name:       "web-rs",
								UID:        "rs-1",
								Controller: &ctrlTrue,
							}},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-pod-unknown",
							UID:       "pod-unk",
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "apps/v1",
								Kind:       "ReplicaSet",
								Name:       "web-rs",
								UID:        "rs-1",
								Controller: &ctrlFalse, // non-controller ownerRef must be ignored
							}},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-pod-conflict",
							UID:       "pod-cf",
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "selector-only-pod",
							UID:       "pod-sel",
							Labels:    map[string]string{"app": "nose"},
						},
					},
				},
			})
		case "/api/v1/namespaces/apps/services":
			writeJSON(w, http.StatusOK, corev1.ServiceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceList"},
				Items: []corev1.Service{
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "web-svc", UID: "svc-1"},
						Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: map[string]string{"app": "web"}},
					},
					{
						// Service with selector matching selector-only-pod, but NO EndpointSlice: must NOT produce edge.
						ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "nose-svc", UID: "svc-nose"},
						Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: map[string]string{"app": "nose"}},
					},
				},
			})
		case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
			writeJSON(w, http.StatusOK, networkingv1.IngressList{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
				Items: []networkingv1.Ingress{
					{
						ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "web-ing", UID: "ing-1"},
						Spec: networkingv1.IngressSpec{
							DefaultBackend: &networkingv1.IngressBackend{
								Service: &networkingv1.IngressServiceBackend{Name: "web-svc"},
							},
							Rules: []networkingv1.IngressRule{{
								Host: "app.example.invalid",
								IngressRuleValue: networkingv1.IngressRuleValue{
									HTTP: &networkingv1.HTTPIngressRuleValue{
										Paths: []networkingv1.HTTPIngressPath{
											{
												Path:     "/",
												PathType: &pathType,
												Backend: networkingv1.IngressBackend{
													Service: &networkingv1.IngressServiceBackend{Name: "web-svc"}, // duplicate backend -> dedup
												},
											},
											{
												Path:     "/missing",
												PathType: &pathType,
												Backend: networkingv1.IngressBackend{
													Service: &networkingv1.IngressServiceBackend{Name: "ghost-svc"}, // missing -> no ghost node
												},
											},
										},
									},
								},
							}},
						},
					},
				},
			})
		case "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices":
			writeJSON(w, http.StatusOK, discoveryv1.EndpointSliceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSliceList"},
				Items: []discoveryv1.EndpointSlice{
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-svc-a",
							UID:       "es-1",
							Labels:    map[string]string{discoveryv1.LabelServiceName: "web-svc"},
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "v1",
								Kind:       "Service",
								Name:       "web-svc",
								UID:        "svc-1",
								Controller: &ctrlTrue,
							}},
						},
						Endpoints: []discoveryv1.Endpoint{
							{
								Addresses:  []string{"10.0.0.1"},
								Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "web-pod-ready", UID: "pod-r"},
							},
							{
								Addresses:  []string{"10.0.0.2"},
								Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(false)},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "web-pod-notready", UID: "pod-nr"},
							},
							{
								Addresses:  []string{"10.0.0.3"},
								Conditions: discoveryv1.EndpointConditions{},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "web-pod-unknown", UID: "pod-unk"},
							},
							{
								Addresses:  []string{"10.0.0.4"},
								Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "web-pod-conflict", UID: "pod-cf"},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "web-svc-b",
							UID:       "es-2",
							Labels:    map[string]string{discoveryv1.LabelServiceName: "web-svc"},
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "v1",
								Kind:       "Service",
								Name:       "web-svc",
								UID:        "svc-1",
								Controller: &ctrlTrue,
							}},
						},
						Endpoints: []discoveryv1.Endpoint{
							{
								// Conflicting readiness for pod-cf across slices -> "unknown"
								Addresses:  []string{"10.0.0.4"},
								Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(false)},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "web-pod-conflict", UID: "pod-cf"},
							},
						},
					},
				},
			})
		default:
			writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
		}
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
	_, raw1 := callTopology(t, context.Background(), kc, Request{Action: "topology", Kubeconfig: kc, Namespace: ns})
	_, raw2 := callTopology(t, context.Background(), kc, Request{Action: "topology", Kubeconfig: kc, Namespace: ns})

	if raw1 != raw2 {
		t.Fatalf("expected deterministic output:\n1: %s\n2: %s", raw1, raw2)
	}
	assertNoJSONNull(t, raw1)
	assertNoCanary(t, raw1, "CANARY_TOPO_DEP_ANN", "CANARY_TOPO_POD_ENV", "10.0.0.1", "ghost-svc")

	// Exactly 6 list calls per request (no N+1).
	if listHits.Load() != 12 {
		t.Fatalf("expected 12 total list calls across 2 runs (6 each), got %d", listHits.Load())
	}

	var resp TopologyResponse
	if err := json.Unmarshal([]byte(raw1), &resp); err != nil {
		t.Fatal(err)
	}
	g := resp.Topology
	if g.Namespace != ns || g.Truncated {
		t.Fatalf("unexpected topology header: %+v", g)
	}
	wantSources := TopologySources{
		Ingresses:      "ok",
		Services:       "ok",
		EndpointSlices: "ok",
		Deployments:    "ok",
		ReplicaSets:    "ok",
		Pods:           "ok",
	}
	if g.Sources != wantSources {
		t.Fatalf("unexpected sources: %+v", g.Sources)
	}
	if len(g.Nodes) != 11 {
		t.Fatalf("expected 11 nodes (incl isolated), got %d: %+v", len(g.Nodes), g.Nodes)
	}

	wantEdges := []TopologyEdge{
		{From: "ing-1", To: "svc-1", Relation: "backend", Readiness: ""},
		{From: "svc-1", To: "pod-cf", Relation: "endpoint", Readiness: "unknown"},
		{From: "svc-1", To: "pod-nr", Relation: "endpoint", Readiness: "notReady"},
		{From: "svc-1", To: "pod-r", Relation: "endpoint", Readiness: "ready"},
		{From: "svc-1", To: "pod-unk", Relation: "endpoint", Readiness: "unknown"},
		{From: "dep-1", To: "rs-1", Relation: "owner", Readiness: ""},
		{From: "rs-1", To: "pod-nr", Relation: "owner", Readiness: ""},
		{From: "rs-1", To: "pod-r", Relation: "owner", Readiness: ""},
	}
	if !reflect.DeepEqual(g.Edges, wantEdges) {
		t.Fatalf("edges mismatch:\ngot:  %+v\nwant: %+v", g.Edges, wantEdges)
	}
}

func TestTopologyStaleIdentityAndScopeIsolation(t *testing.T) {
	const ns = "apps"
	ctrlTrue := true
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/apps/deployments":
			writeJSON(w, http.StatusOK, appsv1.DeploymentList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
				Items: []appsv1.Deployment{
					{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "web", UID: "dep-real"}},
					{ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "leak-dep", UID: "dep-leak"}},
				},
			})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			writeJSON(w, http.StatusOK, appsv1.ReplicaSetList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"},
				Items: []appsv1.ReplicaSet{
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "rs-stale-name",
							UID:       "rs-1",
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "apps/v1",
								Kind:       "Deployment",
								Name:       "wrong-name", // UID matches dep-real, name mismatches -> skip
								UID:        "dep-real",
								Controller: &ctrlTrue,
							}},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "rs-stale-uid",
							UID:       "rs-2",
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "apps/v1",
								Kind:       "Deployment",
								Name:       "web",
								UID:        "dep-old", // name matches, UID mismatches -> skip
								Controller: &ctrlTrue,
							}},
						},
					},
				},
			})
		case "/api/v1/namespaces/apps/pods":
			writeJSON(w, http.StatusOK, corev1.PodList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
				Items: []corev1.Pod{
					{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "api-pod", UID: "pod-1"}},
					{ObjectMeta: metav1.ObjectMeta{Namespace: "secret-ns", Name: "leak-pod", UID: "pod-leak"}},
				},
			})
		case "/api/v1/namespaces/apps/services":
			writeJSON(w, http.StatusOK, corev1.ServiceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceList"},
				Items: []corev1.Service{
					{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "api", UID: "svc-real"}},
				},
			})
		case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
			writeJSON(w, http.StatusOK, networkingv1.IngressList{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
				Items:    []networkingv1.Ingress{},
			})
		case "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices":
			writeJSON(w, http.StatusOK, discoveryv1.EndpointSliceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSliceList"},
				Items: []discoveryv1.EndpointSlice{
					{
						// Spoofed/stale EndpointSlice: label matches, owner UID does NOT match svc-real.
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "api-stale-owner",
							UID:       "es-stale-owner",
							Labels:    map[string]string{discoveryv1.LabelServiceName: "api"},
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "v1",
								Kind:       "Service",
								Name:       "api",
								UID:        "svc-old",
								Controller: &ctrlTrue,
							}},
						},
						Endpoints: []discoveryv1.Endpoint{{
							Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
							TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "api-pod", UID: "pod-1"},
						}},
					},
					{
						// Valid label, NO ownerRef -> untrusted, must skip.
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "api-no-owner",
							UID:       "es-no-owner",
							Labels:    map[string]string{discoveryv1.LabelServiceName: "api"},
						},
						Endpoints: []discoveryv1.Endpoint{{
							Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
							TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "api-pod", UID: "pod-1"},
						}},
					},
					{
						// Valid ownerRef, but TargetRef name mismatch and cross-namespace targetRef.
						ObjectMeta: metav1.ObjectMeta{
							Namespace: ns,
							Name:      "api-bad-target",
							UID:       "es-bad-target",
							Labels:    map[string]string{discoveryv1.LabelServiceName: "api"},
							OwnerReferences: []metav1.OwnerReference{{
								APIVersion: "v1",
								Kind:       "Service",
								Name:       "api",
								UID:        "svc-real",
								Controller: &ctrlTrue,
							}},
						},
						Endpoints: []discoveryv1.Endpoint{
							{
								Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: "wrong-pod", UID: "pod-1"},
							},
							{
								Conditions: discoveryv1.EndpointConditions{Ready: boolPtr(true)},
								TargetRef:  &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "secret-ns", Name: "leak-pod", UID: "pod-leak"},
							},
						},
					},
				},
			})
		default:
			writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
		}
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
	respAny, raw := callTopology(t, context.Background(), kc, Request{Action: "topology", Kubeconfig: kc, Namespace: ns})
	assertNoJSONNull(t, raw)
	assertNoCanary(t, raw, "leak-dep", "leak-pod", "secret-ns", "other")

	resp := respAny.(TopologyResponse)
	if len(resp.Topology.Edges) != 0 {
		t.Fatalf("expected 0 edges from stale/untrusted refs, got %+v", resp.Topology.Edges)
	}
	if len(resp.Topology.Nodes) != 5 {
		t.Fatalf("expected 5 in-namespace nodes, got %+v", resp.Topology.Nodes)
	}
}

func TestTopologyPartialSourcesAndAuth401Fatal(t *testing.T) {
	var auth401 atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth401.Load() {
			writeJSON(w, http.StatusUnauthorized, metav1.Status{Status: "Failure", Code: 401, Message: "CANARY_401"})
			return
		}
		switch r.URL.Path {
		case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
			writeJSON(w, http.StatusOK, networkingv1.IngressList{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
				Items: []networkingv1.Ingress{{
					ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web-ing", UID: "ing-1"},
					Spec: networkingv1.IngressSpec{
						DefaultBackend: &networkingv1.IngressBackend{
							Service: &networkingv1.IngressServiceBackend{Name: "web-svc"},
						},
					},
				}},
			})
		case "/api/v1/namespaces/apps/services":
			writeJSON(w, http.StatusForbidden, metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden, Message: "CANARY_403"})
		case "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices":
			writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404, Message: "CANARY_404"})
		case "/apis/apps/v1/namespaces/apps/deployments":
			writeJSON(w, http.StatusOK, appsv1.DeploymentList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"}, Items: []appsv1.Deployment{}})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			writeJSON(w, http.StatusInternalServerError, metav1.Status{Status: "Failure", Code: 500, Message: "CANARY_500"})
		case "/api/v1/namespaces/apps/pods":
			writeJSON(w, http.StatusOK, corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}, Items: []corev1.Pod{}})
		default:
			writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
		}
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
	respAny, raw := callTopology(t, context.Background(), kc, Request{Action: "topology", Kubeconfig: kc, Namespace: "apps"})
	assertNoJSONNull(t, raw)
	assertNoCanary(t, raw, "CANARY_403", "CANARY_404", "CANARY_500")

	resp := respAny.(TopologyResponse)
	want := TopologySources{
		Ingresses:      "ok",
		Services:       "forbidden",
		EndpointSlices: "unavailable",
		Deployments:    "ok",
		ReplicaSets:    "unavailable",
		Pods:           "ok",
	}
	if resp.Topology.Sources != want {
		t.Fatalf("unexpected sources: %+v (want %+v)", resp.Topology.Sources, want)
	}
	if len(resp.Topology.Nodes) != 1 || resp.Topology.Nodes[0].UID != "ing-1" || len(resp.Topology.Edges) != 0 {
		t.Fatalf("expected only isolated ingress node when services forbidden, got %+v", resp.Topology)
	}

	auth401.Store(true)
	errRespAny, errRaw := callTopology(t, context.Background(), kc, Request{Action: "topology", Kubeconfig: kc, Namespace: "apps"})
	assertNoCanary(t, errRaw, "CANARY_401")
	errResp, ok := errRespAny.(ErrorResponse)
	if !ok || errResp.Error != errUnauthorized {
		t.Fatalf("expected unauthorized error, got %+v", errRespAny)
	}
}

func TestTopologyPaginationAndBoundsLimits(t *testing.T) {
	origMaxNodes := topologyMaxNodes
	origMaxEdges := topologyMaxEdges
	origPageSize := topologyPageSize
	origMaxPerSource := topologyMaxItemsPerSource
	defer func() {
		topologyMaxNodes = origMaxNodes
		topologyMaxEdges = origMaxEdges
		topologyPageSize = origPageSize
		topologyMaxItemsPerSource = origMaxPerSource
	}()

	topologyMaxNodes = 3
	topologyMaxEdges = 1
	topologyPageSize = 2
	topologyMaxItemsPerSource = 2

	ctrlTrue := true
	var podPages atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/apps/deployments":
			writeJSON(w, http.StatusOK, appsv1.DeploymentList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
				Items:    []appsv1.Deployment{{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "dep-a", UID: "dep-1"}}},
			})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			writeJSON(w, http.StatusOK, appsv1.ReplicaSetList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"},
				Items: []appsv1.ReplicaSet{{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "apps",
						Name:      "rs-a",
						UID:       "rs-1",
						OwnerReferences: []metav1.OwnerReference{{
							APIVersion: "apps/v1", Kind: "Deployment", Name: "dep-a", UID: "dep-1", Controller: &ctrlTrue,
						}},
					},
				}},
			})
		case "/api/v1/namespaces/apps/pods":
			podPages.Add(1)
			if r.URL.Query().Get("continue") == "" {
				writeJSON(w, http.StatusOK, corev1.PodList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
					ListMeta: metav1.ListMeta{Continue: "next-tok"},
					Items: []corev1.Pod{
						{
							ObjectMeta: metav1.ObjectMeta{
								Namespace: "apps", Name: "pod-1", UID: types.UID(fmt.Sprintf("pod-%d", 1)),
								OwnerReferences: []metav1.OwnerReference{{
									APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rs-a", UID: "rs-1", Controller: &ctrlTrue,
								}},
							},
						},
						{
							ObjectMeta: metav1.ObjectMeta{
								Namespace: "apps", Name: "pod-2", UID: "pod-2",
								OwnerReferences: []metav1.OwnerReference{{
									APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rs-a", UID: "rs-1", Controller: &ctrlTrue,
								}},
							},
						},
					},
				})
				return
			}
			t.Errorf("unexpected second pod page call after limit reached")
		case "/api/v1/namespaces/apps/services":
			writeJSON(w, http.StatusOK, corev1.ServiceList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceList"}, Items: []corev1.Service{}})
		case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
			writeJSON(w, http.StatusOK, networkingv1.IngressList{TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"}, Items: []networkingv1.Ingress{}})
		case "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices":
			writeJSON(w, http.StatusOK, discoveryv1.EndpointSliceList{TypeMeta: metav1.TypeMeta{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSliceList"}, Items: []discoveryv1.EndpointSlice{}})
		default:
			writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
		}
	}))
	defer srv.Close()

	kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
	respAny, raw := callTopology(t, context.Background(), kc, Request{Action: "topology", Kubeconfig: kc, Namespace: "apps"})
	assertNoJSONNull(t, raw)

	resp := respAny.(TopologyResponse)
	if !resp.Topology.Truncated {
		t.Fatalf("expected truncated=true, got %+v", resp.Topology)
	}
	if resp.Topology.Sources.Pods != topologySourceLimit {
		t.Fatalf("expected pods source=limit, got %+v", resp.Topology.Sources)
	}
	if len(resp.Topology.Nodes) != 3 {
		t.Fatalf("expected max 3 nodes, got %d: %+v", len(resp.Topology.Nodes), resp.Topology.Nodes)
	}
	if len(resp.Topology.Edges) != 1 {
		t.Fatalf("expected max 1 edge, got %d: %+v", len(resp.Topology.Edges), resp.Topology.Edges)
	}
	if podPages.Load() != 1 {
		t.Fatalf("expected 1 pod page fetch, got %d", podPages.Load())
	}
	if strings.Contains(raw, "next-tok") {
		t.Fatalf("continue token leaked into response: %s", raw)
	}
}
