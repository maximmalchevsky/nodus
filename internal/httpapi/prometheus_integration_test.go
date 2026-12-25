package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
)

type prometheusHistoryPoint struct {
	Time   int64    `json:"time"`
	CPU    *float64 `json:"cpu"`
	Memory *float64 `json:"memory"`
}

type prometheusHistoryResponse struct {
	Source  string                   `json:"source"`
	Range   string                   `json:"range"`
	Start   int64                    `json:"start"`
	End     int64                    `json:"end"`
	Step    int64                    `json:"step"`
	Points  []prometheusHistoryPoint `json:"points"`
	Partial bool                     `json:"partial"`
}

func prometheusIntegrationServer(t *testing.T, service string, enableFixtureProm, enableTelemetry bool) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	if enableFixtureProm {
		f.EnablePrometheusScenarios()
	}
	if enableTelemetry {
		f.EnableTelemetryScenarios()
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
		Registry:          registry,
		Sessions:          sessions,
		SecurityGuard:     guard,
		PrometheusService: service,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession(), f
}

func doPromGet(t *testing.T, s *Server, session *security.Session, path string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
	if session != nil {
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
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

func TestPrometheusHistoryDisabledByDefault(t *testing.T) {
	s, session, f := prometheusIntegrationServer(t, "", true, false)

	code, body := doPromGet(t, s, session, "/api/v1/capabilities")
	if code != http.StatusOK {
		t.Fatalf("capabilities: expected 200, got %d: %s", code, body)
	}
	var caps struct {
		Prometheus bool `json:"prometheus"`
	}
	if err := json.Unmarshal(body, &caps); err != nil {
		t.Fatalf("capabilities invalid json: %v", err)
	}
	if caps.Prometheus {
		t.Fatalf("expected prometheus capability false when unconfigured, got true: %s", body)
	}

	for _, path := range []string{
		"/api/v1/clusters/fixture/telemetry/pods/apps/web-frontend-7f98d/history?uid=pod-uid-frontend-01&range=1h",
		"/api/v1/clusters/fixture/telemetry/nodes/node-worker-1/history?uid=telemetry-node-worker-1&range=1h",
	} {
		code, body = doPromGet(t, s, session, path)
		if code < 400 || !json.Valid(body) {
			t.Fatalf("expected JSON error status >= 400 for disabled %s, got %d: %s", path, code, body)
		}
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestPrometheusHistoryIntegrationOnFixture(t *testing.T) {
	for _, withTelemetry := range []bool{false, true} {
		name := "without-metrics-server"
		if withTelemetry {
			name = "with-telemetry-scenarios"
		}
		t.Run(name, func(t *testing.T) {
			s, session, f := prometheusIntegrationServer(t, "monitoring/prometheus:9090", true, withTelemetry)

			code, body := doPromGet(t, s, session, "/api/v1/capabilities")
			if code != http.StatusOK {
				t.Fatalf("capabilities: expected 200, got %d: %s", code, body)
			}
			var caps struct {
				Prometheus bool `json:"prometheus"`
			}
			if err := json.Unmarshal(body, &caps); err != nil {
				t.Fatal(err)
			}
			if !caps.Prometheus {
				t.Fatalf("expected prometheus capability true when configured, got %s", body)
			}

			ranges := []struct {
				param    string
				stepMs   int64
				windowMs int64
			}{
				{"1h", 30_000, 3_600_000},
				{"6h", 180_000, 21_600_000},
				{"24h", 600_000, 86_400_000},
			}
			resources := []struct {
				name string
				path string
			}{
				{"pod", "/api/v1/clusters/fixture/telemetry/pods/apps/web-frontend-7f98d/history?uid=pod-uid-frontend-01&range="},
				{"node", "/api/v1/clusters/fixture/telemetry/nodes/node-worker-1/history?uid=telemetry-node-worker-1&range="},
			}

			for _, res := range resources {
				for _, rng := range ranges {
					code, body = doPromGet(t, s, session, res.path+rng.param)
					if code != http.StatusOK {
						t.Fatalf("%s/%s: expected 200, got %d: %s", res.name, rng.param, code, body)
					}
					var got prometheusHistoryResponse
					if err := json.Unmarshal(body, &got); err != nil {
						t.Fatalf("%s/%s: invalid json: %v", res.name, rng.param, err)
					}
					if got.Source != "prometheus" || got.Range != rng.param || got.Step != rng.stepMs {
						t.Fatalf("%s/%s: unexpected metadata %+v", res.name, rng.param, got)
					}
					span := got.End - got.Start
					if got.Start <= 0 || got.End <= got.Start || span < rng.windowMs-rng.stepMs || span > rng.windowMs+rng.stepMs {
						t.Fatalf("%s/%s: unexpected epoch ms bounds start=%d end=%d span=%d", res.name, rng.param, got.Start, got.End, span)
					}
					if len(got.Points) < 10 {
						t.Fatalf("%s/%s: expected populated series, got %d points", res.name, rng.param, len(got.Points))
					}
					prev := int64(0)
					sawMissing := false
					for _, p := range got.Points {
						if p.Time < got.Start || p.Time > got.End || p.Time <= prev {
							t.Fatalf("%s/%s: unordered or out-of-bounds point time=%d (prev=%d bounds=%d..%d)", res.name, rng.param, p.Time, prev, got.Start, got.End)
						}
						if prev > 0 && p.Time-prev > got.Step {
							sawMissing = true
						}
						prev = p.Time
						if p.CPU == nil || p.Memory == nil {
							sawMissing = true
						}
						if p.CPU != nil && (*p.CPU <= 0 || *p.CPU >= 10) {
							t.Fatalf("%s/%s: expected CPU in fractional cores, got %v", res.name, rng.param, *p.CPU)
						}
						if p.Memory != nil && *p.Memory < 1 {
							t.Fatalf("%s/%s: expected memory in MiB >= 1, got %v", res.name, rng.param, *p.Memory)
						}
					}
					if !sawMissing {
						t.Fatalf("%s/%s: expected gaps or missing fields without invented zeros", res.name, rng.param)
					}
				}
			}

			// Partial case: backend-api-54a8b returns CPU only, no memory.
			code, body = doPromGet(t, s, session, "/api/v1/clusters/fixture/telemetry/pods/apps/backend-api-54a8b/history?uid=pod-uid-backend-02&range=1h")
			if code != http.StatusOK {
				t.Fatalf("partial pod: expected 200, got %d: %s", code, body)
			}
			var partial prometheusHistoryResponse
			if err := json.Unmarshal(body, &partial); err != nil {
				t.Fatal(err)
			}
			if !partial.Partial || len(partial.Points) == 0 {
				t.Fatalf("expected partial=true with CPU points for backend-api-54a8b, got %+v", partial)
			}
			for _, p := range partial.Points {
				if p.Memory != nil {
					t.Fatalf("expected missing memory (nil) for partial pod, got %v", *p.Memory)
				}
			}

			// Empty case: node-worker-2 returns empty points.
			code, body = doPromGet(t, s, session, "/api/v1/clusters/fixture/telemetry/nodes/node-worker-2/history?uid=telemetry-node-worker-2&range=1h")
			if code != http.StatusOK {
				t.Fatalf("empty node: expected 200, got %d: %s", code, body)
			}
			var empty prometheusHistoryResponse
			if err := json.Unmarshal(body, &empty); err != nil {
				t.Fatal(err)
			}
			if len(empty.Points) != 0 {
				t.Fatalf("expected empty points for node-worker-2, got %d", len(empty.Points))
			}

			// Invalid UID / range rejected with non-OK JSON API errors.
			for _, badPath := range []string{
				"/api/v1/clusters/fixture/telemetry/pods/apps/web-frontend-7f98d/history?uid=wrong-uid&range=1h",
				"/api/v1/clusters/fixture/telemetry/pods/apps/web-frontend-7f98d/history?range=1h",
				"/api/v1/clusters/fixture/telemetry/nodes/node-worker-1/history?uid=wrong-uid&range=1h",
				"/api/v1/clusters/fixture/telemetry/nodes/node-worker-1/history?uid=telemetry-node-worker-1&range=7d",
				"/api/v1/clusters/fixture/telemetry/pods/apps/web-frontend-7f98d/history?uid=pod-uid-frontend-01&range=bad",
			} {
				code, body = doPromGet(t, s, session, badPath)
				if code < 400 || !json.Valid(body) {
					t.Fatalf("expected JSON error >= 400 for %s, got %d: %s", badPath, code, body)
				}
			}

			if f.MutationCount() != 0 {
				t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
			}
		})
	}
}
