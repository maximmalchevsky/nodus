package httpapi

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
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
	"nodus/internal/storage"
)

func buildHTTPTestChart(t *testing.T, chartName, version string, extra map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		chartName + "/Chart.yaml":            "apiVersion: v2\nname: " + chartName + "\nversion: " + version + "\nappVersion: \"1.0\"\n",
		chartName + "/values.yaml":           "replicaCount: 1\n",
		chartName + "/templates/config.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + chartName + "-cfg\ndata:\n  mode: synthetic\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func requestRawHelmAction(t *testing.T, s *Server, session *security.Session, origin, action, contentType string, body []byte, want int) map[string]any {
	t.Helper()
	r := httptest.NewRequest("POST", "http://localhost/api/v1/clusters/fixture/resource-actions/"+action, bytes.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Origin", origin)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	r.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	res, err := s.App().Test(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	if res.StatusCode != want || (want < 413 && res.Header.Get("Cache-Control") != "no-store") {
		t.Fatalf("%s expected %d, got %d: %s", action, want, res.StatusCode, buf.String())
	}
	var out map[string]any
	_ = json.Unmarshal(buf.Bytes(), &out)
	return out
}

func writeFakeHelmStub(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX stub executable")
	}
	runner := filepath.Join(t.TempDir(), "helm")
	script := `#!/bin/sh
set -eu
[ -f "$KUBECONFIG" ] && [ "$HELM_DRIVER" = secret ] && [ "$HELM_NO_PLUGINS" = 1 ] || exit 1
for a in "$@"; do
  case "$a" in
    *.tgz|*.yaml)
      [ -f "$a" ] || exit 2
      ;;
  esac
done
echo "$*" >> "$0.calls"
`
	if err := os.WriteFile(runner, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return runner
}

func TestHelmInstallAndUpgradePreviewCommit(t *testing.T) {
	runner := writeFakeHelmStub(t)
	s, session, f := helmServer(t, runner)
	inst, _ := s.cfg.Registry.Get("fixture")
	rows, _, err := inst.Client.HelmReleases(t.Context(), "apps", "gateway")
	if err != nil {
		t.Fatal(err)
	}

	const origin = "http://localhost"
	chartV1 := buildHTTPTestChart(t, "newapp", "1.0.0", nil)
	chartV2 := buildHTTPTestChart(t, "newapp", "1.1.0", nil)

	// Install on absent release (with and without overrides).
	installIntent := kube.HelmIntent{
		Action:      "install",
		Current:     kube.HelmIdentity{Namespace: "apps", Name: "newapp"},
		ChartBase64: chartV1,
		ValuesYAML:  "replicaCount: 2\n",
	}
	preview := requestAction(t, s, session, origin, "helm/preview", installIntent, 200)
	pid, ok := preview["previewId"].(string)
	if !ok || pid == "" || preview["expiresAt"] == "" {
		t.Fatalf("unexpected preview response: %+v", preview)
	}

	commitReq := helmCommit{Intent: installIntent, PreviewID: pid, TypedName: "wrong", Confirmed: true}
	requestAction(t, s, session, origin, "helm/commit", commitReq, 400)
	commitReq.TypedName = "newapp"
	commitReq.Confirmed = false
	requestAction(t, s, session, origin, "helm/commit", commitReq, 400)
	commitReq.Confirmed = true
	requestAction(t, s, session, "", "helm/commit", commitReq, 403)
	requestAction(t, s, s.cfg.Sessions.CreateSession(), origin, "helm/commit", commitReq, 409)

	// Swapped chart or values must fail binding check with 409.
	swappedChart := commitReq
	swappedChart.Intent.ChartBase64 = chartV2
	requestAction(t, s, session, origin, "helm/commit", swappedChart, 409)
	swappedValues := commitReq
	swappedValues.Intent.ValuesYAML = "replicaCount: 99\n"
	requestAction(t, s, session, origin, "helm/commit", swappedValues, 409)

	// Valid commit succeeds once; replay fails with 409.
	accepted := requestAction(t, s, session, origin, "helm/commit", commitReq, 200)
	if accepted["accepted"] != true {
		t.Fatalf("unexpected commit response: %+v", accepted)
	}
	requestAction(t, s, session, origin, "helm/commit", commitReq, 409)

	// Install on existing release (deployed, failed, uninstalled) fails closed with 409.
	for _, existing := range []kube.HelmIdentity{
		{Namespace: "apps", Name: "gateway"},
		{Namespace: "apps", Name: "orders"},
		{Namespace: "default", Name: "demo-cache"},
	} {
		requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{Action: "install", Current: existing, ChartBase64: chartV1}, 409)
	}

	// Upgrade on exact current deployed identity with overrides, and without overrides.
	upgradeIntent := kube.HelmIntent{
		Action:      "upgrade",
		Current:     rows[0].HelmIdentity,
		ChartBase64: chartV2,
		ValuesYAML:  "replicaCount: 5\n",
	}
	upPrev := requestAction(t, s, session, origin, "helm/preview", upgradeIntent, 200)
	upCommit := helmCommit{Intent: upgradeIntent, PreviewID: upPrev["previewId"].(string), TypedName: "gateway", Confirmed: true}
	requestAction(t, s, session, origin, "helm/commit", upCommit, 200)
	requestAction(t, s, session, origin, "helm/commit", upCommit, 409)

	// Upgrade without values omits --values but still passes --reuse-values --skip-crds.
	upgradeNoVals := kube.HelmIntent{Action: "upgrade", Current: rows[0].HelmIdentity, ChartBase64: chartV2}
	upPrev2 := requestAction(t, s, session, origin, "helm/preview", upgradeNoVals, 200)
	requestAction(t, s, session, origin, "helm/commit", helmCommit{Intent: upgradeNoVals, PreviewID: upPrev2["previewId"].(string), TypedName: "gateway", Confirmed: true}, 200)

	// Upgrade stale identity or pending-upgrade release -> 409.
	stale := upgradeIntent
	stale.Current.ResourceVersion = "stale"
	requestAction(t, s, session, origin, "helm/preview", stale, 409)
	pending, _, err := inst.Client.HelmReleases(t.Context(), "apps", "search")
	if err != nil {
		t.Fatal(err)
	}
	requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{Action: "upgrade", Current: pending[0].HelmIdentity, ChartBase64: chartV2}, 409)

	// Upgrade failed release is allowed (matches rollback/uninstall contract).
	failed, _, err := inst.Client.HelmReleases(t.Context(), "apps", "orders")
	if err != nil {
		t.Fatal(err)
	}
	requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{Action: "upgrade", Current: failed[0].HelmIdentity, ChartBase64: chartV2}, 200)

	// Inspect recorded stub invocations and confirm cleanup.
	rawCalls, err := os.ReadFile(runner + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawCalls)), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 helm calls, got %d:\n%s", len(lines), string(rawCalls))
	}
	checks := []struct {
		prefix     string
		dryRun     bool
		reuse      bool
		historyMax bool
		hasVals    bool
		ns         string
	}{
		{"install newapp ", true, false, false, true, "--namespace apps"},
		{"install newapp ", false, false, false, true, "--namespace apps"},
		{"upgrade gateway ", true, true, true, true, "--namespace apps"},
		{"upgrade gateway ", false, true, true, true, "--namespace apps"},
		{"upgrade gateway ", true, true, true, false, "--namespace apps"},
		{"upgrade gateway ", false, true, true, false, "--namespace apps"},
		{"upgrade orders ", true, true, true, false, "--namespace apps"},
	}
	for idx, tc := range checks {
		line := lines[idx]
		if !strings.HasPrefix(line, tc.prefix) ||
			!strings.Contains(line, "--skip-crds") ||
			!strings.Contains(line, "--no-hooks") ||
			!strings.Contains(line, tc.ns) ||
			strings.Contains(line, "--dry-run=server") != tc.dryRun ||
			strings.Contains(line, "--reuse-values") != tc.reuse ||
			strings.Contains(line, "--history-max=0") != tc.historyMax ||
			strings.Contains(line, "--values ") != tc.hasVals ||
			strings.Contains(line, f.Token) {
			t.Fatalf("call %d unexpected: %s", idx, line)
		}
		_, tail, _ := strings.Cut(line, "--kubeconfig ")
		kcPath, _, _ := strings.Cut(tail, " --kube-context")
		if _, err := os.Stat(filepath.Dir(kcPath)); !os.IsNotExist(err) {
			t.Fatalf("temp dir not cleaned up for call %d: %s", idx, filepath.Dir(kcPath))
		}
	}
}

func TestHelmStrictDecoderAndSizeLimits(t *testing.T) {
	runner := writeFakeHelmStub(t)
	s, session, _ := helmServer(t, runner)
	const origin = "http://localhost"
	chart := buildHTTPTestChart(t, "newapp", "1.0.0", nil)

	validPreview := `{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"target":null,"chartBase64":"` + chart + `","valuesYaml":""}`
	requestRawHelmAction(t, s, session, origin, "helm/preview", "text/plain", []byte(validPreview), 415)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(validPreview+"{}"), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"Action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","extra":1,"current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0.5,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":-1,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":null}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`","valuesYaml":null}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`","valuesYaml":"bad:\xff"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`null`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`[]`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":null,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/preview", "application/json", []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"target":"bad","chartBase64":"`+chart+`"}`), 400)
	requestRawHelmAction(t, s, session, origin, "helm/commit", "application/json", []byte(`{"intent":{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"`+chart+`"},"previewId":"p","typedName":"newapp","confirmed":null}`), 400)

	// External schema ref chart rejected with 400.
	badSchema := buildHTTPTestChart(t, "newapp", "1.0.0", map[string]string{
		"newapp/values.schema.json": `{"$ref":"https://evil.example/schema.json"}`,
	})
	requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{Action: "install", Current: kube.HelmIdentity{Namespace: "apps", Name: "newapp"}, ChartBase64: badSchema}, 400)

	// Oversized values (> 64 KiB) -> 413.
	requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{Action: "install", Current: kube.HelmIdentity{Namespace: "apps", Name: "newapp"}, ChartBase64: chart, ValuesYAML: "k: " + strings.Repeat("a", kube.MaxHelmValuesBytes)}, 413)

	// Oversized body (> 2 MiB) is rejected by the global 2 MiB BodyLimit.
	hugeBody := []byte(`{"action":"install","current":{"namespace":"apps","name":"newapp","revision":0,"uid":"","resourceVersion":""},"chartBase64":"` + strings.Repeat("A", (2<<20)+10) + `"}`)
	hugeReq := httptest.NewRequest("POST", "http://localhost/api/v1/clusters/fixture/resource-actions/helm/preview", bytes.NewReader(hugeBody))
	hugeReq.Header.Set("Content-Type", "application/json")
	hugeReq.Header.Set("Origin", origin)
	hugeReq.Header.Set("X-CSRF-Token", session.CSRFToken)
	hugeReq.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	if res, err := s.App().Test(hugeReq); err == nil {
		defer res.Body.Close()
		if res.StatusCode != 413 {
			t.Fatalf("oversized body: expected 413 or body-limit error, got %d", res.StatusCode)
		}
	}

	// Large valid upload (~900 KiB incompressible chart -> ~1.2 MiB base64, well above legacy 776 KiB limit, under 2 MiB global limit).
	noise := make([]byte, 880<<10)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	bigChart := buildHTTPTestChart(t, "bigapp", "1.0.0", map[string]string{
		"bigapp/files/blob.bin": base64.StdEncoding.EncodeToString(noise),
	})
	rawBig, _ := base64.StdEncoding.DecodeString(bigChart)
	if len(rawBig) <= kube.MaxHelmChartBytes {
		// Expected path if base64 blob compressed? Check size: random bytes in base64 shrink slightly; adjust check cleanly.
		if len(bigChart) <= 776<<10 {
			t.Fatalf("expected large payload > 776 KiB, got %d", len(bigChart))
		}
		requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{
			Action:      "install",
			Current:     kube.HelmIdentity{Namespace: "apps", Name: "bigapp"},
			ChartBase64: bigChart,
			ValuesYAML:  "data: " + strings.Repeat("x", 48<<10) + "\n",
		}, 200)
	} else {
		// Build a slightly smaller random binary payload so decoded .tgz is strictly between 700 KiB and 1 MiB.
		noise = noise[:700<<10]
		bigChart = buildHTTPTestChart(t, "bigapp", "1.0.0", map[string]string{
			"bigapp/files/blob.bin": string(noise),
		})
		rawBig, _ = base64.StdEncoding.DecodeString(bigChart)
		if len(rawBig) > kube.MaxHelmChartBytes || len(bigChart) <= 776<<10 {
			t.Fatalf("unexpected bigChart sizes: decoded=%d encoded=%d", len(rawBig), len(bigChart))
		}
		requestAction(t, s, session, origin, "helm/preview", kube.HelmIntent{
			Action:      "install",
			Current:     kube.HelmIdentity{Namespace: "apps", Name: "bigapp"},
			ChartBase64: bigChart,
			ValuesYAML:  "data: " + strings.Repeat("x", 48<<10) + "\n",
		}, 200)
	}

	// Ensure invalid requests never invoked Helm.
	calls, err := os.ReadFile(runner + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(calls)), "\n"); len(lines) != 1 {
		t.Fatalf("expected only 1 valid helm invocation, got %d: %s", len(lines), string(calls))
	}
}

func TestHelmProtectedClusterGuard(t *testing.T) {
	runner := writeFakeHelmStub(t)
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
	store, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "nodus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := store.Queries().InsertCluster(t.Context(), storage.InsertClusterParams{
		ID: "fixture", DisplayName: "Fixture", ContextName: "test", ServerUrl: f.URL, Source: "test", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	guard := security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{"http://localhost"}})
	s, err := NewServer(ServerConfig{Store: store, Registry: registry, Sessions: sessions, SecurityGuard: guard, EnableResourceActions: true, HelmBinary: runner})
	if err != nil {
		t.Fatal(err)
	}
	session := sessions.CreateSession()
	chart := buildHTTPTestChart(t, "newapp", "1.0.0", nil)
	intent := kube.HelmIntent{Action: "install", Current: kube.HelmIdentity{Namespace: "apps", Name: "newapp"}, ChartBase64: chart}

	// Preview while unprotected succeeds.
	prev := requestAction(t, s, session, "http://localhost", "helm/preview", intent, 200)

	// Protect cluster between preview and commit -> commit blocked with 403 CLUSTER_PROTECTED.
	if err := store.SetClusterProtection(t.Context(), "fixture", storage.ClusterProtection{Environment: "production", Protected: true}); err != nil {
		t.Fatal(err)
	}
	resp := requestAction(t, s, session, "http://localhost", "helm/commit", helmCommit{Intent: intent, PreviewID: prev["previewId"].(string), TypedName: "newapp", Confirmed: true}, 403)
	errObj, _ := resp["error"].(map[string]any)
	if errObj["code"] != string(ErrCodeClusterProtected) {
		t.Fatalf("expected CLUSTER_PROTECTED, got %+v", resp)
	}
	// Preview while protected also blocked.
	resp = requestAction(t, s, session, "http://localhost", "helm/preview", intent, 403)
	errObj, _ = resp["error"].(map[string]any)
	if errObj["code"] != string(ErrCodeClusterProtected) {
		t.Fatalf("expected CLUSTER_PROTECTED, got %+v", resp)
	}

	calls, err := os.ReadFile(runner + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(calls)), "\n"); len(lines) != 1 {
		t.Fatalf("protected cluster must not invoke Helm, got %d calls: %s", len(lines), string(calls))
	}
}

func buildNotesOnlyChart(t *testing.T, name, version string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		name + "/Chart.yaml":          "apiVersion: v2\nname: " + name + "\nversion: " + version + "\nappVersion: \"" + version + "\"\n",
		name + "/values.yaml":         "keep: default\nchange: default\n",
		name + "/templates/NOTES.txt": "Release {{ .Release.Name }} version " + version + "\n",
	}
	for p, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// Opt-in real Helm 4 integration test against the synthetic fixture only.
// Set NODUS_TEST_HELM_BINARY to an absolute path to a local Helm 4 executable.
func TestHelmInstallUpgradeCLIOnFixture(t *testing.T) {
	binary := os.Getenv("NODUS_TEST_HELM_BINARY")
	if binary == "" {
		t.Skip("requires local Helm 4")
	}
	ctx := t.Context()
	if err := kube.ValidateHelmBinary(ctx, binary); err != nil {
		t.Fatal(err)
	}
	s, session, f := helmServer(t, binary)
	inst, _ := s.cfg.Registry.Get("fixture")
	const origin = "http://localhost"

	chartV1 := buildNotesOnlyChart(t, "notes-demo", "1.0.0")
	chartV2 := buildNotesOnlyChart(t, "notes-demo", "1.1.0")

	installIntent := kube.HelmIntent{
		Action:      "install",
		Current:     kube.HelmIdentity{Namespace: "apps", Name: "notes-demo"},
		ChartBase64: chartV1,
		ValuesYAML:  "keep: stay\nchange: v1\n",
	}
	before := f.MutationCount()
	prev := requestAction(t, s, session, origin, "helm/preview", installIntent, 200)
	if f.MutationCount() != before {
		t.Fatal("install preview mutated fixture cluster")
	}
	requestAction(t, s, session, origin, "helm/commit", helmCommit{
		Intent:    installIntent,
		PreviewID: prev["previewId"].(string),
		TypedName: "notes-demo",
		Confirmed: true,
	}, 200)

	history, _, err := inst.Client.HelmReleases(ctx, "apps", "notes-demo")
	if err != nil || len(history) != 1 || history[0].Revision != 1 || history[0].Status != "deployed" || history[0].ChartVersion != "1.0.0" {
		t.Fatalf("unexpected history after install: %+v %v", history, err)
	}

	upgradeIntent := kube.HelmIntent{
		Action:      "upgrade",
		Current:     history[0].HelmIdentity,
		ChartBase64: chartV2,
		ValuesYAML:  "change: v2\n",
	}
	before = f.MutationCount()
	upPrev := requestAction(t, s, session, origin, "helm/preview", upgradeIntent, 200)
	if f.MutationCount() != before {
		t.Fatal("upgrade preview mutated fixture cluster")
	}
	requestAction(t, s, session, origin, "helm/commit", helmCommit{
		Intent:    upgradeIntent,
		PreviewID: upPrev["previewId"].(string),
		TypedName: "notes-demo",
		Confirmed: true,
	}, 200)

	history, _, err = inst.Client.HelmReleases(ctx, "apps", "notes-demo")
	if err != nil || len(history) != 2 || history[0].Revision != 2 || history[0].Status != "deployed" || history[0].ChartVersion != "1.1.0" || history[1].Revision != 1 || history[1].Status != "superseded" {
		t.Fatalf("unexpected history after upgrade: %+v %v", history, err)
	}
	values, err := inst.Client.RevealHelm(ctx, history[0].HelmIdentity, "values")
	if err != nil {
		t.Fatalf("reveal upgraded values: %v", err)
	}
	if !strings.Contains(values, "keep: stay") {
		t.Fatalf("expected reused override keep: stay, got:\n%s", values)
	}
	if !strings.Contains(values, "change: v2") {
		t.Fatalf("expected upgraded override change: v2, got:\n%s", values)
	}
}
