package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func registerTestCluster(t *testing.T, app *fiber.App, fakeK8s interface {
	GenerateKubeconfig(contextName string, customServerURL ...string) ([]byte, error)
}) (string, string, *http.Cookie) {
	t.Helper()

	// 1. Session
	sessReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	sessResp, err := app.Test(sessReq)
	if err != nil {
		t.Fatal(err)
	}
	var sessData struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(sessResp.Body).Decode(&sessData)
	sessionCookie := sessResp.Cookies()[0]

	// 2. Kubeconfig
	kubeconfigBytes, err := fakeK8s.GenerateKubeconfig("test-ctx")
	if err != nil {
		t.Fatal(err)
	}

	// 3. Upload
	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports/upload", bytes.NewReader(kubeconfigBytes))
	upReq.Header.Set("Content-Type", "application/yaml")
	upReq.Header.Set("Origin", "http://localhost:5173")
	upReq.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	upReq.AddCookie(sessionCookie)

	upResp, err := app.Test(upReq)
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&preview)

	// 4. Commit
	commitBody := `{"context":"test-ctx","displayName":"TestCluster"}`
	comReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+preview.ID+"/commit", strings.NewReader(commitBody))
	comReq.Header.Set("Content-Type", "application/json")
	comReq.Header.Set("Origin", "http://localhost:5173")
	comReq.Header.Set("X-CSRF-Token", sessData.CSRFToken)
	comReq.AddCookie(sessionCookie)

	comResp, err := app.Test(comReq)
	if err != nil {
		t.Fatal(err)
	}
	var comData struct {
		Cluster clusters.ClusterSummary `json:"cluster"`
	}
	_ = json.NewDecoder(comResp.Body).Decode(&comData)

	return comData.Cluster.ID, sessData.CSRFToken, sessionCookie
}

func TestCanonical17ResourcesListingAndDetail(t *testing.T) {
	server, fakeK8s, cleanup := setupTestApp(t)
	defer cleanup()

	clusterID, _, _ := registerTestCluster(t, server.App(), fakeK8s)

	// All 17 canonical kinds per contract:
	canonicalKinds := []struct {
		key        string
		scope      string // "cluster" or "namespaced"
		sampleName string
		expectedNs string
	}{
		// Core v1 - Cluster
		{key: "nodes", scope: "cluster", sampleName: "node-worker-1", expectedNs: ""},
		{key: "namespaces", scope: "cluster", sampleName: "apps", expectedNs: ""},
		{key: "persistentvolumes", scope: "cluster", sampleName: "pv-data-01", expectedNs: ""},

		// Core v1 - Namespaced
		{key: "pods", scope: "namespaced", sampleName: "web-frontend-7f98d", expectedNs: "apps"},
		{key: "events", scope: "namespaced", sampleName: "web-frontend-started", expectedNs: "apps"},
		{key: "services", scope: "namespaced", sampleName: "web-service", expectedNs: "apps"},
		{key: "configmaps", scope: "namespaced", sampleName: "app-config", expectedNs: "apps"},
		{key: "secrets", scope: "namespaced", sampleName: "app-secrets", expectedNs: "apps"},
		{key: "persistentvolumeclaims", scope: "namespaced", sampleName: "data-pvc", expectedNs: "apps"},

		// Apps v1 - Namespaced
		{key: "deployments", scope: "namespaced", sampleName: "web-frontend", expectedNs: "apps"},
		{key: "replicasets", scope: "namespaced", sampleName: "web-frontend-7f98d", expectedNs: "apps"},
		{key: "statefulsets", scope: "namespaced", sampleName: "db-cluster", expectedNs: "apps"},
		{key: "daemonsets", scope: "namespaced", sampleName: "node-exporter", expectedNs: "kube-system"},

		// Batch v1 - Namespaced
		{key: "jobs", scope: "namespaced", sampleName: "db-migrate", expectedNs: "apps"},
		{key: "cronjobs", scope: "namespaced", sampleName: "backup-nightly", expectedNs: "apps"},

		// Networking v1 - Namespaced
		{key: "ingresses", scope: "namespaced", sampleName: "web-ingress", expectedNs: "apps"},
		{key: "networkpolicies", scope: "namespaced", sampleName: "default-deny-ingress", expectedNs: "apps"},
	}

	for _, cKind := range canonicalKinds {
		t.Run(cKind.key+"_list_and_get", func(t *testing.T) {
			// 1. List
			listPath := fmt.Sprintf("/api/v1/clusters/%s/resources/%s", clusterID, cKind.key)
			if cKind.scope == "namespaced" {
				listPath += "?namespace=*"
			}
			req := httptest.NewRequest(http.MethodGet, listPath, nil)
			resp, err := server.App().Test(req)
			if err != nil {
				t.Fatalf("List %s failed: %v", cKind.key, err)
			}
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("List %s expected 200, got %d: %s", cKind.key, resp.StatusCode, string(body))
			}

			var listData struct {
				Items           []map[string]any `json:"items"`
				ResourceVersion string           `json:"resourceVersion"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&listData); err != nil {
				t.Fatalf("decode list %s: %v", cKind.key, err)
			}
			if len(listData.Items) == 0 {
				t.Fatalf("expected non-empty items for %s", cKind.key)
			}
			if listData.ResourceVersion == "" {
				t.Errorf("expected non-empty resourceVersion for %s", cKind.key)
			}

			// Verify TypeMeta and absence of managedFields
			firstItem := listData.Items[0]
			if firstItem["kind"] == nil || firstItem["apiVersion"] == nil {
				t.Errorf("item missing TypeMeta for %s: %+v", cKind.key, firstItem)
			}
			if md, ok := firstItem["metadata"].(map[string]any); ok {
				if md["managedFields"] != nil {
					t.Errorf("managedFields not stripped for %s: %+v", cKind.key, md["managedFields"])
				}
			}

			// 2. Get Single Resource
			nsParam := cKind.expectedNs
			if cKind.scope == "cluster" {
				nsParam = "_cluster"
			}
			getPath := fmt.Sprintf("/api/v1/clusters/%s/resources/%s/%s/%s", clusterID, cKind.key, nsParam, cKind.sampleName)
			getReq := httptest.NewRequest(http.MethodGet, getPath, nil)
			getResp, err := server.App().Test(getReq)
			if err != nil {
				t.Fatalf("Get %s failed: %v", cKind.key, err)
			}
			if getResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(getResp.Body)
				t.Fatalf("Get %s expected 200, got %d: %s", cKind.key, getResp.StatusCode, string(body))
			}

			var getData struct {
				Item map[string]any `json:"item"`
			}
			if err := json.NewDecoder(getResp.Body).Decode(&getData); err != nil {
				t.Fatalf("decode get %s: %v", cKind.key, err)
			}
			if getData.Item["kind"] == nil {
				t.Errorf("Get %s item missing kind", cKind.key)
			}

			// 3. Get YAML
			yamlPath := getPath + "/yaml"
			yamlReq := httptest.NewRequest(http.MethodGet, yamlPath, nil)
			yamlResp, err := server.App().Test(yamlReq)
			if err != nil {
				t.Fatalf("Get YAML %s failed: %v", cKind.key, err)
			}
			if yamlResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(yamlResp.Body)
				t.Fatalf("Get YAML %s expected 200, got %d: %s", cKind.key, yamlResp.StatusCode, string(body))
			}
			if !strings.Contains(yamlResp.Header.Get("Content-Type"), "application/yaml") {
				t.Errorf("expected application/yaml, got %s", yamlResp.Header.Get("Content-Type"))
			}
		})
	}

	// Verify Kubernetes received ONLY read-only GET/HEAD requests: NO mutations!
	if mutCount := fakeK8s.MutationCount(); mutCount != 0 {
		t.Fatalf("expected 0 Kubernetes mutation requests, got %d", mutCount)
	}
}

func TestUnknownKindAndInvalidScope(t *testing.T) {
	server, fakeK8s, cleanup := setupTestApp(t)
	defer cleanup()

	clusterID, _, _ := registerTestCluster(t, server.App(), fakeK8s)

	// 1. Unknown kind returns 400 INVALID_REQUEST
	unknownReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/unknowncrds", nil)
	unknownResp, err := server.App().Test(unknownReq)
	if err != nil {
		t.Fatal(err)
	}
	if unknownResp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for unknown kind, got %d", unknownResp.StatusCode)
	}
	var errResp map[string]any
	_ = json.NewDecoder(unknownResp.Body).Decode(&errResp)
	errDetail := errResp["error"].(map[string]any)
	if errDetail["code"] != "INVALID_REQUEST" {
		t.Errorf("expected INVALID_REQUEST, got %v", errDetail["code"])
	}

	// 2. Cluster-scoped resource with namespace query returns 400
	invalidScopeReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/nodes?namespace=apps", nil)
	invalidScopeResp, err := server.App().Test(invalidScopeReq)
	if err != nil {
		t.Fatal(err)
	}
	if invalidScopeResp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for cluster-scoped resource with namespace, got %d", invalidScopeResp.StatusCode)
	}

	// 3. Namespaced get with _cluster scope returns 400
	invalidGetScope := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods/_cluster/some-pod", nil)
	invalidGetResp, err := server.App().Test(invalidGetScope)
	if err != nil {
		t.Fatal(err)
	}
	if invalidGetResp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for namespaced get with _cluster, got %d", invalidGetResp.StatusCode)
	}
}

func TestSecretContractStrictRedactionAndCanary(t *testing.T) {
	server, fakeK8s, cleanup := setupTestApp(t)
	defer cleanup()

	clusterID, csrfToken, sessionCookie := registerTestCluster(t, server.App(), fakeK8s)

	// 1. List Secrets: Ensure canary plain, base64 and last-applied annotations are absent
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/secrets?namespace=apps", nil)
	listResp, err := server.App().Test(listReq)
	if err != nil {
		t.Fatal(err)
	}
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 list secrets, got %d", listResp.StatusCode)
	}
	listBodyBytes, _ := io.ReadAll(listResp.Body)
	listStr := string(listBodyBytes)

	// Check absence of all canaries
	canaries := []string{
		"canary-plaintext-secret-token",
		"canary-last-applied-annotation-value",
		"canary-annotation-leak",
		"canary-db-password-string-data",
	}
	for _, c := range canaries {
		if strings.Contains(listStr, c) {
			t.Fatalf("LEAK in Secret list: found %q in payload: %s", c, listStr)
		}
	}

	var listData struct {
		Items []struct {
			APIVersion string         `json:"apiVersion"`
			Kind       string         `json:"kind"`
			Metadata   map[string]any `json:"metadata"`
			Type       string         `json:"type"`
			DataKeys   []string       `json:"dataKeys"`
			Redacted   bool           `json:"redacted"`
		} `json:"items"`
	}
	if err := json.Unmarshal(listBodyBytes, &listData); err != nil {
		t.Fatalf("unmarshal secrets list: %v", err)
	}
	if len(listData.Items) != 1 {
		t.Fatalf("expected 1 secret, got %d", len(listData.Items))
	}
	secItem := listData.Items[0]
	if !secItem.Redacted {
		t.Errorf("expected redacted: true")
	}
	// Check sorted dataKeys
	expectedKeys := []string{"api-key", "binary.dat", "db-password"}
	if len(secItem.DataKeys) != len(expectedKeys) {
		t.Fatalf("expected dataKeys %v, got %v", expectedKeys, secItem.DataKeys)
	}
	for i, k := range expectedKeys {
		if secItem.DataKeys[i] != k {
			t.Errorf("key %d: expected %s, got %s", i, k, secItem.DataKeys[i])
		}
	}
	// Verify annotations are completely stripped from metadata
	if secItem.Metadata["annotations"] != nil {
		t.Errorf("metadata annotations not stripped from Secret view: %+v", secItem.Metadata["annotations"])
	}

	// 2. Secret YAML representation
	yamlReq := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/yaml", nil)
	yamlResp, err := server.App().Test(yamlReq)
	if err != nil {
		t.Fatal(err)
	}
	yamlBytes, _ := io.ReadAll(yamlResp.Body)
	yamlStr := string(yamlBytes)

	for _, c := range canaries {
		if strings.Contains(yamlStr, c) {
			t.Fatalf("LEAK in Secret YAML: found %q in YAML:\n%s", c, yamlStr)
		}
	}
	if !strings.Contains(yamlStr, "# Sanitized Secret manifest") {
		t.Errorf("expected sanitization comment in Secret YAML:\n%s", yamlStr)
	}
	if strings.Contains(yamlStr, "dataKeys:") || strings.Contains(yamlStr, "redacted:") {
		t.Errorf("Secret YAML must NOT serialize internal view fields dataKeys/redacted:\n%s", yamlStr)
	}

	// 3. Reveal Endpoint Security & Contract
	// 3a. Missing CSRF / Origin rejection
	badRevealReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"api-key","uid":"sec-uid-01","resourceVersion":"701","confirm":true}`))
	badRevealReq.Header.Set("Content-Type", "application/json")
	// No origin, no csrf token
	badRevealResp, err := server.App().Test(badRevealReq)
	if err != nil {
		t.Fatal(err)
	}
	if badRevealResp.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 when CSRF/Origin missing, got %d", badRevealResp.StatusCode)
	}

	// 3a-1. Regression test: Missing Origin header with VALID session + CSRF token must still be rejected (403 Forbidden)
	noOriginReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"api-key","uid":"sec-uid-01","resourceVersion":"701","confirm":true}`))
	noOriginReq.Header.Set("Content-Type", "application/json")
	noOriginReq.Header.Set("X-CSRF-Token", csrfToken)
	noOriginReq.AddCookie(sessionCookie)
	// Specifically no Origin header set
	noOriginResp, err := server.App().Test(noOriginReq)
	if err != nil {
		t.Fatal(err)
	}
	if noOriginResp.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 when Origin header is missing even with valid session+CSRF, got %d", noOriginResp.StatusCode)
	}

	// 3a-2. Regression test: Disallowed Origin header with VALID session + CSRF token must be rejected (403 Forbidden)
	badOriginReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"api-key","uid":"sec-uid-01","resourceVersion":"701","confirm":true}`))
	badOriginReq.Header.Set("Content-Type", "application/json")
	badOriginReq.Header.Set("Origin", "http://evil.com")
	badOriginReq.Header.Set("X-CSRF-Token", csrfToken)
	badOriginReq.AddCookie(sessionCookie)
	badOriginResp, err := server.App().Test(badOriginReq)
	if err != nil {
		t.Fatal(err)
	}
	if badOriginResp.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 when Origin header is disallowed, got %d", badOriginResp.StatusCode)
	}

	// 3b. Missing confirm rejection -> 400 INVALID_REQUEST
	noConfirmReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"api-key","uid":"sec-uid-01","resourceVersion":"701","confirm":false}`))
	noConfirmReq.Header.Set("Content-Type", "application/json")
	noConfirmReq.Header.Set("Origin", "http://localhost:5173")
	noConfirmReq.Header.Set("X-CSRF-Token", csrfToken)
	noConfirmReq.AddCookie(sessionCookie)
	noConfirmResp, err := server.App().Test(noConfirmReq)
	if err != nil {
		t.Fatal(err)
	}
	if noConfirmResp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 when confirm is false, got %d", noConfirmResp.StatusCode)
	}

	// 3c. Stale UID / ResourceVersion -> 409 RESOURCE_CHANGED
	staleReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"api-key","uid":"wrong-uid","resourceVersion":"701","confirm":true}`))
	staleReq.Header.Set("Content-Type", "application/json")
	staleReq.Header.Set("Origin", "http://localhost:5173")
	staleReq.Header.Set("X-CSRF-Token", csrfToken)
	staleReq.AddCookie(sessionCookie)
	staleResp, err := server.App().Test(staleReq)
	if err != nil {
		t.Fatal(err)
	}
	if staleResp.StatusCode != http.StatusConflict {
		t.Errorf("expected 409 RESOURCE_CHANGED on UID mismatch, got %d", staleResp.StatusCode)
	}

	// 3d. Missing key -> 404 NOT_FOUND
	missingKeyReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"non-existent-key","uid":"sec-uid-01","resourceVersion":"701","confirm":true}`))
	missingKeyReq.Header.Set("Content-Type", "application/json")
	missingKeyReq.Header.Set("Origin", "http://localhost:5173")
	missingKeyReq.Header.Set("X-CSRF-Token", csrfToken)
	missingKeyReq.AddCookie(sessionCookie)
	missingKeyResp, err := server.App().Test(missingKeyReq)
	if err != nil {
		t.Fatal(err)
	}
	if missingKeyResp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for missing key, got %d", missingKeyResp.StatusCode)
	}

	// 3e. Successful Reveal of text key (api-key)
	goodReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"api-key","uid":"sec-uid-01","resourceVersion":"701","confirm":true}`))
	goodReq.Header.Set("Content-Type", "application/json")
	goodReq.Header.Set("Origin", "http://localhost:5173")
	goodReq.Header.Set("X-CSRF-Token", csrfToken)
	goodReq.AddCookie(sessionCookie)
	goodResp, err := server.App().Test(goodReq)
	if err != nil {
		t.Fatal(err)
	}
	if goodResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(goodResp.Body)
		t.Fatalf("expected 200 reveal, got %d: %s", goodResp.StatusCode, string(body))
	}
	// Verify no-store and Pragma: no-cache
	if !strings.Contains(goodResp.Header.Get("Cache-Control"), "no-store") {
		t.Errorf("expected Cache-Control: no-store, got %s", goodResp.Header.Get("Cache-Control"))
	}
	if goodResp.Header.Get("Pragma") != "no-cache" {
		t.Errorf("expected Pragma: no-cache, got %s", goodResp.Header.Get("Pragma"))
	}

	var revealData struct {
		Key             string `json:"key"`
		UID             string `json:"uid"`
		ResourceVersion string `json:"resourceVersion"`
		Encoding        string `json:"encoding"`
		Value           string `json:"value"`
	}
	if err := json.NewDecoder(goodResp.Body).Decode(&revealData); err != nil {
		t.Fatalf("decode reveal data: %v", err)
	}
	if revealData.Key != "api-key" || revealData.Encoding != "base64" {
		t.Errorf("unexpected reveal data: %+v", revealData)
	}
	decodedBytes, err := base64.StdEncoding.DecodeString(revealData.Value)
	if err != nil {
		t.Fatalf("decode base64 value: %v", err)
	}
	if string(decodedBytes) != "canary-plaintext-secret-token" {
		t.Errorf("expected canary-plaintext-secret-token, got %s", string(decodedBytes))
	}

	// 3f. Successful Reveal of binary key (binary.dat)
	binReq := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/"+clusterID+"/resources/secrets/apps/app-secrets/reveal", strings.NewReader(`{"key":"binary.dat","uid":"sec-uid-01","resourceVersion":"701","confirm":true}`))
	binReq.Header.Set("Content-Type", "application/json")
	binReq.Header.Set("Origin", "http://localhost:5173")
	binReq.Header.Set("X-CSRF-Token", csrfToken)
	binReq.AddCookie(sessionCookie)
	binResp, err := server.App().Test(binReq)
	if err != nil {
		t.Fatal(err)
	}
	if binResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 binary reveal, got %d", binResp.StatusCode)
	}
	var binData struct {
		Value string `json:"value"`
	}
	_ = json.NewDecoder(binResp.Body).Decode(&binData)
	binDecoded, _ := base64.StdEncoding.DecodeString(binData.Value)
	expectedBinary := []byte{0x00, 0xFF, 0xFE, 0x42}
	if !bytes.Equal(binDecoded, expectedBinary) {
		t.Errorf("expected binary bytes %v, got %v", expectedBinary, binDecoded)
	}
}

func extractResourceName(item any) string {
	switch o := item.(type) {
	case *kube.SecretPublicView:
		return o.Metadata.Name
	case metav1.Object:
		return o.GetName()
	case map[string]any:
		if m, ok := o["metadata"].(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				return n
			}
		}
	}
	return ""
}

func TestListAll17ResourcesPaginationLimitAndRV(t *testing.T) {
	server, fakeK8s, cleanup := setupTestApp(t)
	defer cleanup()

	clusterID, _, _ := registerTestCluster(t, server.App(), fakeK8s)

	kubeconfigBytes, err := fakeK8s.GenerateKubeconfig("test-ctx")
	if err != nil {
		t.Fatalf("generate kubeconfig: %v", err)
	}
	typedClient, err := kube.NewK8sClient(kubeconfigBytes)
	if err != nil {
		t.Fatalf("create typed client: %v", err)
	}

	all17Resources := []struct {
		key        string
		scope      string // "cluster" or "namespaced"
		expectedNs string
	}{
		// Core v1 - Cluster
		{key: "nodes", scope: "cluster", expectedNs: ""},
		{key: "namespaces", scope: "cluster", expectedNs: ""},
		{key: "persistentvolumes", scope: "cluster", expectedNs: ""},

		// Core v1 - Namespaced
		{key: "pods", scope: "namespaced", expectedNs: "apps"},
		{key: "events", scope: "namespaced", expectedNs: "apps"},
		{key: "services", scope: "namespaced", expectedNs: "apps"},
		{key: "configmaps", scope: "namespaced", expectedNs: "apps"},
		{key: "secrets", scope: "namespaced", expectedNs: "apps"},
		{key: "persistentvolumeclaims", scope: "namespaced", expectedNs: "apps"},

		// Apps v1 - Namespaced
		{key: "deployments", scope: "namespaced", expectedNs: "apps"},
		{key: "replicasets", scope: "namespaced", expectedNs: "apps"},
		{key: "statefulsets", scope: "namespaced", expectedNs: "apps"},
		{key: "daemonsets", scope: "namespaced", expectedNs: "kube-system"},

		// Batch v1 - Namespaced
		{key: "jobs", scope: "namespaced", expectedNs: "apps"},
		{key: "cronjobs", scope: "namespaced", expectedNs: "apps"},

		// Networking v1 - Namespaced
		{key: "ingresses", scope: "namespaced", expectedNs: "apps"},
		{key: "networkpolicies", scope: "namespaced", expectedNs: "apps"},
	}

	ctx := context.Background()

	// 1. Table-driven regression test for each of all 17 resources: limit=1, continue token, consistent RV, 0 duplicates, 0 missing
	for _, res := range all17Resources {
		t.Run(res.key+"_typed_pagination", func(t *testing.T) {
			// Seed 2 additional items so that total count is at least 3 (>1 page with limit=1)
			if err := fakeK8s.SeedAdditionalItems(res.key, 2); err != nil {
				t.Fatalf("seed items for %s: %v", res.key, err)
			}

			// Get all items at once to establish ground truth
			fullItems, expectedRV, _, err := typedClient.ListResources(ctx, res.key, res.expectedNs, "", 0)
			if err != nil {
				t.Fatalf("full list %s: %v", res.key, err)
			}
			if len(fullItems) < 3 {
				t.Fatalf("expected at least 3 items for %s, got %d", res.key, len(fullItems))
			}

			var (
				collected []any
				contToken string
				pageCount int
				seenNames       = make(map[string]struct{})
				pageLimit int64 = 1
			)

			// Step through pages with limit=1 until continuation token is empty
			for {
				pageItems, pageRV, nextCont, err := typedClient.ListResources(ctx, res.key, res.expectedNs, contToken, pageLimit)
				if err != nil {
					t.Fatalf("page %d list %s: %v", pageCount+1, res.key, err)
				}
				pageCount++

				if pageRV != expectedRV {
					t.Errorf("resource %s page %d RV mismatch: expected %q, got %q", res.key, pageCount, expectedRV, pageRV)
				}

				if len(pageItems) != 1 {
					t.Fatalf("resource %s page %d: expected exactly 1 item with limit 1, got %d", res.key, pageCount, len(pageItems))
				}

				item := pageItems[0]
				collected = append(collected, item)

				name := extractResourceName(item)
				if name != "" {
					if _, exists := seenNames[name]; exists {
						t.Errorf("resource %s: duplicate object %q received across pages", res.key, name)
					}
					seenNames[name] = struct{}{}
				}

				if nextCont == "" {
					break
				}
				if nextCont == contToken {
					t.Fatalf("resource %s: infinite loop detected (continuation token stuck)", res.key)
				}
				contToken = nextCont
			}

			if pageCount < 3 {
				t.Errorf("resource %s: expected at least 3 pages, got %d", res.key, pageCount)
			}
			if len(collected) != len(fullItems) {
				t.Errorf("resource %s: expected %d total items, got %d", res.key, len(fullItems), len(collected))
			}

			// Verify all expected items are present (no missing objects)
			for _, full := range fullItems {
				expectedName := extractResourceName(full)
				if expectedName != "" {
					if _, found := seenNames[expectedName]; !found {
						t.Errorf("resource %s: missing object %q in paginated results", res.key, expectedName)
					}
				}
			}

			// Invalid continuation safe status test
			_, _, _, err = typedClient.ListResources(ctx, res.key, res.expectedNs, "invalid-corrupted-continue-token", 1)
			if err == nil {
				t.Errorf("resource %s: expected error for invalid continuation token, got nil", res.key)
			} else {
				apiErr := security.SanitizeK8sError(err)
				if apiErr == nil || apiErr.Code == "" {
					t.Errorf("resource %s: expected safe sanitized error for invalid token, got nil", res.key)
				}
			}
		})
	}

	// 2. Public HTTP API pagination regression test with server fixed limit 500
	t.Run("public_httpapi_pagination_over_500_items", func(t *testing.T) {
		// Seed 505 additional pods in apps namespace (total 507 with initial 2)
		if err := fakeK8s.SeedAdditionalItems("pods", 505); err != nil {
			t.Fatalf("seed pods: %v", err)
		}

		// Page 1
		page1Req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods?namespace=apps", nil)
		page1Resp, err := server.App().Test(page1Req)
		if err != nil {
			t.Fatalf("page 1 error: %v", err)
		}
		if page1Resp.StatusCode != http.StatusOK {
			t.Fatalf("page 1 status expected 200, got %d", page1Resp.StatusCode)
		}

		var page1Data struct {
			Items           []map[string]any `json:"items"`
			ResourceVersion string           `json:"resourceVersion"`
			Continue        string           `json:"continue"`
		}
		if err := json.NewDecoder(page1Resp.Body).Decode(&page1Data); err != nil {
			t.Fatalf("decode page 1: %v", err)
		}

		if len(page1Data.Items) != 500 {
			t.Fatalf("expected 500 items on page 1, got %d", len(page1Data.Items))
		}
		if page1Data.Continue == "" {
			t.Fatalf("expected non-empty continue token on page 1")
		}
		if page1Data.ResourceVersion == "" {
			t.Fatalf("expected non-empty resourceVersion on page 1")
		}

		// Page 2 using continue token
		page2URL := fmt.Sprintf("/api/v1/clusters/%s/resources/pods?namespace=apps&continue=%s", clusterID, url.QueryEscape(page1Data.Continue))
		page2Req := httptest.NewRequest(http.MethodGet, page2URL, nil)
		page2Resp, err := server.App().Test(page2Req)
		if err != nil {
			t.Fatalf("page 2 error: %v", err)
		}
		if page2Resp.StatusCode != http.StatusOK {
			t.Fatalf("page 2 status expected 200, got %d", page2Resp.StatusCode)
		}

		var page2Data struct {
			Items           []map[string]any `json:"items"`
			ResourceVersion string           `json:"resourceVersion"`
			Continue        string           `json:"continue"`
		}
		if err := json.NewDecoder(page2Resp.Body).Decode(&page2Data); err != nil {
			t.Fatalf("decode page 2: %v", err)
		}

		if len(page2Data.Items) == 0 {
			t.Fatalf("expected remaining items on page 2, got 0")
		}
		totalPods := len(page1Data.Items) + len(page2Data.Items)
		if page2Data.Continue != "" {
			t.Fatalf("expected empty continue on final page, got %q", page2Data.Continue)
		}
		if page2Data.ResourceVersion != page1Data.ResourceVersion {
			t.Errorf("expected consistent resourceVersion %q across pages, got %q", page1Data.ResourceVersion, page2Data.ResourceVersion)
		}

		// Verify no duplicate pods across public API pages
		podNames := make(map[string]struct{})
		for _, item := range page1Data.Items {
			meta := item["metadata"].(map[string]any)
			podNames[meta["name"].(string)] = struct{}{}
		}
		if len(podNames) != 500 {
			t.Errorf("duplicates detected within page 1")
		}
		for _, item := range page2Data.Items {
			meta := item["metadata"].(map[string]any)
			name := meta["name"].(string)
			if _, exists := podNames[name]; exists {
				t.Errorf("duplicate pod %q found across pages", name)
			}
			podNames[name] = struct{}{}
		}
		if len(podNames) != totalPods {
			t.Errorf("expected %d unique pods, got %d", totalPods, len(podNames))
		}

		// Test invalid continue token on public HTTP API returns safe status without panic
		badContURL := fmt.Sprintf("/api/v1/clusters/%s/resources/pods?namespace=apps&continue=invalid-token-payload", clusterID)
		badReq := httptest.NewRequest(http.MethodGet, badContURL, nil)
		badResp, err := server.App().Test(badReq)
		if err != nil {
			t.Fatalf("invalid continue request error: %v", err)
		}
		if badResp.StatusCode != http.StatusInternalServerError && badResp.StatusCode != http.StatusBadRequest {
			t.Errorf("expected error status for invalid continue token, got %d", badResp.StatusCode)
		}
		var errPayload struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.NewDecoder(badResp.Body).Decode(&errPayload); err != nil {
			t.Fatalf("decode error payload: %v", err)
		}
		if errPayload.Error.Code == "" {
			t.Errorf("expected non-empty error code in sanitized response")
		}
	})
}

func TestWatchAll17ResourcesBookmarkAndCancellation(t *testing.T) {
	fakeK8s, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatalf("NewFakeK8sServer: %v", err)
	}
	defer fakeK8s.Close()

	kubeconfigBytes, err := fakeK8s.GenerateKubeconfig("test-ctx")
	if err != nil {
		t.Fatalf("GenerateKubeconfig: %v", err)
	}

	typedClient, err := kube.NewK8sClient(kubeconfigBytes)
	if err != nil {
		t.Fatalf("NewK8sClient: %v", err)
	}

	cases := []struct {
		key         string
		namespace   string
		expectedGVK schema.GroupVersionKind
	}{
		// Core v1 - Cluster
		{key: "nodes", namespace: "", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Node"}},
		{key: "namespaces", namespace: "", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Namespace"}},
		{key: "persistentvolumes", namespace: "", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolume"}},

		// Core v1 - Namespaced
		{key: "pods", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"}},
		{key: "events", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Event"}},
		{key: "services", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Service"}},
		{key: "configmaps", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"}},
		{key: "secrets", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Secret"}},
		{key: "persistentvolumeclaims", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolumeClaim"}},

		// Apps v1 - Namespaced
		{key: "deployments", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}},
		{key: "replicasets", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "ReplicaSet"}},
		{key: "statefulsets", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "StatefulSet"}},
		{key: "daemonsets", namespace: "kube-system", expectedGVK: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "DaemonSet"}},

		// Batch v1 - Namespaced
		{key: "jobs", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: "Job"}},
		{key: "cronjobs", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: "CronJob"}},

		// Networking v1 - Namespaced
		{key: "ingresses", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "Ingress"}},
		{key: "networkpolicies", namespace: "apps", expectedGVK: schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy"}},
	}

	for _, tc := range cases {
		t.Run(tc.key+"_watch_bookmark_and_cancellation", func(t *testing.T) {
			watchCtx, watchCancel := context.WithCancel(context.Background())
			defer watchCancel()

			watcher, err := typedClient.WatchResources(watchCtx, tc.key, tc.namespace, "")
			if err != nil {
				t.Fatalf("WatchResources %s: %v", tc.key, err)
			}
			defer watcher.Stop()

			var bookmarkFound bool
			timeout := time.After(3 * time.Second)

		eventLoop:
			for {
				select {
				case <-timeout:
					t.Fatalf("timeout waiting for BOOKMARK on %s", tc.key)
				case event, ok := <-watcher.ResultChan():
					if !ok {
						t.Fatalf("watch channel closed prematurely on %s", tc.key)
					}

					// Verify Secret events sanitization if watching secrets
					if tc.key == "secrets" {
						norm := kube.NormalizeObject(event.Object)
						secView, ok := norm.(*kube.SecretPublicView)
						if !ok || secView == nil {
							t.Fatalf("Secret event not projected to SecretPublicView: %+v", norm)
						}
						if !secView.Redacted {
							t.Errorf("Secret watch event not marked redacted: %+v", secView)
						}
						if len(secView.DataKeys) == 0 && event.Type != watch.Bookmark {
							t.Errorf("Secret added event missing keys")
						}
						// Verify annotations are stripped
						if secView.Metadata.Labels != nil && secView.Metadata.Labels["annotations"] != "" {
							t.Errorf("annotations leaked in Secret metadata: %+v", secView.Metadata)
						}
						// Verify no canary leak in serialized JSON representation
						b, _ := json.Marshal(secView)
						if strings.Contains(string(b), "canary-plaintext-secret-token") ||
							strings.Contains(string(b), "canary-last-applied-annotation-value") ||
							strings.Contains(string(b), "canary-db-password-string-data") {
							t.Fatalf("Secret event leaked canary in JSON: %s", string(b))
						}
					}

					if event.Type == watch.Bookmark {
						bookmarkFound = true
						gvk := kube.InferGVK(event.Object)
						if gvk != tc.expectedGVK {
							t.Errorf("resource %s bookmark GVK mismatch: expected %v, got %v", tc.key, tc.expectedGVK, gvk)
						}
						break eventLoop
					}
				}
			}

			if !bookmarkFound {
				t.Fatalf("resource %s: BOOKMARK event not received", tc.key)
			}

			// Context cancellation closes watch
			watchCancel()

			// Verify channel closes within deadline after cancellation
			closed := make(chan struct{})
			go func() {
				for range watcher.ResultChan() {
				}
				close(closed)
			}()

			select {
			case <-closed:
				// Successfully closed on context cancellation
			case <-time.After(2 * time.Second):
				t.Fatalf("resource %s: watch did not close after context cancellation", tc.key)
			}
		})
	}
}
