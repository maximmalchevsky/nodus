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

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPodDiagnosticsAction(t *testing.T) {
	finished := metav1.NewTime(time.Unix(1700030000, 0))

	t.Run("validation-and-stale-identity", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.Pod{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
				ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: "uid-new"},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "podDiagnostics", "kubeconfig": kc, "resource": "nodes", "namespace": "apps", "name": "api-0", "uid": "u-1"},
			{"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "u-1", "container": "api"},
			{"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0"},
			{"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "name": "api-0", "uid": "u-1"},
			{"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "namespace": "BAD/NS", "name": "api-0", "uid": "u-1"},
			{"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "BAD/NAME", "uid": "u-1"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}

		staleResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "uid-old",
		}), 5*time.Second)
		assertErrorCode(t, staleResp, errChanged)
	})

	t.Run("projection-allowlist-init-regular-and-missing-status", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/namespaces/apps/pods/api-0" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.Pod{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
				ObjectMeta: metav1.ObjectMeta{
					Name:        "api-0",
					Namespace:   "apps",
					UID:         "uid-1",
					Annotations: map[string]string{"secret": "CANARY_ANN"},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "api", Env: []corev1.EnvVar{{Name: "SECRET", Value: "CANARY_ENV"}}},
						{Name: "missing-status"},
					},
					InitContainers: []corev1.Container{
						{Name: "init"},
					},
				},
				Status: corev1.PodStatus{
					Reason:  "Evicted",
					Message: "CANARY_POD_MSG",
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name:         "api",
							Ready:        false,
							RestartCount: 5,
							State:        corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "CANARY_WAIT_MSG"}},
							LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
								Reason:     "OOMKilled",
								ExitCode:   137,
								FinishedAt: finished,
								Message:    "CANARY_LAST_MSG",
							}},
						},
					},
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:         "init",
							Ready:        true,
							RestartCount: 1,
							State:        corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0, Message: "CANARY_INIT_MSG"}},
						},
					},
					Conditions: []corev1.PodCondition{
						{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady", Message: "CANARY_COND_MSG"},
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "podDiagnostics", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "uid-1",
		}), 5*time.Second)

		for _, canary := range []string{"CANARY_ANN", "CANARY_ENV", "CANARY_POD_MSG", "CANARY_WAIT_MSG", "CANARY_LAST_MSG", "CANARY_INIT_MSG", "CANARY_COND_MSG", "null"} {
			if strings.Contains(raw, canary) {
				t.Fatalf("leaked %q in diagnostics response: %s", canary, raw)
			}
		}

		var resp PodDiagnosticsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		d := resp.Diagnostics
		if d.Reason != "Evicted" || len(d.Containers) != 3 || len(d.Conditions) != 1 {
			t.Fatalf("unexpected diagnostics: %+v", d)
		}
		c0 := d.Containers[0]
		if c0.Name != "api" || c0.IsInit || c0.Ready == nil || *c0.Ready || c0.Restarts == nil || *c0.Restarts != 5 || c0.State != "Waiting" || c0.Reason != "CrashLoopBackOff" || c0.ExitCode != nil {
			t.Fatalf("unexpected api container: %+v", c0)
		}
		if c0.LastReason != "OOMKilled" || c0.LastExitCode == nil || *c0.LastExitCode != 137 || c0.LastFinishedAt == nil || *c0.LastFinishedAt != 1700030000 {
			t.Fatalf("unexpected last termination: %+v", c0)
		}
		c1 := d.Containers[1]
		if c1.Name != "missing-status" || c1.State != "Unknown" || c1.Ready != nil || c1.Restarts != nil || c1.ExitCode != nil || c1.LastExitCode != nil || c1.LastFinishedAt != nil {
			t.Fatalf("expected omitted unknown fields, got %+v", c1)
		}
		c2 := d.Containers[2]
		if c2.Name != "init" || !c2.IsInit || c2.State != "Terminated" || c2.Reason != "Completed" || c2.ExitCode == nil || *c2.ExitCode != 0 {
			t.Fatalf("unexpected init container: %+v", c2)
		}
		if d.Conditions[0].Type != "Ready" || d.Conditions[0].Status != "False" || d.Conditions[0].Reason != "ContainersNotReady" {
			t.Fatalf("unexpected condition: %+v", d.Conditions[0])
		}
	})
}

func TestPreviousLogsAction(t *testing.T) {
	pod := func(uid string) corev1.Pod {
		return corev1.Pod{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: corev1.Pod{}.UID},
			Spec: corev1.PodSpec{
				Containers:     []corev1.Container{{Name: "api"}},
				InitContainers: []corev1.Container{{Name: "init"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
	}

	t.Run("validation-rejects-resource-and-missing-container", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "previousLogs", "kubeconfig": kc, "resource": "pods", "namespace": "apps", "name": "api-0", "uid": "u-1", "container": "api"},
			{"action": "previousLogs", "kubeconfig": kc, "namespace": "apps", "name": "api-0", "uid": "u-1"},
			{"action": "previousLogs", "kubeconfig": kc, "namespace": "apps", "name": "api-0", "container": "api"},
			{"action": "previousLogs", "kubeconfig": kc, "namespace": "BAD/NS", "name": "api-0", "uid": "u-1", "container": "api"},
			{"action": "previousLogs", "kubeconfig": kc, "namespace": "apps", "name": "api-0", "uid": "u-1", "container": "BAD/CONT"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("success-and-previousLogsMissing-and-stale-uid", func(t *testing.T) {
		var logCalls atomic.Int32
		var missing atomic.Bool
		var podUID atomic.Value
		podUID.Store("uid-1")

		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				p := pod("uid-1")
				p.UID = corev1.Pod{}.UID
				switch podUID.Load().(string) {
				case "uid-1":
					p.UID = "uid-1"
				default:
					p.UID = "uid-2"
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(p)
			case "/api/v1/namespaces/apps/pods/api-0/log":
				logCalls.Add(1)
				q := r.URL.Query()
				if q.Get("previous") != "true" || q.Get("tailLines") != "200" || q.Get("container") != "api" {
					t.Errorf("unexpected log query: %s", r.URL.RawQuery)
				}
				if missing.Load() {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(metav1.Status{
						TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
						Status:   metav1.StatusFailure,
						Code:     http.StatusBadRequest,
						Message:  "previous terminated container not found",
					})
					return
				}
				_, _ = fmt.Fprint(w, "2026-01-01T00:00:00Z prev line\n")
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "previousLogs", "kubeconfig": kc, "namespace": "apps", "name": "api-0", "uid": "uid-1", "container": "api",
		}), 5*time.Second)
		var resp LogsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || resp.Logs != "2026-01-01T00:00:00Z prev line\n" || logCalls.Load() != 1 {
			t.Fatalf("unexpected previous logs response: %+v calls=%d", resp, logCalls.Load())
		}

		missing.Store(true)
		missResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "previousLogs", "kubeconfig": kc, "namespace": "apps", "name": "api-0", "uid": "uid-1", "container": "api",
		}), 5*time.Second)
		assertErrorCode(t, missResp, errPreviousLogsMissing)

		podUID.Store("uid-2")
		staleResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "previousLogs", "kubeconfig": kc, "namespace": "apps", "name": "api-0", "uid": "uid-1", "container": "api",
		}), 5*time.Second)
		assertErrorCode(t, staleResp, errChanged)
	})
}
