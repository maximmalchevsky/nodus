package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
	"nodus/internal/storage"
)

type hpaSourcesDTO struct {
	HPAs string `json:"hpas"`
}

type hpaMetricDTO struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	Container string `json:"container"`
	Unit      string `json:"unit"`
	Current   string `json:"current"`
	Target    string `json:"target"`
}

type hpaConditionDTO struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type hpaItemDTO struct {
	Name        string            `json:"name"`
	TargetKind  string            `json:"targetKind"`
	TargetName  string            `json:"targetName"`
	Min         int32             `json:"min"`
	Max         int32             `json:"max"`
	Current     int32             `json:"current"`
	Desired     int32             `json:"desired"`
	LastScaleAt int64             `json:"lastScaleAt"`
	Metrics     []hpaMetricDTO    `json:"metrics"`
	Conditions  []hpaConditionDTO `json:"conditions"`
}

type hpaResponseDTO struct {
	Namespace string        `json:"namespace"`
	AsOf      int64         `json:"asOf"`
	Sources   hpaSourcesDTO `json:"sources"`
	Items     []hpaItemDTO  `json:"items"`
}

type protectionDTO struct {
	Environment string `json:"environment"`
	Protected   bool   `json:"protected"`
}

type yamlCheckResponseDTO struct {
	APIVersion   string   `json:"apiVersion"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Alternatives []string `json:"alternatives"`
}

func registerStoredCluster(t *testing.T, store *storage.Store, registry *clusters.Registry, id, displayName, contextName, serverURL string, cfg []byte) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := store.Queries().InsertCluster(t.Context(), storage.InsertClusterParams{
		ID:              id,
		DisplayName:     displayName,
		ContextName:     contextName,
		ServerUrl:       serverURL,
		Source:          "test",
		InsecureTls:     0,
		CredentialsPath: filepath.Join(t.TempDir(), id+".yaml"),
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Register(id, displayName, contextName, serverURL, "test", false, cfg); err != nil {
		t.Fatal(err)
	}
}

func stages18To21Server(t *testing.T, enableActions bool, configure func(*fixture.FakeK8sServer)) (*Server, *security.Session, *fixture.FakeK8sServer, *clusters.Registry, *storage.Store) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	if configure != nil {
		configure(f)
	}
	cfg, err := f.GenerateKubeconfig("test")
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "nodus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	registry := clusters.NewRegistry(nil)
	t.Cleanup(registry.Close)
	registerStoredCluster(t, store, registry, "fixture", "Synthetic", "test", f.URL, cfg)
	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	guard := security.NewSecurityGuard(security.GuardConfig{
		Sessions:       sessions,
		AllowedHosts:   []string{"localhost"},
		AllowedOrigins: []string{"http://localhost"},
	})
	s, err := NewServer(ServerConfig{
		Store:                 store,
		Registry:              registry,
		Sessions:              sessions,
		SecurityGuard:         guard,
		EnableResourceActions: enableActions,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession(), f, registry, store
}

func doJSONReq(t *testing.T, s *Server, session *security.Session, method, path, origin string, body any) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://localhost"+path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if session != nil {
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		if method != http.MethodGet && method != http.MethodHead {
			req.Header.Set("X-CSRF-Token", session.CSRFToken)
		}
	}
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func TestHPAIntegrationOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, func(f *fixture.FakeK8sServer) {
		f.EnableOperationsScenarios()
	})
	assertBadNamespaceRequests(t, s, session, "/api/v1/clusters/fixture/hpa", "")

	resp, body := doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/hpa?namespace=apps", "", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET hpa?namespace=apps: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var got hpaResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal hpa: %v body=%s", err, body)
	}
	if got.Namespace != "apps" || got.AsOf <= 0 || got.Sources.HPAs != "ok" {
		t.Fatalf("unexpected HPA response header: %+v", got)
	}
	byName := map[string]hpaItemDTO{}
	for _, it := range got.Items {
		if it.Metrics == nil || it.Conditions == nil {
			t.Fatalf("HPA arrays must never be null: %+v", it)
		}
		byName[it.Name] = it
	}
	apiHPA, ok := byName["ops-api-hpa"]
	if !ok || apiHPA.TargetKind != "Deployment" || apiHPA.TargetName != "ops-api" || apiHPA.Min != 2 || apiHPA.Max != 5 || apiHPA.Current != 5 || apiHPA.Desired != 5 || apiHPA.LastScaleAt <= 0 {
		t.Fatalf("unexpected ops-api-hpa: %+v", apiHPA)
	}
	if len(apiHPA.Metrics) != 1 || apiHPA.Metrics[0].Unit != "Utilization" || apiHPA.Metrics[0].Current != "92" || apiHPA.Metrics[0].Target != "70" {
		t.Fatalf("unexpected ops-api-hpa metrics: %+v", apiHPA.Metrics)
	}
	hasLimited := false
	for _, c := range apiHPA.Conditions {
		if c.Type == "ScalingLimited" && c.Status == "True" && c.Reason == "TooManyReplicas" {
			hasLimited = true
		}
	}
	if !hasLimited {
		t.Fatalf("expected ScalingLimited condition on ops-api-hpa: %+v", apiHPA.Conditions)
	}

	workerHPA, ok := byName["ops-worker-hpa"]
	if !ok || workerHPA.Min != 1 || workerHPA.Max != 4 || workerHPA.LastScaleAt != 0 || len(workerHPA.Metrics) != 2 {
		t.Fatalf("unexpected ops-worker-hpa: %+v", workerHPA)
	}
	foundMissingMem, foundMissingCtr := false, false
	for _, m := range workerHPA.Metrics {
		if m.Name == "memory" && m.Unit == "AverageValue" && m.Current == "" && m.Target == "256Mi" {
			foundMissingMem = true
		}
		if m.Name == "cpu" && m.Container == "worker" && m.Unit == "Utilization" && m.Current == "" && m.Target == "80" {
			foundMissingCtr = true
		}
	}
	if !foundMissingMem || !foundMissingCtr {
		t.Fatalf("unexpected missing metrics on ops-worker-hpa: %+v", workerHPA.Metrics)
	}

	// Ensure no raw condition messages leak.
	raw := string(body)
	for _, marker := range []string{
		"ops-hpa-ready-msg-marker",
		"ops-hpa-active-msg-marker",
		"ops-hpa-max-msg-marker",
		"ops-hpa-missing-msg-marker",
		"ops-hpa-failed-metric-msg-marker",
	} {
		if strings.Contains(raw, marker) {
			t.Fatalf("HPA response leaked raw message %q: %s", marker, raw)
		}
	}

	// Clean default and forbidden namespaces.
	resp, body = doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/hpa?namespace=default", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default hpa: got %d body=%s", resp.StatusCode, body)
	}
	var clean hpaResponseDTO
	if err := json.Unmarshal(body, &clean); err != nil {
		t.Fatal(err)
	}
	if clean.Items == nil || len(clean.Items) != 0 {
		t.Fatalf("expected empty non-null HPA items in default, got %s", body)
	}
	resp, body = doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/hpa?namespace=forbidden", "", nil)
	if resp.StatusCode == http.StatusOK {
		var forb hpaResponseDTO
		if err := json.Unmarshal(body, &forb); err != nil {
			t.Fatal(err)
		}
		if forb.Sources.HPAs != "forbidden" || len(forb.Items) != 0 {
			t.Fatalf("unexpected forbidden hpa response: %+v", forb)
		}
	} else if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("forbidden hpa: expected 200/forbidden or 403, got %d body=%s", resp.StatusCode, body)
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestProtectionIntegrationOnFixture(t *testing.T) {
	s, session, f, registry, store := stages18To21Server(t, true, func(f *fixture.FakeK8sServer) {
		f.EnableResourceActionScenarios()
	})
	cfg, err := f.GenerateKubeconfig("other")
	if err != nil {
		t.Fatal(err)
	}
	registerStoredCluster(t, store, registry, "other", "Other", "other", f.URL, cfg)

	// Default protection state.
	resp, body := doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/protection", "", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET protection: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var prot protectionDTO
	if err := json.Unmarshal(body, &prot); err != nil {
		t.Fatal(err)
	}
	if prot.Environment != "" || prot.Protected {
		t.Fatalf("expected default protection {'' false}, got %+v", prot)
	}

	// Reject bad environment and missing Origin on PUT.
	if r, _ := doJSONReq(t, s, session, http.MethodPut, "/api/v1/clusters/fixture/protection", "", map[string]any{"environment": "production", "protected": true}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("PUT protection without Origin: expected 403, got %d", r.StatusCode)
	}
	if r, _ := doJSONReq(t, s, session, http.MethodPut, "/api/v1/clusters/fixture/protection", "http://localhost", map[string]any{"environment": "prod-invalid", "protected": true}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT protection invalid env: expected 400, got %d", r.StatusCode)
	}

	// Fetch CronJob backup-nightly and issue preview BEFORE enabling protection.
	resp, body = doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/resources/cronjobs/apps/backup-nightly", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET backup-nightly: got %d body=%s", resp.StatusCode, body)
	}
	var cjWrap struct {
		Item batchv1.CronJob `json:"item"`
	}
	if err := json.Unmarshal(body, &cjWrap); err != nil {
		t.Fatal(err)
	}
	cj := cjWrap.Item
	intent := map[string]any{
		"action":          "runJob",
		"namespace":       "apps",
		"name":            cj.Name,
		"uid":             string(cj.UID),
		"resourceVersion": cj.ResourceVersion,
		"jobName":         "manual-protect-test",
	}
	resp, body = doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/resource-actions/workload/preview", "http://localhost", intent)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview before protection: expected 200, got %d body=%s", resp.StatusCode, body)
	}
	var prev struct {
		PreviewID string `json:"previewId"`
	}
	if err := json.Unmarshal(body, &prev); err != nil || prev.PreviewID == "" {
		t.Fatalf("invalid preview response: %s", body)
	}
	// Snapshot mutation count after dry-run preview; zero requests may mutate after protection is enabled.
	mutationsAfterPreview := f.MutationCount()

	// Enable protection.
	resp, body = doJSONReq(t, s, session, http.MethodPut, "/api/v1/clusters/fixture/protection", "http://localhost", map[string]any{"environment": "production", "protected": true})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("PUT protection: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &prot); err != nil || prot.Environment != "production" || !prot.Protected {
		t.Fatalf("unexpected PUT protection response: %s", body)
	}

	// Reads remain allowed.
	if r, _ := doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/resources/cronjobs?namespace=apps", "", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("read on protected cluster should remain 200, got %d", r.StatusCode)
	}

	// Commit of earlier preview MUST be blocked with 403 CLUSTER_PROTECTED.
	commitBody := map[string]any{
		"intent":    intent,
		"previewId": prev.PreviewID,
		"confirmed": true,
		"typedName": cj.Name,
	}
	resp, body = doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/resource-actions/workload/commit", "http://localhost", commitBody)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "CLUSTER_PROTECTED") {
		t.Fatalf("commit after protection: expected 403 CLUSTER_PROTECTED, got %d body=%s", resp.StatusCode, body)
	}

	// New preview MUST also be blocked with 403 CLUSTER_PROTECTED.
	resp, body = doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/resource-actions/workload/preview", "http://localhost", intent)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "CLUSTER_PROTECTED") {
		t.Fatalf("new preview on protected cluster: expected 403 CLUSTER_PROTECTED, got %d body=%s", resp.StatusCode, body)
	}

	// Unprotected connection default remains unaffected.
	resp, body = doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/other/protection", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET other protection: got %d body=%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &prot); err != nil || prot.Environment != "" || prot.Protected {
		t.Fatalf("other connection defaults affected: %s", body)
	}

	if f.MutationCount() != mutationsAfterPreview {
		t.Fatalf("expected 0 writes after enabling protection, got before=%d after=%d", mutationsAfterPreview, f.MutationCount())
	}
	// Ensure the blocked runJob commit did not create manual-protect-test.
	resp, body = doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/resources/jobs?namespace=apps", "", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "manual-protect-test") {
		t.Fatalf("blocked runJob must not persist job: status=%d body=%s", resp.StatusCode, body)
	}
}

func TestYAMLCheckIntegrationOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, func(f *fixture.FakeK8sServer) {
		f.EnableAPIDiscoveryScenarios()
	})

	// Available with sorted alternatives (example.test/v1 Widget + example.test/v1beta1 Widget).
	resp, body := doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/yaml-check", "http://localhost", map[string]string{
		"yaml": "apiVersion: example.test/v1\nkind: Widget\nmetadata:\n  name: yaml-canary-secret-name\n",
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("yaml-check available: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "yaml-canary-secret-name") {
		t.Fatalf("yaml-check echoed manifest content: %s", body)
	}
	var got yamlCheckResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.APIVersion != "example.test/v1" || got.Kind != "Widget" || got.Status != "available" {
		t.Fatalf("unexpected available yaml-check: %+v", got)
	}
	if !slices.Contains(got.Alternatives, "example.test/v1beta1") {
		t.Fatalf("expected example.test/v1beta1 alternative, got %+v", got.Alternatives)
	}

	// Missing apiVersion on existing group/kind returns alternatives.
	resp, body = doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/yaml-check", "http://localhost", map[string]string{
		"yaml": "apiVersion: example.test/v99\nkind: Widget\n",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("yaml-check missing: got %d body=%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "missing" && got.Status != "unknown" {
		t.Fatalf("unexpected status for example.test/v99 Widget: %+v", got)
	}
	if !slices.Contains(got.Alternatives, "example.test/v1") || !slices.Contains(got.Alternatives, "example.test/v1beta1") {
		t.Fatalf("expected sorted alternatives for missing Widget version, got %+v", got.Alternatives)
	}

	// Partial discovery (blocked.test/v1 returns 403 in fixture) -> unknown for missing resource.
	resp, body = doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/yaml-check", "http://localhost", map[string]string{
		"yaml": "apiVersion: blocked.test/v1\nkind: MissingKind\n",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("yaml-check partial: got %d body=%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "unknown" {
		t.Fatalf("expected unknown under partial discovery, got %+v", got)
	}

	// Malformed, multi-document, missing fields, and oversized YAML rejected safely without echoing content.
	for name, payload := range map[string]string{
		"multi-doc": "apiVersion: v1\nkind: Pod\n---\napiVersion: v1\nkind: Service\n",
		"missing":   "metadata:\n  name: canary-bad-yaml\n",
		"syntax":    "apiVersion: [unclosed canary-bad-yaml",
		"oversized": "apiVersion: v1\nkind: Pod\nnote: " + strings.Repeat("a", 256*1024),
	} {
		r, b := doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/yaml-check", "http://localhost", map[string]string{"yaml": payload})
		if r.StatusCode != http.StatusBadRequest && r.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: expected 400/413, got %d body=%s", name, r.StatusCode, b)
		}
		if strings.Contains(string(b), "canary-bad-yaml") {
			t.Fatalf("%s: error echoed YAML content: %s", name, b)
		}
	}

	if f.MutationCount() != 0 {
		t.Fatalf("yaml-check must not send writes to Kubernetes, got %d", f.MutationCount())
	}
}
