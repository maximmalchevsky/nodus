package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/httpapi"
	"nodus/internal/kube"
	"nodus/internal/security"
	"nodus/internal/storage"
)

func setupTestApp(t *testing.T) (*httpapi.Server, *fixture.FakeK8sServer, func()) {
	t.Helper()
	tempDir := t.TempDir()

	dbPath := filepath.Join(tempDir, "test-nodus.db")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open sqlite failed: %v", err)
	}

	vault, err := kube.NewVault(filepath.Join(tempDir, "creds"))
	if err != nil {
		t.Fatalf("NewVault failed: %v", err)
	}

	fakeK8s, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatalf("NewFakeK8sServer failed: %v", err)
	}

	registry := clusters.NewRegistry(vault)
	sessions := security.NewSessionManager(time.Hour)
	importMgr := httpapi.NewImportManager()

	guard := security.NewSecurityGuard(security.GuardConfig{
		AllowedHosts:   []string{"localhost", "127.0.0.1", "example.com"},
		AllowedOrigins: []string{"http://localhost:5173", "http://127.0.0.1:8080", "http://localhost:8080"},
		Sessions:       sessions,
		IsSecureCookie: false,
	})

	server, err := httpapi.NewServer(httpapi.ServerConfig{
		Store:          store,
		Vault:          vault,
		Registry:       registry,
		Sessions:       sessions,
		ImportMgr:      importMgr,
		SecurityGuard:  guard,
		Mounts:         nil,
		IsSecureCookie: false,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	cleanup := func() {
		fakeK8s.Close()
		registry.Close()
		sessions.Close()
		importMgr.Close()
		_ = store.Close()
	}

	return server, fakeK8s, cleanup
}

func TestHealthAndReady(t *testing.T) {
	server, _, cleanup := setupTestApp(t)
	defer cleanup()

	// Health
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	resp, err := server.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	// Ready
	reqReady := httptest.NewRequest(http.MethodGet, "/api/v1/ready", nil)
	respReady, err := server.App().Test(reqReady)
	if err != nil {
		t.Fatal(err)
	}
	if respReady.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", respReady.StatusCode)
	}
}

func TestSessionAndCSRFProtection(t *testing.T) {
	server, _, cleanup := setupTestApp(t)
	defer cleanup()

	// 1. Get Session
	req := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	resp, err := server.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Extract cookie and csrf token
	cookies := resp.Cookies()
	var sessionCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == security.SessionCookieName {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatalf("expected nodus_session cookie")
	}

	var sessionBody struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sessionBody)
	if sessionBody.CSRFToken == "" {
		t.Fatalf("expected non-empty csrfToken")
	}

	// 2. Unsafe request without CSRF -> should be 403 Forbidden
	reqSettings := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"theme":"dark","density":"compact"}`))
	reqSettings.Header.Set("Content-Type", "application/json")
	respSettings, err := server.App().Test(reqSettings)
	if err != nil {
		t.Fatal(err)
	}
	if respSettings.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 without CSRF/session, got %d", respSettings.StatusCode)
	}

	// 3. Unsafe request with cross-site Sec-Fetch-Site -> should be 403
	reqCross := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"theme":"dark","density":"compact"}`))
	reqCross.Header.Set("Content-Type", "application/json")
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCross.AddCookie(sessionCookie)
	reqCross.Header.Set("X-CSRF-Token", sessionBody.CSRFToken)
	respCross, err := server.App().Test(reqCross)
	if err != nil {
		t.Fatal(err)
	}
	if respCross.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for cross-site, got %d", respCross.StatusCode)
	}

	// 4. Valid PUT /api/v1/settings
	reqValid := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"theme":"dark","density":"compact"}`))
	reqValid.Header.Set("Content-Type", "application/json")
	reqValid.Header.Set("Origin", "http://localhost:5173")
	reqValid.AddCookie(sessionCookie)
	reqValid.Header.Set("X-CSRF-Token", sessionBody.CSRFToken)
	respValid, err := server.App().Test(reqValid)
	if err != nil {
		t.Fatal(err)
	}
	if respValid.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(respValid.Body)
		t.Fatalf("expected 200, got %d: %s", respValid.StatusCode, string(body))
	}

	// 5. Verify GET /api/v1/settings returns updated values
	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	respGet, err := server.App().Test(reqGet)
	if err != nil {
		t.Fatal(err)
	}
	var savedSettings struct {
		Theme   string `json:"theme"`
		Density string `json:"density"`
	}
	_ = json.NewDecoder(respGet.Body).Decode(&savedSettings)
	if savedSettings.Theme != "dark" || savedSettings.Density != "compact" {
		t.Errorf("unexpected saved settings: %+v", savedSettings)
	}
}

func TestFullClusterLifecycleAndResourceReading(t *testing.T) {
	server, fakeK8s, cleanup := setupTestApp(t)
	defer cleanup()

	// 1. Establish session
	sessReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	sessResp, err := server.App().Test(sessReq)
	if err != nil {
		t.Fatal(err)
	}
	var sessData struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(sessResp.Body).Decode(&sessData)
	sessionCookie := sessResp.Cookies()[0]

	// 2. Upload kubeconfig
	kubeconfigBytes, err := fakeK8s.GenerateKubeconfig("nodus-fixture")
	if err != nil {
		t.Fatal(err)
	}

	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports/upload", bytes.NewReader(kubeconfigBytes))
	upReq.Header.Set("Content-Type", "application/yaml")
	upReq.Header.Set("Origin", "http://localhost:5173")
	upReq.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	upReq.AddCookie(sessionCookie)

	upResp, err := server.App().Test(upReq)
	if err != nil {
		t.Fatal(err)
	}
	if upResp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(upResp.Body)
		t.Fatalf("expected 201 upload, got %d: %s", upResp.StatusCode, string(body))
	}

	var preview httpapi.ImportPreview
	_ = json.NewDecoder(upResp.Body).Decode(&preview)
	if preview.ID == "" || len(preview.Contexts) != 1 {
		t.Fatalf("unexpected import preview: %+v", preview)
	}
	if !preview.Contexts[0].Supported || preview.Contexts[0].Name != "nodus-fixture" {
		t.Fatalf("expected supported nodus-fixture context: %+v", preview.Contexts[0])
	}

	// 3. Commit import
	commitBody := `{"context":"nodus-fixture","displayName":"Test Cluster","confirmInsecureTLS":false}`
	comReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+preview.ID+"/commit", strings.NewReader(commitBody))
	comReq.Header.Set("Content-Type", "application/json")
	comReq.Header.Set("Origin", "http://localhost:5173")
	comReq.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq.AddCookie(sessionCookie)

	comResp, err := server.App().Test(comReq)
	if err != nil {
		t.Fatal(err)
	}
	if comResp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(comResp.Body)
		t.Fatalf("expected 201 commit, got %d: %s", comResp.StatusCode, string(body))
	}

	var comData struct {
		Cluster clusters.ClusterSummary `json:"cluster"`
	}
	_ = json.NewDecoder(comResp.Body).Decode(&comData)
	clusterID := comData.Cluster.ID
	if clusterID == "" {
		t.Fatalf("expected non-empty cluster id")
	}

	if comData.Cluster.Version != "v1.36.0" {
		t.Fatalf("missing fixture version %q", comData.Cluster.Version)
	}

	// 4. List clusters
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters", nil)
	listResp, err := server.App().Test(listReq)
	if err != nil {
		t.Fatal(err)
	}
	var listData struct {
		Items []clusters.ClusterSummary `json:"items"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listData)
	if len(listData.Items) != 1 || listData.Items[0].ID != clusterID || listData.Items[0].Version != comData.Cluster.Version {
		t.Fatalf("expected 1 cluster in list, got %+v", listData)
	}

	// 5. Read Namespaces
	nsReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/namespaces", nil)
	nsResp, err := server.App().Test(nsReq)
	if err != nil {
		t.Fatal(err)
	}
	if nsResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(nsResp.Body)
		t.Fatalf("expected 200 namespaces, got %d: %s", nsResp.StatusCode, string(body))
	}
	var nsData struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(nsResp.Body).Decode(&nsData)
	if len(nsData.Items) != 4 {
		t.Errorf("expected 4 namespaces, got %d", len(nsData.Items))
	}

	// 5b. Verify RBAC 403 behavior in forbidden namespace
	forbiddenReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods?namespace=forbidden", nil)
	forbiddenResp, err := server.App().Test(forbiddenReq)
	if err != nil {
		t.Fatal(err)
	}
	if forbiddenResp.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for forbidden namespace pods, got %d", forbiddenResp.StatusCode)
	}

	// 6. Read Nodes
	nodesReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/nodes", nil)
	nodesResp, err := server.App().Test(nodesReq)
	if err != nil {
		t.Fatal(err)
	}
	if nodesResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 nodes, got %d", nodesResp.StatusCode)
	}
	var nodesData struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(nodesResp.Body).Decode(&nodesData)
	if len(nodesData.Items) != 2 {
		t.Errorf("expected 2 nodes, got %d", len(nodesData.Items))
	}

	// 7. Read Pods in namespace 'apps'
	podsReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods?namespace=apps", nil)
	podsResp, err := server.App().Test(podsReq)
	if err != nil {
		t.Fatal(err)
	}
	if podsResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 pods, got %d", podsResp.StatusCode)
	}
	var podsData struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(podsResp.Body).Decode(&podsData)
	if len(podsData.Items) != 2 {
		t.Errorf("expected 2 pods in apps namespace, got %d", len(podsData.Items))
	}

	// 8. Read Single Pod
	podReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods/apps/web-frontend-7f98d", nil)
	podResp, err := server.App().Test(podReq)
	if err != nil {
		t.Fatal(err)
	}
	if podResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 single pod, got %d", podResp.StatusCode)
	}

	// 9. Read Pod YAML
	yamlReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods/apps/web-frontend-7f98d/yaml", nil)
	yamlResp, err := server.App().Test(yamlReq)
	if err != nil {
		t.Fatal(err)
	}
	if yamlResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 pod yaml, got %d", yamlResp.StatusCode)
	}
	contentType := yamlResp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "application/yaml") {
		t.Errorf("expected application/yaml content-type, got %s", contentType)
	}
	yamlBody, _ := io.ReadAll(yamlResp.Body)
	if !strings.Contains(string(yamlBody), "kind: Pod") || !strings.Contains(string(yamlBody), "apiVersion: v1") {
		t.Errorf("expected clean Kubernetes pod YAML, got:\n%s", string(yamlBody))
	}

	// 10. Delete Cluster
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/clusters/"+clusterID, nil)
	delReq.Header.Set("Origin", "http://localhost:5173")
	delReq.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	delReq.AddCookie(sessionCookie)
	delResp, err := server.App().Test(delReq)
	if err != nil {
		t.Fatal(err)
	}
	if delResp.StatusCode != http.StatusNoContent {
		t.Errorf("expected 204 no content, got %d", delResp.StatusCode)
	}

	// Verify deleted
	getDelReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID, nil)
	getDelResp, err := server.App().Test(getDelReq)
	if err != nil {
		t.Fatal(err)
	}
	if getDelResp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 after delete, got %d", getDelResp.StatusCode)
	}
}

func TestRouting404AndSPA(t *testing.T) {
	server, _, cleanup := setupTestApp(t)
	defer cleanup()

	// 1. Unknown API route MUST return JSON 404
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/non-existent-route", nil)
	apiResp, err := server.App().Test(apiReq)
	if err != nil {
		t.Fatal(err)
	}
	if apiResp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for unknown API, got %d", apiResp.StatusCode)
	}
	var errResp security.APIErrorResponse
	if err := json.NewDecoder(apiResp.Body).Decode(&errResp); err != nil {
		t.Fatalf("expected JSON error response, got error: %v", err)
	}
	if errResp.Error.Code != security.ErrCodeNotFound {
		t.Errorf("expected NOT_FOUND code, got %s", errResp.Error.Code)
	}

	// 2. Missing static asset MUST return 404, NEVER SPA HTML
	assetReq := httptest.NewRequest(http.MethodGet, "/_app/immutable/missing.js", nil)
	assetResp, err := server.App().Test(assetReq)
	if err != nil {
		t.Fatal(err)
	}
	if assetResp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for missing asset, got %d", assetResp.StatusCode)
	}
	assetBody, _ := io.ReadAll(assetResp.Body)
	if strings.Contains(string(assetBody), "<html") {
		t.Errorf("missing asset must never return HTML SPA, got: %s", string(assetBody))
	}

	// 3. UI Navigation route returns 200.html SPA
	uiReq := httptest.NewRequest(http.MethodGet, "/clusters/add", nil)
	uiResp, err := server.App().Test(uiReq)
	if err != nil {
		t.Fatal(err)
	}
	if uiResp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 for UI route, got %d", uiResp.StatusCode)
	}
	uiBody, _ := io.ReadAll(uiResp.Body)
	if !strings.Contains(string(uiBody), "<html") {
		t.Errorf("expected HTML SPA page, got: %s", string(uiBody))
	}
}

func TestWebAppIcons(t *testing.T) {
	server, _, cleanup := setupTestApp(t)
	defer cleanup()

	getAsset := func(url, wantType string) []byte {
		t.Helper()
		resp, err := server.App().Test(httptest.NewRequest(http.MethodGet, url, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if got := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || got != wantType {
			t.Fatalf("%s: got %d %q, want 200 %q", url, resp.StatusCode, got, wantType)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil || len(body) == 0 {
			t.Fatalf("%s: empty or unreadable asset: %v", url, err)
		}
		return body
	}

	getAsset("/favicon.svg", "image/svg+xml")
	getAsset("/favicon.ico", "image/x-icon")
	getAsset("/apple-touch-icon.png", "image/png")
	var manifest struct {
		Icons []struct{ Src, Type string }
	}
	if err := json.Unmarshal(getAsset("/site.webmanifest", "application/manifest+json"), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Icons) == 0 {
		t.Fatal("web manifest has no icons")
	}
	for _, icon := range manifest.Icons {
		getAsset(icon.Src, icon.Type)
	}
}

func TestDiscoveryDeepLinksWithDotsServeSPA(t *testing.T) {
	server, _, cleanup := setupTestApp(t)
	defer cleanup()
	for _, route := range []string{
		"/c/fixture/api/recovery.test/v1/expiring",
		"/c/fixture/api/apiextensions.k8s.io/v1/customresourcedefinitions/_cluster/widgets.example.test?tab=yaml",
	} {
		resp, err := server.App().Test(httptest.NewRequest(http.MethodGet, route, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: expected SPA HTML, got %d %s", route, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}

func TestCommitInsecureTLSRetryPreservesPreview(t *testing.T) {
	server, _, cleanup := setupTestApp(t)
	defer cleanup()

	// 1. Session
	sessReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	sessResp, err := server.App().Test(sessReq)
	if err != nil {
		t.Fatal(err)
	}
	var sessData struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(sessResp.Body).Decode(&sessData)
	sessionCookie := sessResp.Cookies()[0]

	// 2. Upload kubeconfig with insecure-skip-tls-verify: true
	insecureKubeconfig := `
apiVersion: v1
kind: Config
clusters:
- name: test-insecure-cluster
  cluster:
    server: https://127.0.0.1:6443
    insecure-skip-tls-verify: true
users:
- name: test-user
  user:
    token: sample-token
contexts:
- name: insecure-ctx
  context:
    cluster: test-insecure-cluster
    user: test-user
current-context: insecure-ctx
`
	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports/upload", strings.NewReader(insecureKubeconfig))
	upReq.Header.Set("Content-Type", "application/yaml")
	upReq.Header.Set("Origin", "http://localhost:5173")
	upReq.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	upReq.AddCookie(sessionCookie)

	upResp, err := server.App().Test(upReq)
	if err != nil {
		t.Fatal(err)
	}
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 upload, got %d", upResp.StatusCode)
	}
	var preview httpapi.ImportPreview
	_ = json.NewDecoder(upResp.Body).Decode(&preview)

	// 3. Commit with confirmInsecureTLS: false -> MUST fail with 400 INSECURE_TLS_CONFIRMATION_REQUIRED
	comReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+preview.ID+"/commit", strings.NewReader(`{"context":"insecure-ctx","displayName":"Insecure Cluster","confirmInsecureTLS":false}`))
	comReq1.Header.Set("Content-Type", "application/json")
	comReq1.Header.Set("Origin", "http://localhost:5173")
	comReq1.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq1.AddCookie(sessionCookie)

	comResp1, err := server.App().Test(comReq1)
	if err != nil {
		t.Fatal(err)
	}
	if comResp1.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when unconfirmed, got %d", comResp1.StatusCode)
	}
	var errResp security.APIErrorResponse
	_ = json.NewDecoder(comResp1.Body).Decode(&errResp)
	if errResp.Error.Code != security.ErrCodeInsecureTLSConfirmationReq {
		t.Errorf("expected INSECURE_TLS_CONFIRMATION_REQUIRED, got %s", errResp.Error.Code)
	}

	// 4. Retry commit with confirmInsecureTLS: true on the SAME preview ID -> MUST succeed (preview wasn't prematurely deleted)
	comReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+preview.ID+"/commit", strings.NewReader(`{"context":"insecure-ctx","displayName":"Insecure Cluster","confirmInsecureTLS":true}`))
	comReq2.Header.Set("Content-Type", "application/json")
	comReq2.Header.Set("Origin", "http://localhost:5173")
	comReq2.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq2.AddCookie(sessionCookie)

	comResp2, err := server.App().Test(comReq2)
	if err != nil {
		t.Fatal(err)
	}
	if comResp2.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(comResp2.Body)
		t.Fatalf("expected 201 on confirmed retry, got %d: %s", comResp2.StatusCode, string(body))
	}
}

func TestRESTErrorClassificationTLSErrorAndUnreachable(t *testing.T) {
	server, fakeK8s, cleanup := setupTestApp(t)
	defer cleanup()

	// 1. Establish session
	sessReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	sessResp, err := server.App().Test(sessReq)
	if err != nil {
		t.Fatal(err)
	}
	var sessData struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(sessResp.Body).Decode(&sessData)
	sessionCookie := sessResp.Cookies()[0]

	// 2. Test TLS_ERROR: kubeconfig with deliberately wrong tls-server-name
	baseKubeconfig, err := fakeK8s.GenerateKubeconfig("tls-err-ctx")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := clientcmd.Load(baseKubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Clusters["nodus-fixture-cluster"].TLSServerName = "deliberately-wrong.invalid"
	wrongTLSBytes, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatal(err)
	}

	upReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/upload", bytes.NewReader(wrongTLSBytes))
	upReq1.Header.Set("Content-Type", "application/yaml")
	upReq1.Header.Set("Origin", "http://localhost:5173")
	upReq1.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	upReq1.AddCookie(sessionCookie)
	upResp1, err := server.App().Test(upReq1)
	if err != nil || upResp1.StatusCode != http.StatusCreated {
		t.Fatalf("upload wrong TLS kubeconfig failed: %v", err)
	}
	var prev1 httpapi.ImportPreview
	_ = json.NewDecoder(upResp1.Body).Decode(&prev1)

	comReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+prev1.ID+"/commit", strings.NewReader(`{"context":"tls-err-ctx","displayName":"Wrong TLS Cluster"}`))
	comReq1.Header.Set("Content-Type", "application/json")
	comReq1.Header.Set("Origin", "http://localhost:5173")
	comReq1.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq1.AddCookie(sessionCookie)
	comResp1, err := server.App().Test(comReq1)
	if err != nil || comResp1.StatusCode != http.StatusCreated {
		t.Fatalf("commit wrong TLS cluster failed: %v", err)
	}
	var comData1 struct {
		Cluster clusters.ClusterSummary `json:"cluster"`
	}
	_ = json.NewDecoder(comResp1.Body).Decode(&comData1)

	// Query resources/pods on cluster with invalid tls-server-name -> MUST return 502 with TLS_ERROR
	podsReq1 := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+comData1.Cluster.ID+"/resources/pods?namespace=apps", nil)
	podsResp1, err := server.App().Test(podsReq1)
	if err != nil {
		t.Fatal(err)
	}
	if podsResp1.StatusCode != http.StatusBadGateway {
		t.Errorf("expected 502 Bad Gateway for TLS error, got %d", podsResp1.StatusCode)
	}
	var errResp1 security.APIErrorResponse
	_ = json.NewDecoder(podsResp1.Body).Decode(&errResp1)
	if errResp1.Error.Code != security.ErrCodeTLSError {
		t.Errorf("expected error code TLS_ERROR, got %s (msg: %s)", errResp1.Error.Code, errResp1.Error.Message)
	}

	// 3. Test UNREACHABLE: connection refused endpoint
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedAddr := ln.Addr().String()
	_ = ln.Close() // immediately closed so port refuses connection

	refusedKubeconfig := fmt.Sprintf(`
apiVersion: v1
kind: Config
clusters:
- name: refused-cluster
  cluster:
    server: https://%s
    insecure-skip-tls-verify: true
users:
- name: refused-user
  user:
    token: sample-token
contexts:
- name: refused-ctx
  context:
    cluster: refused-cluster
    user: refused-user
current-context: refused-ctx
`, refusedAddr)

	upReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/upload", strings.NewReader(refusedKubeconfig))
	upReq2.Header.Set("Content-Type", "application/yaml")
	upReq2.Header.Set("Origin", "http://localhost:5173")
	upReq2.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	upReq2.AddCookie(sessionCookie)
	upResp2, err := server.App().Test(upReq2)
	if err != nil || upResp2.StatusCode != http.StatusCreated {
		t.Fatalf("upload refused kubeconfig failed: %v", err)
	}
	var prev2 httpapi.ImportPreview
	_ = json.NewDecoder(upResp2.Body).Decode(&prev2)

	comReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+prev2.ID+"/commit", strings.NewReader(`{"context":"refused-ctx","displayName":"Refused Cluster","confirmInsecureTLS":true}`))
	comReq2.Header.Set("Content-Type", "application/json")
	comReq2.Header.Set("Origin", "http://localhost:5173")
	comReq2.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq2.AddCookie(sessionCookie)
	comResp2, err := server.App().Test(comReq2)
	if err != nil || comResp2.StatusCode != http.StatusCreated {
		t.Fatalf("commit refused cluster failed: %v", err)
	}
	var comData2 struct {
		Cluster clusters.ClusterSummary `json:"cluster"`
	}
	_ = json.NewDecoder(comResp2.Body).Decode(&comData2)

	// Query resources/pods on unreachable cluster -> MUST return 502 with UNREACHABLE
	podsReq2 := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+comData2.Cluster.ID+"/resources/pods?namespace=apps", nil)
	podsResp2, err := server.App().Test(podsReq2)
	if err != nil {
		t.Fatal(err)
	}
	if podsResp2.StatusCode != http.StatusBadGateway {
		t.Errorf("expected 502 Bad Gateway for unreachable error, got %d", podsResp2.StatusCode)
	}
	var errResp2 security.APIErrorResponse
	_ = json.NewDecoder(podsResp2.Body).Decode(&errResp2)
	if errResp2.Error.Code != security.ErrCodeUnreachable {
		t.Errorf("expected error code UNREACHABLE, got %s (msg: %s)", errResp2.Error.Code, errResp2.Error.Message)
	}

	// 4. Verify working connection remains readable
	validBytes, err := fakeK8s.GenerateKubeconfig("valid-ctx")
	if err != nil {
		t.Fatal(err)
	}
	upReq3 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/upload", bytes.NewReader(validBytes))
	upReq3.Header.Set("Content-Type", "application/yaml")
	upReq3.Header.Set("Origin", "http://localhost:5173")
	upReq3.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	upReq3.AddCookie(sessionCookie)
	upResp3, err := server.App().Test(upReq3)
	if err != nil || upResp3.StatusCode != http.StatusCreated {
		t.Fatalf("upload valid kubeconfig failed: %v", err)
	}
	var prev3 httpapi.ImportPreview
	_ = json.NewDecoder(upResp3.Body).Decode(&prev3)

	comReq3 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+prev3.ID+"/commit", strings.NewReader(`{"context":"valid-ctx","displayName":"Valid Cluster"}`))
	comReq3.Header.Set("Content-Type", "application/json")
	comReq3.Header.Set("Origin", "http://localhost:5173")
	comReq3.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq3.AddCookie(sessionCookie)
	comResp3, err := server.App().Test(comReq3)
	if err != nil || comResp3.StatusCode != http.StatusCreated {
		t.Fatalf("commit valid cluster failed: %v", err)
	}
	var comData3 struct {
		Cluster clusters.ClusterSummary `json:"cluster"`
	}
	_ = json.NewDecoder(comResp3.Body).Decode(&comData3)

	podsReq3 := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+comData3.Cluster.ID+"/resources/pods?namespace=apps", nil)
	podsResp3, err := server.App().Test(podsReq3)
	if err != nil {
		t.Fatal(err)
	}
	if podsResp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for working cluster, got %d", podsResp3.StatusCode)
	}
	var podsData3 struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(podsResp3.Body).Decode(&podsData3)
	if len(podsData3.Items) != 2 {
		t.Errorf("expected 2 pods from working cluster, got %d", len(podsData3.Items))
	}
}
