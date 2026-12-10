package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"nodus/internal/kube"
)

const existingEditConfigMap = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"namespace":"apps","name":"demo","uid":"one","resourceVersion":"opaque-1","labels":{"default":"kept","remove":"old"},"ownerReferences":[{"name":"owner"}],"managedFields":[{"manager":"controller"}]},"data":{"keep":"kept","remove":"old","change":"before"},"binaryData":{"keep-binary":"AA=="},"status":{"server":"kept"}}`
const configMapEdit = `apiVersion: v1
kind: ConfigMap
metadata:
  name: demo
  namespace: apps
  labels:
    remove: null
    user: new
data:
  remove: null
  change: after
`

func editIntent(resource, manifest string) resourceActionIntent {
	return resourceActionIntent{WorkloadIntent: kube.WorkloadIntent{Action: "edit", Resource: resource, Namespace: "apps", Name: "demo"}, YAML: &manifest}
}

func TestEditPreservesUnmentionedAndServerFields(t *testing.T) {
	f := &workloadFixture{object: []byte(existingEditConfigMap), expectedPath: "/api/v1/namespaces/apps/configmaps/demo"}
	s, session, other := actionTestServer(t, true, f)
	i := editIntent("configmaps", configMapEdit)
	preview := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	before := preview["before"].(map[string]any)
	after := preview["after"].(map[string]any)
	if before["data"].(map[string]any)["change"] != "before" || after["data"].(map[string]any)["change"] != "after" || after["data"].(map[string]any)["remove"] != nil || after["data"].(map[string]any)["keep"] != "kept" {
		t.Fatalf("bad projected diff: %v", preview)
	}
	meta := after["metadata"].(map[string]any)
	if meta["ownerReferences"] != nil || meta["managedFields"] != nil || after["status"] != nil || f.applied != 0 || f.dryCount != 1 {
		t.Fatal("preview leaked server fields or changed state")
	}
	req := resourceCommitRequest{PreviewID: preview["previewId"].(string), Intent: i, Confirmed: true}
	requestAction(t, s, other, "http://localhost", "commit", req, 409)
	changed := req
	changed.Intent = editIntent("configmaps", strings.ReplaceAll(configMapEdit, "change: after", "change: another"))
	requestAction(t, s, session, "http://localhost", "commit", changed, 409)
	requestAction(t, s, session, "http://localhost", "commit", req, 200)
	requestAction(t, s, session, "http://localhost", "commit", req, 409)
	var persisted map[string]any
	if err := json.Unmarshal(f.object, &persisted); err != nil {
		t.Fatal(err)
	}
	storedMeta := persisted["metadata"].(map[string]any)
	labels := storedMeta["labels"].(map[string]any)
	if f.applied != 1 || f.patchCount != 1 || storedMeta["ownerReferences"] == nil || storedMeta["managedFields"] == nil || storedMeta["uid"] != "one" || persisted["status"] == nil || persisted["binaryData"] == nil || labels["default"] != "kept" || labels["remove"] != nil || labels["user"] != "new" {
		t.Fatal("patch did not preserve fields outside the edit")
	}
}

func TestEditConflictsDuringCommit(t *testing.T) {
	for _, key := range []string{"uid", "resourceVersion"} {
		t.Run(key, func(t *testing.T) {
			f := &workloadFixture{object: []byte(existingEditConfigMap), expectedPath: "/api/v1/namespaces/apps/configmaps/demo", changeBeforePatch: key}
			s, session, _ := actionTestServer(t, true, f)
			i := editIntent("configmaps", configMapEdit)
			p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
			req := resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}
			failure := requestAction(t, s, session, "http://localhost", "commit", req, 409)
			if failure["error"].(map[string]any)["code"] != "RESOURCE_CHANGED" || f.applied != 0 || f.patchCount != 1 || !strings.Contains(string(f.object), `"change":"before"`) {
				t.Fatal("edit overwrote or ignored a concurrent change")
			}
			requestAction(t, s, session, "http://localhost", "commit", req, 409)
			if f.patchCount != 1 {
				t.Fatal("conflicted write was retried")
			}
		})
	}
}

func TestEditRejectsProtectedFieldsAndNoOp(t *testing.T) {
	f := &workloadFixture{object: []byte(existingEditConfigMap), expectedPath: "/api/v1/namespaces/apps/configmaps/demo"}
	s, session, _ := actionTestServer(t, true, f)
	for _, tc := range []struct{ resource, manifest string }{
		{"secrets", configMapEdit},
		{"configmaps", configMapEdit + "status: {}\n"},
		{"configmaps", strings.ReplaceAll(configMapEdit, "name: demo", "name: other")},
		{"configmaps", strings.ReplaceAll(configMapEdit, "  name: demo", "  name: demo\n  finalizers: [example.test/keep]")},
		{"configmaps", `apiVersion: v1
kind: ConfigMap
metadata: {name: demo, namespace: apps}
data: {change: before}`},
	} {
		requestAction(t, s, session, "http://localhost", "preview", editIntent(tc.resource, tc.manifest), 400)
	}
	if f.patchCount != 0 || f.dryCount != 0 {
		t.Fatal("invalid or empty edit reached the patch endpoint")
	}
}

func TestEditDeploymentPreservesNestedSpec(t *testing.T) {
	const original = `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"namespace":"apps","name":"demo","uid":"one","resourceVersion":"opaque-1"},"spec":{"replicas":2,"template":{"metadata":{"labels":{"app":"demo"}},"spec":{"containers":[{"name":"demo","image":"demo:v1"}],"restartPolicy":"Always"}},"selector":{"matchLabels":{"app":"demo"}}}}`
	const patch = `apiVersion: apps/v1
kind: Deployment
metadata: {name: demo, namespace: apps}
spec:
  template:
    spec:
      containers:
      - name: demo
        image: demo:v2`
	f := &workloadFixture{object: []byte(original), expectedPath: "/apis/apps/v1/namespaces/apps/deployments/demo"}
	s, session, _ := actionTestServer(t, true, f)
	i := editIntent("deployments", patch)
	p := requestAction(t, s, session, "http://localhost", "preview", i, 200)
	requestAction(t, s, session, "http://localhost", "commit", resourceCommitRequest{PreviewID: p["previewId"].(string), Intent: i, Confirmed: true}, 200)
	var persisted map[string]any
	if err := json.Unmarshal(f.object, &persisted); err != nil {
		t.Fatal(err)
	}
	spec := persisted["spec"].(map[string]any)
	if spec["selector"] == nil || spec["replicas"] != float64(2) || !strings.Contains(string(f.object), `"restartPolicy":"Always"`) || !strings.Contains(string(f.object), `"image":"demo:v2"`) {
		t.Fatal("merge did not preserve unmentioned nested fields")
	}
}
