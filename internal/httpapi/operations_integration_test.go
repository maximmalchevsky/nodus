package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
)

type opsBudgetSourcesDTO struct {
	Quotas      string `json:"quotas"`
	Limits      string `json:"limits"`
	Pods        string `json:"pods"`
	ReplicaSets string `json:"replicaSets"`
}

type opsQuotaResourceDTO struct {
	Name      string `json:"name"`
	Used      string `json:"used"`
	Hard      string `json:"hard"`
	Remaining string `json:"remaining"`
}

type opsQuotaDTO struct {
	Name      string                `json:"name"`
	Scopes    []string              `json:"scopes"`
	Resources []opsQuotaResourceDTO `json:"resources"`
}

type opsLimitDTO struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Resource       string `json:"resource"`
	Min            string `json:"min"`
	Max            string `json:"max"`
	DefaultRequest string `json:"defaultRequest"`
	DefaultLimit   string `json:"defaultLimit"`
	MaxRatio       string `json:"maxRatio"`
}

type opsWorkloadBudgetDTO struct {
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Pods          int    `json:"pods"`
	CPUMilli      int64  `json:"cpuMilli"`
	MemoryBytes   int64  `json:"memoryBytes"`
	MissingCPU    int    `json:"missingCPU"`
	MissingMemory int    `json:"missingMemory"`
}

type opsBudgetResponseDTO struct {
	Namespace string                 `json:"namespace"`
	AsOf      int64                  `json:"asOf"`
	Sources   opsBudgetSourcesDTO    `json:"sources"`
	Quotas    []opsQuotaDTO          `json:"quotas"`
	Limits    []opsLimitDTO          `json:"limits"`
	Workloads []opsWorkloadBudgetDTO `json:"workloads"`
}

type opsUsageSourcesDTO struct {
	Pods         string `json:"pods"`
	Deployments  string `json:"deployments"`
	ReplicaSets  string `json:"replicasets"`
	StatefulSets string `json:"statefulsets"`
	DaemonSets   string `json:"daemonsets"`
	Jobs         string `json:"jobs"`
	CronJobs     string `json:"cronjobs"`
}

type opsUsageItemDTO struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Locations []string `json:"locations"`
}

type opsUsageResponseDTO struct {
	Namespace string             `json:"namespace"`
	AsOf      int64              `json:"asOf"`
	Kind      string             `json:"kind"`
	Name      string             `json:"name"`
	Sources   opsUsageSourcesDTO `json:"sources"`
	Usages    []opsUsageItemDTO  `json:"usages"`
}

type opsScheduleSourcesDTO struct {
	CronJobs string `json:"cronjobs"`
	Jobs     string `json:"jobs"`
	Pods     string `json:"pods"`
}

type opsScheduleJobDTO struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	StartedAt  int64    `json:"startedAt"`
	FinishedAt int64    `json:"finishedAt"`
	Pods       []string `json:"pods"`
}

type opsCronJobDTO struct {
	Name              string              `json:"name"`
	Schedule          string              `json:"schedule"`
	TimeZone          string              `json:"timeZone"`
	Suspended         bool                `json:"suspended"`
	LastScheduleAt    int64               `json:"lastScheduleAt"`
	LastSuccessfulAt  int64               `json:"lastSuccessfulAt"`
	ConcurrencyPolicy string              `json:"concurrencyPolicy"`
	Jobs              []opsScheduleJobDTO `json:"jobs"`
}

type opsSchedulesResponseDTO struct {
	Namespace string                `json:"namespace"`
	AsOf      int64                 `json:"asOf"`
	Sources   opsScheduleSourcesDTO `json:"sources"`
	CronJobs  []opsCronJobDTO       `json:"cronJobs"`
}

func opsIntegrationServer(t *testing.T) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableOperationsScenarios()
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

func doOpsGet(t *testing.T, s *Server, session *security.Session, path string) (*http.Response, []byte) {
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
	return resp, body
}

func assertBadNamespaceRequests(t *testing.T, s *Server, session *security.Session, route, extra string) {
	t.Helper()
	badPaths := []string{
		route,
		route + "?namespace=" + extra,
		route + "?namespace=*" + extra,
		route + "?namespace=_cluster" + extra,
		route + "?namespace=Apps" + extra,
		route + "?namespace=apps&namespace=default" + extra,
	}
	for _, p := range badPaths {
		resp, body := doOpsGet(t, s, session, p)
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d cache=%q body=%s", p, resp.StatusCode, resp.Header.Get("Cache-Control"), body)
		}
	}
}

func TestBudgetIntegrationOnFixture(t *testing.T) {
	s, session, f := opsIntegrationServer(t)
	assertBadNamespaceRequests(t, s, session, "/api/v1/clusters/fixture/budget", "")

	resp, body := doOpsGet(t, s, session, "/api/v1/clusters/fixture/budget?namespace=apps")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET budget?namespace=apps: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var got opsBudgetResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal budget: %v body=%s", err, body)
	}
	if got.Namespace != "apps" || got.AsOf <= 0 {
		t.Fatalf("unexpected top-level budget fields: %+v", got)
	}
	if got.Sources != (opsBudgetSourcesDTO{Quotas: "ok", Limits: "ok", Pods: "ok", ReplicaSets: "ok"}) {
		t.Fatalf("unexpected budget sources: %+v", got.Sources)
	}
	if len(got.Quotas) != 2 {
		t.Fatalf("expected 2 separate overlapping quotas, got %+v", got.Quotas)
	}
	foundNeg := false
	for _, q := range got.Quotas {
		if q.Name == "ops-compute-quota" {
			for _, r := range q.Resources {
				if r.Name == "requests.cpu" && r.Remaining == "-500m" {
					foundNeg = true
				}
			}
		}
	}
	if !foundNeg {
		t.Fatalf("expected negative remaining -500m preserved on ops-compute-quota: %+v", got.Quotas)
	}
	if len(got.Limits) < 2 {
		t.Fatalf("expected cpu and memory limitrange entries, got %+v", got.Limits)
	}
	var opsAPI *opsWorkloadBudgetDTO
	for i := range got.Workloads {
		w := &got.Workloads[i]
		if w.Name == "ops-api" && (w.Kind == "Deployment" || w.Kind == "deployments") {
			opsAPI = w
		}
	}
	if opsAPI == nil || opsAPI.Pods != 2 || opsAPI.CPUMilli != 300 || opsAPI.MemoryBytes != 320*1024*1024 || opsAPI.MissingCPU != 1 || opsAPI.MissingMemory != 1 {
		t.Fatalf("unexpected ops-api budget workload (expected 2 active pods excl Succeeded, 300m, 320Mi, 1 missing): %+v", opsAPI)
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestUsageIntegrationOnFixture(t *testing.T) {
	s, session, f := opsIntegrationServer(t)
	assertBadNamespaceRequests(t, s, session, "/api/v1/clusters/fixture/usage", "&kind=configmaps&name=app-config")

	for _, bad := range []string{
		"/api/v1/clusters/fixture/usage?namespace=apps",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=pods&name=web",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets",
	} {
		resp, _ := doOpsGet(t, s, session, bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d", bad, resp.StatusCode)
		}
	}

	check := func(kind, name string, want map[string][]string, forbiddenMarkers []string) {
		t.Helper()
		resp, body := doOpsGet(t, s, session, "/api/v1/clusters/fixture/usage?namespace=apps&kind="+kind+"&name="+name)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("GET usage %s/%s: expected 200/no-store, got %d body=%s", kind, name, resp.StatusCode, body)
		}
		var got opsUsageResponseDTO
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if got.Kind != kind || got.Name != name || got.Namespace != "apps" {
			t.Fatalf("unexpected usage header: %+v", got)
		}
		if got.Sources != (opsUsageSourcesDTO{
			Pods: "ok", Deployments: "ok", ReplicaSets: "ok",
			StatefulSets: "ok", DaemonSets: "ok", Jobs: "ok", CronJobs: "ok",
		}) {
			t.Fatalf("unexpected usage sources: %+v", got.Sources)
		}
		seen := map[string]bool{}
		for _, u := range got.Usages {
			if u.Name == "ops-unrelated" {
				t.Fatalf("unrelated workload leaked into usage for %s/%s: %+v", kind, name, u)
			}
			if len(u.Locations) == 0 {
				t.Fatalf("usage item missing locations: %+v", u)
			}
			seen[u.Kind+"/"+u.Name] = true
		}
		for wk, names := range want {
			for _, wn := range names {
				if !seen[wk+"/"+wn] {
					t.Fatalf("usage %s/%s missing %s/%s in %+v", kind, name, wk, wn, got.Usages)
				}
			}
		}
		raw := string(body)
		for _, marker := range forbiddenMarkers {
			if strings.Contains(raw, marker) {
				t.Fatalf("usage %s/%s leaked %q: %s", kind, name, marker, raw)
			}
		}
	}

	canaries := []string{"ops-secret-canary-do-not-leak", "ops-env-canary-do-not-leak"}
	check("configmaps", "app-config", map[string][]string{
		"pods":        {"ops-api-7a1-p1", "ops-worker"},
		"deployments": {"ops-api"},
		"replicasets": {"ops-api-7a1"},
		"daemonsets":  {"ops-agent"},
		"cronjobs":    {"ops-nightly"},
	}, canaries)
	check("secrets", "app-secret", map[string][]string{
		"pods":         {"ops-api-7a1-p1", "ops-worker"},
		"deployments":  {"ops-api"},
		"replicasets":  {"ops-api-7a1"},
		"statefulsets": {"ops-store"},
		"jobs":         {"ops-migrate"},
		"cronjobs":     {"ops-nightly"},
	}, canaries)
	check("persistentvolumeclaims", "data-pvc", map[string][]string{
		"pods":         {"ops-api-7a1-p1"},
		"deployments":  {"ops-api"},
		"statefulsets": {"ops-store"},
		"jobs":         {"ops-migrate"},
		"cronjobs":     {"ops-nightly"},
	}, canaries)

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestSchedulesIntegrationOnFixture(t *testing.T) {
	s, session, f := opsIntegrationServer(t)
	assertBadNamespaceRequests(t, s, session, "/api/v1/clusters/fixture/schedules", "")

	resp, body := doOpsGet(t, s, session, "/api/v1/clusters/fixture/schedules?namespace=apps")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET schedules?namespace=apps: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var got opsSchedulesResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Namespace != "apps" || got.AsOf <= 0 {
		t.Fatalf("unexpected schedules top-level fields: %+v", got)
	}
	if got.Sources != (opsScheduleSourcesDTO{CronJobs: "ok", Jobs: "ok", Pods: "ok"}) {
		t.Fatalf("unexpected schedules sources: %+v", got.Sources)
	}

	byName := map[string]opsCronJobDTO{}
	for _, cj := range got.CronJobs {
		if cj.Jobs == nil {
			t.Fatalf("cronJob %s jobs must never be null", cj.Name)
		}
		byName[cj.Name] = cj
	}
	nightly, ok := byName["ops-nightly"]
	if !ok || nightly.Suspended || nightly.TimeZone != "UTC" || nightly.ConcurrencyPolicy != "Forbid" || nightly.LastScheduleAt <= 0 || nightly.LastSuccessfulAt <= 0 {
		t.Fatalf("unexpected ops-nightly cronjob: %+v", nightly)
	}
	if len(nightly.Jobs) != 2 || nightly.Jobs[0].Name != "ops-nightly-run-2" || nightly.Jobs[1].Name != "ops-nightly-run-1" {
		t.Fatalf("expected newest-first [run-2, run-1] excluding stale UID job, got %+v", nightly.Jobs)
	}
	if nightly.Jobs[0].Status != "Running" || !slices.Equal(nightly.Jobs[0].Pods, []string{"ops-nightly-run-2-pod"}) {
		t.Fatalf("unexpected run-2 status/pods (must exclude stale UID pod): %+v", nightly.Jobs[0])
	}
	if nightly.Jobs[1].Status != "Complete" || !slices.Equal(nightly.Jobs[1].Pods, []string{"ops-nightly-run-1-pod"}) {
		t.Fatalf("unexpected run-1 status/pods: %+v", nightly.Jobs[1])
	}
	weekly, ok := byName["ops-weekly"]
	if !ok || !weekly.Suspended || len(weekly.Jobs) != 0 {
		t.Fatalf("unexpected ops-weekly cronjob: %+v", weekly)
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}
