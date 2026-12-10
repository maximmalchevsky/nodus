package fixture

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDiagnosticScenariosOptInAndCurrentInitLogs(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	originalPods, originalEvents := len(f.pods), len(f.events)
	f.EnableDiagnosticScenarios()
	if len(f.pods) != originalPods+11 || len(f.events) != originalEvents+3 {
		t.Fatal("unexpected diagnostic seed size")
	}
	f.EnableDiagnosticScenarios()
	if len(f.pods) != originalPods+11 {
		t.Fatal("diagnostic mode not idempotent")
	}
	seen := map[string]bool{}
	for _, p := range f.pods {
		if !strings.HasPrefix(p.Name, "diag-") {
			continue
		}
		if p.UID == "" || seen[string(p.UID)] || p.Namespace != "apps" || p.Kind != "Pod" {
			t.Fatal("invalid fixture identity")
		}
		seen[string(p.UID)] = true
		if p.Name == "diag-exit137" && p.Status.ContainerStatuses[0].State.Terminated.Reason == "OOMKilled" {
			t.Fatal("exit137 incorrectly diagnosed")
		}
	}
	for _, name := range []string{"diag-init-running", "diag-init-failed"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		// follow=false proves bounded current logs for both running and terminated init.
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.URL+"/api/v1/namespaces/apps/pods/"+name+"/log?container=setup&follow=false&tailLines=200", nil)
		req.Header.Set("Authorization", "Bearer "+f.Token)
		resp, err := f.Server.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), "container setup") {
			t.Fatalf("init current logs unavailable: %v", err)
		}
	}
	if f.MutationCount() != 0 {
		t.Fatal("fixture test mutated Kubernetes")
	}
}
