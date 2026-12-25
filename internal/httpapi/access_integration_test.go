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

type accessPodDTO struct {
	Name           string   `json:"name"`
	ServiceAccount string   `json:"serviceAccount"`
	HostNetwork    bool     `json:"hostNetwork"`
	Ingress        []string `json:"ingress"`
	Egress         []string `json:"egress"`
}

type accessRuleDTO struct {
	Peers []string `json:"peers"`
	Ports []string `json:"ports"`
}

type accessPolicyDTO struct {
	Name     string          `json:"name"`
	Selector string          `json:"selector"`
	Types    []string        `json:"types"`
	Ingress  []accessRuleDTO `json:"ingress"`
	Egress   []accessRuleDTO `json:"egress"`
}

type accessGrantDTO struct {
	Verbs           []string `json:"verbs"`
	APIGroups       []string `json:"apiGroups"`
	Resources       []string `json:"resources"`
	ResourceNames   []string `json:"resourceNames"`
	NonResourceURLs []string `json:"nonResourceURLs"`
}

type accessBindingDTO struct {
	Name     string           `json:"name"`
	Kind     string           `json:"kind"`
	RoleKind string           `json:"roleKind"`
	RoleName string           `json:"roleName"`
	Subjects []string         `json:"subjects"`
	Resolved bool             `json:"resolved"`
	Rules    []accessGrantDTO `json:"rules"`
}

type accessSourcesDTO struct {
	Policies            string `json:"policies"`
	RoleBindings        string `json:"roleBindings"`
	ClusterRoleBindings string `json:"clusterRoleBindings"`
	Roles               string `json:"roles"`
	ClusterRoles        string `json:"clusterRoles"`
}

type accessResponseDTO struct {
	Namespace string             `json:"namespace"`
	AsOf      int64              `json:"asOf"`
	Pods      []accessPodDTO     `json:"pods"`
	Policies  []accessPolicyDTO  `json:"policies"`
	Bindings  []accessBindingDTO `json:"bindings"`
	Sources   accessSourcesDTO   `json:"sources"`
}

func accessIntegrationServer(t *testing.T) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableAccessScenarios()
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

func doAccessGet(t *testing.T, s *Server, session *security.Session, path string) (*http.Response, []byte) {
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

func TestAccessIntegrationOnFixture(t *testing.T) {
	s, session, f := accessIntegrationServer(t)

	// Invalid / missing / wildcard namespaces rejected with 400 INVALID_REQUEST.
	for _, bad := range []string{
		"/api/v1/clusters/fixture/access",
		"/api/v1/clusters/fixture/access?namespace=",
		"/api/v1/clusters/fixture/access?namespace=*",
		"/api/v1/clusters/fixture/access?namespace=_cluster",
		"/api/v1/clusters/fixture/access?namespace=UPPER",
	} {
		resp, body := doAccessGet(t, s, session, bad)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "INVALID_REQUEST") {
			t.Fatalf("expected 400 INVALID_REQUEST for %s, got %d: %s", bad, resp.StatusCode, body)
		}
	}

	// Restricted namespace returns 403 FORBIDDEN when pod list is denied.
	resp, body := doAccessGet(t, s, session, "/api/v1/clusters/fixture/access?namespace=forbidden")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "FORBIDDEN") {
		t.Fatalf("expected 403 FORBIDDEN for forbidden ns, got %d: %s", resp.StatusCode, body)
	}

	// Full apps snapshot.
	resp, body = doAccessGet(t, s, session, "/api/v1/clusters/fixture/access?namespace=apps")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", resp.Header.Get("Cache-Control"))
	}

	var got accessResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("invalid json: %v: %s", err, body)
	}
	if got.Namespace != "apps" || got.AsOf <= 0 {
		t.Fatalf("unexpected header ns=%q asOf=%d", got.Namespace, got.AsOf)
	}
	if got.Sources != (accessSourcesDTO{
		Policies:            "ok",
		RoleBindings:        "ok",
		ClusterRoleBindings: "ok",
		Roles:               "ok",
		ClusterRoles:        "ok",
	}) {
		t.Fatalf("unexpected sources: %+v", got.Sources)
	}

	podByName := map[string]accessPodDTO{}
	for _, p := range got.Pods {
		podByName[p.Name] = p
	}
	fe, ok := podByName["web-frontend-7f98d"]
	if !ok || fe.ServiceAccount != "frontend-sa" || fe.HostNetwork ||
		!slices.Equal(fe.Ingress, []string{"default-deny-ingress"}) ||
		!slices.Equal(fe.Egress, []string{"frontend-egress"}) {
		t.Fatalf("unexpected frontend pod: %+v", fe)
	}
	be, ok := podByName["backend-api-54a8b"]
	if !ok || be.ServiceAccount != "backend-sa" || be.HostNetwork ||
		!slices.Equal(be.Ingress, []string{"allow-backend-ingress", "default-deny-ingress"}) ||
		be.Egress == nil || len(be.Egress) != 0 {
		t.Fatalf("unexpected backend pod: %+v", be)
	}

	policyByName := map[string]accessPolicyDTO{}
	for _, p := range got.Policies {
		policyByName[p.Name] = p
	}
	if len(policyByName) != 3 {
		t.Fatalf("expected 3 policies, got %+v", got.Policies)
	}
	if !strings.Contains(policyByName["allow-backend-ingress"].Selector, "app") ||
		len(policyByName["allow-backend-ingress"].Ingress) != 1 ||
		!slices.Contains(policyByName["allow-backend-ingress"].Ingress[0].Ports, "TCP/8080") {
		t.Fatalf("unexpected allow-backend-ingress policy: %+v", policyByName["allow-backend-ingress"])
	}

	bindingByName := map[string]accessBindingDTO{}
	for _, b := range got.Bindings {
		bindingByName[b.Name] = b
	}
	if len(bindingByName) != 3 {
		t.Fatalf("expected 3 matched bindings (unrelated/other-ns filtered), got %+v", got.Bindings)
	}
	feRB, ok := bindingByName["frontend-config-rb"]
	if !ok || feRB.Kind != "RoleBinding" || feRB.RoleKind != "Role" || !feRB.Resolved ||
		!slices.Equal(feRB.Subjects, []string{"frontend-sa"}) ||
		len(feRB.Rules) != 2 || !slices.Equal(feRB.Rules[0].APIGroups, []string{""}) {
		t.Fatalf("unexpected frontend-config-rb: %+v", feRB)
	}
	beRB, ok := bindingByName["backend-metrics-rb"]
	if !ok || beRB.Kind != "RoleBinding" || beRB.RoleKind != "ClusterRole" || !beRB.Resolved ||
		!slices.Equal(beRB.Subjects, []string{"backend-sa"}) {
		t.Fatalf("unexpected backend-metrics-rb: %+v", beRB)
	}
	for _, rule := range beRB.Rules {
		if len(rule.NonResourceURLs) > 0 {
			t.Fatalf("RoleBinding must not grant nonResourceURLs: %+v", beRB.Rules)
		}
	}
	crb, ok := bindingByName["apps-serviceaccounts-view"]
	if !ok || crb.Kind != "ClusterRoleBinding" || !crb.Resolved ||
		!slices.Equal(crb.Subjects, []string{"backend-sa", "frontend-sa"}) {
		t.Fatalf("unexpected apps-serviceaccounts-view: %+v", crb)
	}

	// Verify no unrelated objects or raw metadata leak.
	text := string(body)
	for _, leaked := range []string{
		"unrelated-rb",
		"unrelated-crb",
		"unrelated-role",
		"unrelated-cluster-role",
		"default-group-rb",
		"pod-uid-",
		"netpol-uid-",
		"ghcr.io/nodus/",
	} {
		if strings.Contains(text, leaked) {
			t.Fatalf("access response leaked %q: %s", leaked, text)
		}
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}
