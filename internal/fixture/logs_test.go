package fixture

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestFixtureLogTailZeroAndTerminatedEOF(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.mu.Lock()
	f.pods[1].Spec.InitContainers = []corev1.Container{{Name: "setup", Image: "test/setup"}}
	f.pods[1].Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "setup", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}}
	f.mu.Unlock()
	for _, tc := range []struct {
		name, query string
		empty       bool
	}{
		{"tail-zero", "container=api&follow=false&tailLines=0", true},
		{"terminated-eof", "container=setup&follow=true&tailLines=200", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL+"/api/v1/namespaces/apps/pods/backend-api-54a8b/log?"+tc.query, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+f.Token)
			resp, err := f.Server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("expected clean EOF, got %v", err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("unexpected status %d", resp.StatusCode)
			}
			if tc.empty && len(body) != 0 {
				t.Fatal("tailLines=0 replayed historical fixture logs")
			}
			if !tc.empty && !strings.Contains(string(body), "Server initialization completed successfully") {
				t.Fatal("terminated stream lost its final log line")
			}
		})
	}
}
