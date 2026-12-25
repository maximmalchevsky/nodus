package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/security"
)

func healthSummaryTestApp(t *testing.T, handler http.HandlerFunc) *fiber.App {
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
	s := &Server{
		cfg: ServerConfig{
			Registry:      registry,
			Sessions:      sessions,
			SecurityGuard: guard,
		},
	}
	app := fiber.New(fiber.Config{
		ErrorHandler: func(c fiber.Ctx, err error) error {
			return security.SendAPIError(c, err)
		},
	})
	app.Use(guard.HostGuard())
	app.Use(guard.SecurityHeaders())
	app.Use(guard.CSRFAndOriginGuard())
	app.Get("/api/v1/clusters/:id/health-summary", s.handleHealthSummary)
	return app
}

func TestHandleHealthSummaryContractAndGuards(t *testing.T) {
	app := healthSummaryTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "w1", UID: "n1"},
					Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Message: "raw-secret-msg"}}},
				},
			}})
		case "/api/v1/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: "p1"},
					Status: corev1.PodStatus{
						Phase: corev1.PodRunning,
						ContainerStatuses: []corev1.ContainerStatus{
							{Name: "api", RestartCount: 4, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "secret-detail"}}},
						},
					},
				},
			}})
		case "/apis/apps/v1/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: []appsv1.Deployment{}})
		case "/apis/apps/v1/statefulsets":
			_ = json.NewEncoder(w).Encode(appsv1.StatefulSetList{Items: []appsv1.StatefulSet{}})
		case "/apis/batch/v1/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: []batchv1.Job{}})
		case "/api/v1/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/health-summary", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200/no-store, got %d cache=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}

	var snap map[string]any
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatal(err)
	}
	if _, ok := snap["asOf"].(float64); !ok {
		t.Fatalf("asOf missing or not number: %s", body)
	}
	sources, ok := snap["sources"].(map[string]any)
	if !ok {
		t.Fatalf("sources missing: %s", body)
	}
	for _, key := range []string{"nodes", "pods", "deployments", "statefulsets", "jobs", "persistentvolumeclaims"} {
		if sources[key] != "ok" {
			t.Fatalf("source %s expected ok, got %v", key, sources[key])
		}
	}
	issues, ok := snap["issues"].([]any)
	if !ok || len(issues) != 2 {
		t.Fatalf("expected 2 issues, got %s", body)
	}
	restarts, ok := snap["restarts"].([]any)
	if !ok || len(restarts) != 1 {
		t.Fatalf("expected 1 restart entry, got %s", body)
	}

	// Unknown cluster returns 404.
	missing, err := app.Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/missing/health-summary", nil))
	if err != nil {
		t.Fatal(err)
	}
	missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", missing.StatusCode)
	}

	// 401 propagates without leaking raw upstream message.
	unauth := healthSummaryTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized","message":"secret-detail"}`)
	})
	ur, err := unauth.Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/health-summary", nil))
	if err != nil {
		t.Fatal(err)
	}
	ubody, _ := io.ReadAll(ur.Body)
	ur.Body.Close()
	if ur.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 propagation, got %d", ur.StatusCode)
	}
	if string(ubody) == "" || (len(ubody) > 0 && contains(string(ubody), "secret-detail")) {
		t.Fatalf("unauthorized body leaked raw error: %s", ubody)
	}
}

func TestHandleHealthSummaryFixturesAndFalsePositives(t *testing.T) {
	fk, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fk.Close)
	fk.EnableDiagnosticScenarios()
	fk.EnableIncidentScenarios()
	cfg, err := fk.GenerateKubeconfig("test")
	if err != nil {
		t.Fatal(err)
	}

	registry := clusters.NewRegistry(nil)
	t.Cleanup(registry.Close)
	if _, err := registry.Register("fixture", "Synthetic", "fixture", fk.URL, "test", false, cfg); err != nil {
		t.Fatal(err)
	}
	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	guard := security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{"http://localhost"}})
	s := &Server{
		cfg: ServerConfig{
			Registry:      registry,
			Sessions:      sessions,
			SecurityGuard: guard,
		},
	}
	app := fiber.New(fiber.Config{
		ErrorHandler: func(c fiber.Ctx, err error) error {
			return security.SendAPIError(c, err)
		},
	})
	app.Use(guard.HostGuard())
	app.Use(guard.SecurityHeaders())
	app.Use(guard.CSRFAndOriginGuard())
	app.Get("/api/v1/clusters/:id/health-summary", s.handleHealthSummary)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/health-summary", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200/no-store, got %d cache=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
	}

	raw := string(body)
	for _, leak := range []string{"diag-annotation-marker", "diag-env-marker", "diag-data-prov-fail-marker", "Back-off restarting failed container"} {
		if contains(raw, leak) {
			t.Fatalf("raw fixture detail leaked in health summary: %q", leak)
		}
	}

	var snap struct {
		Sources map[string]string `json:"sources"`
		Issues  []struct {
			Resource  string `json:"resource"`
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
			Reason    string `json:"reason"`
			Severity  string `json:"severity"`
		} `json:"issues"`
		Restarts []struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
			Count     int64  `json:"count"`
		} `json:"restarts"`
	}
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"nodes", "pods", "deployments", "statefulsets", "jobs", "persistentvolumeclaims"} {
		if snap.Sources[key] != "ok" {
			t.Fatalf("expected source %s=ok, got %q", key, snap.Sources[key])
		}
	}

	hasIssue := func(res, ns, name, reason, sev string) bool {
		for _, iss := range snap.Issues {
			if iss.Resource == res && iss.Namespace == ns && iss.Name == name && iss.Reason == reason && iss.Severity == sev {
				return true
			}
		}
		return false
	}
	hasAnyName := func(res, ns, name string) bool {
		for _, iss := range snap.Issues {
			if iss.Resource == res && iss.Namespace == ns && iss.Name == name {
				return true
			}
		}
		return false
	}

	for _, want := range []struct{ res, ns, name, reason, sev string }{
		{"pods", "apps", "diag-crashloop", "CrashLoopBackOff", "critical"},
		{"pods", "apps", "diag-imagepull", "ImagePullBackOff", "critical"},
		{"pods", "apps", "diag-shop-7f89c-a1", "CrashLoopBackOff", "critical"},
		{"pods", "apps", "diag-shop-7f89c-b2", "ImagePullBackOff", "critical"},
		{"deployments", "apps", "diag-shop", "ProgressDeadlineExceeded", "critical"},
		{"jobs", "apps", "diag-backup", "BackoffLimitExceeded", "critical"},
		{"persistentvolumeclaims", "apps", "diag-data", "PendingStuck", "warning"},
	} {
		if !hasIssue(want.res, want.ns, want.name, want.reason, want.sev) {
			t.Fatalf("missing expected fixture issue %+v in %+v", want, snap.Issues)
		}
	}

	// False positives MUST be excluded.
	if hasAnyName("persistentvolumeclaims", "apps", "diag-lazy") {
		t.Fatalf("unreferenced WFFC PVC apps/diag-lazy must not be flagged: %+v", snap.Issues)
	}
	if hasAnyName("pods", "apps", "diag-completed") {
		t.Fatalf("completed Pod apps/diag-completed must not be flagged: %+v", snap.Issues)
	}
	if hasAnyName("pods", "apps", "diag-healthy") {
		t.Fatalf("healthy Pod apps/diag-healthy must not be flagged: %+v", snap.Issues)
	}

	// Verify active restart counts for crashlooping fixture pods.
	restartByName := make(map[string]int64)
	for _, r := range snap.Restarts {
		restartByName[r.Namespace+"/"+r.Name] = r.Count
	}
	if restartByName["apps/diag-crashloop"] != 3 {
		t.Fatalf("expected apps/diag-crashloop restarts=3, got %+v", restartByName)
	}
	if restartByName["apps/diag-shop-7f89c-a1"] != 5 {
		t.Fatalf("expected apps/diag-shop-7f89c-a1 restarts=5, got %+v", restartByName)
	}
}

func contains(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) && (func() bool {
		for i := 0; i <= len(haystack)-len(needle); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
