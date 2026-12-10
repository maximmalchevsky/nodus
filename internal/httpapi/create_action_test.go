package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"nodus/internal/kube"
)

const createConfigMap = `apiVersion: v1
kind: ConfigMap
metadata:
  name: demo
  namespace: apps
data:
  greeting: fixture
`

func createIntent(resource, manifest string) resourceActionIntent {
	return resourceActionIntent{WorkloadIntent: kube.WorkloadIntent{Action: "create", Resource: resource, Namespace: "apps", Name: "demo"}, YAML: &manifest}
}

func TestCreatePreviewShowsAdmittedFieldsAndBindsCanonicalManifest(t *testing.T) {
	var dry, writes atomic.Int32
	s, session, other := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/namespaces/apps/configmaps" || r.URL.Query().Get("fieldValidation") != "Strict" {
			t.Errorf("unexpected method/path/options: %s %s", r.Method, r.URL)
			fixtureActionStatus(w, 400, "BadRequest")
			return
		}
		var object map[string]any
		if err := json.NewDecoder(r.Body).Decode(&object); err != nil {
			t.Error(err)
			fixtureActionStatus(w, 400, "BadRequest")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("dryRun") == "All" {
			dry.Add(1)
		} else {
			writes.Add(1)
		}
		metadata := object["metadata"].(map[string]any)
		metadata["uid"] = "fixture-uid"
		metadata["managedFields"] = []map[string]any{{"manager": "hidden-manager"}}
		metadata["labels"] = map[string]string{"admitted": "yes"}
		object["status"] = map[string]any{"ignored": true}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(object)
	})
	i := createIntent("configmaps", createConfigMap)
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	after := p["after"].(map[string]any)
	meta := after["metadata"].(map[string]any)
	if after["kind"] != "ConfigMap" || meta["uid"] != nil || meta["managedFields"] != nil || after["status"] != nil || meta["labels"].(map[string]any)["admitted"] != "yes" || dry.Load() != 1 || writes.Load() != 0 {
		t.Fatalf("bad preview: %v", p)
	}
	req := resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
	requestAction(t, s, other, "http://localhost", "commit", req, 409)
	changed := req
	changed.Intent = createIntent("configmaps", strings.ReplaceAll(createConfigMap, "greeting: fixture", "greeting: different"))
	requestAction(t, s, session, "http://localhost", "commit", changed, 409)
	req.Intent = createIntent("configmaps", "# same object with a comment\n"+createConfigMap)
	requestAction(t, s, session, "http://localhost", "commit", req, 200)
	requestAction(t, s, session, "http://localhost", "commit", req, 409)
	if writes.Load() != 1 {
		t.Fatalf("expected one committed write, got %d", writes.Load())
	}
}

func TestCreateFixedKindAndEndpoints(t *testing.T) {
	for _, tc := range []struct{ resource, kind, version, path, fields string }{
		{"deployments", "Deployment", "apps/v1", "/apis/apps/v1/namespaces/apps/deployments", "spec: {}\n"},
		{"statefulsets", "StatefulSet", "apps/v1", "/apis/apps/v1/namespaces/apps/statefulsets", "spec: {}\n"},
		{"services", "Service", "v1", "/api/v1/namespaces/apps/services", "spec: {}\n"},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			var dry, writes atomic.Int32
			s, session, _ := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != tc.path {
					t.Errorf("unexpected request target: %s %s", r.Method, r.URL.Path)
					fixtureActionStatus(w, 400, "BadRequest")
					return
				}
				if r.URL.Query().Get("dryRun") == "All" {
					dry.Add(1)
				} else {
					writes.Add(1)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(201)
				_ = json.NewEncoder(w).Encode(body)
			})
			i := createIntent(tc.resource, fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata:\n  name: demo\n  namespace: apps\n%s", tc.version, tc.kind, tc.fields))
			p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
			requestAction(t, s, session, "http://localhost", "commit", resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}, 200)
			if dry.Load() != 1 || writes.Load() != 1 {
				t.Fatal("wrong preview or commit count")
			}
		})
	}
}

func TestCreateRejectsInvalidManifestsBeforeUpstream(t *testing.T) {
	var calls atomic.Int32
	s, session, _ := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fixtureActionStatus(w, 500, "InternalError")
	})
	for _, test := range []struct{ name, resource, yaml string }{
		{"two documents", "configmaps", createConfigMap + "---\n" + createConfigMap},
		{"duplicate", "configmaps", createConfigMap + "  greeting: different\n"},
		{"generated name", "configmaps", strings.ReplaceAll(createConfigMap, "  name: demo", "  name: demo\n  generateName: demo-")},
		{"alias", "configmaps", strings.ReplaceAll(createConfigMap, "  greeting: fixture", "  a: &v fixture\n  b: *v")},
		{"server fields", "configmaps", strings.ReplaceAll(createConfigMap, "  name: demo", "  name: demo\n  resourceVersion: '5'")},
		{"status field", "configmaps", createConfigMap + "status: {}\n"},
		{"different namespace", "configmaps", strings.ReplaceAll(createConfigMap, "namespace: apps", "namespace: different")},
		{"different name", "configmaps", strings.ReplaceAll(createConfigMap, "name: demo", "name: different")},
		{"different version", "configmaps", strings.ReplaceAll(createConfigMap, "apiVersion: v1", "apiVersion: fake.test/v1")},
		{"secret body", "configmaps", strings.ReplaceAll(createConfigMap, "kind: ConfigMap", "kind: Secret")},
		{"secret target", "secrets", strings.ReplaceAll(createConfigMap, "kind: ConfigMap", "kind: Secret")},
		{"arbitrary target", "customresourcedefinitions", createConfigMap},
		{"RBAC", "roles", createConfigMap},
	} {
		t.Run(test.name, func(t *testing.T) {
			requestAction(t, s, session, "http://localhost", "preview", createIntent(test.resource, test.yaml), 400)
		})
	}
	requestAction(t, s, session, "http://localhost", "preview", createIntent("configmaps", strings.Repeat("x", kube.MaxActionManifestSize+1)), 413)
	if calls.Load() != 0 {
		t.Fatalf("invalid create targets sent %d upstream requests", calls.Load())
	}
}

func TestCreateConflictDuringCommitDoesNotUpdateExistingObject(t *testing.T) {
	var commits atomic.Int32
	s, session, _ := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("dryRun") != "All" {
			commits.Add(1)
			fixtureActionStatus(w, 409, "AlreadyExists")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(body)
	})
	i := createIntent("configmaps", createConfigMap)
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	req := resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
	err := requestAction(t, s, session, "http://localhost", "commit", req, 409)
	if err["error"].(map[string]any)["code"] != "RESOURCE_CHANGED" {
		t.Fatalf("wrong error: %v", err)
	}
	requestAction(t, s, session, "http://localhost", "commit", req, 409)
	if commits.Load() != 1 {
		t.Fatal("unexpected repeat or fallback write")
	}
}
