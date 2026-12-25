package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"nodus/internal/fixture"
)

func TestForbiddenErrorSourceOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, nil)

	for _, p := range []string{
		"/api/v1/clusters/fixture/resources/pods?namespace=forbidden",
		"/api/v1/clusters/fixture/resources/pods/forbidden/missing-pod",
		"/api/v1/clusters/fixture/resources/pods/forbidden/missing-pod/yaml",
	} {
		resp, body := doJSONReq(t, s, session, http.MethodGet, p, "", nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: expected 403, got %d body=%s", p, resp.StatusCode, body)
		}
		var errEnv struct {
			Error struct {
				Code   string `json:"code"`
				Source string `json:"source"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &errEnv); err != nil {
			t.Fatalf("%s: unmarshal error body: %v raw=%s", p, err, body)
		}
		if errEnv.Error.Code != "FORBIDDEN" || errEnv.Error.Source != "kubernetes" {
			t.Fatalf("%s: expected code=FORBIDDEN source=kubernetes, got %+v", p, errEnv.Error)
		}
	}

	// Explicit CSRF/Origin guard failure must be attributed to session or nodus (never kubernetes).
	resp, body := doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/draft-check", "http://evil.invalid", map[string]string{
		"resource":  "configmaps",
		"namespace": "apps",
		"name":      "app-config",
		"yaml":      "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\n  namespace: apps\n",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad Origin guard: expected 403, got %d body=%s", resp.StatusCode, body)
	}
	var guardErr struct {
		Error struct {
			Source string `json:"source"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &guardErr); err != nil {
		t.Fatal(err)
	}
	if guardErr.Error.Source != "session" && guardErr.Error.Source != "nodus" {
		t.Fatalf("expected Origin/CSRF guard error.source session or nodus, got %q body=%s", guardErr.Error.Source, body)
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestDraftCheckIntegrationOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, func(f *fixture.FakeK8sServer) {})

	// Valid ConfigMap edit draft returns 200 {valid:true} without echoing content or contacting K8s.
	resp, body := doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/draft-check", "http://localhost", map[string]string{
		"resource":  "configmaps",
		"namespace": "apps",
		"name":      "app-config",
		"yaml":      "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\n  namespace: apps\ndata:\n  key: draft-canary-value\n",
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("draft-check valid: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "draft-canary-value") {
		t.Fatalf("draft-check echoed YAML content: %s", body)
	}
	var okRes struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal(body, &okRes); err != nil || !okRes.Valid {
		t.Fatalf("expected {valid:true}, got %s", body)
	}

	// Secret drafts, identity mismatches, and oversized payloads must fail safely without echoing content.
	for name, payload := range map[string]map[string]string{
		"secret": {
			"resource": "secrets", "namespace": "apps", "name": "app-secrets",
			"yaml": "apiVersion: v1\nkind: Secret\nmetadata:\n  name: app-secrets\n  namespace: apps\nstringData:\n  pw: draft-canary-secret\n",
		},
		"mismatch": {
			"resource": "configmaps", "namespace": "apps", "name": "app-config",
			"yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: other-cm\n  namespace: apps\ndata:\n  k: draft-canary-mismatch\n",
		},
		"oversized": {
			"resource": "configmaps", "namespace": "apps", "name": "app-config",
			"yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\n  namespace: apps\ndata:\n  blob: " + strings.Repeat("a", 128*1024),
		},
	} {
		r, b := doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/fixture/draft-check", "http://localhost", payload)
		if r.StatusCode != http.StatusBadRequest && r.StatusCode != http.StatusForbidden && r.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: expected 400/403/413, got %d body=%s", name, r.StatusCode, b)
		}
		if strings.Contains(string(b), "draft-canary-") {
			t.Fatalf("%s: draft-check leaked payload content: %s", name, b)
		}
	}

	// Missing cluster returns 404.
	r, _ := doJSONReq(t, s, session, http.MethodPost, "/api/v1/clusters/missing/draft-check", "http://localhost", map[string]string{
		"resource": "configmaps", "namespace": "apps", "name": "app-config",
		"yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\n  namespace: apps\n",
	})
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("missing cluster draft-check: expected 404, got %d", r.StatusCode)
	}

	// Zero Kubernetes writes or upstream requests.
	if f.MutationCount() != 0 {
		t.Fatalf("draft-check must not mutate Kubernetes, got %d", f.MutationCount())
	}
}
