package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/clusters"
	"nodus/internal/security"
	"nodus/internal/storage"
)

func fleetRouteServer(t *testing.T, handler http.HandlerFunc) *Server {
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
	s, err := NewServer(ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: guard})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFleetRoutesContractRedactionAndGuards(t *testing.T) {
	var two int32 = 2
	var upstreamCalls atomic.Int32
	s := fleetRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{
				{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
			}})
		case "/api/v1/pods":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		case "/apis/apps/v1/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: []appsv1.Deployment{
				{ObjectMeta: metav1.ObjectMeta{Name: "web-frontend", Namespace: "apps"}, Spec: appsv1.DeploymentSpec{Replicas: &two}, Status: appsv1.DeploymentStatus{AvailableReplicas: 1}},
			}})
		case "/api/v1/services":
			_ = json.NewEncoder(w).Encode(corev1.ServiceList{Items: []corev1.Service{
				{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			}})
		case "/apis/apps/v1/namespaces/apps/deployments/web-frontend":
			_ = json.NewEncoder(w).Encode(appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: "web-frontend", Namespace: "apps", Annotations: map[string]string{"leak": "canary-ann"}},
				Spec: appsv1.DeploymentSpec{
					Replicas: &two,
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name:      "frontend",
								Image:     "ghcr.io/nodus/frontend:v1",
								Env:       []corev1.EnvVar{{Name: "SECRET", Value: "canary-env"}},
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}},
							}},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Fleet snapshot endpoint.
	resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/fleet", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET fleet: expected 200/no-store, got %d cache=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	var snap map[string]any
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatal(err)
	}
	sources := snap["sources"].(map[string]any)
	if sources["nodes"] != "ok" || sources["pods"] != "forbidden" || sources["deployments"] != "ok" || sources["services"] != "ok" {
		t.Fatalf("unexpected fleet sources: %+v", sources)
	}
	if len(snap["items"].([]any)) != 3 {
		t.Fatalf("expected 3 fleet items, got %s", body)
	}

	// Deployment projection endpoint.
	depResp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/fleet/deployments/apps/web-frontend", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer depResp.Body.Close()
	depBody, _ := io.ReadAll(depResp.Body)
	if depResp.StatusCode != http.StatusOK || depResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET fleet deployment: expected 200/no-store, got %d body=%s", depResp.StatusCode, depBody)
	}
	if strings.Contains(string(depBody), "canary-") || !strings.Contains(string(depBody), `"containers.frontend.requests.cpu":"100m"`) {
		t.Fatalf("unexpected deployment projection: %s", depBody)
	}

	// Invalid namespace/name rejected before upstream.
	before := upstreamCalls.Load()
	for _, bad := range []string{
		"/api/v1/clusters/fixture/fleet/deployments/Apps/web-frontend",
		"/api/v1/clusters/fixture/fleet/deployments/apps/Bad_Name",
	} {
		r, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+bad, nil))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest || r.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, r.StatusCode)
		}
	}
	if upstreamCalls.Load() != before {
		t.Fatal("invalid deployment names reached upstream")
	}

	// Unknown cluster returns 404.
	missing, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/fleet", nil))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", missing.StatusCode)
	}

	// 401 from cluster propagates as 401 UNAUTHORIZED on /fleet.
	unauth := fleetRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized","message":"secret-detail"}`)
	})
	ur, err := unauth.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/fleet", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer ur.Body.Close()
	if ur.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 propagation on fleet, got %d", ur.StatusCode)
	}
}

func TestListClustersBoundedConcurrentAndOrdered(t *testing.T) {
	store, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "nodus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	registry := clusters.NewRegistry(nil)
	t.Cleanup(registry.Close)

	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	guard := security.NewSecurityGuard(security.GuardConfig{
		Sessions:       sessions,
		AllowedHosts:   []string{"localhost"},
		AllowedOrigins: []string{"http://localhost"},
	})
	s, err := NewServer(ServerConfig{
		Store:         store,
		Registry:      registry,
		Sessions:      sessions,
		SecurityGuard: guard,
	})
	if err != nil {
		t.Fatal(err)
	}

	var active, peak, arrived atomic.Int32
	var barrierTimedOut atomic.Bool
	fourReady := make(chan struct{})
	var closeOnce sync.Once

	wantIDs := []string{"c-0", "c-1", "c-2", "c-3", "c-4", "c-5", "c-6"}
	const unregisteredID = "c-2"
	baseTime := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	for idx, id := range wantIDs {
		serverURL := "http://127.0.0.1:1"
		if id != unregisteredID {
			version := fmt.Sprintf("v1.32.%d", idx)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/version" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				cur := active.Add(1)
				for {
					prev := peak.Load()
					if cur <= prev || peak.CompareAndSwap(prev, cur) {
						break
					}
				}
				if arrived.Add(1) == maxClusterStatusChecks {
					closeOnce.Do(func() { close(fourReady) })
				}
				timer := time.NewTimer(2 * time.Second)
				select {
				case <-fourReady:
					timer.Stop()
				case <-timer.C:
					barrierTimedOut.Store(true)
				}
				time.Sleep(40 * time.Millisecond)
				active.Add(-1)

				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"gitVersion":%q}`, version)
			}))
			t.Cleanup(upstream.Close)
			serverURL = upstream.URL

			cfg := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: %s\n  cluster:\n    server: %s\ncontexts:\n- name: %s\n  context:\n    cluster: %s\ncurrent-context: %s\n", id, serverURL, id, id, id)
			if _, err := registry.Register(id, "Cluster "+id, id, serverURL, "test", false, []byte(cfg)); err != nil {
				t.Fatal(err)
			}
		}

		ts := baseTime.Add(time.Duration(idx) * time.Second).Format(time.RFC3339)
		if _, err := store.Queries().InsertCluster(t.Context(), storage.InsertClusterParams{
			ID:              id,
			DisplayName:     "Cluster " + id,
			ContextName:     id,
			ServerUrl:       serverURL,
			Source:          "test",
			InsecureTls:     0,
			CredentialsPath: "",
			CreatedAt:       ts,
			UpdatedAt:       ts,
		}); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/clusters: expected 200, got %d body=%s", resp.StatusCode, body)
	}

	if barrierTimedOut.Load() {
		t.Fatalf("status checks did not reach expected parallelism of %d (peak=%d)", maxClusterStatusChecks, peak.Load())
	}
	if got := peak.Load(); got != maxClusterStatusChecks {
		t.Fatalf("expected peak concurrency %d, got %d", maxClusterStatusChecks, got)
	}

	var payload struct {
		Items []clusters.ClusterSummary `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != len(wantIDs) {
		t.Fatalf("expected %d clusters, got %d body=%s", len(wantIDs), len(payload.Items), body)
	}
	for idx, wantID := range wantIDs {
		got := payload.Items[idx]
		if got.ID != wantID {
			t.Fatalf("cluster[%d]: expected id %q, got %q", idx, wantID, got.ID)
		}
		if wantID == unregisteredID {
			if got.Status != "unknown" || got.Version != "" {
				t.Fatalf("cluster[%d] (%s): expected unknown/empty version, got status=%q version=%q", idx, wantID, got.Status, got.Version)
			}
			continue
		}
		wantVersion := fmt.Sprintf("v1.32.%d", idx)
		if got.Status != "connected" || got.Version != wantVersion {
			t.Fatalf("cluster[%d] (%s): expected connected/%s, got status=%q version=%q", idx, wantID, wantVersion, got.Status, got.Version)
		}
	}
}
