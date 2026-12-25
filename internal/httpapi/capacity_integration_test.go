package httpapi

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
)

type capacityBudgetDTO struct {
	Requests        float64  `json:"requests"`
	Limits          float64  `json:"limits"`
	MissingRequests int      `json:"missingRequests"`
	MissingLimits   int      `json:"missingLimits"`
	Allocatable     *float64 `json:"allocatable"`
	Usage           *float64 `json:"usage"`
}

type capacityGroupDTO struct {
	Pods   int               `json:"pods"`
	CPU    capacityBudgetDTO `json:"cpu"`
	Memory capacityBudgetDTO `json:"memory"`
}

type capacityNodeDTO struct {
	Name          string `json:"name"`
	Ready         bool   `json:"ready"`
	Unschedulable bool   `json:"unschedulable"`
	capacityGroupDTO
}

type capacityNsDTO struct {
	Name string `json:"name"`
	capacityGroupDTO
}

type capacityResponseDTO struct {
	AsOf       int64             `json:"asOf"`
	Metrics    string            `json:"metrics"`
	Nodes      []capacityNodeDTO `json:"nodes"`
	Namespaces []capacityNsDTO   `json:"namespaces"`
	Unassigned capacityGroupDTO  `json:"unassigned"`
}

func capacityIntegrationServer(t *testing.T, withTelemetry bool) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableCapacityScenarios()
	if withTelemetry {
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
		Registry:      registry,
		Sessions:      sessions,
		SecurityGuard: guard,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, sessions.CreateSession(), f
}

func assertNear(t *testing.T, label string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

func TestCapacityIntegrationOnFixture(t *testing.T) {
	for _, tc := range []struct {
		name          string
		withTelemetry bool
		wantMetrics   string
	}{
		{"without-metrics-server", false, "unavailable"},
		{"with-partial-telemetry", true, "partial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, session, f := capacityIntegrationServer(t, tc.withTelemetry)

			req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/capacity", nil)
			req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
			resp, err := s.App().Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
			}
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("expected Cache-Control: no-store, got %q", resp.Header.Get("Cache-Control"))
			}

			var got capacityResponseDTO
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("invalid json: %v: %s", err, body)
			}
			if got.AsOf <= 0 || got.Metrics != tc.wantMetrics {
				t.Fatalf("unexpected header asOf=%d metrics=%q (want %q)", got.AsOf, got.Metrics, tc.wantMetrics)
			}
			if got.Nodes == nil || got.Namespaces == nil {
				t.Fatalf("expected non-null nodes and namespaces arrays: %s", body)
			}

			byNode := map[string]capacityNodeDTO{}
			for _, n := range got.Nodes {
				byNode[n.Name] = n
			}
			w1, ok := byNode["node-worker-1"]
			if !ok || !w1.Ready || w1.Unschedulable || w1.Pods != 3 {
				t.Fatalf("unexpected node-worker-1: %+v", w1)
			}
			assertNear(t, "w1.cpu.requests", w1.CPU.Requests, 1.0)
			assertNear(t, "w1.cpu.limits", w1.CPU.Limits, 0.5)
			if w1.CPU.MissingRequests != 0 || w1.CPU.MissingLimits != 2 {
				t.Fatalf("unexpected w1.cpu missing counts: %+v", w1.CPU)
			}
			if w1.CPU.Allocatable == nil || w1.Memory.Allocatable == nil {
				t.Fatalf("expected w1 allocatable set")
			}
			assertNear(t, "w1.cpu.allocatable", *w1.CPU.Allocatable, 3.0)
			assertNear(t, "w1.mem.requests", w1.Memory.Requests, 832.0)
			assertNear(t, "w1.mem.limits", w1.Memory.Limits, 128.0)
			assertNear(t, "w1.mem.allocatable", *w1.Memory.Allocatable, 4096.0)

			if tc.withTelemetry {
				if w1.CPU.Usage == nil || w1.Memory.Usage == nil {
					t.Fatalf("expected w1 usage with telemetry enabled: %+v", w1)
				}
				assertNear(t, "w1.cpu.usage", *w1.CPU.Usage, 0.75)
				assertNear(t, "w1.mem.usage", *w1.Memory.Usage, 256.0)
			} else if w1.CPU.Usage != nil || w1.Memory.Usage != nil {
				t.Fatalf("expected w1 usage omitted without telemetry: %+v", w1)
			}

			w2, ok := byNode["node-worker-2"]
			if !ok || !w2.Ready || !w2.Unschedulable || w2.Pods != 1 {
				t.Fatalf("unexpected node-worker-2: %+v", w2)
			}
			assertNear(t, "w2.cpu.requests", w2.CPU.Requests, 1.5)
			assertNear(t, "w2.cpu.limits", w2.CPU.Limits, 2.0)
			assertNear(t, "w2.cpu.allocatable", *w2.CPU.Allocatable, 1.0)
			assertNear(t, "w2.mem.requests", w2.Memory.Requests, 1536.0)
			assertNear(t, "w2.mem.limits", w2.Memory.Limits, 2048.0)
			assertNear(t, "w2.mem.allocatable", *w2.Memory.Allocatable, 1024.0)
			if w2.CPU.Usage != nil || w2.Memory.Usage != nil {
				t.Fatalf("expected node-worker-2 usage omitted (partial/unavailable): %+v", w2)
			}

			// Unassigned demand: capacity-pending + capacity-missing-node.
			if got.Unassigned.Pods != 2 {
				t.Fatalf("unexpected unassigned pods: %+v", got.Unassigned)
			}
			assertNear(t, "unassigned.cpu.requests", got.Unassigned.CPU.Requests, 0.5)
			assertNear(t, "unassigned.cpu.limits", got.Unassigned.CPU.Limits, 1.0)
			assertNear(t, "unassigned.mem.requests", got.Unassigned.Memory.Requests, 512.0)
			assertNear(t, "unassigned.mem.limits", got.Unassigned.Memory.Limits, 1024.0)
			if got.Unassigned.CPU.MissingRequests != 1 || got.Unassigned.CPU.MissingLimits != 1 ||
				got.Unassigned.Memory.MissingRequests != 1 || got.Unassigned.Memory.MissingLimits != 1 {
				t.Fatalf("unexpected unassigned missing counts: %+v", got.Unassigned)
			}

			byNs := map[string]capacityNsDTO{}
			for _, ns := range got.Namespaces {
				byNs[ns.Name] = ns
			}
			apps, ok := byNs["apps"]
			if !ok || apps.Pods != 4 {
				t.Fatalf("unexpected apps namespace row: %+v", apps)
			}
			assertNear(t, "apps.cpu.requests", apps.CPU.Requests, 2.75)
			assertNear(t, "apps.cpu.limits", apps.CPU.Limits, 3.5)
			assertNear(t, "apps.mem.requests", apps.Memory.Requests, 2624.0)
			assertNear(t, "apps.mem.limits", apps.Memory.Limits, 3200.0)
			if apps.CPU.MissingRequests != 0 || apps.CPU.MissingLimits != 1 {
				t.Fatalf("unexpected apps missing counts: %+v", apps.CPU)
			}

			def, ok := byNs["default"]
			if !ok || def.Pods != 2 {
				t.Fatalf("unexpected default namespace row: %+v", def)
			}
			assertNear(t, "default.cpu.requests", def.CPU.Requests, 0.25)
			assertNear(t, "default.cpu.limits", def.CPU.Limits, 0.0)
			assertNear(t, "default.mem.requests", def.Memory.Requests, 256.0)
			assertNear(t, "default.mem.limits", def.Memory.Limits, 0.0)
			if def.CPU.MissingRequests != 1 || def.CPU.MissingLimits != 2 {
				t.Fatalf("unexpected default missing counts: %+v", def.CPU)
			}

			// Verify zero Pod metadata leakage.
			text := string(body)
			for _, forbidden := range []string{
				"web-frontend-7f98d",
				"backend-api-54a8b",
				"capacity-worker-cordon",
				"capacity-cache",
				"capacity-pending",
				"capacity-missing-node",
				"capacity-completed",
				"pod-uid-",
				"capacity-worker",
			} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("response leaked pod metadata %q: %s", forbidden, text)
				}
			}

			if f.MutationCount() != 0 {
				t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
			}
		})
	}
}
