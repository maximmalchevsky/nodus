package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
)

type incidentSourcesDTO struct {
	Pods           string `json:"pods"`
	ReplicaSets    string `json:"replicaSets"`
	Deployments    string `json:"deployments"`
	Jobs           string `json:"jobs"`
	PVCs           string `json:"pvcs"`
	Events         string `json:"events"`
	Nodes          string `json:"nodes"`
	StorageClasses string `json:"storageClasses"`
}

type incidentEvidenceDTO struct {
	Reason string `json:"reason"`
	Type   string `json:"type"`
	Count  int32  `json:"count"`
	At     int64  `json:"at"`
}

type incidentSchedulingDTO struct {
	Message      string   `json:"message"`
	Requests     []string `json:"requests"`
	NodeSelector []string `json:"nodeSelector"`
	Tolerations  []string `json:"tolerations"`
	Affinity     []string `json:"affinity"`
	Claims       []string `json:"claims"`
}

type incidentMemberDTO struct {
	Kind       string                 `json:"kind"`
	Name       string                 `json:"name"`
	Status     string                 `json:"status"`
	Reason     string                 `json:"reason"`
	Images     []string               `json:"images"`
	Events     []incidentEvidenceDTO  `json:"events"`
	Scheduling *incidentSchedulingDTO `json:"scheduling,omitempty"`
}

type incidentGroupDTO struct {
	ID            string              `json:"id"`
	Namespace     string              `json:"namespace"`
	OwnerKind     string              `json:"ownerKind"`
	OwnerName     string              `json:"ownerName"`
	OwnerResolved *bool               `json:"ownerResolved"`
	Severity      string              `json:"severity"`
	Members       []incidentMemberDTO `json:"members"`
}

var incidentGroupIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

type incidentResponseDTO struct {
	AsOf       int64              `json:"asOf"`
	Namespace  string             `json:"namespace"`
	Sources    incidentSourcesDTO `json:"sources"`
	NodeTaints []string           `json:"nodeTaints"`
	Groups     []incidentGroupDTO `json:"groups"`
}

func incidentIntegrationServer(t *testing.T) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableIncidentScenarios()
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

func doIncidentGet(t *testing.T, s *Server, session *security.Session, path string) (*http.Response, []byte) {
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

func TestIncidentsIntegrationOnFixture(t *testing.T) {
	s, session, f := incidentIntegrationServer(t)

	// Namespace apps full snapshot.
	resp, body := doIncidentGet(t, s, session, "/api/v1/clusters/fixture/incidents?namespace=apps")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET incidents?namespace=apps: expected 200/no-store, got %d cache=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}

	var got incidentResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal incidents response: %v body=%s", err, body)
	}
	if got.AsOf <= 0 || got.Namespace != "apps" {
		t.Fatalf("unexpected top-level fields: %+v", got)
	}
	wantSources := incidentSourcesDTO{
		Pods: "ok", ReplicaSets: "ok", Deployments: "ok", Jobs: "ok",
		PVCs: "ok", Events: "ok", Nodes: "ok", StorageClasses: "ok",
	}
	if got.Sources != wantSources {
		t.Fatalf("unexpected sources: got=%+v want=%+v", got.Sources, wantSources)
	}

	foundTaint := false
	for _, taint := range got.NodeTaints {
		if strings.Contains(taint, "node-worker-1") && strings.Contains(taint, "env=prod:NoSchedule") {
			foundTaint = true
		}
	}
	if !foundTaint {
		t.Fatalf("expected node-worker-1 env=prod:NoSchedule taint in %+v", got.NodeTaints)
	}

	var shopGroup *incidentGroupDTO
	var queueGroup *incidentGroupDTO
	var backupGroup *incidentGroupDTO
	var dataPVCGroup *incidentGroupDTO
	var queueMember *incidentMemberDTO
	var backupMember *incidentMemberDTO
	var dataPVCMember *incidentMemberDTO
	seenIDs := map[string]string{}
	firstIDs := map[string]string{}
	for i := range got.Groups {
		g := &got.Groups[i]
		groupKey := g.Namespace + "/" + g.OwnerKind + "/" + g.OwnerName
		if !incidentGroupIDRE.MatchString(g.ID) {
			t.Fatalf("group %s id must be 32 lowercase hex chars, got %q", groupKey, g.ID)
		}
		if prev, dup := seenIDs[g.ID]; dup {
			t.Fatalf("duplicate group id %q for %s and %s", g.ID, prev, groupKey)
		}
		seenIDs[g.ID] = groupKey
		firstIDs[groupKey] = g.ID
		if g.OwnerResolved == nil {
			t.Fatalf("group %s missing ownerResolved boolean field", groupKey)
		}
		if g.Namespace == "apps" && g.OwnerKind == "Deployment" && g.OwnerName == "diag-shop" {
			shopGroup = g
		}
		for j := range g.Members {
			m := &g.Members[j]
			switch {
			case m.Kind == "Pod" && m.Name == "diag-queue":
				queueMember = m
				queueGroup = g
			case m.Kind == "Job" && m.Name == "diag-backup":
				backupMember = m
				backupGroup = g
			case m.Kind == "PersistentVolumeClaim" && m.Name == "diag-data":
				dataPVCMember = m
				dataPVCGroup = g
			case m.Kind == "PersistentVolumeClaim" && m.Name == "diag-lazy":
				t.Fatalf("normal WaitForFirstConsumer Pending PVC diag-lazy must be excluded from problems: %+v", g)
			}
		}
	}

	if shopGroup == nil {
		t.Fatalf("missing Deployment/diag-shop group in %+v", got.Groups)
	}
	if !*shopGroup.OwnerResolved {
		t.Fatalf("expected Deployment/diag-shop ownerResolved=true for live listed Deployment")
	}
	shopPods := map[string]bool{}
	for _, m := range shopGroup.Members {
		if m.Kind == "Pod" {
			shopPods[m.Name] = true
		}
	}
	if !shopPods["diag-shop-7f89c-a1"] || !shopPods["diag-shop-7f89c-b2"] {
		t.Fatalf("expected both unhealthy Pods joined under diag-shop, got %+v", shopGroup.Members)
	}

	if queueMember == nil || queueMember.Scheduling == nil {
		t.Fatalf("expected standalone unscheduled Pod diag-queue with scheduling facts, got %+v", queueMember)
	}
	if queueGroup == nil || !*queueGroup.OwnerResolved {
		t.Fatalf("expected Pod/diag-queue ownerResolved=true for self")
	}
	if len(queueMember.Scheduling.Requests) == 0 ||
		len(queueMember.Scheduling.NodeSelector) == 0 ||
		len(queueMember.Scheduling.Tolerations) == 0 ||
		len(queueMember.Scheduling.Affinity) == 0 ||
		len(queueMember.Scheduling.Claims) == 0 {
		t.Fatalf("incomplete scheduling facts on diag-queue: %+v", queueMember.Scheduling)
	}
	hasMatchEv := false
	for _, ev := range queueMember.Events {
		if ev.Reason == "FailedScheduling" {
			hasMatchEv = true
		}
		if ev.Reason == "StaleFailedScheduling" {
			t.Fatalf("stale UID event leaked onto diag-queue: %+v", queueMember.Events)
		}
	}
	if !hasMatchEv {
		t.Fatalf("expected FailedScheduling evidence on diag-queue, got %+v", queueMember.Events)
	}

	if backupMember == nil {
		t.Fatalf("expected failed Job diag-backup in groups: %+v", got.Groups)
	}
	if backupGroup == nil || !*backupGroup.OwnerResolved {
		t.Fatalf("expected Job/diag-backup ownerResolved=true for self")
	}
	if dataPVCMember == nil {
		t.Fatalf("expected provisioning-failed PVC diag-data in groups: %+v", got.Groups)
	}
	if dataPVCGroup == nil || !*dataPVCGroup.OwnerResolved {
		t.Fatalf("expected PersistentVolumeClaim/diag-data ownerResolved=true for self")
	}

	// Ensure group IDs are stable across repeated fetches.
	resp2, body2 := doIncidentGet(t, s, session, "/api/v1/clusters/fixture/incidents?namespace=apps")
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("repeat GET incidents?namespace=apps: got %d body=%s", resp2.StatusCode, body2)
	}
	var got2 incidentResponseDTO
	if err := json.Unmarshal(body2, &got2); err != nil {
		t.Fatal(err)
	}
	if len(got2.Groups) != len(got.Groups) {
		t.Fatalf("repeat fetch changed group count: %d vs %d", len(got2.Groups), len(got.Groups))
	}
	for i := range got2.Groups {
		g := &got2.Groups[i]
		groupKey := g.Namespace + "/" + g.OwnerKind + "/" + g.OwnerName
		if firstIDs[groupKey] != g.ID {
			t.Fatalf("group %s id not stable across requests: %q vs %q", groupKey, firstIDs[groupKey], g.ID)
		}
	}

	// Ensure no raw UIDs, free-text event messages, env values, or annotations leak into report JSON.
	raw := string(body)
	for _, marker := range []string{
		"diag-shop-deploy-uid",
		"diag-shop-rs-uid",
		"diag-shop-pod-uid-",
		"diag-queue-pod-uid-",
		"diag-backup-job-uid",
		"diag-data-pvc-uid",
		"diag-annotation-marker",
		"diag-env-marker",
		"diag-shop-backoff-marker",
		"diag-shop-imagepull-marker",
		"diag-queue-match-marker",
		"diag-queue-stale-marker",
		"diag-backup-event-marker",
		"diag-data-prov-fail-marker",
	} {
		if strings.Contains(raw, marker) {
			t.Fatalf("incidents response leaked raw UID/free-text/metadata marker %q: %s", marker, raw)
		}
	}

	// Omitted and '*' namespace both query all namespaces.
	for _, p := range []string{"/api/v1/clusters/fixture/incidents", "/api/v1/clusters/fixture/incidents?namespace=*"} {
		resp, body = doIncidentGet(t, s, session, p)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 200/no-store, got %d body=%s", p, resp.StatusCode, body)
		}
		var all incidentResponseDTO
		if err := json.Unmarshal(body, &all); err != nil {
			t.Fatal(err)
		}
		if all.Namespace != "*" || len(all.Groups) == 0 {
			t.Fatalf("%s: expected namespace='*' and non-empty groups, got %+v", p, all)
		}
	}

	// Clean default namespace returns empty array, never null.
	resp, body = doIncidentGet(t, s, session, "/api/v1/clusters/fixture/incidents?namespace=default")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default namespace: expected 200, got %d body=%s", resp.StatusCode, body)
	}
	var clean incidentResponseDTO
	if err := json.Unmarshal(body, &clean); err != nil {
		t.Fatal(err)
	}
	if clean.Groups == nil || len(clean.Groups) != 0 {
		t.Fatalf("expected empty non-null groups in clean default namespace, got %s", body)
	}

	// Forbidden namespace returns forbidden source statuses (or 403) without leaking data.
	resp, body = doIncidentGet(t, s, session, "/api/v1/clusters/fixture/incidents?namespace=forbidden")
	if resp.StatusCode == http.StatusOK {
		var forb incidentResponseDTO
		if err := json.Unmarshal(body, &forb); err != nil {
			t.Fatal(err)
		}
		if forb.Sources.Pods != "forbidden" || len(forb.Groups) != 0 {
			t.Fatalf("unexpected forbidden namespace response: %+v", forb)
		}
	} else if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("forbidden namespace: expected 200 with forbidden sources or 403, got %d body=%s", resp.StatusCode, body)
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}
