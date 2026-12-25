package fixture

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWidgetPreviewCommitAndVersions(t *testing.T) {
	f := &FakeK8sServer{Token: "fixture-token"}
	f.EnableAPIDiscoveryScenarios()
	call := func(method, path, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.Token)
		rec := httptest.NewRecorder()
		f.handleK8sRoot(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: expected %d, got %d: %s", method, path, status, rec.Code, rec.Body)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	encode := func(body any) string {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	const list = "/apis/example.test/v1/namespaces/default/widgets"
	const path = list + "/sample"
	const beta = "/apis/example.test/v1beta1/namespaces/default/widgets"
	const body = `{"apiVersion":"example.test/v1","kind":"Widget","metadata":{"name":"sample","namespace":"default"},"spec":{"replicas":2}}`
	call("POST", list+"?dryRun=All&fieldValidation=Strict", strings.Replace(body, `"replicas":2`, "", 1), 422)
	call("POST", list+"?dryRun=All&fieldValidation=Strict", strings.Replace(body, `"replicas":2`, `"replicas":2,"typo":1`, 1), 400)
	call("POST", list+"?dryRun=All", body, 201)
	call("GET", path, "", 404)
	if f.MutationCount() != 3 {
		t.Fatal("mutation counter should include all attempted writes")
	}

	created := call("POST", list, body, 201)
	call("POST", list, body, 409)
	if items := call("GET", beta, "", 200)["items"].([]any); len(items) != 1 || items[0].(map[string]any)["apiVersion"] != "example.test/v1beta1" {
		t.Fatal("second served version did not list created object")
	}
	created["spec"] = map[string]any{"replicas": 5}
	edit := encode(created)
	call("PUT", path+"?dryRun=All", edit, 200)
	if got := call("GET", path, "", 200)["spec"].(map[string]any)["replicas"]; got != float64(2) {
		t.Fatal("dry-run update changed storage")
	}
	updated := call("PUT", path, edit, 200)
	call("PUT", path, edit, 409)
	if got := call("GET", beta+"/sample", "", 200)["spec"].(map[string]any)["replicas"]; got != float64(5) {
		t.Fatal("update not visible in second served version")
	}

	meta := updated["metadata"].(map[string]any)
	options := map[string]any{"preconditions": map[string]any{"uid": meta["uid"], "resourceVersion": meta["resourceVersion"]}}
	call("DELETE", path, "{}", 400)
	call("DELETE", path, strings.Replace(encode(options), meta["uid"].(string), "old-uid", 1), 409)
	options["dryRun"] = []string{"All"}
	call("DELETE", path, encode(options), 200)
	if got := call("GET", path, "", 200); encode(got) != encode(updated) {
		t.Fatal("dry-run delete changed storage")
	}
	delete(options, "dryRun")
	call("DELETE", path, encode(options), 200)
	call("GET", beta+"/sample", "", 404)
}
