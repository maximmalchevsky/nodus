package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func helmServer(t *testing.T, binary string) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableHelmScenarios()
	cfg, err := f.GenerateKubeconfig("test")
	if err != nil {
		t.Fatal(err)
	}
	registry := clusters.NewRegistry(nil)
	t.Cleanup(registry.Close)
	if _, err = registry.Register("fixture", "Synthetic", "test", f.URL, "test", false, cfg); err != nil {
		t.Fatal(err)
	}
	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	guard := security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{"http://localhost"}})
	s, err := NewServer(ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: guard, EnableResourceActions: true, HelmBinary: binary})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession(), f
}

func TestHelmReadsAndReveal(t *testing.T) {
	s, session, f := helmServer(t, "")
	call := func(path string, payload any, origin string, want int) string {
		t.Helper()
		method := "GET"
		if payload != nil {
			method = "POST"
		}
		b, _ := json.Marshal(payload)
		r := httptest.NewRequest(method, "http://localhost/api/v1/clusters/fixture/helm"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", session.CSRFToken)
		r.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		res, err := s.App().Test(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body bytes.Buffer
		_, _ = body.ReadFrom(res.Body)
		if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("expected %d/no-store, got %d: %s", want, res.StatusCode, body.String())
		}
		return body.String()
	}
	for _, tc := range []struct {
		path  string
		count int
	}{{"", 6}, {"?namespace=apps", 3}, {"/apps/gateway", 4}, {"/default/gateway", 2}} {
		text := call(tc.path, nil, "", 200)
		var list struct {
			Items   []kube.HelmRelease
			Actions bool
		}
		if json.Unmarshal([]byte(text), &list) != nil || len(list.Items) != tc.count || list.Actions {
			t.Fatalf("unexpected list %s", text)
		}
		for _, value := range []string{"synthetic-values-only", "fixture-only", "Synthetic release", "\"manifest\"", "\"config\""} {
			if strings.Contains(text, value) {
				t.Fatal("sensitive values in summary")
			}
		}
		if tc.path == "/apps/gateway" && (list.Items[0].Revision != 4 || list.Items[3].Revision != 1 || list.Items[0].Chart != "edge-proxy") {
			t.Fatal("revision order/chart")
		}
	}
	call("?namespace=forbidden", nil, "", 403)
	call("/apps/missing", nil, "", 404)
	call("?namespace=..", nil, "", 400)
	inst, _ := s.cfg.Registry.Get("fixture")
	history, _, err := inst.Client.HelmReleases(t.Context(), "apps", "gateway")
	if err != nil {
		t.Fatal(err)
	}
	req := helmRevealRequest{Release: history[1].HelmIdentity, Section: "values"}
	const origin = "http://localhost"
	call("/reveal", req, origin, 400)
	req.Confirm = true
	call("/reveal", req, "", 403)
	values := call("/reveal", req, origin, 200)
	if !strings.Contains(values, "replicaCount: 3") || strings.Contains(values, "fixture-only") {
		t.Fatal("expected only revision 3 values")
	}
	req.Section = "manifest"
	manifest := call("/reveal", req, origin, 200)
	if !strings.Contains(manifest, "gateway-settings") || strings.Contains(manifest, "synthetic-values-only") {
		t.Fatal("expected only manifest")
	}
	req.Release.ResourceVersion = "stale"
	call("/reveal", req, origin, 409)
	req.Section = "chart"
	call("/reveal", req, origin, 400)
	requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{}, 403)
	if f.MutationCount() != 0 {
		t.Fatal("read requests mutated the cluster")
	}
}

func TestHelmPreviewBindingAndCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX stub executable")
	}
	dir := t.TempDir()
	runner := filepath.Join(dir, "helm")
	// The stub validates command boundaries and records arguments, never credentials.
	script := `#!/bin/sh
set -eu
[ -f "$KUBECONFIG" ] && [ "$HELM_DRIVER" = secret ] && [ "$HELM_NO_PLUGINS" = 1 ] || exit 1
echo "$*" >> "$0.calls"
`
	if err := os.WriteFile(runner, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s, session, f := helmServer(t, runner)
	inst, _ := s.cfg.Registry.Get("fixture")
	rows, _, err := inst.Client.HelmReleases(t.Context(), "apps", "gateway")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost"
	i := kube.HelmIntent{Action: "rollback", Current: rows[0].HelmIdentity, Target: &rows[1].HelmIdentity}
	bad := i
	bad.Current.ResourceVersion = "stale"
	requestAction(t, s, session, origin, "helm/preview", bad, 409)
	bad.Current = rows[1].HelmIdentity
	bad.Target = &rows[2].HelmIdentity
	requestAction(t, s, session, origin, "helm/preview", bad, 409)
	bad.Current.Name = "--help"
	requestAction(t, s, session, origin, "helm/preview", bad, 400)
	requestAction(t, s, session, "", "helm/preview", i, 403)
	for _, intent := range []kube.HelmIntent{i, {Action: "uninstall", Current: i.Current}} {
		preview := requestAction(t, s, session, origin, "helm/preview", intent, 200)
		req := helmCommit{PreviewID: preview["previewId"].(string), Confirmed: true, Intent: intent, TypedName: "wrong"}
		requestAction(t, s, session, origin, "helm/commit", req, 400)
		req.TypedName = "gateway"
		requestAction(t, s, s.cfg.Sessions.CreateSession(), origin, "helm/commit", req, 409)
		swapped := req
		swapped.Intent.Target = &rows[2].HelmIdentity
		requestAction(t, s, session, origin, "helm/commit", swapped, 409)
		requestAction(t, s, session, origin, "helm/commit", req, 200)
		requestAction(t, s, session, origin, "helm/commit", req, 409)
	}
	b, err := os.ReadFile(runner + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 4 {
		t.Fatalf("invoked Helm %d times", len(lines))
	}
	for j, line := range lines {
		if !strings.Contains(line, "--no-hooks") || !strings.Contains(line, "--namespace apps") || strings.Contains(line, "--dry-run") != (j%2 == 0) || strings.Contains(line, f.Token) {
			t.Fatal("unexpected Helm flags")
		}
		if j < 2 && !strings.HasPrefix(line, "rollback gateway 3 ") || j >= 2 && !strings.HasPrefix(line, "uninstall gateway --keep-history ") {
			t.Fatal("wrong Helm operation")
		}
		_, tail, _ := strings.Cut(line, "--kubeconfig ")
		path, _, _ := strings.Cut(tail, " --kube-context")
		if _, err := os.Stat(path); path == "" || !os.IsNotExist(err) {
			t.Fatal("temporary kubeconfig remained")
		}
	}
}

// Set NODUS_TEST_HELM_BINARY to a local Helm 4 executable. The cluster and
// credentials are generated in this test, even when KUBECONFIG is set.
func TestHelmCLIOnFixture(t *testing.T) {
	binary := os.Getenv("NODUS_TEST_HELM_BINARY")
	if binary == "" {
		t.Skip("requires local Helm 4")
	}
	ctx := t.Context()
	if err := kube.ValidateHelmBinary(ctx, binary); err != nil {
		t.Fatal(err)
	}
	s, _, f := helmServer(t, binary)
	inst, _ := s.cfg.Registry.Get("fixture")
	history := func(revision int, status string) []kube.HelmRelease {
		t.Helper()
		rows, _, err := inst.Client.HelmReleases(ctx, "apps", "gateway")
		if err != nil || len(rows) != revision || rows[0].Revision != revision || rows[0].Status != status {
			t.Fatalf("history %v %v", rows, err)
		}
		return rows
	}
	checkConfigMap := func(revision string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", f.URL+"/api/v1/namespaces/apps/configmaps/gateway-settings", nil)
		req.Header.Set("Authorization", "Bearer "+f.Token)
		res, err := f.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if revision == "" {
			if res.StatusCode != 404 {
				t.Fatalf("expected ConfigMap removal, got %d", res.StatusCode)
			}
			return
		}
		var cm struct{ Data map[string]string }
		if json.NewDecoder(res.Body).Decode(&cm) != nil || cm.Data["revision"] != revision {
			t.Fatalf("expected ConfigMap revision %s", revision)
		}
	}
	checkConfigMap("4")
	rows := history(4, "deployed")
	i := kube.HelmIntent{Action: "rollback", Current: rows[0].HelmIdentity, Target: &rows[2].HelmIdentity}
	for _, action := range []string{"rollback", "uninstall"} {
		if action == "uninstall" {
			i = kube.HelmIntent{Action: action, Current: rows[0].HelmIdentity}
		}
		before := f.MutationCount()
		if err := inst.Client.RunHelm(ctx, binary, i, true); err != nil {
			t.Fatalf("%s preview: %v", action, err)
		}
		if f.MutationCount() != before {
			t.Fatal("preview attempted to persist changes")
		}
		if err := inst.Client.RunHelm(ctx, binary, i, false); err != nil {
			t.Fatalf("%s failed: %v", action, err)
		}
		if action == "rollback" {
			rows = history(5, "deployed")
			checkConfigMap("2")
			if rows[0].ChartVersion != "1.2.0" {
				t.Fatal("wrong rollback target")
			}
		} else {
			history(5, "uninstalled")
			checkConfigMap("")
		}
	}
}
