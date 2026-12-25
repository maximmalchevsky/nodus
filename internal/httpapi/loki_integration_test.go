package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
)

type lokiSearchEntry struct {
	Time      int64  `json:"time"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Line      string `json:"line"`
}

type lokiSearchResponse struct {
	Source    string            `json:"source"`
	Start     int64             `json:"start"`
	End       int64             `json:"end"`
	Truncated bool              `json:"truncated"`
	Entries   []lokiSearchEntry `json:"entries"`
}

func lokiIntegrationServer(t *testing.T, service string, enableFixture bool) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	if enableFixture {
		f.EnableLokiScenarios()
	}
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
	guard := security.NewSecurityGuard(security.GuardConfig{
		Sessions:       sessions,
		AllowedHosts:   []string{"localhost"},
		AllowedOrigins: []string{"http://localhost"},
	})
	s, err := NewServer(ServerConfig{
		Registry:      registry,
		Sessions:      sessions,
		SecurityGuard: guard,
		LokiService:   service,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession(), f
}

func doLokiSearch(t *testing.T, s *Server, session *security.Session, payload any, withCSRF bool) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/clusters/fixture/logs/search", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost")
	if session != nil {
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		if withCSRF {
			req.Header.Set("X-CSRF-Token", session.CSRFToken)
		}
	}
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func TestLokiSearchDisabledByDefault(t *testing.T) {
	s, session, f := lokiIntegrationServer(t, "", true)

	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/capabilities", nil)
	req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var caps map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&caps); err != nil {
		t.Fatal(err)
	}
	if _, exists := caps["loki"]; exists {
		t.Fatalf("expected loki capability omitted when disabled, got %+v", caps)
	}

	code, body := doLokiSearch(t, s, session, map[string]any{
		"namespace": "apps",
		"range":     "1h",
		"limit":     100,
	}, true)
	if code != http.StatusForbidden || !strings.Contains(string(body), "FORBIDDEN") {
		t.Fatalf("expected 403 FORBIDDEN when disabled, got %d: %s", code, body)
	}
	if f.LokiProxyRequests() != 0 || f.MutationCount() != 0 {
		t.Fatalf("expected no Loki request and 0 mutations, loki=%d mutations=%d", f.LokiProxyRequests(), f.MutationCount())
	}
}

func TestLokiSearchIntegrationOnFixture(t *testing.T) {
	s, session, f := lokiIntegrationServer(t, "monitoring/loki:3100", true)

	// Capability enabled.
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/capabilities", nil)
	req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var caps map[string]bool
	if err := json.NewDecoder(resp.Body).Decode(&caps); err != nil || !caps["loki"] {
		t.Fatalf("expected loki:true capability, got %+v err=%v", caps, err)
	}

	// CSRF required.
	code, _ := doLokiSearch(t, s, session, map[string]any{"namespace": "apps", "range": "15m", "limit": 100}, false)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", code)
	}

	// Denied access in forbidden namespace must fail closed BEFORE contacting Loki.
	beforeDenied := f.LokiProxyRequests()
	code, body := doLokiSearch(t, s, session, map[string]any{"namespace": "forbidden", "range": "1h", "limit": 100}, true)
	if code != http.StatusForbidden || !strings.Contains(string(body), "FORBIDDEN") {
		t.Fatalf("expected 403 FORBIDDEN for forbidden ns, got %d: %s", code, body)
	}
	if f.LokiProxyRequests() != beforeDenied {
		t.Fatalf("Loki proxy must not be called when SSAR denies access (before=%d after=%d)", beforeDenied, f.LokiProxyRequests())
	}

	// 24h limit=100 truncates (>100 entries in apps).
	code, body = doLokiSearch(t, s, session, map[string]any{"namespace": "apps", "range": "24h", "limit": 100}, true)
	if code != http.StatusOK {
		t.Fatalf("apps/24h limit=100: expected 200, got %d: %s", code, body)
	}
	var trunc lokiSearchResponse
	if err := json.Unmarshal(body, &trunc); err != nil {
		t.Fatal(err)
	}
	if trunc.Source != "loki" || !trunc.Truncated || len(trunc.Entries) != 100 {
		t.Fatalf("expected truncated 100 entries from loki, got source=%s truncated=%v len=%d", trunc.Source, trunc.Truncated, len(trunc.Entries))
	}
	if trunc.Start <= 0 || trunc.End <= trunc.Start {
		t.Fatalf("invalid bounds start=%d end=%d", trunc.Start, trunc.End)
	}
	prev := int64(0)
	for _, e := range trunc.Entries {
		if e.Time < trunc.Start || e.Time >= trunc.End {
			t.Fatalf("entry time %d outside [%d,%d)", e.Time, trunc.Start, trunc.End)
		}
		if prev > 0 && e.Time > prev {
			t.Fatalf("expected newest-first order, prev=%d got=%d", prev, e.Time)
		}
		prev = e.Time
	}

	// 24h limit=200 returns complete untruncated set.
	code, body = doLokiSearch(t, s, session, map[string]any{"namespace": "apps", "range": "24h", "limit": 200}, true)
	if code != http.StatusOK {
		t.Fatalf("apps/24h limit=200: expected 200, got %d: %s", code, body)
	}
	var full lokiSearchResponse
	if err := json.Unmarshal(body, &full); err != nil {
		t.Fatal(err)
	}
	if full.Truncated || len(full.Entries) <= 100 {
		t.Fatalf("expected >100 untruncated entries, got truncated=%v len=%d", full.Truncated, len(full.Entries))
	}

	// Pod, container, and literal case-sensitive text filters.
	code, body = doLokiSearch(t, s, session, map[string]any{
		"namespace": "apps",
		"pod":       "web-frontend-7f98d",
		"container": "frontend",
		"text":      "timeout",
		"range":     "24h",
		"limit":     100,
	}, true)
	if code != http.StatusOK {
		t.Fatalf("filtered search: expected 200, got %d: %s", code, body)
	}
	var filtered lokiSearchResponse
	if err := json.Unmarshal(body, &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Entries) == 0 {
		t.Fatal("expected matching filtered entries")
	}
	for _, e := range filtered.Entries {
		if e.Pod != "web-frontend-7f98d" || e.Container != "frontend" || !strings.Contains(e.Line, "timeout") {
			t.Fatalf("unexpected filtered entry: %+v", e)
		}
	}

	// Literal metacharacter search (never regex).
	code, body = doLokiSearch(t, s, session, map[string]any{
		"namespace": "apps",
		"text":      "[v1]+.(json)",
		"range":     "24h",
		"limit":     100,
	}, true)
	if code != http.StatusOK {
		t.Fatalf("literal metachar search: expected 200, got %d: %s", code, body)
	}
	var lit lokiSearchResponse
	if err := json.Unmarshal(body, &lit); err != nil {
		t.Fatal(err)
	}
	if len(lit.Entries) == 0 {
		t.Fatal("expected literal metacharacter matches")
	}

	// Empty namespace default returns valid empty array [].
	code, body = doLokiSearch(t, s, session, map[string]any{"namespace": "default", "range": "1h", "limit": 100}, true)
	if code != http.StatusOK {
		t.Fatalf("default ns: expected 200, got %d: %s", code, body)
	}
	var empty lokiSearchResponse
	if err := json.Unmarshal(body, &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Entries == nil || len(empty.Entries) != 0 || empty.Truncated {
		t.Fatalf("expected valid empty non-nil array, got %s", body)
	}

	// Invalid requests -> 400 INVALID_REQUEST.
	for _, bad := range []map[string]any{
		{"namespace": "*", "range": "1h", "limit": 100},
		{"namespace": "", "range": "1h", "limit": 100},
		{"namespace": "apps", "range": "2h", "limit": 100},
		{"namespace": "apps", "range": "1h", "limit": 150},
		{"namespace": "apps", "range": "1h", "limit": 100, "text": "bad\nline"},
		{"namespace": "apps", "range": "1h", "limit": 100, "text": strings.Repeat("a", 257)},
	} {
		code, body = doLokiSearch(t, s, session, bad, true)
		if code != http.StatusBadRequest || !strings.Contains(string(body), "INVALID_REQUEST") {
			t.Fatalf("expected 400 INVALID_REQUEST for %+v, got %d: %s", bad, code, body)
		}
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 cluster mutations, got %d", f.MutationCount())
	}
}
