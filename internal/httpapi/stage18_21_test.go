package httpapi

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/fasthttp/websocket"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/clusters"
	"nodus/internal/portforward"
	"nodus/internal/security"
	"nodus/internal/storage"
)

func newStage18To21Server(t *testing.T, handler http.HandlerFunc) (*Server, *security.Session, *storage.Store, string) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)

	store, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "nodus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.Queries().InsertCluster(t.Context(), storage.InsertClusterParams{
		ID: "c1", DisplayName: "Cluster 1", ContextName: "c1", ServerUrl: upstream.URL,
		Source: "test", InsecureTls: 0, CredentialsPath: "", CreatedAt: "2026-12-22T00:00:00Z", UpdatedAt: "2026-12-22T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	registry := clusters.NewRegistry(nil)
	t.Cleanup(registry.Close)
	cfg := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: c1\n  cluster:\n    server: %s\ncontexts:\n- name: c1\n  context:\n    cluster: c1\ncurrent-context: c1\n", upstream.URL)
	if _, err := registry.Register("c1", "Cluster 1", "c1", upstream.URL, "test", false, []byte(cfg)); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	addr := ln.Addr().String()

	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	sess := sessions.CreateSession()
	pf, err := portforward.New(portforward.Config{}, func(ctx context.Context, _ string, _ portforward.Attempt, _ func() bool) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pf.Shutdown(context.Background()) })

	s, err := NewServer(ServerConfig{
		Store:                 store,
		Registry:              registry,
		Sessions:              sessions,
		EnableResourceActions: true,
		EnableExec:            true,
		HelmBinary:            "/nonexistent-helm-for-guard-test",
		PortForward:           pf,
		SecurityGuard: security.NewSecurityGuard(security.GuardConfig{
			Sessions:       sessions,
			AllowedHosts:   []string{"localhost", "127.0.0.1"},
			AllowedOrigins: []string{"http://localhost", "http://" + addr},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.App().Listener(ln) }()
	return s, sess, store, addr
}

func doAuthedJSON(t *testing.T, s *Server, sess *security.Session, method, url, origin string, body any) (int, []byte, http.Header) {
	t.Helper()
	var buf bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		buf = *bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, url, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sess != nil {
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: sess.ID})
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := s.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, resp.Header
}

func assertClusterProtected(t *testing.T, status int, body []byte) {
	t.Helper()
	if status != http.StatusForbidden || !strings.Contains(string(body), `"CLUSTER_PROTECTED"`) {
		t.Fatalf("expected 403 CLUSTER_PROTECTED, got %d body=%s", status, body)
	}
}

func TestStages18To21HPAProtectionAndYAMLCheck(t *testing.T) {
	var writes atomic.Int32
	var execStarted atomic.Int32
	execRelease := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-execRelease:
		default:
			close(execRelease)
		}
	})
	var one int32 = 1

	s, sess, store, addr := newStage18To21Server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && !strings.Contains(r.URL.Path, "/exec") {
			writes.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/exec"):
			execStarted.Add(1)
			// Hold upgrade until context canceled (revocation) or test cleanup.
			select {
			case <-r.Context().Done():
			case <-execRelease:
			}
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/apis/autoscaling/v2/namespaces/apps/horizontalpodautoscalers":
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		case r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web":
			_ = json.NewEncoder(w).Encode(appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps", UID: "dep-1", ResourceVersion: "1"},
				Spec:       appsv1.DeploymentSpec{Replicas: &one},
			})
		case r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web/scale":
			reps := 1
			if r.Method == http.MethodPatch {
				reps = 2
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "autoscaling/v1", "kind": "Scale",
				"metadata": map[string]any{"name": "web", "namespace": "apps", "uid": "dep-1", "resourceVersion": "1"},
				"spec":     map[string]any{"replicas": reps},
			})
		case r.URL.Path == "/api":
			_ = json.NewEncoder(w).Encode(metav1.APIVersions{Versions: []string{"v1"}})
		case r.URL.Path == "/api/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "Pod"}}})
		case r.URL.Path == "/apis":
			_ = json.NewEncoder(w).Encode(metav1.APIGroupList{})
		case r.URL.Path == "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Stage 18: HPA route + validation.
	st, body, hdr := doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/hpa?namespace=apps", "", nil)
	if st != 200 || hdr.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), `"items":[]`) {
		t.Fatalf("GET hpa: status=%d cache=%q body=%s", st, hdr.Get("Cache-Control"), body)
	}
	for _, bad := range []string{"", "?namespace=*", "?namespace=apps&namespace=default"} {
		st, _, _ = doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/hpa"+bad, "", nil)
		if st != http.StatusBadRequest {
			t.Fatalf("GET hpa%s: expected 400, got %d", bad, st)
		}
	}

	// Stage 21: YAML check route.
	st, body, hdr = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/yaml-check", "http://localhost", map[string]string{"yaml": "apiVersion: v1\nkind: Pod\n"})
	if st != 200 || hdr.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), `"status":"available"`) {
		t.Fatalf("POST yaml-check: status=%d cache=%q body=%s", st, hdr.Get("Cache-Control"), body)
	}
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/yaml-check", "http://localhost", map[string]string{"yaml": "apiVersion: v1\nkind: Pod\n---\napiVersion: v1\nkind: Service\n"})
	if st != 400 || strings.Contains(string(body), "Service") {
		t.Fatalf("multi-doc yaml-check expected safe 400, got %d body=%s", st, body)
	}
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/yaml-check", "http://localhost", map[string]string{"yaml": strings.Repeat("x", 256*1024+1)})
	if st != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize yaml-check expected 413, got %d", st)
	}

	// Stage 20: Protection defaults, CSRF/Origin guards, validation, unknown cluster.
	st, body, hdr = doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/protection", "", nil)
	if st != 200 || hdr.Get("Cache-Control") != "no-store" || !strings.Contains(string(body), `"environment":"","protected":false`) {
		t.Fatalf("default protection mismatch: %d %s", st, body)
	}
	// Missing Origin rejected.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPut, "http://localhost/api/v1/clusters/c1/protection", "", map[string]any{"environment": "production", "protected": true})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 without Origin, got %d", st)
	}
	// Missing CSRF rejected.
	st, _, _ = doAuthedJSON(t, s, nil, http.MethodPut, "http://localhost/api/v1/clusters/c1/protection", "http://localhost", map[string]any{"environment": "production", "protected": true})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", st)
	}
	// Invalid environment rejected.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPut, "http://localhost/api/v1/clusters/c1/protection", "http://localhost", map[string]any{"environment": "prod", "protected": true})
	if st != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid env, got %d", st)
	}
	// Unknown cluster -> 404.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/missing/protection", "", nil)
	if st != http.StatusNotFound {
		t.Fatalf("expected 404 unknown cluster protection, got %d", st)
	}

	// Issue a preview while cluster is UNPROTECTED so we can verify recheck on commit!
	scaleIntent := map[string]any{"action": "scale", "resource": "deployments", "namespace": "apps", "name": "web", "replicas": 2}
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/preview", "http://localhost", scaleIntent)
	if st != 200 {
		t.Fatalf("expected preview 200 while unprotected, got %d body=%s", st, body)
	}
	var previewResp struct {
		PreviewID string `json:"previewId"`
	}
	_ = json.Unmarshal(body, &previewResp)

	// Start an active terminal while UNPROTECTED.
	dialHeaders := http.Header{
		"Origin": {"http://" + addr},
		"Cookie": {security.SessionCookieName + "=" + sess.ID},
	}
	wsConn, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/v1/ws/terminal", dialHeaders)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.Close()
	if err := wsConn.WriteJSON(map[string]string{
		"clusterId": "c1", "csrf": sess.CSRFToken, "namespace": "apps", "pod": "web-1", "uid": "u1", "container": "app",
	}); err != nil {
		t.Fatal(err)
	}
	// Wait briefly until terminal reaches upstream exec or is registered.
	deadline := time.Now().Add(2 * time.Second)
	for execStarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	// Enable protection -> revokes active terminal!
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPut, "http://localhost/api/v1/clusters/c1/protection", "http://localhost", map[string]any{"environment": "production", "protected": true})
	if st != 200 || !strings.Contains(string(body), `"protected":true`) {
		t.Fatalf("PUT protection failed: %d %s", st, body)
	}

	// Malformed/partial/null/duplicate/wrong-case/unknown PUT payloads MUST fail 400 and leave production lock intact.
	for _, rawBody := range []string{
		`null`,
		`{}`,
		`{"environment":"production"}`,
		`{"protected":false}`,
		`{"environment":null,"protected":false}`,
		`{"environment":"production","protected":null}`,
		`{"environment":"production","protected":false,"protected":true}`,
		`{"environment":"staging","environment":"development","protected":false}`,
		`{"Environment":"production","Protected":false}`,
		`{"environment":"production","protected":false,"extra":true}`,
		`{"environment":"production","protected":"false"}`,
		`{"environment":123,"protected":false}`,
		`{"environment":"production","protected":false}{}`,
	} {
		req := httptest.NewRequest(http.MethodPut, "http://localhost/api/v1/clusters/c1/protection", strings.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost")
		req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: sess.ID})
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		resp, err := s.App().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("malformed PUT protection %s: expected 400, got %d", rawBody, resp.StatusCode)
		}
	}
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/protection", "", nil)
	if st != 200 || string(body) != `{"environment":"production","protected":true}` {
		t.Fatalf("malformed PUT protection altered lock state: %d %s", st, body)
	}

	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, readErr := wsConn.ReadMessage()
	var closeErr *websocket.CloseError
	if readErr == nil {
		t.Fatal("expected active terminal to be closed on protection enable")
	}
	if !strings.Contains(readErr.Error(), "1008") && !strings.Contains(readErr.Error(), "protected") {
		_ = closeErr
		t.Fatalf("expected 1008 protected close on active terminal, got %v", readErr)
	}

	// New terminal connection on protected cluster blocked immediately after first frame.
	wsConn2, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/v1/ws/terminal", dialHeaders)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn2.Close()
	beforeExec := execStarted.Load()
	_ = wsConn2.WriteJSON(map[string]string{
		"clusterId": "c1", "csrf": sess.CSRFToken, "namespace": "apps", "pod": "web-1", "uid": "u1", "container": "app",
	})
	_ = wsConn2.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, readErr2 := wsConn2.ReadMessage()
	if readErr2 == nil || !strings.Contains(readErr2.Error(), "1008") || !strings.Contains(readErr2.Error(), "protected") {
		t.Fatalf("expected new terminal blocked with 1008 protected, got %v", readErr2)
	}
	if execStarted.Load() != beforeExec {
		t.Fatal("protected terminal reached upstream exec")
	}

	// Commit using preview issued BEFORE protection MUST be rejected with 403 CLUSTER_PROTECTED!
	beforeWrites := writes.Load()
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/commit", "http://localhost", map[string]any{
		"previewId": previewResp.PreviewID, "intent": scaleIntent, "confirmed": true,
	})
	assertClusterProtected(t, st, body)

	// ALL preview/commit routes + port-forward start blocked with 403 CLUSTER_PROTECTED!
	for _, path := range []string{
		"/api/v1/clusters/c1/resource-actions/preview",
		"/api/v1/clusters/c1/resource-actions/commit",
		"/api/v1/clusters/c1/resource-actions/workload/preview",
		"/api/v1/clusters/c1/resource-actions/workload/commit",
		"/api/v1/clusters/c1/resource-actions/gitops/preview",
		"/api/v1/clusters/c1/resource-actions/gitops/commit",
		"/api/v1/clusters/c1/resource-actions/helm/preview",
		"/api/v1/clusters/c1/resource-actions/helm/commit",
		"/api/v1/clusters/c1/resource-actions/custom/example.io/v1/widgets/preview",
		"/api/v1/clusters/c1/resource-actions/custom/example.io/v1/widgets/commit",
		"/api/v1/clusters/c1/port-forward/sessions",
	} {
		st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost"+path, "http://localhost", map[string]any{})
		assertClusterProtected(t, st, body)
	}
	if writes.Load() != beforeWrites {
		t.Fatal("protected cluster received upstream write requests")
	}

	// Reads and stopping forwards remain allowed on protected cluster.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/hpa?namespace=apps", "", nil)
	if st != 200 {
		t.Fatalf("read HPA should remain allowed on protected cluster, got %d", st)
	}
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/port-forward/sessions", "", nil)
	if st != 200 {
		t.Fatalf("list port-forwards should remain allowed on protected cluster, got %d", st)
	}
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodDelete, "http://localhost/api/v1/clusters/c1/port-forward/sessions/missing", "http://localhost", nil)
	if st != http.StatusNotFound {
		t.Fatalf("stop port-forward should not be blocked by protection (expected 404 for missing), got %d", st)
	}

	// Closed DB fails closed on write paths!
	_ = store.Close()
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/preview", "http://localhost", scaleIntent)
	if st != http.StatusServiceUnavailable {
		t.Fatalf("expected fail-closed 503 when protection DB fails, got %d", st)
	}
}
