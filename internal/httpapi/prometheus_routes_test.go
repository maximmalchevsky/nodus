package httpapi

import (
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

func prometheusRouteServer(t *testing.T, promService string, handler http.HandlerFunc) (*Server, *security.Session) {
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
	s, err := NewServer(ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: guard, PrometheusService: promService})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession()
}

func TestPrometheusCapabilitiesAndDisabledRoutes(t *testing.T) {
	var upstreamCalls atomic.Int32
	s, session := prometheusRouteServer(t, "", func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	capReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/capabilities", nil)
	capResp, err := s.App().Test(capReq)
	if err != nil {
		t.Fatal(err)
	}
	defer capResp.Body.Close()
	var caps map[string]bool
	if capResp.StatusCode != http.StatusOK || capResp.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(capResp.Body).Decode(&caps) != nil {
		t.Fatalf("unexpected capabilities response: %d", capResp.StatusCode)
	}
	if _, exists := caps["prometheus"]; exists {
		t.Fatalf("prometheus capability must be omitted when disabled: %+v", caps)
	}
	for _, path := range []string{
		"/api/v1/clusters/fixture/telemetry/pods/apps/demo/history?uid=u1&range=1h",
		"/api/v1/clusters/fixture/telemetry/nodes/node-1/history?uid=u2&range=1h",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		resp, err := s.App().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 403/no-store when disabled, got %d cache=%q", path, resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("disabled Prometheus routes sent %d upstream requests", upstreamCalls.Load())
	}

	if _, err := NewServer(ServerConfig{
		SecurityGuard:     security.NewSecurityGuard(security.GuardConfig{AllowedHosts: []string{"localhost"}}),
		PrometheusService: "https://monitoring/prometheus:9090",
	}); err == nil {
		t.Fatal("expected NewServer to reject URL-shaped PrometheusService")
	}
}

func TestPrometheusEnabledRoutesAndValidation(t *testing.T) {
	nowSec := (time.Now().UTC().Unix() / 30) * 30
	sampleTS := nowSec - 60
	var upstreamCalls atomic.Int32
	s, session := prometheusRouteServer(t, "monitoring/prometheus:9090", func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods/demo":
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"pod-uid","creationTimestamp":"2023-11-10T00:00:00Z"}}`)
		case "/api/v1/nodes/node-1":
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"node-1","uid":"node-uid","creationTimestamp":"2023-11-10T00:00:00Z"}}`)
		case "/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query_range":
			q := r.URL.Query().Get("query")
			if strings.Contains(q, "cpu") {
				_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"0.4"]]}]}}`, sampleTS)
			} else {
				_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"%d"]]}]}}`, sampleTS, 64*1024*1024)
			}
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
	if err := json.NewDecoder(capResp.Body).Decode(&caps); err != nil || !caps["prometheus"] {
		t.Fatalf("expected prometheus:true in capabilities, got %+v err=%v", caps, err)
	}

	// Invalid range / missing uid rejected before upstream.
	before := upstreamCalls.Load()
	for _, bad := range []string{
		"/api/v1/clusters/fixture/telemetry/pods/apps/demo/history?uid=pod-uid&range=2h",
		"/api/v1/clusters/fixture/telemetry/pods/apps/demo/history?range=1h",
		"/api/v1/clusters/fixture/telemetry/nodes/node-1/history?uid=node-uid&range=bad",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+bad, nil)
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		resp, err := s.App().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, resp.StatusCode)
		}
	}
	if upstreamCalls.Load() != before {
		t.Fatal("invalid query parameters reached upstream")
	}

	// Valid pod and node history requests return projected JSON.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/clusters/fixture/telemetry/pods/apps/demo/history?uid=pod-uid&range=1h", `"cpu":0.4`},
		{"/api/v1/clusters/fixture/telemetry/nodes/node-1/history?uid=node-uid&range=1h", `"memory":64`},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+tc.path, nil)
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		resp, err := s.App().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		var body strings.Builder
		var raw json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
			resp.Body.Close()
			t.Fatal(err)
		}
		resp.Body.Close()
		body.Write(raw)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body.String(), tc.want) || !strings.Contains(body.String(), `"source":"prometheus"`) {
			t.Fatalf("%s: status=%d cache=%q body=%s", tc.path, resp.StatusCode, resp.Header.Get("Cache-Control"), body.String())
		}
	}

	// Unknown cluster returns 404.
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/telemetry/nodes/node-1/history?uid=node-uid&range=1h", nil)
	req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown cluster: expected 404, got %d", resp.StatusCode)
	}
}
