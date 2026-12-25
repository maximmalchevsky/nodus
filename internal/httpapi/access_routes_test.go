package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/clusters"
	"nodus/internal/security"
)

func accessRouteServer(t *testing.T, handler http.HandlerFunc) *Server {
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

func TestAccessRouteContractAndValidation(t *testing.T) {
	var upstreamCalls atomic.Int32
	s := accessRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{
				{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "apps"}, Spec: corev1.PodSpec{ServiceAccountName: "web-sa"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
			}})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: []networkingv1.NetworkPolicy{}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: []rbacv1.RoleBinding{}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: []rbacv1.ClusterRoleBinding{}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleList{Items: []rbacv1.Role{}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleList{Items: []rbacv1.ClusterRole{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	for _, bad := range []string{
		"/api/v1/clusters/fixture/access",
		"/api/v1/clusters/fixture/access?namespace=",
		"/api/v1/clusters/fixture/access?namespace=apps&namespace=default",
		"/api/v1/clusters/fixture/access?namespace=apps&namespace=apps",
		"/api/v1/clusters/fixture/access?namespace=*",
		"/api/v1/clusters/fixture/access?namespace=Apps",
	} {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+bad, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, resp.StatusCode)
		}
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("invalid or duplicated namespace query params reached upstream (%d calls)", upstreamCalls.Load())
	}

	resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/access?namespace=apps", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200/no-store, got %d body=%s", resp.StatusCode, raw)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["namespace"] != "apps" || len(got["pods"].([]any)) != 1 || len(got["policies"].([]any)) != 0 || len(got["bindings"].([]any)) != 0 {
		t.Fatalf("unexpected access JSON: %s", raw)
	}
	sources := got["sources"].(map[string]any)
	for _, key := range []string{"policies", "roleBindings", "clusterRoleBindings", "roles", "clusterRoles"} {
		if sources[key] != "ok" {
			t.Fatalf("expected source %s=ok, got %v", key, sources[key])
		}
	}

	missing, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/access?namespace=apps", nil))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", missing.StatusCode)
	}
}
