package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"nodus/internal/fixture"
	"nodus/internal/security"
)

func workloadOpServer(t *testing.T) (*Server, *security.Session, *fixture.FakeK8sServer) {
	t.Helper()
	s, session, f := helmServer(t, "")
	f.EnableAcceptanceScenarios()
	f.EnableResourceActionScenarios()
	return s, session, f
}

func rawFixtureGet(t *testing.T, f *fixture.FakeK8sServer, path string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.Token)
	resp, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func assertWorkloadPreviewSummary(t *testing.T, preview map[string]any, token string) string {
	t.Helper()
	id, ok := preview["previewId"].(string)
	if !ok || id == "" {
		t.Fatalf("expected non-empty previewId string, got %#v", preview["previewId"])
	}
	expiresAt, ok := preview["expiresAt"].(string)
	if !ok || expiresAt == "" {
		t.Fatalf("expected non-empty expiresAt ISO string, got %#v", preview["expiresAt"])
	}
	if _, err := time.Parse(time.RFC3339Nano, expiresAt); err != nil {
		t.Fatalf("expected RFC3339/ISO expiresAt, got %q: %v", expiresAt, err)
	}
	before, ok := preview["before"].(string)
	if !ok || strings.TrimSpace(before) == "" {
		t.Fatalf("expected non-empty plain string before, got %#v", preview["before"])
	}
	after, ok := preview["after"].(string)
	if !ok || strings.TrimSpace(after) == "" {
		t.Fatalf("expected non-empty plain string after, got %#v", preview["after"])
	}
	for _, secret := range []string{token, "canary-"} {
		if secret != "" && (strings.Contains(before, secret) || strings.Contains(after, secret)) {
			t.Fatalf("preview summary leaked sensitive data: before=%q after=%q", before, after)
		}
	}
	return id
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		if nested, ok := v.(map[string]any); ok {
			out[k] = cloneMap(nested)
		} else {
			out[k] = v
		}
	}
	return out
}

func TestWorkloadOperationsRunJobContractAndPersistence(t *testing.T) {
	const origin = "http://localhost"
	s, session, f := workloadOpServer(t)

	cronCode, cronBody := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/cronjobs/backup-nightly")
	if cronCode != http.StatusOK {
		t.Fatalf("GET backup-nightly: expected 200, got %d: %s", cronCode, cronBody)
	}
	var cronBefore batchv1.CronJob
	if err := json.Unmarshal(cronBody, &cronBefore); err != nil {
		t.Fatal(err)
	}
	listCode, listBody := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/jobs")
	if listCode != http.StatusOK {
		t.Fatalf("GET jobs: expected 200, got %d", listCode)
	}
	var jobsBefore batchv1.JobList
	if err := json.Unmarshal(listBody, &jobsBefore); err != nil {
		t.Fatal(err)
	}

	const jobName = "manual-backup-1"
	intent := map[string]any{
		"action":          "runJob",
		"namespace":       cronBefore.Namespace,
		"name":            cronBefore.Name,
		"uid":             string(cronBefore.UID),
		"resourceVersion": cronBefore.ResourceVersion,
		"jobName":         jobName,
	}

	// Origin / session guards on preview.
	requestAction(t, s, session, "", "workload/preview", intent, http.StatusForbidden)
	requestAction(t, s, session, "http://elsewhere.test", "workload/preview", intent, http.StatusForbidden)
	requestAction(t, s, nil, origin, "workload/preview", intent, http.StatusForbidden)

	// Invalid jobName, extra replicaSet, and unknown action must return 400.
	badMissingJobName := cloneMap(intent)
	delete(badMissingJobName, "jobName")
	badExtraRS := cloneMap(intent)
	badExtraRS["replicaSet"] = map[string]any{"name": "web-frontend-7f98d", "uid": "rs-uid-01", "resourceVersion": "1001", "revision": "1"}
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"missing jobName", badMissingJobName},
		{"empty jobName", map[string]any{"action": "runJob", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": ""}},
		{"missing manual prefix", map[string]any{"action": "runJob", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": "backup-now"}},
		{"manual dash only", map[string]any{"action": "runJob", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": "manual-"}},
		{"uppercase jobName", map[string]any{"action": "runJob", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": "manual-Backup"}},
		{"underscore jobName", map[string]any{"action": "runJob", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": "manual-bad_name"}},
		{"jobName over 63 chars", map[string]any{"action": "runJob", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": "manual-" + strings.Repeat("a", 57)}},
		{"extra replicaSet field", badExtraRS},
		{"unsupported action", map[string]any{"action": "restart", "namespace": "apps", "name": cronBefore.Name, "uid": string(cronBefore.UID), "resourceVersion": cronBefore.ResourceVersion, "jobName": jobName}},
	} {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			requestAction(t, s, session, origin, "workload/preview", tc.body, http.StatusBadRequest)
		})
	}

	// Stale UID and RV on CronJob preview must return 409.
	staleUID := cloneMap(intent)
	staleUID["uid"] = "stale-cron-uid"
	requestAction(t, s, session, origin, "workload/preview", staleUID, http.StatusConflict)
	staleRV := cloneMap(intent)
	staleRV["resourceVersion"] = "stale-rv"
	requestAction(t, s, session, origin, "workload/preview", staleRV, http.StatusConflict)

	// Valid preview with max-length 63 jobName must succeed without persisting.
	maxName := "manual-" + strings.Repeat("a", 56)
	maxIntent := cloneMap(intent)
	maxIntent["jobName"] = maxName
	maxPreview := requestAction(t, s, session, origin, "workload/preview", maxIntent, http.StatusOK)
	assertWorkloadPreviewSummary(t, maxPreview, f.Token)
	if code, _ := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/jobs/"+maxName); code != http.StatusNotFound {
		t.Fatalf("dry-run max-length job persisted unexpectedly, GET status %d", code)
	}

	// Issue two previews for the same jobName; dry run must not persist or mutate CronJob.
	firstPreview := requestAction(t, s, session, origin, "workload/preview", intent, http.StatusOK)
	firstID := assertWorkloadPreviewSummary(t, firstPreview, f.Token)
	secondPreview := requestAction(t, s, session, origin, "workload/preview", intent, http.StatusOK)
	secondID := assertWorkloadPreviewSummary(t, secondPreview, f.Token)

	if code, _ := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/jobs/"+jobName); code != http.StatusNotFound {
		t.Fatalf("preview mutated cluster: expected 404 for %s, got %d", jobName, code)
	}
	_, cronAfterDryBody := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/cronjobs/backup-nightly")
	var cronAfterDry batchv1.CronJob
	if err := json.Unmarshal(cronAfterDryBody, &cronAfterDry); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cronBefore, cronAfterDry) {
		t.Fatalf("preview mutated source CronJob: before=%+v after=%+v", cronBefore, cronAfterDry)
	}

	// Invalid commit envelopes and wrong typedName must return 400.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"unconfirmed", map[string]any{"intent": intent, "previewId": firstID, "confirmed": false, "typedName": cronBefore.Name}},
		{"missing previewId", map[string]any{"intent": intent, "confirmed": true, "typedName": cronBefore.Name}},
		{"empty typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": ""}},
		{"wrong typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": "wrong"}},
		{"jobName as typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": jobName}},
		{"wrong case typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": strings.ToUpper(cronBefore.Name)}},
	} {
		t.Run("bad_commit_"+tc.name, func(t *testing.T) {
			requestAction(t, s, session, origin, "workload/commit", tc.body, http.StatusBadRequest)
		})
	}

	// Different session and modified intents must return 409 PREVIEW_INVALID.
	commitReq := map[string]any{
		"intent":    intent,
		"previewId": firstID,
		"confirmed": true,
		"typedName": cronBefore.Name,
	}
	if code := errCode(requestAction(t, s, s.cfg.Sessions.CreateSession(), origin, "workload/commit", commitReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("different session commit: expected PREVIEW_INVALID, got %q", code)
	}
	modifiedJob := cloneMap(intent)
	modifiedJob["jobName"] = "manual-backup-2"
	modifiedReq := map[string]any{"intent": modifiedJob, "previewId": firstID, "confirmed": true, "typedName": cronBefore.Name}
	if code := errCode(requestAction(t, s, session, origin, "workload/commit", modifiedReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("modified jobName commit: expected PREVIEW_INVALID, got %q", code)
	}
	modifiedRV := cloneMap(intent)
	modifiedRV["resourceVersion"] = "9999"
	modifiedRVReq := map[string]any{"intent": modifiedRV, "previewId": firstID, "confirmed": true, "typedName": cronBefore.Name}
	if code := errCode(requestAction(t, s, session, origin, "workload/commit", modifiedRVReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("modified RV commit: expected PREVIEW_INVALID, got %q", code)
	}

	// Successful commit returns {accepted: true}.
	accepted := requestAction(t, s, session, origin, "workload/commit", commitReq, http.StatusOK)
	if accepted["accepted"] != true {
		t.Fatalf("expected accepted:true, got %#v", accepted)
	}

	// Replay is rejected with 409 PREVIEW_INVALID.
	if code := errCode(requestAction(t, s, session, origin, "workload/commit", commitReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("replayed runJob commit: expected PREVIEW_INVALID, got %q", code)
	}

	// Committing the second preview for the now-existing jobName conflicts with 409.
	conflictReq := map[string]any{"intent": intent, "previewId": secondID, "confirmed": true, "typedName": cronBefore.Name}
	requestAction(t, s, session, origin, "workload/commit", conflictReq, http.StatusConflict)

	// Previewing an already-existing jobName conflicts with 409.
	requestAction(t, s, session, origin, "workload/preview", intent, http.StatusConflict)

	// Persisted job matches CronJob jobTemplate spec; source CronJob is unchanged.
	jobCode, jobBody := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/jobs/"+jobName)
	if jobCode != http.StatusOK {
		t.Fatalf("GET persisted job %s: expected 200, got %d: %s", jobName, jobCode, jobBody)
	}
	var persistedJob batchv1.Job
	if err := json.Unmarshal(jobBody, &persistedJob); err != nil {
		t.Fatal(err)
	}
	if persistedJob.Name != jobName || persistedJob.Namespace != "apps" {
		t.Fatalf("unexpected persisted job identity: %s/%s", persistedJob.Namespace, persistedJob.Name)
	}
	if !reflect.DeepEqual(persistedJob.Spec.Template.Spec, cronBefore.Spec.JobTemplate.Spec.Template.Spec) {
		t.Fatalf("persisted job template spec mismatch:\ngot:  %+v\nwant: %+v", persistedJob.Spec.Template.Spec, cronBefore.Spec.JobTemplate.Spec.Template.Spec)
	}
	_, cronAfterBody := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/cronjobs/backup-nightly")
	var cronAfter batchv1.CronJob
	if err := json.Unmarshal(cronAfterBody, &cronAfter); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cronBefore, cronAfter) {
		t.Fatalf("commit mutated source CronJob: before=%+v after=%+v", cronBefore, cronAfter)
	}
	_, listAfterBody := rawFixtureGet(t, f, "/apis/batch/v1/namespaces/apps/jobs")
	var jobsAfter batchv1.JobList
	if err := json.Unmarshal(listAfterBody, &jobsAfter); err != nil {
		t.Fatal(err)
	}
	if len(jobsAfter.Items) != len(jobsBefore.Items)+1 {
		t.Fatalf("expected exactly one new persisted job, before=%d after=%d", len(jobsBefore.Items), len(jobsAfter.Items))
	}
}

func TestWorkloadOperationsRollbackContractAndTemplateOnly(t *testing.T) {
	const origin = "http://localhost"
	s, session, f := workloadOpServer(t)

	depCode, depBody := rawFixtureGet(t, f, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	if depCode != http.StatusOK {
		t.Fatalf("GET web-frontend: expected 200, got %d: %s", depCode, depBody)
	}
	var depBefore appsv1.Deployment
	if err := json.Unmarshal(depBody, &depBefore); err != nil {
		t.Fatal(err)
	}
	rsOldCode, rsOldBody := rawFixtureGet(t, f, "/apis/apps/v1/namespaces/apps/replicasets/web-frontend-7f98d")
	if rsOldCode != http.StatusOK {
		t.Fatalf("GET web-frontend-7f98d: expected 200, got %d", rsOldCode)
	}
	var rsOld appsv1.ReplicaSet
	if err := json.Unmarshal(rsOldBody, &rsOld); err != nil {
		t.Fatal(err)
	}
	rsNewCode, rsNewBody := rawFixtureGet(t, f, "/apis/apps/v1/namespaces/apps/replicasets/web-frontend-6b4c9")
	if rsNewCode != http.StatusOK {
		t.Fatalf("GET web-frontend-6b4c9: expected 200, got %d", rsNewCode)
	}
	var rsNew appsv1.ReplicaSet
	if err := json.Unmarshal(rsNewBody, &rsNew); err != nil {
		t.Fatal(err)
	}

	intent := map[string]any{
		"action":          "rollback",
		"namespace":       depBefore.Namespace,
		"name":            depBefore.Name,
		"uid":             string(depBefore.UID),
		"resourceVersion": depBefore.ResourceVersion,
		"replicaSet": map[string]any{
			"name":            rsOld.Name,
			"uid":             string(rsOld.UID),
			"resourceVersion": rsOld.ResourceVersion,
			"revision":        rsOld.Annotations["deployment.kubernetes.io/revision"],
		},
	}

	// Invalid rollback intents must return 400.
	missingRS := cloneMap(intent)
	delete(missingRS, "replicaSet")
	extraJobName := cloneMap(intent)
	extraJobName["jobName"] = "manual-extra"
	for _, field := range []string{"name", "uid", "resourceVersion", "revision"} {
		badRS := cloneMap(intent["replicaSet"].(map[string]any))
		delete(badRS, field)
		badIntent := cloneMap(intent)
		badIntent["replicaSet"] = badRS
		requestAction(t, s, session, origin, "workload/preview", badIntent, http.StatusBadRequest)
	}
	requestAction(t, s, session, origin, "workload/preview", missingRS, http.StatusBadRequest)
	requestAction(t, s, session, origin, "workload/preview", extraJobName, http.StatusBadRequest)

	// Stale Deployment UID/RV and mismatching ReplicaSet UID/RV/revision must return 409.
	for _, tc := range []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{"stale deployment uid", func(m map[string]any) { m["uid"] = "stale-deploy-uid" }},
		{"stale deployment rv", func(m map[string]any) { m["resourceVersion"] = "stale-deploy-rv" }},
		{"mismatching rs uid", func(m map[string]any) { m["replicaSet"].(map[string]any)["uid"] = "wrong-rs-uid" }},
		{"mismatching rs rv", func(m map[string]any) { m["replicaSet"].(map[string]any)["resourceVersion"] = "wrong-rs-rv" }},
		{"mismatching rs revision", func(m map[string]any) { m["replicaSet"].(map[string]any)["revision"] = "99" }},
		{"current revision mismatch", func(m map[string]any) { m["replicaSet"].(map[string]any)["revision"] = "2" }},
	} {
		t.Run("conflict_"+tc.name, func(t *testing.T) {
			bad := cloneMap(intent)
			tc.mutate(bad)
			requestAction(t, s, session, origin, "workload/preview", bad, http.StatusConflict)
		})
	}

	// Issue two previews; dry run must not mutate Deployment and before/after must differ.
	firstPreview := requestAction(t, s, session, origin, "workload/preview", intent, http.StatusOK)
	firstID := assertWorkloadPreviewSummary(t, firstPreview, f.Token)
	if firstPreview["before"].(string) == firstPreview["after"].(string) {
		t.Fatalf("expected rollback before and after summaries to differ: %q", firstPreview["before"])
	}
	secondPreview := requestAction(t, s, session, origin, "workload/preview", intent, http.StatusOK)
	secondID := assertWorkloadPreviewSummary(t, secondPreview, f.Token)

	_, depAfterDryBody := rawFixtureGet(t, f, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	var depAfterDry appsv1.Deployment
	if err := json.Unmarshal(depAfterDryBody, &depAfterDry); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(depBefore, depAfterDry) {
		t.Fatalf("rollback preview mutated Deployment: before=%+v after=%+v", depBefore, depAfterDry)
	}

	// Wrong typedName and incomplete commit envelopes must return 400.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"unconfirmed", map[string]any{"intent": intent, "previewId": firstID, "confirmed": false, "typedName": depBefore.Name}},
		{"missing previewId", map[string]any{"intent": intent, "confirmed": true, "typedName": depBefore.Name}},
		{"empty typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": ""}},
		{"wrong typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": "wrong"}},
		{"rs name as typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": rsOld.Name}},
		{"wrong case typedName", map[string]any{"intent": intent, "previewId": firstID, "confirmed": true, "typedName": strings.ToUpper(depBefore.Name)}},
	} {
		t.Run("bad_commit_"+tc.name, func(t *testing.T) {
			requestAction(t, s, session, origin, "workload/commit", tc.body, http.StatusBadRequest)
		})
	}

	// Different session and modified intent must return 409 PREVIEW_INVALID.
	commitReq := map[string]any{
		"intent":    intent,
		"previewId": firstID,
		"confirmed": true,
		"typedName": depBefore.Name,
	}
	if code := errCode(requestAction(t, s, s.cfg.Sessions.CreateSession(), origin, "workload/commit", commitReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("different session rollback commit: expected PREVIEW_INVALID, got %q", code)
	}
	modifiedIntent := cloneMap(intent)
	modifiedIntent["replicaSet"].(map[string]any)["name"] = rsNew.Name
	modifiedIntent["replicaSet"].(map[string]any)["uid"] = string(rsNew.UID)
	modifiedIntent["replicaSet"].(map[string]any)["resourceVersion"] = rsNew.ResourceVersion
	modifiedIntent["replicaSet"].(map[string]any)["revision"] = rsNew.Annotations["deployment.kubernetes.io/revision"]
	modifiedReq := map[string]any{"intent": modifiedIntent, "previewId": firstID, "confirmed": true, "typedName": depBefore.Name}
	if code := errCode(requestAction(t, s, session, origin, "workload/commit", modifiedReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("modified RS rollback commit: expected PREVIEW_INVALID, got %q", code)
	}

	// Successful commit returns {accepted: true}.
	accepted := requestAction(t, s, session, origin, "workload/commit", commitReq, http.StatusOK)
	if accepted["accepted"] != true {
		t.Fatalf("expected accepted:true, got %#v", accepted)
	}

	// Replay and stale second preview are rejected with 409.
	if code := errCode(requestAction(t, s, session, origin, "workload/commit", commitReq, http.StatusConflict)); code != "PREVIEW_INVALID" {
		t.Fatalf("replayed rollback commit: expected PREVIEW_INVALID, got %q", code)
	}
	staleCommitReq := map[string]any{"intent": intent, "previewId": secondID, "confirmed": true, "typedName": depBefore.Name}
	requestAction(t, s, session, origin, "workload/commit", staleCommitReq, http.StatusConflict)

	// Verify only Deployment spec.template (plus fixture-bumped resourceVersion) changed.
	_, depAfterBody := rawFixtureGet(t, f, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	var depAfter appsv1.Deployment
	if err := json.Unmarshal(depAfterBody, &depAfter); err != nil {
		t.Fatal(err)
	}
	if depAfter.ResourceVersion == depBefore.ResourceVersion {
		t.Fatalf("expected Deployment resourceVersion to change after rollback, stayed %q", depAfter.ResourceVersion)
	}
	if !reflect.DeepEqual(depAfter.Spec.Template, rsOld.Spec.Template) {
		t.Fatalf("Deployment spec.template mismatch:\ngot:  %+v\nwant: %+v", depAfter.Spec.Template, rsOld.Spec.Template)
	}
	expected := depBefore.DeepCopy()
	expected.ResourceVersion = depAfter.ResourceVersion
	expected.Spec.Template = rsOld.Spec.Template
	if !reflect.DeepEqual(&depAfter, expected) {
		t.Fatalf("rollback modified fields outside Deployment spec.template:\ngot:  %+v\nwant: %+v", depAfter, *expected)
	}

	// Verify ReplicaSets themselves were untouched.
	for _, tc := range []struct {
		name string
		want appsv1.ReplicaSet
	}{
		{rsOld.Name, rsOld},
		{rsNew.Name, rsNew},
	} {
		_, rsAfterBody := rawFixtureGet(t, f, "/apis/apps/v1/namespaces/apps/replicasets/"+tc.name)
		var rsAfter appsv1.ReplicaSet
		if err := json.Unmarshal(rsAfterBody, &rsAfter); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(tc.want, rsAfter) {
			t.Fatalf("rollback modified ReplicaSet %s", tc.name)
		}
	}
}

func TestWorkloadOperationsRejectsNonOwnedReplicaSet(t *testing.T) {
	controllerTrue := true
	controllerFalse := false
	three := int32(3)
	one := int32(1)
	dep := appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: "web-frontend", Namespace: "apps", UID: "deploy-uid-01", ResourceVersion: "901", Annotations: map[string]string{"deployment.kubernetes.io/revision": "2"}},
		Spec: appsv1.DeploymentSpec{
			Replicas: &three,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v2.0"}}},
			},
		},
	}
	makeRS := func(name, uid string, owners []metav1.OwnerReference) appsv1.ReplicaSet {
		return appsv1.ReplicaSet{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", UID: types.UID(uid), ResourceVersion: "1001", Annotations: map[string]string{"deployment.kubernetes.io/revision": "1"}, OwnerReferences: owners},
			Spec: appsv1.ReplicaSetSpec{
				Replicas: &one,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v1.0"}}},
				},
			},
		}
	}
	rsByName := map[string]appsv1.ReplicaSet{
		"rs-no-owner":       makeRS("rs-no-owner", "rs-uid-none", nil),
		"rs-wrong-uid":      makeRS("rs-wrong-uid", "rs-uid-other-uid", []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "web-frontend", UID: "other-deploy-uid", Controller: &controllerTrue}}),
		"rs-wrong-name":     makeRS("rs-wrong-name", "rs-uid-other-name", []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "other-web", UID: "deploy-uid-01", Controller: &controllerTrue}}),
		"rs-not-controller": makeRS("rs-not-controller", "rs-uid-non-ctrl", []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "web-frontend", UID: "deploy-uid-01", Controller: &controllerFalse}}),
	}

	var mu sync.Mutex
	var patchCount int
	s, session, _ := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPatch {
			patchCount++
			fixtureActionStatus(w, http.StatusInternalServerError, "InternalError")
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web-frontend" {
			_ = json.NewEncoder(w).Encode(dep)
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/apps/replicasets/") {
			name := strings.TrimPrefix(r.URL.Path, "/apis/apps/v1/namespaces/apps/replicasets/")
			if rs, ok := rsByName[name]; ok {
				_ = json.NewEncoder(w).Encode(rs)
				return
			}
		}
		fixtureActionStatus(w, http.StatusNotFound, "NotFound")
	})

	for name, rs := range rsByName {
		t.Run(name, func(t *testing.T) {
			intent := map[string]any{
				"action":          "rollback",
				"namespace":       "apps",
				"name":            dep.Name,
				"uid":             string(dep.UID),
				"resourceVersion": dep.ResourceVersion,
				"replicaSet": map[string]any{
					"name":            rs.Name,
					"uid":             string(rs.UID),
					"resourceVersion": rs.ResourceVersion,
					"revision":        "1",
				},
			}
			res := requestAction(t, s, session, "http://localhost", "workload/preview", intent, http.StatusBadRequest)
			if code := errCode(res); code != "INVALID_REQUEST" {
				t.Fatalf("%s: expected INVALID_REQUEST, got %q", name, code)
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if patchCount != 0 {
		t.Fatalf("non-owned ReplicaSet reached PATCH (%d calls)", patchCount)
	}
}

func TestWorkloadOperationsNoAutoRetryOnCommit(t *testing.T) {
	const origin = "http://localhost"
	controllerTrue := true
	one := int32(1)
	two := int32(2)

	t.Run("runJob_503_not_retried", func(t *testing.T) {
		cron := batchv1.CronJob{
			TypeMeta:   metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
			ObjectMeta: metav1.ObjectMeta{Name: "backup-nightly", Namespace: "apps", UID: "cron-uid-01", ResourceVersion: "1401"},
			Spec: batchv1.CronJobSpec{
				Schedule: "0 2 * * *",
				JobTemplate: batchv1.JobTemplateSpec{
					Spec: batchv1.JobSpec{
						Template: corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyOnFailure, Containers: []corev1.Container{{Name: "backup", Image: "backup:v1"}}},
						},
					},
				},
			},
		}
		var mu sync.Mutex
		var dryPosts, commitPosts int
		s, session, _ := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/apis/batch/v1/namespaces/apps/cronjobs/backup-nightly":
				_ = json.NewEncoder(w).Encode(cron)
			case r.Method == http.MethodGet && r.URL.Path == "/apis/batch/v1/namespaces/apps/jobs/manual-retry-check":
				fixtureActionStatus(w, http.StatusNotFound, "NotFound")
			case r.Method == http.MethodPost && r.URL.Path == "/apis/batch/v1/namespaces/apps/jobs":
				if r.URL.Query().Get("dryRun") == "All" {
					dryPosts++
					var job batchv1.Job
					if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
						fixtureActionStatus(w, http.StatusBadRequest, "BadRequest")
						return
					}
					job.TypeMeta = metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"}
					job.Namespace = "apps"
					job.UID = types.UID("fixture-job-" + job.Name)
					job.ResourceVersion = "3001"
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(job)
					return
				}
				commitPosts++
				fixtureActionStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable")
			default:
				fixtureActionStatus(w, http.StatusNotFound, "NotFound")
			}
		})
		intent := map[string]any{
			"action":          "runJob",
			"namespace":       "apps",
			"name":            cron.Name,
			"uid":             string(cron.UID),
			"resourceVersion": cron.ResourceVersion,
			"jobName":         "manual-retry-check",
		}
		p := requestAction(t, s, session, origin, "workload/preview", intent, http.StatusOK)
		req := map[string]any{"intent": intent, "previewId": assertWorkloadPreviewSummary(t, p, ""), "confirmed": true, "typedName": cron.Name}
		requestAction(t, s, session, origin, "workload/commit", req, http.StatusBadGateway)
		requestAction(t, s, session, origin, "workload/commit", req, http.StatusConflict)
		mu.Lock()
		defer mu.Unlock()
		if dryPosts != 1 || commitPosts != 1 {
			t.Fatalf("expected 1 dry-run and 1 commit POST with no retries, got dry=%d commit=%d", dryPosts, commitPosts)
		}
	})

	t.Run("rollback_503_not_retried", func(t *testing.T) {
		dep := appsv1.Deployment{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
			ObjectMeta: metav1.ObjectMeta{Name: "web-frontend", Namespace: "apps", UID: "deploy-uid-01", ResourceVersion: "901", Annotations: map[string]string{"deployment.kubernetes.io/revision": "2"}},
			Spec: appsv1.DeploymentSpec{
				Replicas: &two,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v2.0"}}},
				},
			},
		}
		rs := appsv1.ReplicaSet{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "web-frontend-7f98d",
				Namespace:       "apps",
				UID:             "rs-uid-01",
				ResourceVersion: "1001",
				Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
				OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "web-frontend", UID: "deploy-uid-01", Controller: &controllerTrue}},
			},
			Spec: appsv1.ReplicaSetSpec{
				Replicas: &one,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v1.0"}}},
				},
			},
		}
		var mu sync.Mutex
		var dryPatches, commitPatches int
		s, session, _ := actionHTTPTestServer(t, true, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web-frontend":
				_ = json.NewEncoder(w).Encode(dep)
			case r.Method == http.MethodGet && r.URL.Path == "/apis/apps/v1/namespaces/apps/replicasets/web-frontend-7f98d":
				_ = json.NewEncoder(w).Encode(rs)
			case r.Method == http.MethodPatch && r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web-frontend":
				if r.URL.Query().Get("dryRun") == "All" {
					dryPatches++
					body, err := io.ReadAll(r.Body)
					if err != nil {
						fixtureActionStatus(w, http.StatusBadRequest, "BadRequest")
						return
					}
					patch, err := jsonpatch.DecodePatch(body)
					if err != nil {
						fixtureActionStatus(w, http.StatusBadRequest, "BadRequest")
						return
					}
					before, _ := json.Marshal(dep)
					after, err := patch.Apply(before)
					if err != nil {
						fixtureActionStatus(w, http.StatusConflict, "Conflict")
						return
					}
					_, _ = w.Write(after)
					return
				}
				commitPatches++
				fixtureActionStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable")
			default:
				fixtureActionStatus(w, http.StatusNotFound, "NotFound")
			}
		})
		intent := map[string]any{
			"action":          "rollback",
			"namespace":       "apps",
			"name":            dep.Name,
			"uid":             string(dep.UID),
			"resourceVersion": dep.ResourceVersion,
			"replicaSet": map[string]any{
				"name":            rs.Name,
				"uid":             string(rs.UID),
				"resourceVersion": rs.ResourceVersion,
				"revision":        "1",
			},
		}
		p := requestAction(t, s, session, origin, "workload/preview", intent, http.StatusOK)
		req := map[string]any{"intent": intent, "previewId": assertWorkloadPreviewSummary(t, p, ""), "confirmed": true, "typedName": dep.Name}
		requestAction(t, s, session, origin, "workload/commit", req, http.StatusBadGateway)
		requestAction(t, s, session, origin, "workload/commit", req, http.StatusConflict)
		mu.Lock()
		defer mu.Unlock()
		if dryPatches != 1 || commitPatches != 1 {
			t.Fatalf("expected 1 dry-run and 1 commit PATCH with no retries, got dry=%d commit=%d", dryPatches, commitPatches)
		}
	})
}

func TestWorkloadOperationsDisabledGate(t *testing.T) {
	s, session, f := workloadOpServer(t)
	cfg := s.cfg
	cfg.EnableResourceActions = false
	disabled, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}

	runJobIntent := map[string]any{
		"action":          "runJob",
		"namespace":       "apps",
		"name":            "backup-nightly",
		"uid":             "cron-uid-01",
		"resourceVersion": "1401",
		"jobName":         "manual-disabled-check",
	}
	rollbackIntent := map[string]any{
		"action":          "rollback",
		"namespace":       "apps",
		"name":            "web-frontend",
		"uid":             "deploy-uid-01",
		"resourceVersion": "901",
		"replicaSet": map[string]any{
			"name":            "web-frontend-7f98d",
			"uid":             "rs-uid-01",
			"resourceVersion": "1001",
			"revision":        "1",
		},
	}

	for _, tc := range []struct {
		name      string
		intent    map[string]any
		typedName string
	}{
		{"runJob", runJobIntent, "backup-nightly"},
		{"rollback", rollbackIntent, "web-frontend"},
	} {
		requestAction(t, disabled, session, "http://localhost", "workload/preview", tc.intent, http.StatusForbidden)
		requestAction(t, disabled, session, "http://localhost", "workload/commit", map[string]any{
			"intent":    tc.intent,
			"previewId": "disabled-preview-id",
			"confirmed": true,
			"typedName": tc.typedName,
		}, http.StatusForbidden)
	}
	if f.MutationCount() != 0 {
		t.Fatalf("disabled gate sent %d mutating requests to upstream", f.MutationCount())
	}
}
