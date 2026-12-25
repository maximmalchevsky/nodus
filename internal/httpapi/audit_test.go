package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
	"nodus/internal/storage"
)

func newAuditTestServer(t *testing.T, handler http.HandlerFunc) (*Server, *security.Session, *storage.Store, *atomic.Int32) {
	t.Helper()
	var k8sWrites atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			k8sWrites.Add(1)
		}
		if handler != nil {
			handler(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(upstream.Close)

	store, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "nodus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, id := range []string{"c1", "c2"} {
		if _, err := store.Queries().InsertCluster(t.Context(), storage.InsertClusterParams{
			ID: id, DisplayName: id, ContextName: id, ServerUrl: upstream.URL,
			Source: "test", InsecureTls: 0, CredentialsPath: "",
			CreatedAt: "2026-12-23T00:00:00Z", UpdatedAt: "2026-12-23T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}

	vault, err := kube.NewVault(filepath.Join(t.TempDir(), "creds"))
	if err != nil {
		t.Fatal(err)
	}

	registry := clusters.NewRegistry(vault)
	t.Cleanup(registry.Close)
	cfg := "apiVersion: v1\nkind: Config\nclusters:\n- name: c1\n  cluster:\n    server: " + upstream.URL + "\ncontexts:\n- name: c1\n  context:\n    cluster: c1\ncurrent-context: c1\n"
	for _, id := range []string{"c1", "c2"} {
		if _, err := registry.Register(id, id, id, upstream.URL, "test", false, []byte(cfg)); err != nil {
			t.Fatal(err)
		}
	}

	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	sess := sessions.CreateSession()

	s, err := NewServer(ServerConfig{
		Store:                 store,
		Vault:                 vault,
		Registry:              registry,
		Sessions:              sessions,
		EnableResourceActions: true,
		HelmBinary:            "/nonexistent-helm-for-audit-test",
		SecurityGuard: security.NewSecurityGuard(security.GuardConfig{
			Sessions:       sessions,
			AllowedHosts:   []string{"localhost"},
			AllowedOrigins: []string{"http://localhost"},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, sess, store, &k8sWrites
}

func testAuditJSON(t *testing.T, s *Server, sess *security.Session, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(payload))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sess != nil {
		req.Header.Set("Origin", "http://localhost")
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: sess.ID})
	}
	res, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	return res, buf.Bytes()
}

func TestExtractAuditMetadataPrivacyAndLargeBody(t *testing.T) {
	// Secret payloads, YAML, UID, tokens, typedName, previewId, and arbitrary action strings are stripped.
	clean := extractAuditMetadata(auditFamilyCore, "", []byte(`{
		"previewId":"secret-preview-token-123",
		"typedName":"api-secret",
		"confirmed":true,
		"intent":{
			"action":"edit",
			"resource":"secrets",
			"namespace":"prod",
			"name":"api-secret",
			"expectedUid":"uid-sensitive-999",
			"expectedResourceVersion":"42",
			"yaml":"apiVersion: v1\nstringData:\n  token: super-secret-value\n"
		}
	}`))
	if clean.Action != "edit" || clean.Resource != "secrets" || clean.Namespace != "prod" || clean.Name != "api-secret" {
		t.Fatalf("unexpected clean metadata: %+v", clean)
	}
	encoded, _ := json.Marshal(clean)
	for _, forbidden := range []string{"secret-preview-token-123", "uid-sensitive-999", "super-secret-value", "yaml", "previewId", "typedName"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("sensitive string %q leaked into audit metadata: %s", forbidden, encoded)
		}
	}

	// Arbitrary action strings become "unknown" and drop untrusted body metadata.
	bad := extractAuditMetadata(auditFamilyCore, "", []byte(`{
		"intent":{"action":"sk-live-secret-token","resource":"pods","namespace":"prod","name":"leak-name"}
	}`))
	if bad.Action != "unknown" || bad.Resource != "" || bad.Namespace != "" || bad.Name != "" {
		t.Fatalf("expected unknown sanitized metadata, got %+v", bad)
	}

	// Helm actions incl install/upgrade work even for ~1.5 MiB valid JSON bodies (under 2 MiB limit).
	largeChart := strings.Repeat("A", 1400*1024)
	largeValues := "secretKey: " + strings.Repeat("x", 32*1024)
	for _, sub := range []string{"install", "upgrade", "rollback", "uninstall"} {
		payload, err := json.Marshal(map[string]any{
			"previewId": "pv-secret",
			"typedName": "web-chart",
			"confirmed": true,
			"intent": map[string]any{
				"action": sub,
				"current": map[string]any{
					"namespace": "apps", "name": "web-chart", "revision": 3, "uid": "u-secret", "resourceVersion": "99",
				},
				"target":      nil,
				"chartBase64": largeChart,
				"valuesYaml":  largeValues,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(payload) <= 1<<20 || len(payload) > auditMaxBodyScanBytes {
			t.Fatalf("unexpected large test payload size: %d", len(payload))
		}
		hEntry := extractAuditMetadata(auditFamilyHelm, "", payload)
		if hEntry.Action != "helm/"+sub || hEntry.Resource != "helm" || hEntry.Namespace != "apps" || hEntry.Name != "web-chart" {
			t.Fatalf("helm/%s large body extract mismatch: %+v", sub, hEntry)
		}
		rawEntry, _ := json.Marshal(hEntry)
		if strings.Contains(string(rawEntry), "secretKey") || strings.Contains(string(rawEntry), "u-secret") || strings.Contains(string(rawEntry), "AAAA") {
			t.Fatalf("sensitive Helm payload leaked: %s", rawEntry)
		}
	}

	// Bodies exceeding the 2 MiB scan cap safely drop to unknown without panicking.
	over := make([]byte, auditMaxBodyScanBytes+1)
	overEntry := extractAuditMetadata(auditFamilyHelm, "", over)
	if overEntry.Action != "unknown" || overEntry.Resource != "helm" || overEntry.Name != "" {
		t.Fatalf("expected safe fallback on oversized body, got %+v", overEntry)
	}
}

func TestClassifyAuditOutcomeDoesNotFalselyAccept(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		err    error
		wantO  string
		wantS  int
	}{
		{"explicit accepted", 200, `{"accepted":true}`, nil, storage.AuditOutcomeAccepted, 200},
		{"accepted with target", 200, `{"accepted":true,"target":{"name":"x"}}`, nil, storage.AuditOutcomeAccepted, 200},
		{"accepted false", 200, `{"accepted":false}`, nil, storage.AuditOutcomeUnknown, 200},
		{"empty 200", 200, ``, nil, storage.AuditOutcomeUnknown, 200},
		{"missing accepted field", 200, `{"ok":true}`, nil, storage.AuditOutcomeUnknown, 200},
		{"202 without accepted", 202, `{"status":"pending"}`, nil, storage.AuditOutcomeUnknown, 202},
		{"invalid json 200", 200, `not-json`, nil, storage.AuditOutcomeUnknown, 200},
		{"403 forbidden", 403, `{"error":{"code":"FORBIDDEN"}}`, nil, storage.AuditOutcomeFailed, 403},
		{"409 conflict", 409, `{"error":{"code":"PREVIEW_INVALID"}}`, nil, storage.AuditOutcomeFailed, 409},
		{"500 error", 500, `{"error":{"code":"INTERNAL"}}`, nil, storage.AuditOutcomeUnknown, 500},
		{"502 unreachable", 502, `{"error":{"code":"UNREACHABLE"}}`, nil, storage.AuditOutcomeUnknown, 502},
		{"503 unavailable", 503, `{}`, nil, storage.AuditOutcomeUnknown, 503},
		{"handler api err 422", 200, ``, security.NewAPIError(422, security.ErrCodeInvalidRequest, "bad"), storage.AuditOutcomeFailed, 422},
		{"handler raw err", 200, ``, errors.New("raw sensitive boom"), storage.AuditOutcomeUnknown, 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotO, gotS := classifyAuditOutcome(tc.status, []byte(tc.body), tc.err)
			if gotO != tc.wantO || gotS != tc.wantS {
				t.Fatalf("got (%s, %d), want (%s, %d)", gotO, gotS, tc.wantO, tc.wantS)
			}
		})
	}
}

func TestAuditMiddlewareAndEndpointIntegration(t *testing.T) {
	s, sess, store, k8sWrites := newAuditTestServer(t, nil)

	// 1. Auth and cluster validation on GET /audit (no cluster writes, no-store).
	res, _ := testAuditJSON(t, s, nil, http.MethodGet, "/api/v1/clusters/c1/audit", nil)
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 401/no-store without session, got %d/%s", res.StatusCode, res.Header.Get("Cache-Control"))
	}
	res, _ = testAuditJSON(t, s, sess, http.MethodGet, "/api/v1/clusters/missing/audit", nil)
	if res.StatusCode != http.StatusNotFound || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 404/no-store for unknown cluster, got %d/%s", res.StatusCode, res.Header.Get("Cache-Control"))
	}

	// 2. Preview routes must NOT be audited.
	res, _ = testAuditJSON(t, s, sess, http.MethodPost, "/api/v1/clusters/c1/resource-actions/preview", map[string]any{
		"action": "scale", "resource": "deployments", "namespace": "apps", "name": "web", "replicas": 2,
	})
	if res.StatusCode == http.StatusOK {
		t.Fatal("expected preview to fail against stub upstream")
	}
	items, err := store.ListActionAudit(t.Context(), "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("expected preview not to be audited, got %+v", items)
	}

	// 3. All 5 actual commit routes record failed outcomes on invalid/missing preview (preserving original response).
	commitCalls := []struct {
		path string
		body map[string]any
		want string
	}{
		{"/api/v1/clusters/c1/resource-actions/commit", map[string]any{
			"previewId": "bad", "confirmed": true,
			"intent": map[string]any{"action": "scale", "resource": "deployments", "namespace": "apps", "name": "web", "replicas": 3},
		}, "scale"},
		{"/api/v1/clusters/c1/resource-actions/workload/commit", map[string]any{
			"previewId": "bad", "confirmed": true, "typedName": "nightly",
			"intent": map[string]any{"action": "runJob", "namespace": "apps", "name": "nightly", "uid": "u1", "resourceVersion": "1", "jobName": "manual-1"},
		}, "workload/runJob"},
		{"/api/v1/clusters/c1/resource-actions/gitops/commit", map[string]any{
			"previewId": "bad", "confirmed": true, "typedName": "app-1",
			"intent": map[string]any{"action": "sync", "group": "argoproj.io", "version": "v1alpha1", "resource": "applications", "namespace": "argocd", "name": "app-1", "uid": "u1", "resourceVersion": "1"},
		}, "gitops/sync"},
		{"/api/v1/clusters/c1/resource-actions/custom/example.io/v1/widgets/commit", map[string]any{
			"previewId": "bad", "confirmed": true,
			"intent": map[string]any{"action": "edit", "namespace": "apps", "name": "w1", "uid": "u1", "resourceVersion": "1", "yaml": "secret: never-stored"},
		}, "custom/edit"},
		{"/api/v1/clusters/c1/resource-actions/helm/commit", map[string]any{
			"previewId": "bad", "confirmed": true, "typedName": "gw",
			"intent": map[string]any{
				"action":  "rollback",
				"current": map[string]any{"namespace": "apps", "name": "gw", "revision": 2, "uid": "u1", "resourceVersion": "1"},
				"target":  map[string]any{"namespace": "apps", "name": "gw", "revision": 1, "uid": "u0", "resourceVersion": "1"},
			},
		}, "helm/rollback"},
	}
	for _, cc := range commitCalls {
		resp, body := testAuditJSON(t, s, sess, http.MethodPost, cc.path, cc.body)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("%s: expected original 409 response, got %d: %s", cc.path, resp.StatusCode, body)
		}
	}

	// 4. Synthetic large ~1.5 MiB Helm install/upgrade commits verify accepted & unknown outcomes via middleware.
	largeChart := strings.Repeat("A", 1400*1024)
	testApp := fiber.New(fiber.Config{BodyLimit: 2 * 1024 * 1024})
	testApp.Post("/api/v1/clusters/:id/resource-actions/helm/commit", s.auditActionCommitMiddleware(auditFamilyHelm), func(c fiber.Ctx) error {
		if strings.Contains(string(c.Body()), `"action":"install"`) {
			return c.Status(http.StatusOK).JSON(fiber.Map{"accepted": true})
		}
		return c.Status(http.StatusOK).JSON(fiber.Map{"status": "maybe"})
	})
	for _, tc := range []struct {
		action string
		name   string
	}{
		{"install", "chart-a"},
		{"upgrade", "chart-b"},
	} {
		raw, err := json.Marshal(map[string]any{
			"previewId": "pv", "typedName": tc.name, "confirmed": true,
			"intent": map[string]any{
				"action":      tc.action,
				"current":     map[string]any{"namespace": "apps", "name": tc.name, "revision": 0, "uid": "", "resourceVersion": ""},
				"target":      nil,
				"chartBase64": largeChart,
				"valuesYaml":  "secretToken: never-leaked\n",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/helm/commit", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := testApp.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("helm/%s expected 200, got %d", tc.action, resp.StatusCode)
		}
	}

	// 5. Verify GET /api/v1/clusters/c1/audit returns newest-first JSON, no-store, isolated from c2, no K8s writes.
	getReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/c1/audit", nil)
	getReq.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: sess.ID})
	res, err = s.App().Test(getReq)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var rawBuf bytes.Buffer
	_, _ = rawBuf.ReadFrom(res.Body)
	raw := rawBuf.Bytes()
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET audit failed: %d / %s", res.StatusCode, res.Header.Get("Cache-Control"))
	}
	if strings.Contains(string(raw), "never-stored") || strings.Contains(string(raw), "never-leaked") || strings.Contains(string(raw), "PREVIEW_INVALID") {
		t.Fatalf("sensitive or raw error text leaked in audit JSON: %s", raw)
	}
	var auditResp struct {
		Items []storage.ActionAuditEntry `json:"items"`
	}
	if err := json.Unmarshal(raw, &auditResp); err != nil {
		t.Fatal(err)
	}
	if len(auditResp.Items) != 7 {
		t.Fatalf("expected 7 audit entries, got %d: %+v", len(auditResp.Items), auditResp.Items)
	}
	if auditResp.Items[0].Action != "helm/upgrade" || auditResp.Items[0].Name != "chart-b" || auditResp.Items[0].Outcome != storage.AuditOutcomeUnknown {
		t.Fatalf("expected newest item helm/upgrade chart-b unknown, got %+v", auditResp.Items[0])
	}
	if auditResp.Items[1].Action != "helm/install" || auditResp.Items[1].Name != "chart-a" || auditResp.Items[1].Outcome != storage.AuditOutcomeAccepted {
		t.Fatalf("expected second item helm/install chart-a accepted, got %+v", auditResp.Items[1])
	}
	seenActions := map[string]bool{}
	for _, it := range auditResp.Items {
		seenActions[it.Action] = true
	}
	for _, want := range []string{"scale", "workload/runJob", "gitops/sync", "custom/edit", "helm/rollback", "helm/install", "helm/upgrade"} {
		if !seenActions[want] {
			t.Fatalf("missing expected action %q in audit log: %+v", want, auditResp.Items)
		}
	}
	for i := 0; i < len(auditResp.Items)-1; i++ {
		if auditResp.Items[i].Timestamp < auditResp.Items[i+1].Timestamp {
			t.Fatalf("items not newest-first at index %d: %d < %d", i, auditResp.Items[i].Timestamp, auditResp.Items[i+1].Timestamp)
		}
	}

	// c2 must still be empty.
	resC2, rawC2 := testAuditJSON(t, s, sess, http.MethodGet, "/api/v1/clusters/c2/audit", nil)
	if resC2.StatusCode != http.StatusOK || !strings.Contains(string(rawC2), `"items":[]`) {
		t.Fatalf("expected empty isolated audit for c2, got %d: %s", resC2.StatusCode, rawC2)
	}

	// Persistence error (unknown cluster FK) must NOT alter the original action response.
	resMissing, _ := testAuditJSON(t, s, sess, http.MethodPost, "/api/v1/clusters/missing-cluster/resource-actions/commit", map[string]any{
		"previewId": "bad", "confirmed": true,
		"intent": map[string]any{"action": "scale", "resource": "deployments", "namespace": "apps", "name": "web", "replicas": 2},
	})
	if resMissing.StatusCode != http.StatusNotFound {
		t.Fatalf("expected original 404 preserved on audit FK error, got %d", resMissing.StatusCode)
	}

	// Deleting c1 removes its audit rows in SQLite and returns 404.
	resDel, _ := testAuditJSON(t, s, sess, http.MethodDelete, "/api/v1/clusters/c1", nil)
	if resDel.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 deleting c1, got %d", resDel.StatusCode)
	}
	var remaining int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(1) FROM action_audit WHERE cluster_id = 'c1'`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected cascaded delete of c1 audit rows, got %d", remaining)
	}
	resAfterDel, _ := testAuditJSON(t, s, sess, http.MethodGet, "/api/v1/clusters/c1/audit", nil)
	if resAfterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after deleting c1, got %d", resAfterDel.StatusCode)
	}
	if k8sWrites.Load() != 0 {
		t.Fatalf("expected zero k8s writes in synthetic audit tests, got %d", k8sWrites.Load())
	}
}
