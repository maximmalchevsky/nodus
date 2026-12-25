package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/clusters"
	"nodus/internal/security"
)

func capacityRouteServer(t *testing.T, handler http.HandlerFunc) *Server {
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

func TestCapacityRouteContractAndGuards(t *testing.T) {
	s := capacityRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{}})
		case "/api/v1/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "secret-pod-name", Namespace: "apps", Annotations: map[string]string{"leak": "canary-value"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Env: []corev1.EnvVar{{Name: "TOKEN", Value: "canary-env"}}}}},
					Status:     corev1.PodStatus{Phase: corev1.PodPending},
				},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/capacity", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200/no-store, got %d cache=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}
	for _, sensitive := range []string{"secret-pod-name", "canary-value", "canary-env"} {
		if strings.Contains(string(body), sensitive) {
			t.Fatalf("capacity response leaked sensitive field %q: %s", sensitive, body)
		}
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	nodes, ok := got["nodes"].([]any)
	if !ok || len(nodes) != 0 || got["metrics"] != "unavailable" {
		t.Fatalf("expected empty nodes [] and metrics=unavailable, got %s", body)
	}

	// Reject namespace parameter and unknown cluster.
	badResp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/capacity?namespace=apps", nil))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest || badResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 400/no-store for namespace query param, got %d", badResp.StatusCode)
	}
	missingResp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/capacity", nil))
	if err != nil {
		t.Fatal(err)
	}
	missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", missingResp.StatusCode)
	}

	// Expired snapshot (410) maps to 410 RESOURCE_CHANGED.
	expiredSrv := capacityRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGone)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":410,"reason":"Expired","message":"continue expired"}`)
	})
	expResp, err := expiredSrv.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/capacity", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer expResp.Body.Close()
	if expResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 for expired snapshot, got %d", expResp.StatusCode)
	}
}
