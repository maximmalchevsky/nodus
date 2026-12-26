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
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"nodus/internal/kube"
)

func assertNoJSONNull(t *testing.T, raw string) {
	t.Helper()
	if strings.Contains(raw, "null") {
		t.Fatalf("expected no JSON null values, got: %s", raw)
	}
}

func assertNoCanary(t *testing.T, raw string, canaries ...string) {
	t.Helper()
	for _, c := range canaries {
		if strings.Contains(raw, c) {
			t.Fatalf("response leaked canary %q: %s", c, raw)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestHealthAction(t *testing.T) {
	t.Run("validation-rejects-extra-fields", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "health", "kubeconfig": kc, "namespace": "apps"},
			{"action": "health", "kubeconfig": kc, "namespace": "*"},
			{"action": "health", "kubeconfig": kc, "resource": "pods"},
			{"action": "health", "kubeconfig": kc, "name": "api"},
			{"action": "health", "kubeconfig": kc, "uid": "u-1"},
			{"action": "health", "kubeconfig": kc, "container": "app"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("success-with-issues-restarts-and-no-nulls", func(t *testing.T) {
		oldTime := metav1.NewTime(time.Now().Add(-15 * time.Minute))
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
			}
			switch r.URL.Path {
			case "/api/v1/nodes":
				writeJSON(w, http.StatusOK, corev1.NodeList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"},
					Items: []corev1.Node{{
						ObjectMeta: metav1.ObjectMeta{
							Name:              "node-1",
							UID:               "n-1",
							Annotations:       map[string]string{"note": "CANARY_HEALTH_NODE_ANN"},
							CreationTimestamp: oldTime,
						},
						Status: corev1.NodeStatus{
							Conditions: []corev1.NodeCondition{{
								Type:    corev1.NodeReady,
								Status:  corev1.ConditionFalse,
								Message: "CANARY_HEALTH_NODE_MSG",
							}},
						},
					}},
				})
			case "/apis/apps/v1/deployments":
				writeJSON(w, http.StatusOK, appsv1.DeploymentList{
					TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
					Items:    []appsv1.Deployment{},
				})
			case "/apis/apps/v1/statefulsets":
				writeJSON(w, http.StatusOK, appsv1.StatefulSetList{
					TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSetList"},
					Items:    []appsv1.StatefulSet{},
				})
			case "/apis/batch/v1/jobs":
				writeJSON(w, http.StatusOK, batchv1.JobList{
					TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "JobList"},
					Items:    []batchv1.Job{},
				})
			case "/api/v1/pods":
				writeJSON(w, http.StatusOK, corev1.PodList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
					Items: []corev1.Pod{{
						ObjectMeta: metav1.ObjectMeta{
							Namespace:         "apps",
							Name:              "api-0",
							UID:               "p-1",
							CreationTimestamp: oldTime,
						},
						Status: corev1.PodStatus{
							Phase: corev1.PodRunning,
							ContainerStatuses: []corev1.ContainerStatus{{
								Name:         "api",
								RestartCount: 4,
								State: corev1.ContainerState{
									Waiting: &corev1.ContainerStateWaiting{
										Reason:  "CrashLoopBackOff",
										Message: "CANARY_HEALTH_WAIT_MSG",
									},
								},
							}},
						},
					}},
				})
			case "/api/v1/persistentvolumeclaims":
				writeJSON(w, http.StatusOK, corev1.PersistentVolumeClaimList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaimList"},
					Items:    []corev1.PersistentVolumeClaim{},
				})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		top, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "health", "kubeconfig": kc,
		}), 5*time.Second)

		assertNoJSONNull(t, raw)
		assertNoCanary(t, raw, "CANARY_HEALTH_NODE_ANN", "CANARY_HEALTH_NODE_MSG", "CANARY_HEALTH_WAIT_MSG")
		if len(top) != 1 || top["health"] == nil {
			t.Fatalf("expected only health key, got %v", top)
		}

		var resp HealthResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Health.AsOf <= 1_000_000_000_000 {
			t.Fatalf("expected asOf in integer milliseconds, got %d", resp.Health.AsOf)
		}
		if resp.Health.Sources.Nodes != kube.IncidentSourceOK || resp.Health.Sources.Pods != kube.IncidentSourceOK {
			t.Fatalf("unexpected sources: %+v", resp.Health.Sources)
		}
		if len(resp.Health.Issues) != 2 {
			t.Fatalf("expected 2 issues, got %+v", resp.Health.Issues)
		}
		if len(resp.Health.Restarts) != 1 || resp.Health.Restarts[0].UID != "p-1" || resp.Health.Restarts[0].Count != 4 {
			t.Fatalf("unexpected restarts: %+v", resp.Health.Restarts)
		}
	})

	t.Run("forbidden-source-and-unauthorized", func(t *testing.T) {
		var return401 atomic.Bool
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if return401.Load() {
				writeJSON(w, http.StatusUnauthorized, metav1.Status{Status: "Failure", Code: 401, Message: "CANARY_401"})
				return
			}
			switch r.URL.Path {
			case "/api/v1/pods":
				writeJSON(w, http.StatusForbidden, metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden, Message: "CANARY_403_PODS"})
			case "/api/v1/nodes":
				writeJSON(w, http.StatusOK, corev1.NodeList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"}, Items: []corev1.Node{}})
			case "/apis/apps/v1/deployments":
				writeJSON(w, http.StatusOK, appsv1.DeploymentList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"}, Items: []appsv1.Deployment{}})
			case "/apis/apps/v1/statefulsets":
				writeJSON(w, http.StatusOK, appsv1.StatefulSetList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSetList"}, Items: []appsv1.StatefulSet{}})
			case "/apis/batch/v1/jobs":
				writeJSON(w, http.StatusOK, batchv1.JobList{TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "JobList"}, Items: []batchv1.Job{}})
			case "/api/v1/persistentvolumeclaims":
				writeJSON(w, http.StatusOK, corev1.PersistentVolumeClaimList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaimList"}, Items: []corev1.PersistentVolumeClaim{}})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "health", "kubeconfig": kc,
		}), 5*time.Second)
		assertNoJSONNull(t, raw)
		assertNoCanary(t, raw, "CANARY_403_PODS")

		var resp HealthResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Health.Sources.Pods != kube.IncidentSourceForbidden {
			t.Fatalf("expected pods source forbidden, got %+v", resp.Health.Sources)
		}
		if len(resp.Health.Issues) != 0 || len(resp.Health.Restarts) != 0 {
			t.Fatalf("expected empty issues/restarts, got %+v", resp.Health)
		}

		return401.Store(true)
		errResp, errRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "health", "kubeconfig": kc,
		}), 5*time.Second)
		assertErrorCode(t, errResp, errUnauthorized)
		assertNoCanary(t, errRaw, "CANARY_401")
	})
}

func TestIncidentsAction(t *testing.T) {
	t.Run("validation-rejects-invalid-namespace-and-extra-fields", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "incidents", "kubeconfig": kc, "namespace": "*"},
			{"action": "incidents", "kubeconfig": kc, "namespace": "_cluster"},
			{"action": "incidents", "kubeconfig": kc, "namespace": "BAD/NS"},
			{"action": "incidents", "kubeconfig": kc, "resource": "pods"},
			{"action": "incidents", "kubeconfig": kc, "name": "api"},
			{"action": "incidents", "kubeconfig": kc, "uid": "u-1"},
			{"action": "incidents", "kubeconfig": kc, "container": "app"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("all-and-single-namespace-success-and-redaction", func(t *testing.T) {
		evTime := metav1.NewTime(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
		var lastPodsPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
			}
			switch r.URL.Path {
			case "/api/v1/pods", "/api/v1/namespaces/apps/pods":
				lastPodsPath = r.URL.Path
				writeJSON(w, http.StatusOK, corev1.PodList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
					Items: []corev1.Pod{{
						ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web-1", UID: "pod-u1"},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name:  "web",
								Image: "ghcr.io/org/web:1.0",
								Resources: corev1.ResourceRequirements{
									Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
								},
							}},
						},
						Status: corev1.PodStatus{
							Phase: corev1.PodPending,
							Conditions: []corev1.PodCondition{{
								Type:    corev1.PodScheduled,
								Status:  corev1.ConditionFalse,
								Reason:  "Unschedulable",
								Message: "0/3 nodes available; Bearer CANARY_TOKEN_SECRET",
							}},
						},
					}},
				})
			case "/apis/apps/v1/replicasets", "/apis/apps/v1/namespaces/apps/replicasets":
				writeJSON(w, http.StatusOK, appsv1.ReplicaSetList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"}, Items: []appsv1.ReplicaSet{}})
			case "/apis/apps/v1/deployments", "/apis/apps/v1/namespaces/apps/deployments":
				writeJSON(w, http.StatusOK, appsv1.DeploymentList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"}, Items: []appsv1.Deployment{}})
			case "/apis/batch/v1/jobs", "/apis/batch/v1/namespaces/apps/jobs":
				writeJSON(w, http.StatusOK, batchv1.JobList{TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "JobList"}, Items: []batchv1.Job{}})
			case "/api/v1/persistentvolumeclaims", "/api/v1/namespaces/apps/persistentvolumeclaims":
				writeJSON(w, http.StatusOK, corev1.PersistentVolumeClaimList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaimList"}, Items: []corev1.PersistentVolumeClaim{}})
			case "/api/v1/events", "/api/v1/namespaces/apps/events":
				writeJSON(w, http.StatusOK, corev1.EventList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
					Items: []corev1.Event{{
						ObjectMeta:     metav1.ObjectMeta{Namespace: "apps", Name: "ev-1", UID: "ev-u1"},
						InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "web-1", UID: types.UID("pod-u1")},
						Type:           corev1.EventTypeWarning,
						Reason:         "FailedScheduling",
						Count:          3,
						LastTimestamp:  evTime,
						Message:        "CANARY_EVENT_MSG",
					}},
				})
			case "/api/v1/nodes":
				writeJSON(w, http.StatusOK, corev1.NodeList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"}, Items: []corev1.Node{}})
			case "/apis/storage.k8s.io/v1/storageclasses":
				writeJSON(w, http.StatusOK, storagev1.StorageClassList{TypeMeta: metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClassList"}, Items: []storagev1.StorageClass{}})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		// Omitted namespace -> all namespaces.
		top, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "incidents", "kubeconfig": kc,
		}), 5*time.Second)
		if lastPodsPath != "/api/v1/pods" {
			t.Fatalf("expected /api/v1/pods, got %q", lastPodsPath)
		}
		assertNoJSONNull(t, raw)
		assertNoCanary(t, raw, "CANARY_TOKEN_SECRET", "CANARY_EVENT_MSG")
		if len(top) != 1 || top["incidents"] == nil {
			t.Fatalf("expected only incidents key, got %v", top)
		}

		var resp IncidentsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Incidents.AsOf <= 1_000_000_000_000 {
			t.Fatalf("expected asOf in milliseconds, got %d", resp.Incidents.AsOf)
		}
		if len(resp.Incidents.Groups) != 1 || len(resp.Incidents.Groups[0].Members) != 1 {
			t.Fatalf("unexpected groups: %+v", resp.Incidents.Groups)
		}
		m := resp.Incidents.Groups[0].Members[0]
		if len(m.Events) != 1 || m.Events[0].At != evTime.UnixMilli() {
			t.Fatalf("expected event timestamp %d ms, got %+v", evTime.UnixMilli(), m.Events)
		}
		if m.Scheduling == nil || !strings.Contains(m.Scheduling.Message, "redacted") {
			t.Fatalf("expected redacted scheduling message, got %+v", m.Scheduling)
		}

		// Explicit single namespace.
		_, nsRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "incidents", "kubeconfig": kc, "namespace": "apps",
		}), 5*time.Second)
		if lastPodsPath != "/api/v1/namespaces/apps/pods" {
			t.Fatalf("expected /api/v1/namespaces/apps/pods, got %q", lastPodsPath)
		}
		assertNoJSONNull(t, nsRaw)
		var nsResp IncidentsResponse
		if err := json.Unmarshal([]byte(nsRaw), &nsResp); err != nil {
			t.Fatal(err)
		}
		if nsResp.Incidents.Namespace != "apps" {
			t.Fatalf("expected namespace apps, got %q", nsResp.Incidents.Namespace)
		}
	})

	t.Run("forbidden-events-source", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/events":
				writeJSON(w, http.StatusForbidden, metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden, Message: "CANARY_403_EVENTS"})
			case "/api/v1/pods":
				writeJSON(w, http.StatusOK, corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}, Items: []corev1.Pod{}})
			case "/apis/apps/v1/replicasets":
				writeJSON(w, http.StatusOK, appsv1.ReplicaSetList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"}, Items: []appsv1.ReplicaSet{}})
			case "/apis/apps/v1/deployments":
				writeJSON(w, http.StatusOK, appsv1.DeploymentList{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"}, Items: []appsv1.Deployment{}})
			case "/apis/batch/v1/jobs":
				writeJSON(w, http.StatusOK, batchv1.JobList{TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "JobList"}, Items: []batchv1.Job{}})
			case "/api/v1/persistentvolumeclaims":
				writeJSON(w, http.StatusOK, corev1.PersistentVolumeClaimList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaimList"}, Items: []corev1.PersistentVolumeClaim{}})
			case "/api/v1/nodes":
				writeJSON(w, http.StatusOK, corev1.NodeList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"}, Items: []corev1.Node{}})
			case "/apis/storage.k8s.io/v1/storageclasses":
				writeJSON(w, http.StatusOK, storagev1.StorageClassList{TypeMeta: metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClassList"}, Items: []storagev1.StorageClass{}})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "incidents", "kubeconfig": kc,
		}), 5*time.Second)
		assertNoJSONNull(t, raw)
		assertNoCanary(t, raw, "CANARY_403_EVENTS")

		var resp IncidentsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Incidents.Sources.Events != kube.IncidentSourceForbidden {
			t.Fatalf("expected events forbidden, got %+v", resp.Incidents.Sources)
		}
	})
}

func TestCertificatesAction(t *testing.T) {
	t.Run("validation-requires-single-namespace-and-no-extra-fields", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "certificates", "kubeconfig": kc},
			{"action": "certificates", "kubeconfig": kc, "namespace": ""},
			{"action": "certificates", "kubeconfig": kc, "namespace": "*"},
			{"action": "certificates", "kubeconfig": kc, "namespace": "_cluster"},
			{"action": "certificates", "kubeconfig": kc, "namespace": "BAD/NS"},
			{"action": "certificates", "kubeconfig": kc, "namespace": "apps", "resource": "certificates"},
			{"action": "certificates", "kubeconfig": kc, "namespace": "apps", "name": "tls"},
			{"action": "certificates", "kubeconfig": kc, "namespace": "apps", "uid": "u-1"},
			{"action": "certificates", "kubeconfig": kc, "namespace": "apps", "container": "c"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("success-with-rfc3339-and-ingress-correlation", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
			}
			switch r.URL.Path {
			case "/apis/cert-manager.io/v1/namespaces/apps/certificates":
				writeJSON(w, http.StatusOK, map[string]any{
					"apiVersion": "cert-manager.io/v1",
					"kind":       "CertificateList",
					"metadata":   map[string]any{},
					"items": []any{
						map[string]any{
							"apiVersion": "cert-manager.io/v1",
							"kind":       "Certificate",
							"metadata": map[string]any{
								"name":        "api-tls",
								"namespace":   "apps",
								"generation":  2,
								"annotations": map[string]string{"note": "CANARY_CERT_ANN"},
							},
							"spec": map[string]any{
								"secretName": "api-tls-secret",
							},
							"status": map[string]any{
								"notAfter":    "2027-01-15T12:00:00Z",
								"renewalTime": "2026-12-16T12:00:00Z",
								"conditions": []any{
									map[string]any{"type": "Ready", "status": "True", "observedGeneration": 2, "message": "CANARY_CERT_MSG"},
									map[string]any{"type": "Issuing", "status": "False", "observedGeneration": 1},
								},
							},
						},
					},
				})
			case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
				writeJSON(w, http.StatusOK, map[string]any{
					"apiVersion": "networking.k8s.io/v1",
					"kind":       "IngressList",
					"metadata":   map[string]any{},
					"items": []any{
						map[string]any{
							"apiVersion": "networking.k8s.io/v1",
							"kind":       "Ingress",
							"metadata":   map[string]any{"name": "z-ing", "namespace": "apps"},
							"spec":       map[string]any{"tls": []any{map[string]any{"secretName": "api-tls-secret"}}},
						},
						map[string]any{
							"apiVersion": "networking.k8s.io/v1",
							"kind":       "Ingress",
							"metadata":   map[string]any{"name": "a-ing", "namespace": "apps"},
							"spec":       map[string]any{"tls": []any{map[string]any{"secretName": "api-tls-secret"}}},
						},
					},
				})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		top, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "certificates", "kubeconfig": kc, "namespace": "apps",
		}), 5*time.Second)
		assertNoJSONNull(t, raw)
		assertNoCanary(t, raw, "CANARY_CERT_ANN", "CANARY_CERT_MSG", "api-tls-secret")
		if len(top) != 1 || top["certificates"] == nil {
			t.Fatalf("expected only certificates key, got %v", top)
		}

		var resp CertificatesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Certificates.IngressStatus != "complete" || len(resp.Certificates.Certificates) != 1 {
			t.Fatalf("unexpected calendar: %+v", resp.Certificates)
		}
		cert := resp.Certificates.Certificates[0]
		if cert.Name != "api-tls" || cert.NotAfter == nil || cert.NotAfter.Format(time.RFC3339) != "2027-01-15T12:00:00Z" {
			t.Fatalf("unexpected cert dates: %+v", cert)
		}
		if cert.Ready == nil || cert.Ready.Status != "True" || cert.Ready.Observation != "current" {
			t.Fatalf("unexpected ready condition: %+v", cert.Ready)
		}
		if cert.Issuing == nil || cert.Issuing.Status != "False" || cert.Issuing.Observation != "stale" {
			t.Fatalf("unexpected issuing condition: %+v", cert.Issuing)
		}
		if len(cert.Ingresses) != 2 || cert.Ingresses[0] != "a-ing" || cert.Ingresses[1] != "z-ing" {
			t.Fatalf("unexpected ingresses: %+v", cert.Ingresses)
		}
	})

	t.Run("missing-api-forbidden-and-ingress-forbidden", func(t *testing.T) {
		mode := "missing"
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/apis/cert-manager.io/v1/namespaces/apps/certificates":
				switch mode {
				case "missing":
					writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404, Message: "CANARY_CERT_404"})
				case "forbidden":
					writeJSON(w, http.StatusForbidden, metav1.Status{Status: "Failure", Code: 403, Message: "CANARY_CERT_403"})
				case "ingressForbidden":
					writeJSON(w, http.StatusOK, map[string]any{
						"apiVersion": "cert-manager.io/v1",
						"kind":       "CertificateList",
						"metadata":   map[string]any{},
						"items": []any{
							map[string]any{
								"apiVersion": "cert-manager.io/v1",
								"kind":       "Certificate",
								"metadata":   map[string]any{"name": "api-tls", "namespace": "apps"},
								"spec":       map[string]any{"secretName": "api-tls-secret"},
							},
						},
					})
				}
			case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
				writeJSON(w, http.StatusForbidden, metav1.Status{Status: "Failure", Code: 403, Message: "CANARY_ING_403"})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "certificates", "kubeconfig": kc, "namespace": "apps",
		}), 5*time.Second)
		assertErrorCode(t, resp, errNotFound)
		assertNoCanary(t, raw, "CANARY_CERT_404")

		mode = "forbidden"
		resp, raw = runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "certificates", "kubeconfig": kc, "namespace": "apps",
		}), 5*time.Second)
		assertErrorCode(t, resp, errForbidden)
		assertNoCanary(t, raw, "CANARY_CERT_403")

		mode = "ingressForbidden"
		_, raw = runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "certificates", "kubeconfig": kc, "namespace": "apps",
		}), 5*time.Second)
		assertNoJSONNull(t, raw)
		assertNoCanary(t, raw, "CANARY_ING_403")
		var calResp CertificatesResponse
		if err := json.Unmarshal([]byte(raw), &calResp); err != nil {
			t.Fatal(err)
		}
		if calResp.Certificates.IngressStatus != "forbidden" || len(calResp.Certificates.Certificates[0].Ingresses) != 0 {
			t.Fatalf("unexpected ingress-forbidden response: %+v", calResp)
		}
	})
}

func TestMetricsAction(t *testing.T) {
	t.Run("validation-rejects-bad-target-fields", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "metrics", "kubeconfig": kc, "namespace": "apps", "name": "api", "uid": "u-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "deployments", "namespace": "apps", "name": "api", "uid": "u-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "pods", "name": "api", "uid": "u-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "*", "name": "api", "uid": "u-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api"},
			{"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "uid": "u-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api", "uid": strings.Repeat("u", 129)},
			{"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api", "uid": "u-1", "container": "c"},
			{"action": "metrics", "kubeconfig": kc, "resource": "nodes", "namespace": "apps", "name": "node-1", "uid": "n-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "nodes", "name": "BAD/NAME", "uid": "n-1"},
			{"action": "metrics", "kubeconfig": kc, "resource": "nodes", "name": "node-1", "uid": "n-1", "container": "c"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("pod-and-node-metrics-success", func(t *testing.T) {
		created := metav1.NewTime(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		sampleTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
			}
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				writeJSON(w, http.StatusOK, corev1.Pod{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
					ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "api-0", UID: "pod-uid-1", CreationTimestamp: created},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{
							Name: "app",
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("1"),
									corev1.ResourceMemory: resource.MustParse("256Mi"),
								},
							},
						}},
					},
				})
			case "/apis/metrics.k8s.io/v1beta1/namespaces/apps/pods/api-0":
				writeJSON(w, http.StatusOK, map[string]any{
					"apiVersion": "metrics.k8s.io/v1beta1",
					"kind":       "PodMetrics",
					"metadata":   map[string]any{"name": "api-0", "namespace": "apps", "uid": "pod-uid-1"},
					"timestamp":  sampleTime.Format(time.RFC3339),
					"window":     "30s",
					"containers": []any{
						map[string]any{
							"name": "app",
							"usage": map[string]string{
								"cpu":    "250m",
								"memory": "128Mi",
							},
						},
					},
				})
			case "/api/v1/nodes/node-1":
				writeJSON(w, http.StatusOK, corev1.Node{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
					ObjectMeta: metav1.ObjectMeta{Name: "node-1", UID: "node-uid-1", CreationTimestamp: created},
					Status: corev1.NodeStatus{
						Allocatable: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("8Gi"),
						},
					},
				})
			case "/apis/metrics.k8s.io/v1beta1/nodes/node-1":
				writeJSON(w, http.StatusOK, map[string]any{
					"apiVersion": "metrics.k8s.io/v1beta1",
					"kind":       "NodeMetrics",
					"metadata":   map[string]any{"name": "node-1", "uid": "node-uid-1"},
					"timestamp":  sampleTime.Format(time.RFC3339),
					"window":     "15s",
					"usage": map[string]string{
						"cpu":    "1",
						"memory": "2Gi",
					},
				})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		top, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "pod-uid-1",
		}), 5*time.Second)
		assertNoJSONNull(t, raw)
		if len(top) != 1 || top["metrics"] == nil {
			t.Fatalf("expected only metrics key, got %v", top)
		}
		var podResp MetricsResponse
		if err := json.Unmarshal([]byte(raw), &podResp); err != nil {
			t.Fatal(err)
		}
		if podResp.Metrics.Timestamp.Format(time.RFC3339) != sampleTime.Format(time.RFC3339) || podResp.Metrics.Window != "30s" || podResp.Metrics.Partial {
			t.Fatalf("unexpected pod metrics: %+v", podResp.Metrics)
		}
		if len(podResp.Metrics.Containers) != 1 || podResp.Metrics.Containers[0].CPU == nil || podResp.Metrics.Containers[0].CPU.Percent == nil {
			t.Fatalf("unexpected container metrics: %+v", podResp.Metrics.Containers)
		}

		_, nodeRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "metrics", "kubeconfig": kc, "resource": "nodes", "name": "node-1", "uid": "node-uid-1",
		}), 5*time.Second)
		assertNoJSONNull(t, nodeRaw)
		var nodeResp MetricsResponse
		if err := json.Unmarshal([]byte(nodeRaw), &nodeResp); err != nil {
			t.Fatal(err)
		}
		if nodeResp.Metrics.Usage.CPU == nil || nodeResp.Metrics.Usage.CPU.Value != 1 || nodeResp.Metrics.Usage.CPU.Percent == nil {
			t.Fatalf("unexpected node metrics: %+v", nodeResp.Metrics)
		}
		if len(nodeResp.Metrics.Containers) != 0 {
			t.Fatalf("expected no containers for node metrics, got %+v", nodeResp.Metrics.Containers)
		}
	})

	t.Run("uid-mismatch-missing-api-missing-sample-forbidden-and-sanitized-failure", func(t *testing.T) {
		created := metav1.NewTime(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		mode := "apiMissing"
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				uid := types.UID("pod-uid-1")
				if mode == "uidMismatch" {
					uid = "pod-uid-other"
				}
				writeJSON(w, http.StatusOK, corev1.Pod{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
					ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "api-0", UID: uid, CreationTimestamp: created},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				})
			case "/apis/metrics.k8s.io/v1beta1/namespaces/apps/pods/api-0":
				switch mode {
				case "apiMissing", "sampleMissing":
					writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404, Message: "CANARY_METRIC_404"})
				case "forbidden":
					writeJSON(w, http.StatusForbidden, metav1.Status{Status: "Failure", Code: 403, Message: "CANARY_METRIC_403"})
				case "badUpstream":
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "CANARY_METRIC_500"})
				}
			case "/apis/metrics.k8s.io/v1beta1":
				if mode == "sampleMissing" {
					writeJSON(w, http.StatusOK, metav1.APIResourceList{
						TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
						GroupVersion: "metrics.k8s.io/v1beta1",
					})
					return
				}
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404, Message: "CANARY_DISC_404"})
			default:
				writeJSON(w, http.StatusNotFound, metav1.Status{Status: "Failure", Code: 404})
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		cases := []struct {
			mode     string
			wantCode string
			canary   string
		}{
			{"uidMismatch", errChanged, ""},
			{"apiMissing", errNotFound, "CANARY_DISC_404"},
			{"sampleMissing", errNotFound, "CANARY_METRIC_404"},
			{"forbidden", errForbidden, "CANARY_METRIC_403"},
			{"badUpstream", errUnreachable, "CANARY_METRIC_500"},
		}
		for _, tc := range cases {
			mode = tc.mode
			resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
				"action": "metrics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "pod-uid-1",
			}), 5*time.Second)
			assertErrorCode(t, resp, tc.wantCode)
			if tc.canary != "" {
				assertNoCanary(t, raw, tc.canary)
			}
		}
	})
}

func TestMonitoringNormalizeNilLists(t *testing.T) {
	var h kube.HealthSummary
	normalizeHealthSummary(&h)
	hb, err := json.Marshal(HealthResponse{Health: h})
	if err != nil {
		t.Fatal(err)
	}
	assertNoJSONNull(t, string(hb))

	s := kube.IncidentSnapshot{
		Groups: []kube.IncidentGroup{{
			ID: "g1",
			Members: []kube.IncidentMember{{
				Kind:       "Pod",
				Name:       "p1",
				Scheduling: &kube.IncidentScheduling{Message: "unschedulable"},
			}},
		}},
	}
	normalizeIncidentSnapshot(&s)
	sb, err := json.Marshal(IncidentsResponse{Incidents: s})
	if err != nil {
		t.Fatal(err)
	}
	assertNoJSONNull(t, string(sb))

	c := kube.CertificateCalendar{
		Certificates:  []kube.CalendarCertificate{{Name: "c1", Namespace: "apps"}},
		IngressStatus: "complete",
	}
	normalizeCertificateCalendar(&c)
	cb, err := json.Marshal(CertificatesResponse{Certificates: c})
	if err != nil {
		t.Fatal(err)
	}
	assertNoJSONNull(t, string(cb))
}
