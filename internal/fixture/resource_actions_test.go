package fixture

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/kube"
)

func doFixtureRequest(t *testing.T, f *FakeK8sServer, method, path, contentType string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, f.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data
}

func TestResourceActionJobCreateFixture(t *testing.T) {
	defaultServer, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(defaultServer.Close)

	validJob := batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "manual-backup-1",
			Namespace: "apps",
			Labels:    map[string]string{"origin": "manual"},
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyOnFailure,
					Containers:    []corev1.Container{{Name: "backup", Image: "backup:v1"}},
				},
			},
		},
	}

	// Without opt-in, POST must not persist a job.
	doFixtureRequest(t, defaultServer, http.MethodPost, "/apis/batch/v1/namespaces/apps/jobs", "application/json", validJob)
	if code, _ := getFixture(t, defaultServer, "/apis/batch/v1/namespaces/apps/jobs/manual-backup-1"); code != http.StatusNotFound {
		t.Fatalf("expected job not to persist without EnableResourceActionScenarios, got %d", code)
	}

	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableResourceActionScenarios()

	// Invalid names, metadata, and payloads must return 400.
	invalidJobs := []struct {
		name string
		body any
	}{
		{"malformed JSON", "{"},
		{"missing name", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps"}}},
		{"non-manual prefix", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "backup-1"}}},
		{"existing seed name", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "db-migrate"}}},
		{"trailing dash only", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "manual-"}}},
		{"uppercase", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "manual-Backup"}}},
		{"underscore", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "manual-bad_name"}}},
		{"too long 64", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "manual-" + strings.Repeat("a", 57)}}},
		{"generateName set", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "manual-gen", "generateName": "manual-"}}},
		{"wrong kind", map[string]any{"apiVersion": "batch/v1", "kind": "ConfigMap", "metadata": map[string]any{"namespace": "apps", "name": "manual-wrong-kind"}}},
		{"wrong apiVersion", map[string]any{"apiVersion": "v1", "kind": "Job", "metadata": map[string]any{"namespace": "apps", "name": "manual-wrong-ver"}}},
		{"wrong namespace", map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"namespace": "default", "name": "manual-wrong-ns"}}},
	}
	for _, tc := range invalidJobs {
		t.Run(tc.name, func(t *testing.T) {
			code, _ := doFixtureRequest(t, f, http.MethodPost, "/apis/batch/v1/namespaces/apps/jobs", "application/json", tc.body)
			if code != http.StatusBadRequest {
				t.Fatalf("%s: expected 400, got %d", tc.name, code)
			}
		})
	}

	// dryRun=All returns 201 and never persists.
	dryCode, dryBody := doFixtureRequest(t, f, http.MethodPost, "/apis/batch/v1/namespaces/apps/jobs?dryRun=All", "application/json", validJob)
	if dryCode != http.StatusCreated {
		t.Fatalf("dryRun POST job: expected 201, got %d: %s", dryCode, dryBody)
	}
	var dryJob batchv1.Job
	if err := json.Unmarshal(dryBody, &dryJob); err != nil {
		t.Fatal(err)
	}
	if dryJob.Name != validJob.Name || dryJob.Namespace != "apps" || dryJob.UID == "" || dryJob.ResourceVersion == "" {
		t.Fatalf("unexpected dry-run job response: %+v", dryJob)
	}
	if code, _ := getFixture(t, f, "/apis/batch/v1/namespaces/apps/jobs/manual-backup-1"); code != http.StatusNotFound {
		t.Fatalf("dry-run job should not persist, GET returned %d", code)
	}

	// Real POST persists the job and GET/list return it.
	createCode, createBody := doFixtureRequest(t, f, http.MethodPost, "/apis/batch/v1/namespaces/apps/jobs", "application/json", validJob)
	if createCode != http.StatusCreated {
		t.Fatalf("POST job: expected 201, got %d: %s", createCode, createBody)
	}
	getCode, getBody := getFixture(t, f, "/apis/batch/v1/namespaces/apps/jobs/manual-backup-1")
	if getCode != http.StatusOK {
		t.Fatalf("GET persisted job: expected 200, got %d: %s", getCode, getBody)
	}
	var persisted batchv1.Job
	if err := json.Unmarshal(getBody, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Kind != "Job" || persisted.APIVersion != "batch/v1" || persisted.UID == "" || persisted.ResourceVersion == "" {
		t.Fatalf("unexpected persisted job metadata: %+v", persisted)
	}
	if !reflect.DeepEqual(persisted.Spec.Template.Spec, validJob.Spec.Template.Spec) {
		t.Fatalf("persisted job spec.template.spec mismatch: got %+v want %+v", persisted.Spec.Template.Spec, validJob.Spec.Template.Spec)
	}

	// Duplicate POST conflicts with 409 both with and without dryRun=All.
	for _, suffix := range []string{"", "?dryRun=All"} {
		code, _ := doFixtureRequest(t, f, http.MethodPost, "/apis/batch/v1/namespaces/apps/jobs"+suffix, "application/json", validJob)
		if code != http.StatusConflict {
			t.Fatalf("duplicate POST%s: expected 409, got %d", suffix, code)
		}
	}

	// Omitted TypeMeta/Namespace are defaulted; exact max length 63 is accepted.
	maxName := "manual-" + strings.Repeat("a", 56)
	minimalJob := batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: maxName}}
	minCode, minBody := doFixtureRequest(t, f, http.MethodPost, "/apis/batch/v1/namespaces/apps/jobs", "application/json", minimalJob)
	if minCode != http.StatusCreated {
		t.Fatalf("max-length minimal POST job: expected 201, got %d: %s", minCode, minBody)
	}
	var createdMin batchv1.Job
	if err := json.Unmarshal(minBody, &createdMin); err != nil {
		t.Fatal(err)
	}
	if createdMin.APIVersion != "batch/v1" || createdMin.Kind != "Job" || createdMin.Namespace != "apps" || createdMin.Name != maxName {
		t.Fatalf("unexpected defaulted minimal job: %+v", createdMin)
	}
}

func TestResourceActionDeploymentPatchWithAcceptanceScenarios(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableResourceActionScenarios()
	f.EnableAcceptanceScenarios()

	// Verify CronJob apps/backup-nightly exists.
	if code, body := getFixture(t, f, "/apis/batch/v1/namespaces/apps/cronjobs/backup-nightly"); code != http.StatusOK {
		t.Fatalf("GET backup-nightly: expected 200, got %d: %s", code, body)
	}

	depCode, depBody := getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	if depCode != http.StatusOK {
		t.Fatalf("GET web-frontend: expected 200, got %d: %s", depCode, depBody)
	}
	var depBefore appsv1.Deployment
	if err := json.Unmarshal(depBody, &depBefore); err != nil {
		t.Fatal(err)
	}

	rsCode, rsBody := getFixture(t, f, "/apis/apps/v1/namespaces/apps/replicasets/web-frontend-7f98d")
	if rsCode != http.StatusOK {
		t.Fatalf("GET old RS: expected 200, got %d: %s", rsCode, rsBody)
	}
	var rsOld appsv1.ReplicaSet
	if err := json.Unmarshal(rsBody, &rsOld); err != nil {
		t.Fatal(err)
	}
	if rsOld.Annotations["deployment.kubernetes.io/revision"] != "1" {
		t.Fatalf("expected old RS revision 1, got %q", rsOld.Annotations["deployment.kubernetes.io/revision"])
	}

	// First apply a template annotation and extra label, then ensure replacing /spec/template removes them cleanly.
	prepPatch := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": depBefore.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": depBefore.ResourceVersion},
		{"op": "add", "path": "/spec/template/metadata/annotations", "value": map[string]string{"kubectl.kubernetes.io/restartedAt": "2026-12-20T00:00:00Z"}},
		{"op": "add", "path": "/spec/template/metadata/labels/pod-template-hash", "value": "6b4c9"},
	}
	prepCode, prepBody := doFixtureRequest(t, f, http.MethodPatch, "/apis/apps/v1/namespaces/apps/deployments/web-frontend", "application/json-patch+json", prepPatch)
	if prepCode != http.StatusOK {
		t.Fatalf("prep PATCH: expected 200, got %d: %s", prepCode, prepBody)
	}
	var depPrepped appsv1.Deployment
	if err := json.Unmarshal(prepBody, &depPrepped); err != nil {
		t.Fatal(err)
	}

	rollbackPatch := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": depPrepped.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": depPrepped.ResourceVersion},
		{"op": "replace", "path": "/spec/template", "value": rsOld.Spec.Template},
	}

	// Stale test op must return 409 without mutating.
	stalePatch := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": depPrepped.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": "stale-rv"},
		{"op": "replace", "path": "/spec/template", "value": rsOld.Spec.Template},
	}
	if code, _ := doFixtureRequest(t, f, http.MethodPatch, "/apis/apps/v1/namespaces/apps/deployments/web-frontend", "application/json-patch+json", stalePatch); code != http.StatusConflict {
		t.Fatalf("stale PATCH: expected 409, got %d", code)
	}

	// dryRun=All returns patched preview without persisting.
	dryCode, dryBody := doFixtureRequest(t, f, http.MethodPatch, "/apis/apps/v1/namespaces/apps/deployments/web-frontend?dryRun=All", "application/json-patch+json", rollbackPatch)
	if dryCode != http.StatusOK {
		t.Fatalf("dryRun PATCH: expected 200, got %d: %s", dryCode, dryBody)
	}
	var depDry appsv1.Deployment
	if err := json.Unmarshal(dryBody, &depDry); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(depDry.Spec.Template, rsOld.Spec.Template) {
		t.Fatalf("dryRun template mismatch: got %+v want %+v", depDry.Spec.Template, rsOld.Spec.Template)
	}
	_, afterDryBody := getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	var depAfterDry appsv1.Deployment
	if err := json.Unmarshal(afterDryBody, &depAfterDry); err != nil {
		t.Fatal(err)
	}
	if depAfterDry.ResourceVersion != depPrepped.ResourceVersion || depAfterDry.Spec.Template.Spec.Containers[0].Image != "ghcr.io/nodus/frontend:v2.0-rc1" {
		t.Fatalf("dryRun PATCH mutated deployment: %+v", depAfterDry)
	}

	// Commit PATCH replaces template cleanly (dropping prior annotation & pod-template-hash) and bumps RV.
	patchCode, patchBody := doFixtureRequest(t, f, http.MethodPatch, "/apis/apps/v1/namespaces/apps/deployments/web-frontend", "application/json-patch+json", rollbackPatch)
	if patchCode != http.StatusOK {
		t.Fatalf("commit PATCH: expected 200, got %d: %s", patchCode, patchBody)
	}
	var depAfter appsv1.Deployment
	if err := json.Unmarshal(patchBody, &depAfter); err != nil {
		t.Fatal(err)
	}
	if depAfter.ResourceVersion == depPrepped.ResourceVersion {
		t.Fatalf("expected resourceVersion to bump, stayed %q", depAfter.ResourceVersion)
	}
	if !reflect.DeepEqual(depAfter.Spec.Template, rsOld.Spec.Template) {
		t.Fatalf("rollback template did not match old RS (stale nested map/field leaked?): got %+v want %+v", depAfter.Spec.Template, rsOld.Spec.Template)
	}
	if !reflect.DeepEqual(depAfter.Annotations, depPrepped.Annotations) || !reflect.DeepEqual(depAfter.Spec.Selector, depPrepped.Spec.Selector) || *depAfter.Spec.Replicas != *depPrepped.Spec.Replicas {
		t.Fatalf("rollback PATCH unexpectedly altered non-template fields: %+v", depAfter)
	}

	// Replaying the same patch with old RV conflicts with 409.
	if code, _ := doFixtureRequest(t, f, http.MethodPatch, "/apis/apps/v1/namespaces/apps/deployments/web-frontend", "application/json-patch+json", rollbackPatch); code != http.StatusConflict {
		t.Fatalf("replayed PATCH: expected 409, got %d", code)
	}
}

func TestBulkWorkloadScenariosDefaultsAndGating(t *testing.T) {
	defaultServer, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(defaultServer.Close)
	defaultServer.EnableResourceActionScenarios()

	// Without EnableBulkWorkloadScenarios, only the original seed Deployment and StatefulSet exist.
	_, depBody := getFixture(t, defaultServer, "/apis/apps/v1/namespaces/apps/deployments")
	var depList appsv1.DeploymentList
	if err := json.Unmarshal(depBody, &depList); err != nil {
		t.Fatal(err)
	}
	if len(depList.Items) != 1 || depList.Items[0].Name != "web-frontend" {
		t.Fatalf("expected only web-frontend by default, got %+v", depList.Items)
	}
	_, stsBody := getFixture(t, defaultServer, "/apis/apps/v1/namespaces/apps/statefulsets")
	var stsList appsv1.StatefulSetList
	if err := json.Unmarshal(stsBody, &stsList); err != nil {
		t.Fatal(err)
	}
	if len(stsList.Items) != 1 || stsList.Items[0].Name != "db-cluster" {
		t.Fatalf("expected only db-cluster by default, got %+v", stsList.Items)
	}
	if code, _ := getFixture(t, defaultServer, "/apis/apps/v1/namespaces/apps/deployments/bulk-worker-a"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for bulk-worker-a without flag, got %d", code)
	}
	if code, _ := getFixture(t, defaultServer, "/apis/apps/v1/namespaces/apps/statefulsets/bulk-state-a/scale"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for bulk-state-a/scale without flag, got %d", code)
	}

	// EnableBulkWorkloadScenarios alone seeds the 4 objects and preserves acceptance without allowing writes.
	seedOnly, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(seedOnly.Close)
	seedOnly.EnableBulkWorkloadScenarios()
	seedOnly.EnableBulkWorkloadScenarios() // idempotent
	seedOnly.EnableAcceptanceScenarios()

	_, depBody = getFixture(t, seedOnly, "/apis/apps/v1/namespaces/apps/deployments")
	depList = appsv1.DeploymentList{}
	if err := json.Unmarshal(depBody, &depList); err != nil {
		t.Fatal(err)
	}
	if len(depList.Items) != 3 {
		t.Fatalf("expected 3 deployments with bulk flag, got %d", len(depList.Items))
	}
	_, stsBody = getFixture(t, seedOnly, "/apis/apps/v1/namespaces/apps/statefulsets")
	stsList = appsv1.StatefulSetList{}
	if err := json.Unmarshal(stsBody, &stsList); err != nil {
		t.Fatal(err)
	}
	if len(stsList.Items) != 3 {
		t.Fatalf("expected 3 statefulsets with bulk flag, got %d", len(stsList.Items))
	}
	// Without EnableResourceActionScenarios, PATCH does not mutate the seeded workload.
	doFixtureRequest(t, seedOnly, http.MethodPatch, "/apis/apps/v1/namespaces/apps/statefulsets/bulk-state-a", "application/json-patch+json", []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": "bulk-sts-uid-01"},
		{"op": "test", "path": "/metadata/resourceVersion", "value": "3100"},
		{"op": "add", "path": "/spec/template/metadata/annotations", "value": map[string]string{"kubectl.kubernetes.io/restartedAt": "2026-12-20T00:00:00Z"}},
	})
	_, stsAfterBody := getFixture(t, seedOnly, "/apis/apps/v1/namespaces/apps/statefulsets/bulk-state-a")
	var stsAfter appsv1.StatefulSet
	if err := json.Unmarshal(stsAfterBody, &stsAfter); err != nil {
		t.Fatal(err)
	}
	if stsAfter.ResourceVersion != "3100" || stsAfter.Spec.Template.Annotations != nil {
		t.Fatalf("expected no mutation without EnableResourceActionScenarios, got %+v", stsAfter)
	}

	// Acceptance scenario metadata on web-frontend remains intact.
	_, wfBody := getFixture(t, seedOnly, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	var wf appsv1.Deployment
	if err := json.Unmarshal(wfBody, &wf); err != nil {
		t.Fatal(err)
	}
	if wf.Annotations["deployment.kubernetes.io/revision"] != "2" || wf.Status.ObservedGeneration != 2 {
		t.Fatalf("acceptance scenario on web-frontend broken: %+v", wf)
	}
}

func TestBulkWorkloadFixtureScaleRestartAndAcceptance(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableAcceptanceScenarios()
	f.EnableResourceActionScenarios()
	f.EnableBulkWorkloadScenarios()

	// Pre-existing db-cluster StatefulSet must remain untouched by bulk write handler.
	doFixtureRequest(t, f, http.MethodPatch, "/apis/apps/v1/namespaces/apps/statefulsets/db-cluster/scale", "application/json-patch+json", []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": "sts-uid-01"},
		{"op": "test", "path": "/metadata/resourceVersion", "value": "1101"},
		{"op": "replace", "path": "/spec/replicas", "value": 5},
	})
	_, dbBody := getFixture(t, f, "/apis/apps/v1/namespaces/apps/statefulsets/db-cluster")
	var db appsv1.StatefulSet
	if err := json.Unmarshal(dbBody, &db); err != nil {
		t.Fatal(err)
	}
	if *db.Spec.Replicas != 1 || db.ResourceVersion != "1101" {
		t.Fatalf("db-cluster should not be writable by bulk scenario handler, got replicas=%d rv=%s", *db.Spec.Replicas, db.ResourceVersion)
	}

	// Verify /scale GET, dryRun=All, stale 409, commit, and 0->2 on both Deployments and StatefulSets.
	for _, tc := range []struct {
		resource, name, uid, rv string
		initial                 int32
	}{
		{"deployments", "bulk-worker-a", "bulk-deploy-uid-01", "2900", 2},
		{"deployments", "bulk-worker-b", "bulk-deploy-uid-02", "2950", 1},
		{"statefulsets", "bulk-state-a", "bulk-sts-uid-01", "3100", 2},
		{"statefulsets", "bulk-state-b", "bulk-sts-uid-02", "3150", 1},
	} {
		t.Run(tc.resource+"/"+tc.name, func(t *testing.T) {
			basePath := "/apis/apps/v1/namespaces/apps/" + tc.resource + "/" + tc.name
			scalePath := basePath + "/scale"

			code, body := getFixture(t, f, scalePath)
			if code != http.StatusOK {
				t.Fatalf("GET scale: expected 200, got %d: %s", code, body)
			}
			var scale autoscalingv1.Scale
			if err := json.Unmarshal(body, &scale); err != nil {
				t.Fatal(err)
			}
			if string(scale.UID) != tc.uid || scale.ResourceVersion != tc.rv || scale.Spec.Replicas != tc.initial {
				t.Fatalf("unexpected scale object: %+v", scale)
			}

			// Stale RV returns 409.
			stale := []map[string]any{
				{"op": "test", "path": "/metadata/uid", "value": tc.uid},
				{"op": "test", "path": "/metadata/resourceVersion", "value": "stale"},
				{"op": "replace", "path": "/spec/replicas", "value": 0},
			}
			if code, _ := doFixtureRequest(t, f, http.MethodPatch, scalePath, "application/json-patch+json", stale); code != http.StatusConflict {
				t.Fatalf("stale scale PATCH: expected 409, got %d", code)
			}

			// Scale to 0 persists and bumps RV.
			toZero := []map[string]any{
				{"op": "test", "path": "/metadata/uid", "value": tc.uid},
				{"op": "test", "path": "/metadata/resourceVersion", "value": tc.rv},
				{"op": "add", "path": "/spec/replicas", "value": 0},
			}
			dryCode, dryBody := doFixtureRequest(t, f, http.MethodPatch, scalePath+"?dryRun=All", "application/json-patch+json", toZero)
			if dryCode != http.StatusOK {
				t.Fatalf("dryRun scale PATCH: expected 200, got %d: %s", dryCode, dryBody)
			}
			_, afterDryBody := getFixture(t, f, scalePath)
			var afterDry autoscalingv1.Scale
			if err := json.Unmarshal(afterDryBody, &afterDry); err != nil {
				t.Fatal(err)
			}
			if afterDry.ResourceVersion != tc.rv || afterDry.Spec.Replicas != tc.initial {
				t.Fatalf("dryRun scale mutated state: %+v", afterDry)
			}

			// Scale to 0 persists and bumps RV.
			zeroCode, zeroBody := doFixtureRequest(t, f, http.MethodPatch, scalePath, "application/json-patch+json", toZero)
			if zeroCode != http.StatusOK {
				t.Fatalf("scale to 0: expected 200, got %d: %s", zeroCode, zeroBody)
			}
			var zeroScale autoscalingv1.Scale
			if err := json.Unmarshal(zeroBody, &zeroScale); err != nil {
				t.Fatal(err)
			}
			if zeroScale.Spec.Replicas != 0 || zeroScale.ResourceVersion == tc.rv {
				t.Fatalf("expected replicas=0 and bumped RV, got %+v", zeroScale)
			}

			// Scale back up from 0 to 3 works with actual autoscalingv1.Scale JSON (replicas omitted at 0).
			toThree := []map[string]any{
				{"op": "test", "path": "/metadata/uid", "value": tc.uid},
				{"op": "test", "path": "/metadata/resourceVersion", "value": zeroScale.ResourceVersion},
				{"op": "add", "path": "/spec/replicas", "value": 3},
			}
			threeCode, threeBody := doFixtureRequest(t, f, http.MethodPatch, scalePath, "application/json-patch+json", toThree)
			if threeCode != http.StatusOK {
				t.Fatalf("scale 0->3: expected 200, got %d: %s", threeCode, threeBody)
			}
			var threeScale autoscalingv1.Scale
			if err := json.Unmarshal(threeBody, &threeScale); err != nil {
				t.Fatal(err)
			}
			if threeScale.Spec.Replicas != 3 || threeScale.ResourceVersion == zeroScale.ResourceVersion {
				t.Fatalf("expected replicas=3 and bumped RV, got %+v", threeScale)
			}

			// Restart dryRun=All and real patch (adds annotations map).
			restartPatch := []map[string]any{
				{"op": "test", "path": "/metadata/uid", "value": tc.uid},
				{"op": "test", "path": "/metadata/resourceVersion", "value": threeScale.ResourceVersion},
				{"op": "add", "path": "/spec/template/metadata/annotations", "value": map[string]string{"kubectl.kubernetes.io/restartedAt": "2026-12-20T10:00:00Z"}},
			}
			if code, _ := doFixtureRequest(t, f, http.MethodPatch, basePath+"?dryRun=All", "application/json-patch+json", restartPatch); code != http.StatusOK {
				t.Fatalf("dryRun restart PATCH: expected 200, got %d", code)
			}
			rCode, rBody := doFixtureRequest(t, f, http.MethodPatch, basePath, "application/json-patch+json", restartPatch)
			if rCode != http.StatusOK {
				t.Fatalf("restart PATCH: expected 200, got %d: %s", rCode, rBody)
			}
			if !strings.Contains(string(rBody), "2026-12-20T10:00:00Z") {
				t.Fatalf("restart annotation missing in response: %s", rBody)
			}
		})
	}

	// Acceptance ReplicaSets remain intact alongside bulk workloads.
	if code, body := getFixture(t, f, "/apis/apps/v1/namespaces/apps/replicasets"); code != http.StatusOK {
		t.Fatalf("GET replicasets: expected 200, got %d: %s", code, body)
	} else {
		var rsList appsv1.ReplicaSetList
		if err := json.Unmarshal(body, &rsList); err != nil || len(rsList.Items) != 2 {
			t.Fatalf("expected 2 acceptance replicasets, got %d (err=%v)", len(rsList.Items), err)
		}
	}
}

func TestBulkWorkloadKubeClientScaleAndRestart(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.EnableAcceptanceScenarios()
	f.EnableResourceActionScenarios()
	f.EnableBulkWorkloadScenarios()

	kubeconfig, err := f.GenerateKubeconfig("nodus-fixture")
	if err != nil {
		t.Fatal(err)
	}
	client, err := kube.NewK8sClient(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	zero := int32(0)
	three := int32(3)
	for _, tc := range []struct {
		resource, scaleName, restartName string
	}{
		{"deployments", "bulk-worker-a", "bulk-worker-b"},
		{"statefulsets", "bulk-state-a", "bulk-state-b"},
	} {
		// Scale 2 -> 0 -> 3 via kube.K8sClient over JSON wire.
		scaleZero := kube.WorkloadIntent{Action: "scale", Resource: tc.resource, Namespace: "apps", Name: tc.scaleName, Replicas: &zero}
		prev, err := client.PreviewWorkloadAction(ctx, scaleZero)
		if err != nil {
			t.Fatalf("%s/%s preview scale->0: %v", tc.resource, tc.scaleName, err)
		}
		if prev.Before != int32(2) || prev.After != int32(0) {
			t.Fatalf("%s/%s unexpected scale->0 preview: %+v", tc.resource, tc.scaleName, prev)
		}
		if err := client.CommitWorkloadAction(ctx, scaleZero, prev.Version); err != nil {
			t.Fatalf("%s/%s commit scale->0: %v", tc.resource, tc.scaleName, err)
		}
		// Reusing stale version must fail with conflict.
		if err := client.CommitWorkloadAction(ctx, scaleZero, prev.Version); err == nil {
			t.Fatalf("%s/%s expected stale version commit to fail", tc.resource, tc.scaleName)
		}

		scaleThree := kube.WorkloadIntent{Action: "scale", Resource: tc.resource, Namespace: "apps", Name: tc.scaleName, Replicas: &three}
		prevUp, err := client.PreviewWorkloadAction(ctx, scaleThree)
		if err != nil {
			t.Fatalf("%s/%s preview scale 0->3: %v", tc.resource, tc.scaleName, err)
		}
		if prevUp.Before != int32(0) || prevUp.After != int32(3) {
			t.Fatalf("%s/%s unexpected scale 0->3 preview: %+v", tc.resource, tc.scaleName, prevUp)
		}
		if err := client.CommitWorkloadAction(ctx, scaleThree, prevUp.Version); err != nil {
			t.Fatalf("%s/%s commit scale 0->3: %v", tc.resource, tc.scaleName, err)
		}

		// Restart preserves existing annotations and supports updating restartedAt.
		seedBase := "/apis/apps/v1/namespaces/apps/" + tc.resource + "/" + tc.restartName
		_, beforeSeed := getFixture(t, f, seedBase)
		var metaObj struct {
			Metadata metav1.ObjectMeta `json:"metadata"`
		}
		if err := json.Unmarshal(beforeSeed, &metaObj); err != nil {
			t.Fatal(err)
		}
		seedCode, seedBody := doFixtureRequest(t, f, http.MethodPatch, seedBase, "application/json-patch+json", []map[string]any{
			{"op": "test", "path": "/metadata/uid", "value": metaObj.Metadata.UID},
			{"op": "test", "path": "/metadata/resourceVersion", "value": metaObj.Metadata.ResourceVersion},
			{"op": "add", "path": "/spec/template/metadata/annotations", "value": map[string]string{"preserve": "yes"}},
		})
		if seedCode != http.StatusOK {
			t.Fatalf("%s/%s seed annotation: expected 200, got %d: %s", tc.resource, tc.restartName, seedCode, seedBody)
		}
		restart := kube.WorkloadIntent{Action: "restart", Resource: tc.resource, Namespace: "apps", Name: tc.restartName}
		r1, err := client.PreviewWorkloadAction(ctx, restart)
		if err != nil {
			t.Fatalf("%s/%s preview restart #1: %v", tc.resource, tc.restartName, err)
		}
		if err := client.CommitWorkloadAction(ctx, restart, r1.Version); err != nil {
			t.Fatalf("%s/%s commit restart #1: %v", tc.resource, tc.restartName, err)
		}
		_, afterR1 := getFixture(t, f, seedBase)
		if !strings.Contains(string(afterR1), `"preserve":"yes"`) || !strings.Contains(string(afterR1), r1.After.(string)) {
			t.Fatalf("%s/%s restart #1 did not preserve annotations: %s", tc.resource, tc.restartName, afterR1)
		}
		r2, err := client.PreviewWorkloadAction(ctx, restart)
		if err != nil {
			t.Fatalf("%s/%s preview restart #2: %v", tc.resource, tc.restartName, err)
		}
		if r2.Before != r1.After {
			t.Fatalf("%s/%s expected restart #2 before=%q to match #1 after=%q", tc.resource, tc.restartName, r2.Before, r1.After)
		}
		if err := client.CommitWorkloadAction(ctx, restart, r2.Version); err != nil {
			t.Fatalf("%s/%s commit restart #2: %v", tc.resource, tc.restartName, err)
		}
		_, afterR2 := getFixture(t, f, seedBase)
		if !strings.Contains(string(afterR2), `"preserve":"yes"`) || !strings.Contains(string(afterR2), r2.After.(string)) {
			t.Fatalf("%s/%s restart #2 did not preserve annotations: %s", tc.resource, tc.restartName, afterR2)
		}
	}
}

func TestWorkloadRestartHandlesEmptyAnnotationsMap(t *testing.T) {
	// Return a non-nil empty annotations map on GET while applying the patch against
	// standard Go JSON serialization (which omits empty annotations due to omitempty).
	dep := appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "apps", UID: "dep-uid-empty", ResourceVersion: "10"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "demo"}, Annotations: map[string]string{}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:v1"}}},
			},
		},
	}
	var gotPatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"demo","namespace":"apps","uid":"dep-uid-empty","resourceVersion":"10"},"spec":{"template":{"metadata":{"labels":{"app":"demo"},"annotations":{}},"spec":{"containers":[{"name":"app","image":"app:v1"}]}}}}`))
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			apiFixtureStatus(w, http.StatusBadRequest)
			return
		}
		gotPatch = string(raw)
		patch, err := jsonpatch.DecodePatch(raw)
		if err != nil {
			apiFixtureStatus(w, http.StatusBadRequest)
			return
		}
		before, _ := json.Marshal(dep)
		after, err := patch.Apply(before)
		if err != nil {
			apiFixtureStatus(w, http.StatusConflict)
			return
		}
		_, _ = w.Write(after)
	}))
	t.Cleanup(srv.Close)

	client, err := kube.NewK8sClient([]byte("apiVersion: v1\nkind: Config\nclusters:\n- name: t\n  cluster:\n    server: " + srv.URL + "\ncontexts:\n- name: t\n  context:\n    cluster: t\ncurrent-context: t\n"))
	if err != nil {
		t.Fatal(err)
	}
	intent := kube.WorkloadIntent{Action: "restart", Resource: "deployments", Namespace: "apps", Name: "demo"}
	prev, err := client.PreviewWorkloadAction(context.Background(), intent)
	if err != nil {
		t.Fatalf("preview restart with empty annotations map failed: %v", err)
	}
	if !strings.Contains(gotPatch, `{"op":"test","path":"/metadata/uid","value":"dep-uid-empty"}`) ||
		!strings.Contains(gotPatch, `{"op":"test","path":"/metadata/resourceVersion","value":"10"}`) ||
		!strings.Contains(gotPatch, `{"op":"add","path":"/spec/template/metadata/annotations","value":{"kubectl.kubernetes.io/restartedAt":`) {
		t.Fatalf("unexpected patch ops for empty annotations map: %s", gotPatch)
	}
	if err := client.CommitWorkloadAction(context.Background(), intent, prev.Version); err != nil {
		t.Fatalf("commit restart with empty annotations map failed: %v", err)
	}
}
