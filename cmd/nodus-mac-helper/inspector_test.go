package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestResourceYAMLAction(t *testing.T) {
	t.Run("identity-and-scope-validation", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0"},                        // missing uid
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "PODS", "namespace": "apps", "name": "api-0", "uid": "u-1"},          // uppercase resource
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "unknown", "namespace": "apps", "name": "api-0", "uid": "u-1"},       // unknown resource
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "namespaces", "namespace": "apps", "name": "apps", "uid": "u-1"},     // cluster with namespace
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "namespaces", "namespace": "_cluster", "name": "apps", "uid": "u-1"}, // _cluster forbidden
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "pods", "name": "api-0", "uid": "u-1"},                               // namespaced missing namespace
			{"action": "resourceYAML", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "BAD/NAME", "uid": "u-1"},       // invalid name
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("uid-mismatch-returns-changed", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.Pod{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
				ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: "uid-new"},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "resourceYAML",
			"kubeconfig": kc,
			"resource":   "pods",
			"namespace":  "apps",
			"name":       "api-0",
			"uid":        "uid-old",
		}), 5*time.Second)
		assertErrorCode(t, resp, errChanged)
	})

	t.Run("secret-and-configmap-redaction-with-canaries", func(t *testing.T) {
		bTrue := true
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/secrets/creds":
				_ = json.NewEncoder(w).Encode(corev1.Secret{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
					ObjectMeta: metav1.ObjectMeta{
						Name:          "creds",
						Namespace:     "apps",
						UID:           "u-sec",
						Labels:        map[string]string{"app": "api"},
						Annotations:   map[string]string{"note": "CANARY_SEC_ANN"},
						ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "CANARY_SEC_MF"}},
					},
					Type:       corev1.SecretTypeOpaque,
					Immutable:  &bTrue,
					Data:       map[string][]byte{"token": []byte("CANARY_SECRET_BYTES")},
					StringData: map[string]string{"bad\nkey": "CANARY_SECRET_STR"},
				})
			case "/api/v1/namespaces/apps/configmaps/cfg":
				_ = json.NewEncoder(w).Encode(corev1.ConfigMap{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
					ObjectMeta: metav1.ObjectMeta{
						Name:          "cfg",
						Namespace:     "apps",
						UID:           "u-cm",
						Labels:        map[string]string{"app": "api"},
						Annotations:   map[string]string{"note": "CANARY_CM_ANN"},
						ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "CANARY_CM_MF"}},
					},
					Immutable:  &bTrue,
					Data:       map[string]string{"app.yaml": "CANARY_CM_VALUE"},
					BinaryData: map[string][]byte{"blob.bin": []byte("CANARY_CM_BIN")},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		_, secRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceYAML", "kubeconfig": kc, "resource": "secrets", "namespace": "apps", "name": "creds", "uid": "u-sec",
		}), 5*time.Second)
		var secResp ResourceYAMLResponse
		if err := json.Unmarshal([]byte(secRaw), &secResp); err != nil {
			t.Fatal(err)
		}
		if !secResp.Redacted {
			t.Fatal("expected secret redacted=true")
		}
		for _, c := range []string{"CANARY_SEC_ANN", "CANARY_SEC_MF", "CANARY_SECRET_BYTES", "CANARY_SECRET_STR", "Q0FOQVJZX1NFQ1JFVF9CWVRFUw==", "\ndata:", "\nstringData:"} {
			if strings.Contains(secResp.YAML, c) {
				t.Fatalf("secret YAML leaked %q:\n%s", c, secResp.YAML)
			}
		}
		if !strings.Contains(secResp.YAML, "#   - token\n") || !strings.Contains(secResp.YAML, `"bad\nkey"`) {
			t.Fatalf("expected sanitized key comments in secret YAML:\n%s", secResp.YAML)
		}

		_, cmRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceYAML", "kubeconfig": kc, "resource": "configmaps", "namespace": "apps", "name": "cfg", "uid": "u-cm",
		}), 5*time.Second)
		var cmResp ResourceYAMLResponse
		if err := json.Unmarshal([]byte(cmRaw), &cmResp); err != nil {
			t.Fatal(err)
		}
		if !cmResp.Redacted {
			t.Fatal("expected configmap redacted=true")
		}
		for _, c := range []string{"CANARY_CM_ANN", "CANARY_CM_MF", "CANARY_CM_VALUE", "CANARY_CM_BIN", "\ndata:", "\nbinaryData:"} {
			if strings.Contains(cmResp.YAML, c) {
				t.Fatalf("configmap YAML leaked %q:\n%s", c, cmResp.YAML)
			}
		}
		if !strings.Contains(cmResp.YAML, "#   - app.yaml\n") || !strings.Contains(cmResp.YAML, "#   - blob.bin\n") {
			t.Fatalf("expected key comments in configmap YAML:\n%s", cmResp.YAML)
		}
	})

	t.Run("strips-last-applied-and-managedFields-and-enforces-2mib", func(t *testing.T) {
		hugeVal := strings.Repeat("z", maxYAMLBytes+100)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/apis/apps/v1/namespaces/apps/deployments/web":
				_ = json.NewEncoder(w).Encode(appsv1.Deployment{
					TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
					ObjectMeta: metav1.ObjectMeta{
						Name:      "web",
						Namespace: "apps",
						UID:       "u-dep",
						Annotations: map[string]string{
							lastAppliedAnnotation: "CANARY_LAST_APPLIED",
							"keep-me":             "yes",
						},
						ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "CANARY_DEP_MF"}},
					},
				})
			case "/api/v1/namespaces/apps/pods/huge":
				_ = json.NewEncoder(w).Encode(corev1.Pod{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
					ObjectMeta: metav1.ObjectMeta{
						Name:        "huge",
						Namespace:   "apps",
						UID:         "u-huge",
						Annotations: map[string]string{"big": hugeVal},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceYAML", "kubeconfig": kc, "resource": "deployments", "namespace": "apps", "name": "web", "uid": "u-dep",
		}), 5*time.Second)
		var resp ResourceYAMLResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Redacted {
			t.Fatal("expected deployment redacted=false")
		}
		if strings.Contains(resp.YAML, "CANARY_LAST_APPLIED") || strings.Contains(resp.YAML, "CANARY_DEP_MF") || !strings.Contains(resp.YAML, "keep-me") {
			t.Fatalf("unexpected deployment YAML:\n%s", resp.YAML)
		}

		bigResp, bigRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceYAML", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "huge", "uid": "u-huge",
		}), 5*time.Second)
		assertErrorCode(t, bigResp, errTooLarge)
		if strings.Contains(bigRaw, "zzzz") {
			t.Fatalf("oversized error leaked content")
		}
	})
}

func TestResourceEventsAction(t *testing.T) {
	tOld := metav1.NewTime(time.Unix(1700020100, 0))
	tNew := metav1.NewTime(time.Unix(1700020200, 0))

	t.Run("field-selector-and-local-uid-filter-and-cluster-scope", func(t *testing.T) {
		var seenPath, seenSelector string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				_ = json.NewEncoder(w).Encode(corev1.Pod{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
					ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: "u-target"},
				})
			case "/api/v1/namespaces/apps/events":
				seenPath = r.URL.Path
				seenSelector = r.URL.Query().Get("fieldSelector")
				// Intentionally ignore selector and return an extra unrelated event to verify local UID filter.
				_ = json.NewEncoder(w).Encode(corev1.EventList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
					Items: []corev1.Event{
						{ObjectMeta: metav1.ObjectMeta{UID: "e-other", Name: "other", Namespace: "apps"}, InvolvedObject: corev1.ObjectReference{UID: "u-other", Kind: "Pod", Name: "api-0"}, LastTimestamp: tNew},
						{ObjectMeta: metav1.ObjectMeta{UID: "e-old", Name: "old", Namespace: "apps"}, InvolvedObject: corev1.ObjectReference{UID: "u-target", Kind: "Pod", Name: "api-0"}, LastTimestamp: tOld, Reason: "Scheduled"},
						{ObjectMeta: metav1.ObjectMeta{UID: "e-new", Name: "new", Namespace: "apps"}, InvolvedObject: corev1.ObjectReference{UID: "u-target", Kind: "Pod", Name: "api-0"}, LastTimestamp: tNew, Reason: "Started"},
					},
				})
			case "/api/v1/nodes/node-1":
				_ = json.NewEncoder(w).Encode(corev1.Node{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
					ObjectMeta: metav1.ObjectMeta{Name: "node-1", UID: "u-node"},
				})
			case "/api/v1/events":
				seenPath = r.URL.Path
				seenSelector = r.URL.Query().Get("fieldSelector")
				_ = json.NewEncoder(w).Encode(corev1.EventList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
					Items: []corev1.Event{
						{ObjectMeta: metav1.ObjectMeta{UID: "e-node", Name: "ready", Namespace: "default"}, InvolvedObject: corev1.ObjectReference{UID: "u-node", Kind: "Node", Name: "node-1"}, LastTimestamp: tNew},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceEvents", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "u-target",
		}), 5*time.Second)
		if seenPath != "/api/v1/namespaces/apps/events" || seenSelector != "involvedObject.uid=u-target" {
			t.Fatalf("unexpected namespaced events query: path=%q selector=%q", seenPath, seenSelector)
		}
		var resp EventsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || len(resp.Events) != 2 || resp.Events[0].UID != "e-new" || resp.Events[1].UID != "e-old" {
			t.Fatalf("expected only target events sorted desc, got %+v", resp)
		}

		// Cluster-scoped node uses /api/v1/events.
		_, nodeRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceEvents", "kubeconfig": kc, "resource": "nodes", "name": "node-1", "uid": "u-node",
		}), 5*time.Second)
		if seenPath != "/api/v1/events" || seenSelector != "involvedObject.uid=u-node" {
			t.Fatalf("unexpected cluster events query: path=%q selector=%q", seenPath, seenSelector)
		}
		var nodeResp EventsResponse
		if err := json.Unmarshal([]byte(nodeRaw), &nodeResp); err != nil {
			t.Fatal(err)
		}
		if len(nodeResp.Events) != 1 || nodeResp.Events[0].UID != "e-node" {
			t.Fatalf("unexpected cluster events: %+v", nodeResp)
		}
	})

	t.Run("rbac-and-uid-mismatch", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				_ = json.NewEncoder(w).Encode(corev1.Pod{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
					ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: "u-target"},
				})
			case "/api/v1/namespaces/apps/events":
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(metav1.Status{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
					Status:   metav1.StatusFailure,
					Code:     http.StatusForbidden,
					Message:  "secret-re-rbac",
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		forbResp, forbRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceEvents", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "u-target",
		}), 5*time.Second)
		assertErrorCode(t, forbResp, errForbidden)
		if strings.Contains(forbRaw, "secret-re-rbac") {
			t.Fatalf("raw RBAC message leaked: %s", forbRaw)
		}

		changedResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "resourceEvents", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "u-stale",
		}), 5*time.Second)
		assertErrorCode(t, changedResp, errChanged)
	})
}
