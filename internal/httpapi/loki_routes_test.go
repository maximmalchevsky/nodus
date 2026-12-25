package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/security"
)

func lokiRouteServer(t *testing.T, lokiService string, handler http.HandlerFunc) (*Server, *security.Session) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	registry := clusters.NewRegistry(nil)
	t.Cleanup(registry.Close)
	cfg := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: fixture\n  cluster:\n    server: %s\ncontexts:\n- name: fixture\n  context:\n    cluster: fixture\ncurrent-context: fixture\n", upstream.URL)
	if _, err := registry.Register("fixture", "Synthetic", "fixture", upstream.URL, "test", false, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	guard := security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{"http://localhost"}})
	s, err := NewServer(ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: guard, LokiService: lokiService})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession()
}

func doLogSearch(t *testing.T, s *Server, session *security.Session, origin, path, contentType string, rawBody []byte) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://localhost"+path, bytes.NewReader(rawBody))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if session != nil {
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		req.Header.Set("X-CSRF-Token", session.CSRFToken)
	}
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestLokiCapabilitiesAndDisabledRoute(t *testing.T) {
	var upstreamCalls atomic.Int32
	s, session := lokiRouteServer(t, "", func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	capResp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/capabilities", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer capResp.Body.Close()
	var caps map[string]bool
	if capResp.StatusCode != http.StatusOK || capResp.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(capResp.Body).Decode(&caps) != nil {
		t.Fatalf("unexpected capabilities status: %d", capResp.StatusCode)
	}
	if _, exists := caps["loki"]; exists {
		t.Fatalf("loki capability must be omitted when disabled: %+v", caps)
	}
	resp := doLogSearch(t, s, session, "http://localhost", "/api/v1/clusters/fixture/logs/search", "application/json", []byte(`{"namespace":"apps","range":"1h","limit":100}`))
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Cache-Control") != "no-store" || upstreamCalls.Load() != 0 {
		t.Fatalf("expected 403/no-store and zero upstream calls, got %d cache=%q calls=%d", resp.StatusCode, resp.Header.Get("Cache-Control"), upstreamCalls.Load())
	}

	if _, err := NewServer(ServerConfig{
		SecurityGuard: security.NewSecurityGuard(security.GuardConfig{AllowedHosts: []string{"localhost"}}),
		LokiService:   "http://monitoring/loki:3100",
	}); err == nil {
		t.Fatal("expected NewServer to reject URL-shaped LokiService")
	}
}

func TestLokiEnabledRouteGuardsAndContract(t *testing.T) {
	sampleNS := time.Now().UTC().Add(-2*time.Minute).UnixMilli() * 1_000_000
	var upstreamCalls atomic.Int32
	s, session := lokiRouteServer(t, "monitoring/loki:3100", func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
		case "/api/v1/namespaces/monitoring/services/loki:3100/proxy/loki/api/v1/query_range":
			_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"namespace":"apps","pod":"web-1","container":"app"},"values":[["%d","timeout reached"]]}]}}`, sampleNS)
		default:
			http.NotFound(w, r)
		}
	})

	capResp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/capabilities", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer capResp.Body.Close()
	var caps map[string]bool
	if err := json.NewDecoder(capResp.Body).Decode(&caps); err != nil || !caps["loki"] {
		t.Fatalf("expected loki:true in capabilities, got %+v err=%v", caps, err)
	}

	validBody := []byte(`{"namespace":"apps","pod":"web-1","container":"app","text":"timeout","range":"1h","limit":100}`)
	// Missing session/CSRF and disallowed origin rejected.
	for _, tc := range []struct {
		name    string
		sess    *security.Session
		origin  string
		ctype   string
		body    []byte
		wantErr int
	}{
		{"no_session", nil, "http://localhost", "application/json", validBody, http.StatusForbidden},
		{"bad_origin", session, "http://evil.test", "application/json", validBody, http.StatusForbidden},
		{"wrong_content_type", session, "http://localhost", "text/plain", validBody, http.StatusUnsupportedMediaType},
		{"oversized_body", session, "http://localhost", "application/json", []byte(`{"namespace":"apps","range":"1h","limit":100,"text":"` + strings.Repeat("a", maxLogSearchBodyBytes) + `"}`), http.StatusRequestEntityTooLarge},
		{"unknown_query_field", session, "http://localhost", "application/json", []byte(`{"namespace":"apps","range":"1h","limit":100,"query":"{}"}`), http.StatusBadRequest},
		{"unknown_proxy_url", session, "http://localhost", "application/json", []byte(`{"namespace":"apps","range":"1h","limit":100,"proxyUrl":"http://evil"}`), http.StatusBadRequest},
		{"trailing_json", session, "http://localhost", "application/json", []byte(`{"namespace":"apps","range":"1h","limit":100}{}`), http.StatusBadRequest},
		{"wildcard_ns", session, "http://localhost", "application/json", []byte(`{"namespace":"*","range":"1h","limit":100}`), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := doLogSearch(t, s, tc.sess, tc.origin, "/api/v1/clusters/fixture/logs/search", tc.ctype, tc.body)
			resp.Body.Close()
			if resp.StatusCode != tc.wantErr {
				t.Fatalf("%s: expected %d, got %d", tc.name, tc.wantErr, resp.StatusCode)
			}
		})
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("guard/validation rejections reached upstream (%d calls)", upstreamCalls.Load())
	}

	// Valid request succeeds with exact wire shape.
	resp := doLogSearch(t, s, session, "http://localhost", "/api/v1/clusters/fixture/logs/search", "application/json", validBody)
	defer resp.Body.Close()
	var result map[string]any
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(resp.Body).Decode(&result) != nil {
		t.Fatalf("unexpected search response: status=%d cache=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	entries := result["entries"].([]any)
	if result["source"] != "loki" || result["truncated"] != false || len(entries) != 1 {
		t.Fatalf("unexpected search body: %+v", result)
	}
	entry := entries[0].(map[string]any)
	if entry["pod"] != "web-1" || entry["container"] != "app" || entry["line"] != "timeout reached" || entry["time"] != float64(sampleNS/1_000_000) {
		t.Fatalf("unexpected log entry: %+v", entry)
	}

	// Unknown cluster returns 404.
	missingResp := doLogSearch(t, s, session, "http://localhost", "/api/v1/clusters/missing/logs/search", "application/json", validBody)
	missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown cluster: expected 404, got %d", missingResp.StatusCode)
	}
}
