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

func opsRouteServer(t *testing.T, handler http.HandlerFunc) *Server {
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

func TestOpsRoutesContractAndValidation(t *testing.T) {
	var upstreamCalls atomic.Int32
	s := opsRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"items":[]}`)
	})

	// Valid requests for budget, usage, schedules.
	for _, tc := range []struct {
		url    string
		arrays []string
	}{
		{"/api/v1/clusters/fixture/budget?namespace=apps", []string{"quotas", "limits", "workloads"}},
		{"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets&name=app-secret", []string{"usages"}},
		{"/api/v1/clusters/fixture/schedules?namespace=apps", []string{"cronJobs"}},
	} {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+tc.url, nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 200/no-store, got %d cache=%q body=%s", tc.url, resp.StatusCode, resp.Header.Get("Cache-Control"), body)
		}
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["namespace"] != "apps" {
			t.Fatalf("%s: expected namespace apps, got %v", tc.url, doc["namespace"])
		}
		for _, field := range tc.arrays {
			if _, ok := doc[field].([]any); !ok {
				t.Fatalf("%s: %s must be JSON array, got %s", tc.url, field, body)
			}
		}
	}

	// Bad / duplicate / wildcard / missing params rejected before upstream.
	before := upstreamCalls.Load()
	for _, bad := range []string{
		"/api/v1/clusters/fixture/budget",
		"/api/v1/clusters/fixture/budget?namespace=*",
		"/api/v1/clusters/fixture/budget?namespace=apps&namespace=default",
		"/api/v1/clusters/fixture/budget?namespace=Apps",
		"/api/v1/clusters/fixture/schedules",
		"/api/v1/clusters/fixture/schedules?namespace=*",
		"/api/v1/clusters/fixture/schedules?namespace=apps&namespace=default",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets",
		"/api/v1/clusters/fixture/usage?namespace=apps&name=foo",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=pods&name=foo",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets&kind=configmaps&name=foo",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets&name=foo&name=bar",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets&name=Bad_Name",
		"/api/v1/clusters/fixture/usage?namespace=*&kind=secrets&name=foo",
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
	if upstreamCalls.Load() != before {
		t.Fatal("invalid params reached upstream")
	}

	// Unknown cluster -> 404.
	missing, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/budget?namespace=apps", nil))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", missing.StatusCode)
	}

	// 401 propagation across all 3 endpoints.
	unauth := opsRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized","message":"secret-detail"}`)
	})
	for _, url := range []string{
		"/api/v1/clusters/fixture/budget?namespace=apps",
		"/api/v1/clusters/fixture/usage?namespace=apps&kind=secrets&name=s",
		"/api/v1/clusters/fixture/schedules?namespace=apps",
	} {
		ur, err := unauth.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+url, nil))
		if err != nil {
			t.Fatal(err)
		}
		ur.Body.Close()
		if ur.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d", url, ur.StatusCode)
		}
	}
}
