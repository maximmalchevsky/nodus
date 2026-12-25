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

	"nodus/internal/clusters"
	"nodus/internal/security"
)

func storageRouteServer(t *testing.T, handler http.HandlerFunc) *Server {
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

func TestStorageRouteContractAndGuards(t *testing.T) {
	var upstreamCalls atomic.Int32
	s := storageRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"items":[]}`)
	})

	for _, tc := range []struct {
		query  string
		wantNS string
	}{
		{"?namespace=apps", "apps"},
		{"?namespace=*", "*"},
		{"", "*"},
	} {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/storage"+tc.query, nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%q: expected 200/no-store, got %d cache=%q body=%s", tc.query, resp.StatusCode, resp.Header.Get("Cache-Control"), body)
		}
		var snap map[string]any
		if err := json.Unmarshal(body, &snap); err != nil {
			t.Fatal(err)
		}
		if snap["namespace"] != tc.wantNS {
			t.Fatalf("%q: expected namespace %q, got %v", tc.query, tc.wantNS, snap["namespace"])
		}
		if _, ok := snap["claims"].([]any); !ok {
			t.Fatalf("%q: claims must be JSON array, got %s", tc.query, body)
		}
	}

	before := upstreamCalls.Load()
	for _, bad := range []string{
		"?namespace=apps&namespace=default",
		"?namespace=Apps",
		"?namespace=bad_ns",
	} {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/storage"+bad, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, resp.StatusCode)
		}
	}
	if upstreamCalls.Load() != before {
		t.Fatal("invalid or duplicate namespace reached upstream")
	}

	missing, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/storage?namespace=apps", nil))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", missing.StatusCode)
	}

	unauth := storageRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized","message":"secret-detail"}`)
	})
	ur, err := unauth.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/storage?namespace=apps", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer ur.Body.Close()
	if ur.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 propagation, got %d", ur.StatusCode)
	}
}
