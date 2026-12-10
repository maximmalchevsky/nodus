package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/evanphx/json-patch.v4"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

// This upstream is entirely in-memory; every GET, dry-run and persistent patch
// is recorded separately. JSON Patch tests and mutation are applied atomically.
type workloadFixture struct {
	mu                                       sync.Mutex
	object                                   []byte
	readCount, dryCount, patchCount, applied int
	changeBeforePatch                        string
	denyDryRun                               bool
	indeterminate                            bool
	expectedPath                             string
}

func (f *workloadFixture) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != f.expectedPath {
		fixtureActionStatus(w, http.StatusNotFound, "NotFound")
		return
	}
	if r.Method == http.MethodGet {
		f.readCount++
		_, _ = w.Write(f.object)
		return
	}
	if r.Method != http.MethodPatch {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, _ := io.ReadAll(r.Body)
	dry := r.URL.Query().Get("dryRun") == "All"
	if dry {
		f.dryCount++
	} else {
		f.patchCount++
	}
	if dry && f.denyDryRun {
		fixtureActionStatus(w, 403, "Forbidden")
		return
	}
	if !dry && f.indeterminate {
		fixtureActionStatus(w, 503, "ServiceUnavailable")
		return
	}
	if !dry && f.changeBeforePatch != "" {
		var object map[string]any
		_ = json.Unmarshal(f.object, &object)
		metadata := object["metadata"].(map[string]any)
		metadata[f.changeBeforePatch] = "changed-at-write"
		f.object, _ = json.Marshal(object)
		f.changeBeforePatch = ""
	}
	patch, err := jsonpatch.DecodePatch(body)
	if err != nil {
		fixtureActionStatus(w, 400, "BadRequest")
		return
	}
	next, err := patch.Apply(f.object)
	if err != nil {
		fixtureActionStatus(w, 422, "Invalid")
		return
	}
	if !dry {
		f.applied++
		f.object = next
	}
	_, _ = w.Write(next)
}

func fixtureActionStatus(w http.ResponseWriter, code int, reason string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Failure", "reason": reason, "code": code, "message": "synthetic upstream detail not for disclosure"})
}

func actionTestServer(t *testing.T, enabled bool, f *workloadFixture) (*Server, *security.Session, *security.Session) {
	t.Helper()
	if f.expectedPath == "" {
		f.expectedPath = "/apis/apps/v1/namespaces/apps/deployments/demo/scale"
	}
	return actionHTTPTestServer(t, enabled, f.handle)
}

type workloadCommitRequest struct {
	PreviewID string              `json:"previewId"`
	Intent    kube.WorkloadIntent `json:"intent"`
	Confirmed bool                `json:"confirmed"`
}

func actionHTTPTestServer(t *testing.T, enabled bool, handler http.HandlerFunc) (*Server, *security.Session, *security.Session) {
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
	server, err := NewServer(ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{"http://localhost"}}), EnableResourceActions: enabled})
	if err != nil {
		t.Fatal(err)
	}
	return server, sessions.CreateSession(), sessions.CreateSession()
}

func requestAction(t *testing.T, s *Server, session *security.Session, origin, path string, payload any, want int) map[string]any {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/clusters/fixture/resource-actions/"+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if session != nil {
		r.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
		r.Header.Set("X-CSRF-Token", session.CSRFToken)
	}
	resp, err := s.App().Test(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: expected %d/no-store, got %d: %s", path, want, resp.StatusCode, data)
	}
	if bytes.Contains(data, []byte("synthetic upstream detail")) {
		t.Fatal("raw upstream message escaped")
	}
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const scaleFixtureObject = `{"apiVersion":"autoscaling/v1","kind":"Scale","metadata":{"name":"demo","namespace":"apps","uid":"one","resourceVersion":"opaque-1"},"spec":{"replicas":2}}`

func scaleIntent() kube.WorkloadIntent {
	replicas := int32(0)
	return kube.WorkloadIntent{Action: "scale", Resource: "deployments", Namespace: "apps", Name: "demo", Replicas: &replicas}
}

func TestWorkloadScalePreviewCommitAndReplay(t *testing.T) {
	f := &workloadFixture{object: []byte(scaleFixtureObject)}
	s, session, other := actionTestServer(t, true, f)
	i := scaleIntent()
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	if p["before"] != float64(2) || p["after"] != float64(0) || !strings.Contains(p["effect"].(string), "zero") || f.dryCount != 1 || f.applied != 0 {
		t.Fatalf("invalid scale preview: %v", p)
	}
	req := workloadCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
	requestAction(t, s, other, "http://localhost", "commit", req, 409)
	changed := req
	replicas := int32(5)
	changed.Intent.Replicas = &replicas
	requestAction(t, s, session, "http://localhost", "commit", changed, 409)
	requestAction(t, s, session, "http://localhost", "commit", req, 200)
	requestAction(t, s, session, "http://localhost", "commit", req, 409)
	if f.applied != 1 || f.patchCount != 1 || !strings.Contains(string(f.object), `"replicas":0`) {
		t.Fatal("scale was not applied exactly once")
	}
}

func TestWorkloadStatefulSetScaleUp(t *testing.T) {
	f := &workloadFixture{object: []byte(scaleFixtureObject), expectedPath: "/apis/apps/v1/namespaces/apps/statefulsets/demo/scale"}
	s, session, _ := actionTestServer(t, true, f)
	replicas := int32(4)
	i := kube.WorkloadIntent{Action: "scale", Resource: "statefulsets", Namespace: "apps", Name: "demo", Replicas: &replicas}
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	requestAction(t, s, session, "http://localhost", "commit", workloadCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}, 200)
	if f.applied != 1 || f.dryCount != 1 || !bytes.Contains(f.object, []byte(`"replicas":4`)) {
		t.Fatal("StatefulSet scale did not use the expected subresource")
	}
}

func TestWorkloadPatchTransactionRejectsConcurrentReplacementAndUpdate(t *testing.T) {
	for _, key := range []string{"uid", "resourceVersion"} {
		t.Run(key, func(t *testing.T) {
			f := &workloadFixture{object: []byte(scaleFixtureObject), changeBeforePatch: key, expectedPath: "/apis/apps/v1/namespaces/apps/statefulsets/demo/scale"}
			s, session, _ := actionTestServer(t, true, f)
			i := scaleIntent()
			i.Resource = "statefulsets"
			p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
			req := workloadCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
			failure := requestAction(t, s, session, "http://localhost", "commit", req, 409)
			if failure["error"].(map[string]any)["code"] != "RESOURCE_CHANGED" || f.patchCount != 1 || f.applied != 0 || !strings.Contains(string(f.object), `"replicas":2`) {
				t.Fatal("concurrent change was not rejected atomically")
			}
			requestAction(t, s, session, "http://localhost", "commit", req, 409)
			if f.patchCount != 1 {
				t.Fatal("conflicted write was retried")
			}
		})
	}
}

func TestWorkloadGatesAndDryRunDenial(t *testing.T) {
	f := &workloadFixture{object: []byte(scaleFixtureObject)}
	s, session, _ := actionTestServer(t, false, f)
	requestAction(t, s, session, "http://localhost", "preview", scaleIntent(), 403)
	requestAction(t, s, session, "http://localhost", "commit", workloadCommitRequest{Confirmed: true}, 403)
	if f.readCount != 0 || f.dryCount != 0 || f.patchCount != 0 {
		t.Fatal("disabled actions read or wrote upstream")
	}
	s, session, _ = actionTestServer(t, true, f)
	requestAction(t, s, session, "", "preview", scaleIntent(), 403)
	requestAction(t, s, nil, "http://localhost", "preview", scaleIntent(), 403)
	requestAction(t, s, session, "http://elsewhere.test", "preview", scaleIntent(), 403)
	bad := scaleIntent()
	bad.Resource = "secrets"
	requestAction(t, s, session, "http://localhost", "preview", bad, 400)
	bad = scaleIntent()
	bad.Namespace = "*"
	requestAction(t, s, session, "http://localhost", "preview", bad, 400)
	if f.readCount != 0 || f.dryCount != 0 || f.patchCount != 0 {
		t.Fatal("guard rejection reached upstream")
	}
	f.denyDryRun = true
	result := requestAction(t, s, session, "http://localhost", "preview", scaleIntent(), 403)
	if result["previewId"] != nil || f.patchCount != 0 || f.applied != 0 {
		t.Fatal("denied dry-run yielded a commit")
	}
}

func TestWorkloadIndeterminateCommitIsNotRetried(t *testing.T) {
	f := &workloadFixture{object: []byte(scaleFixtureObject), indeterminate: true}
	s, session, _ := actionTestServer(t, true, f)
	i := scaleIntent()
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	req := workloadCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
	failure := requestAction(t, s, session, "http://localhost", "commit", req, 502)
	if failure["error"].(map[string]any)["code"] != "OUTCOME_UNKNOWN" {
		t.Fatal("uncertain outcome not reported")
	}
	requestAction(t, s, session, "http://localhost", "commit", req, 409)
	if f.patchCount != 1 {
		t.Fatal("uncertain write was retried")
	}
}

func TestWorkloadRestartOnlyChangesTemplateAnnotation(t *testing.T) {
	for _, workload := range []struct{ resource, kind, strategy string }{{"deployments", "Deployment", ``}, {"statefulsets", "StatefulSet", `,"updateStrategy":{"type":"RollingUpdate"}`}} {
		t.Run(workload.kind, func(t *testing.T) {
			object := fmt.Sprintf(`{"apiVersion":"apps/v1","kind":%q,"metadata":{"name":"demo","namespace":"apps","uid":"one","resourceVersion":"opaque-1"},"spec":{"template":{"metadata":{"annotations":{"preserve":"yes"}},"spec":{"containers":[{"name":"api","image":"fixture-only"}]}}%s}}`, workload.kind, workload.strategy)
			f := &workloadFixture{object: []byte(object), expectedPath: "/apis/apps/v1/namespaces/apps/" + workload.resource + "/demo"}
			s, session, _ := actionTestServer(t, true, f)
			i := kube.WorkloadIntent{Action: "restart", Resource: workload.resource, Namespace: "apps", Name: "demo"}
			p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
			if _, err := time.Parse(time.RFC3339Nano, p["after"].(string)); err != nil {
				t.Fatal(err)
			}
			requestAction(t, s, session, "http://localhost", "commit", workloadCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}, 200)
			if !bytes.Contains(f.object, []byte(`"preserve":"yes"`)) || !bytes.Contains(f.object, []byte(p["after"].(string))) || !bytes.Contains(f.object, []byte("fixture-only")) || f.applied != 1 {
				t.Fatal("restart did not preserve the workload")
			}
		})
	}
}

func TestWorkloadRestartRejectsUnsupportedStrategy(t *testing.T) {
	for _, workload := range []struct{ resource, kind, spec string }{{"deployments", "Deployment", `"paused":true`}, {"statefulsets", "StatefulSet", `"updateStrategy":{"type":"OnDelete"}`}, {"statefulsets", "StatefulSet", `"updateStrategy":{"type":"RollingUpdate","rollingUpdate":{"partition":1}}`}} {
		object := fmt.Sprintf(`{"apiVersion":"apps/v1","kind":%q,"metadata":{"name":"demo","namespace":"apps","uid":"one","resourceVersion":"opaque-1"},"spec":{%s}}`, workload.kind, workload.spec)
		f := &workloadFixture{object: []byte(object), expectedPath: "/apis/apps/v1/namespaces/apps/" + workload.resource + "/demo"}
		s, session, _ := actionTestServer(t, true, f)
		requestAction(t, s, session, "http://localhost", "preview", kube.WorkloadIntent{Action: "restart", Resource: workload.resource, Namespace: "apps", Name: "demo"}, 400)
		if f.dryCount != 0 || f.patchCount != 0 {
			t.Fatal("unsupported restart reached patch")
		}
	}
}
