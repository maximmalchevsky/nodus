package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/kube"
)

type deleteFixture struct {
	mu                               sync.Mutex
	path, kind, apiVersion           string
	uid, rv                          string
	terminating, denied, unavailable bool
	gets, dryRuns, writes, accepted  int
}

func (f *deleteFixture) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != f.path {
		fixtureActionStatus(w, 404, "NotFound")
		return
	}
	if r.Method == http.MethodGet {
		f.gets++
		metadata := map[string]any{"name": "demo", "namespace": "apps", "uid": f.uid, "resourceVersion": f.rv}
		if f.terminating {
			metadata["deletionTimestamp"] = "2026-11-20T00:00:00Z"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": f.apiVersion, "kind": f.kind, "metadata": metadata})
		return
	}
	if r.Method != http.MethodDelete {
		fixtureActionStatus(w, 405, "MethodNotAllowed")
		return
	}
	var opts metav1.DeleteOptions
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&opts) != nil || opts.PropagationPolicy == nil || *opts.PropagationPolicy != metav1.DeletePropagationForeground || opts.GracePeriodSeconds != nil || opts.OrphanDependents != nil || opts.IgnoreStoreReadErrorWithClusterBreakingPotential != nil || opts.Preconditions == nil || opts.Preconditions.UID == nil || opts.Preconditions.ResourceVersion == nil {
		fixtureActionStatus(w, 400, "BadRequest")
		return
	}
	dryRun := len(opts.DryRun) == 1 && opts.DryRun[0] == metav1.DryRunAll
	if dryRun {
		f.dryRuns++
	} else {
		f.writes++
	}
	if f.denied {
		fixtureActionStatus(w, 403, "Forbidden")
		return
	}
	if f.unavailable && !dryRun {
		fixtureActionStatus(w, 503, "ServiceUnavailable")
		return
	}
	if string(*opts.Preconditions.UID) != f.uid || *opts.Preconditions.ResourceVersion != f.rv {
		fixtureActionStatus(w, 409, "Conflict")
		return
	}
	if !dryRun {
		f.accepted++
		f.terminating = true
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Success", "code": 202})
}

func deleteIntent(resource string) resourceActionIntent {
	return resourceActionIntent{WorkloadIntent: kube.WorkloadIntent{Action: "delete", Resource: resource, Namespace: "apps", Name: "demo"}}
}

func TestDeleteSingleResourceRequiresExactTypedNameAndPreview(t *testing.T) {
	for _, tc := range []struct{ resource, kind, apiVersion, prefix string }{
		{"deployments", "Deployment", "apps/v1", "/apis/apps/v1"},
		{"statefulsets", "StatefulSet", "apps/v1", "/apis/apps/v1"},
		{"services", "Service", "v1", "/api/v1"},
		{"configmaps", "ConfigMap", "v1", "/api/v1"},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			f := &deleteFixture{path: fmt.Sprintf("%s/namespaces/apps/%s/demo", tc.prefix, tc.resource), kind: tc.kind, apiVersion: tc.apiVersion, uid: "one", rv: "opaque-1"}
			s, session, other := actionHTTPTestServer(t, true, f.handle)
			i := deleteIntent(tc.resource)
			p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
			if !strings.Contains(p["effect"].(string), "Foreground") || f.dryRuns != 1 || f.writes != 0 || f.terminating {
				t.Fatalf("preview had unexpected effect: %v", p)
			}
			req := resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
			requestAction(t, s, session, "http://localhost", "commit", req, 400)
			for _, name := range []string{"wrong", "DEMO", "demo "} {
				req.TypedName = &name
				requestAction(t, s, session, "http://localhost", "commit", req, 400)
			}
			req.TypedName = &i.Name
			requestAction(t, s, other, "http://localhost", "commit", req, 409)
			if f.writes != 0 {
				t.Fatal("unconfirmed deletion reached upstream")
			}
			result := requestAction(t, s, session, "http://localhost", "commit", req, 200)
			if result["accepted"] != true || f.accepted != 1 || !f.terminating {
				t.Fatal("deletion request was not accepted")
			}
			requestAction(t, s, session, "http://localhost", "commit", req, 409)
			terminating := requestAction(t, s, session, "http://localhost", "preview", i, 409)
			if !strings.Contains(terminating["error"].(map[string]any)["message"].(string), "terminating") || f.writes != 1 || f.dryRuns != 1 {
				t.Fatal("terminal state caused an additional delete")
			}
		})
	}
}

func newConfigMapDeleteFixture() *deleteFixture {
	return &deleteFixture{path: "/api/v1/namespaces/apps/configmaps/demo", kind: "ConfigMap", apiVersion: "v1", uid: "one", rv: "opaque-1"}
}

func TestDeleteDoesNotRemoveRecreatedOrUpdatedResource(t *testing.T) {
	for _, field := range []string{"UID", "RV"} {
		t.Run(field, func(t *testing.T) {
			f := newConfigMapDeleteFixture()
			s, session, _ := actionHTTPTestServer(t, true, f.handle)
			i := deleteIntent("configmaps")
			p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
			f.mu.Lock()
			if field == "UID" {
				f.uid = "new-object"
			} else {
				f.rv = "opaque-2"
			}
			f.mu.Unlock()
			req := resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true, TypedName: &i.Name}
			err := requestAction(t, s, session, "http://localhost", "commit", req, 409)
			if err["error"].(map[string]any)["code"] != "RESOURCE_CHANGED" || f.accepted != 0 || f.terminating {
				t.Fatal("stale target was deleted")
			}
			requestAction(t, s, session, "http://localhost", "commit", req, 409)
			if f.writes != 1 {
				t.Fatal("conflicted delete was retried")
			}
		})
	}
}

func TestDeleteRejectsDangerousTargetsAndDryRunDenial(t *testing.T) {
	f := newConfigMapDeleteFixture()
	s, session, _ := actionHTTPTestServer(t, true, f.handle)
	for _, resource := range []string{"secrets", "namespaces", "roles", "customresourcedefinitions", "configmaps/demo"} {
		requestAction(t, s, session, "http://localhost", "preview", deleteIntent(resource), 400)
	}
	i := deleteIntent("configmaps")
	i.Name = ""
	requestAction(t, s, session, "http://localhost", "preview", i, 400)
	i = deleteIntent("configmaps")
	i.Namespace = "*"
	requestAction(t, s, session, "http://localhost", "preview", i, 400)
	requestAction(t, s, session, "http://localhost", "preview", map[string]any{"action": "delete", "resource": "configmaps", "namespace": "apps", "name": "demo", "force": true}, 400)
	if f.gets != 0 || f.dryRuns != 0 || f.writes != 0 {
		t.Fatal("unsupported delete targets reached upstream")
	}
	f.denied = true
	p := requestAction(t, s, session, "http://localhost", "preview", deleteIntent("configmaps"), 403)
	if p["previewId"] != nil || f.writes != 0 {
		t.Fatal("denied dry run issued a delete confirmation")
	}
}

func TestDeleteIndeterminateCommitIsNotRetried(t *testing.T) {
	f := newConfigMapDeleteFixture()
	f.unavailable = true
	s, session, _ := actionHTTPTestServer(t, true, f.handle)
	i := deleteIntent("configmaps")
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	req := resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true, TypedName: &i.Name}
	err := requestAction(t, s, session, "http://localhost", "commit", req, 502)
	if err["error"].(map[string]any)["code"] != "OUTCOME_UNKNOWN" {
		t.Fatal("uncertain delete should be reported as unknown")
	}
	requestAction(t, s, session, "http://localhost", "commit", req, 409)
	if f.writes != 1 {
		t.Fatal("uncertain delete was retried")
	}
}
