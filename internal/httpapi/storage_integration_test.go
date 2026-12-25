package httpapi

import (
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

type storageSourcesDTO struct {
	PVCs           string `json:"pvcs"`
	PVs            string `json:"pvs"`
	StorageClasses string `json:"storageClasses"`
	Pods           string `json:"pods"`
	Events         string `json:"events"`
}

type storageEvidenceDTO struct {
	Reason string `json:"reason"`
	Type   string `json:"type"`
	Count  int32  `json:"count"`
	At     int64  `json:"at"`
}

type storageClassDTO struct {
	Name          string `json:"name"`
	Provisioner   string `json:"provisioner"`
	BindingMode   string `json:"bindingMode"`
	ReclaimPolicy string `json:"reclaimPolicy"`
}

type storageVolumeDTO struct {
	Name             string               `json:"name"`
	Phase            string               `json:"phase"`
	Capacity         string               `json:"capacity"`
	AccessModes      []string             `json:"accessModes"`
	ReclaimPolicy    string               `json:"reclaimPolicy"`
	StorageClassName string               `json:"storageClassName"`
	Events           []storageEvidenceDTO `json:"events"`
}

type storageConsumerDTO struct {
	Name     string               `json:"name"`
	Phase    string               `json:"phase"`
	NodeName string               `json:"nodeName"`
	ReadOnly bool                 `json:"readOnly"`
	Events   []storageEvidenceDTO `json:"events"`
}

type storageClaimDTO struct {
	Namespace          string               `json:"namespace"`
	Name               string               `json:"name"`
	Phase              string               `json:"phase"`
	Requested          string               `json:"requested"`
	Capacity           string               `json:"capacity"`
	AccessModes        []string             `json:"accessModes"`
	StorageClassName   string               `json:"storageClassName"`
	StorageClass       *storageClassDTO     `json:"storageClass,omitempty"`
	VolumeName         string               `json:"volumeName"`
	Volume             *storageVolumeDTO    `json:"volume,omitempty"`
	Binding            string               `json:"binding"`
	WaitingForConsumer bool                 `json:"waitingForConsumer"`
	Consumers          []storageConsumerDTO `json:"consumers"`
	Events             []storageEvidenceDTO `json:"events"`
}

type storageResponseDTO struct {
	AsOf      int64             `json:"asOf"`
	Namespace string            `json:"namespace"`
	Sources   storageSourcesDTO `json:"sources"`
	Claims    []storageClaimDTO `json:"claims"`
}

func storageIntegrationServer(t *testing.T) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableStorageScenarios()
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

func doStorageGet(t *testing.T, s *Server, session *security.Session, path string) (*http.Response, []byte) {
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

func TestStorageIntegrationOnFixture(t *testing.T) {
	s, session, f := storageIntegrationServer(t)

	// Namespace apps full snapshot.
	resp, body := doStorageGet(t, s, session, "/api/v1/clusters/fixture/storage?namespace=apps")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET storage?namespace=apps: expected 200/no-store, got %d cache=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}

	var got storageResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal storage response: %v body=%s", err, body)
	}
	if got.AsOf <= 0 || got.Namespace != "apps" {
		t.Fatalf("unexpected top-level fields: %+v", got)
	}
	wantSources := storageSourcesDTO{
		PVCs: "ok", PVs: "ok", StorageClasses: "ok", Pods: "ok", Events: "ok",
	}
	if got.Sources != wantSources {
		t.Fatalf("unexpected sources: got=%+v want=%+v", got.Sources, wantSources)
	}

	byName := map[string]storageClaimDTO{}
	for _, cl := range got.Claims {
		if cl.Namespace != "apps" {
			t.Fatalf("unexpected cross-namespace claim in apps query: %+v", cl)
		}
		if cl.AccessModes == nil || cl.Consumers == nil || cl.Events == nil {
			t.Fatalf("claim arrays must never be null: %+v", cl)
		}
		byName[cl.Name] = cl
	}

	// Verified bound claim store-cache -> pv-store-cache -> fast-ssd -> consumer Pod store-api.
	cache, ok := byName["store-cache"]
	if !ok {
		t.Fatalf("missing store-cache claim in %+v", got.Claims)
	}
	if cache.Binding != "verified" || cache.VolumeName != "pv-store-cache" || cache.Volume == nil || cache.Volume.Name != "pv-store-cache" {
		t.Fatalf("expected verified binding to pv-store-cache, got %+v", cache)
	}
	if cache.StorageClass == nil || cache.StorageClass.Name != "fast-ssd" || cache.StorageClass.BindingMode != "Immediate" || cache.StorageClass.ReclaimPolicy != "Retain" {
		t.Fatalf("unexpected store-cache storageClass: %+v", cache.StorageClass)
	}
	if len(cache.Consumers) != 1 || cache.Consumers[0].Name != "store-api" || cache.Consumers[0].NodeName != "node-worker-1" || cache.Consumers[0].ReadOnly {
		t.Fatalf("unexpected store-cache consumers: %+v", cache.Consumers)
	}
	hasCurrentMount := false
	for _, ev := range cache.Consumers[0].Events {
		if ev.Reason == "FailedMount" {
			hasCurrentMount = true
		}
		if ev.Reason == "StaleFailedMount" {
			t.Fatalf("stale UID mount event leaked onto store-api: %+v", cache.Consumers[0].Events)
		}
	}
	if !hasCurrentMount {
		t.Fatalf("expected current-UID FailedMount event on store-api, got %+v", cache.Consumers[0].Events)
	}

	// Normal Pending WFFC claim store-lazy.
	lazy, ok := byName["store-lazy"]
	if !ok || lazy.Phase != "Pending" || !lazy.WaitingForConsumer || lazy.StorageClass == nil || lazy.StorageClass.BindingMode != "WaitForFirstConsumer" || len(lazy.Events) != 0 {
		t.Fatalf("unexpected store-lazy claim: %+v", lazy)
	}

	// Explicit provisioning failure claim store-broken.
	broken, ok := byName["store-broken"]
	if !ok || broken.Phase != "Pending" || broken.WaitingForConsumer {
		t.Fatalf("unexpected store-broken claim: %+v", broken)
	}
	hasProvFail := false
	for _, ev := range broken.Events {
		if ev.Reason == "ProvisioningFailed" {
			hasProvFail = true
		}
	}
	if !hasProvFail {
		t.Fatalf("expected ProvisioningFailed evidence on store-broken, got %+v", broken.Events)
	}

	// Privacy: no raw event messages, env values, annotations, or raw UIDs.
	raw := string(body)
	for _, leaked := range []string{
		"store-annotation-marker",
		"store-env-marker",
		"store-mount-current-marker",
		"store-mount-stale-marker",
		"store-broken-prov-marker",
		"store-pv-event-marker",
		"store-cache-pvc-uid",
		"store-cache-pv-uid",
		"store-api-pod-uid-",
		"store-lazy-pvc-uid",
		"store-broken-pvc-uid",
		"hostPath",
	} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("storage response leaked %q: %s", leaked, raw)
		}
	}

	// Omitted and '*' namespace both query all namespaces.
	for _, p := range []string{"/api/v1/clusters/fixture/storage", "/api/v1/clusters/fixture/storage?namespace=*"} {
		resp, body = doStorageGet(t, s, session, p)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 200/no-store, got %d body=%s", p, resp.StatusCode, body)
		}
		var all storageResponseDTO
		if err := json.Unmarshal(body, &all); err != nil {
			t.Fatal(err)
		}
		if all.Namespace != "*" || len(all.Claims) == 0 {
			t.Fatalf("%s: expected namespace='*' and non-empty claims, got %+v", p, all)
		}
	}

	// Clean default namespace returns empty non-null array.
	resp, body = doStorageGet(t, s, session, "/api/v1/clusters/fixture/storage?namespace=default")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default namespace: expected 200, got %d body=%s", resp.StatusCode, body)
	}
	var clean storageResponseDTO
	if err := json.Unmarshal(body, &clean); err != nil {
		t.Fatal(err)
	}
	if clean.Claims == nil || len(clean.Claims) != 0 {
		t.Fatalf("expected empty non-null claims in clean default namespace, got %s", body)
	}

	// Forbidden namespace returns forbidden sources (or 403) without leaking data.
	resp, body = doStorageGet(t, s, session, "/api/v1/clusters/fixture/storage?namespace=forbidden")
	if resp.StatusCode == http.StatusOK {
		var forb storageResponseDTO
		if err := json.Unmarshal(body, &forb); err != nil {
			t.Fatal(err)
		}
		if forb.Sources.PVCs != "forbidden" || len(forb.Claims) != 0 {
			t.Fatalf("unexpected forbidden namespace response: %+v", forb)
		}
	} else if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("forbidden namespace: expected 200 with forbidden sources or 403, got %d body=%s", resp.StatusCode, body)
	}

	// Missing cluster returns 404.
	resp, _ = doStorageGet(t, s, session, "/api/v1/clusters/missing/storage?namespace=apps")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing cluster: expected 404, got %d", resp.StatusCode)
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}
