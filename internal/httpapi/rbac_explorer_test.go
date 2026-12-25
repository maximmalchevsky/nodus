package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func TestRBACExplorerRouteValidationAndNoStore(t *testing.T) {
	var upstreamCalls atomic.Int32
	s := accessRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})

	badPaths := []string{
		"/api/v1/clusters/fixture/rbac-explorer",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=User",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&name=alice",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&namespace=default&kind=User&name=alice",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=User&kind=Group&name=alice",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=User&name=alice&name=bob",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=ServiceAccount&name=fe&subjectNamespace=a&subjectNamespace=b",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=ServiceAccount&name=fe&subjectNamespace=",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=User&name=alice&subjectNamespace=apps",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=*&kind=User&name=alice",
		"/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=Role&name=alice",
	}
	for _, p := range badPaths {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+p, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d cache=%q", p, resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected 0 upstream calls on invalid params, got %d", upstreamCalls.Load())
	}

	missing, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/rbac-explorer?namespace=apps&kind=User&name=alice", nil))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound || missing.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 404/no-store for unknown cluster, got %d", missing.StatusCode)
	}
}

func TestRBACExplorerIntegrationOnFixture(t *testing.T) {
	s, session, f := accessIntegrationServer(t)

	// 1. User alice@example.com: resolves RoleBinding, ClusterRoleBinding, dangling missing Role, no leakage of bob/charlie.
	resp, body := doAccessGet(t, s, session, "/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=User&name=alice%40example.com")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200/no-store, got %d: %s", resp.StatusCode, body)
	}
	var alice kube.RBACExplorerSnapshot
	if err := json.Unmarshal(body, &alice); err != nil {
		t.Fatalf("invalid json: %v: %s", err, body)
	}
	if len(alice.Bindings) != 3 {
		t.Fatalf("expected 3 bindings for alice, got %+v", alice.Bindings)
	}
	for _, leaked := range []string{"bob@example.com", "charlie@example.com", "platform-team", "frontend-sa", "rb-uid-"} {
		if strings.Contains(string(body), leaked) {
			t.Fatalf("alice response leaked %q: %s", leaked, body)
		}
	}
	if !slices.Contains(alice.Disclaimers, "missing-role") {
		t.Fatalf("expected missing-role disclaimer, got %+v", alice.Disclaimers)
	}

	// 2. Cross-namespace ServiceAccount ops/deployer-sa in target namespace apps.
	resp, body = doAccessGet(t, s, session, "/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=ServiceAccount&name=deployer-sa&subjectNamespace=ops")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	var ops kube.RBACExplorerSnapshot
	if err := json.Unmarshal(body, &ops); err != nil {
		t.Fatal(err)
	}
	if len(ops.Bindings) != 1 || ops.Bindings[0].Name != "ops-deployer-rb" || ops.Bindings[0].Scope != "namespace" || ops.Bindings[0].IgnoredNonResourceRules != 1 {
		t.Fatalf("unexpected ops/deployer-sa snapshot: %+v", ops)
	}
	if !slices.Contains(ops.Disclaimers, "cross-namespace-subject") {
		t.Fatalf("expected cross-namespace-subject disclaimer, got %+v", ops.Disclaimers)
	}

	// 3. Forbidden namespace returns 200 with explicit partial uncertainty (never false deny).
	resp, body = doAccessGet(t, s, session, "/api/v1/clusters/fixture/rbac-explorer?namespace=forbidden&kind=Group&name=platform-team")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200/no-store for forbidden ns partial result, got %d: %s", resp.StatusCode, body)
	}
	var partial kube.RBACExplorerSnapshot
	if err := json.Unmarshal(body, &partial); err != nil {
		t.Fatal(err)
	}
	if partial.Sources.RoleBindings != kube.RBACSourceForbidden || !slices.Contains(partial.Disclaimers, "partial-sources") {
		t.Fatalf("unexpected forbidden ns sources/disclaimers: %+v", partial)
	}

	// 4. User SA alias matches direct RoleBinding + built-in SA group CRB.
	resp, body = doAccessGet(t, s, session, "/api/v1/clusters/fixture/rbac-explorer?namespace=apps&kind=User&name=system%3Aserviceaccount%3Aapps%3Abackend-sa")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	var alias kube.RBACExplorerSnapshot
	if err := json.Unmarshal(body, &alias); err != nil {
		t.Fatal(err)
	}
	if alias.Subject.Alias == nil || alias.Subject.Alias.Name != "backend-sa" || len(alias.Bindings) != 2 {
		t.Fatalf("unexpected SA alias snapshot: %+v", alias)
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 cluster mutations, got %d", f.MutationCount())
	}

	// Ensure unused imports aren't flagged if accessIntegrationServer handles setup.
	_ = clusters.Registry{}
	_ = security.Session{}
	_ = time.Second
	_ = io.EOF
}
