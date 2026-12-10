package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestCurrentLogsSelectedContainerState(t *testing.T) {
	for _, tc := range []struct {
		name, container string
		phase           corev1.PodPhase
		state           corev1.ContainerState
		allowed         bool
	}{
		{"pending-running-init", "setup", corev1.PodPending, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, true},
		{"pending-terminated-init", "setup", corev1.PodPending, corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 2}}, true},
		{"pending-waiting-init", "setup", corev1.PodPending, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}, false},
		{"running-waiting-regular", "api", corev1.PodRunning, corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}, false},
		{"running-regular", "api", corev1.PodRunning, corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, true},
		{"pending-unknown-init", "setup", corev1.PodPending, corev1.ContainerState{}, false},
		{"unknown-container", "missing", corev1.PodRunning, corev1.ContainerState{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := corev1.Pod{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"}, ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "apps"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "api"}}, InitContainers: []corev1.Container{{Name: "setup"}}}, Status: corev1.PodStatus{Phase: tc.phase}}
			cs := corev1.ContainerStatus{Name: tc.container, State: tc.state}
			if tc.container == "setup" {
				p.Status.InitContainerStatuses = []corev1.ContainerStatus{cs}
			} else {
				p.Status.ContainerStatuses = []corev1.ContainerStatus{cs}
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation %s", r.Method)
				}
				switch r.URL.Path {
				case "/api/v1/namespaces/apps/pods/test":
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(p)
				case "/api/v1/namespaces/apps/pods/test/log":
					calls.Add(1)
					if r.URL.Query().Get("container") != tc.container || r.URL.Query().Get("previous") == "true" {
						t.Error("wrong container or previous request")
					}
					_, _ = fmt.Fprintln(w, "current fixture log")
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			csClient, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			client := &K8sClient{unaryClientset: csClient, streamingClientset: csClient}
			stream, err := client.GetPodLogsStream(context.Background(), "apps", "test", tc.container, false, 200, true)
			if !tc.allowed {
				if err == nil || calls.Load() != 0 {
					t.Fatal("blocked container reached current log API")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			if _, err := io.ReadAll(stream); err != nil || calls.Load() != 1 {
				t.Fatalf("current logs failed: %v, calls=%d", err, calls.Load())
			}
		})
	}
}
