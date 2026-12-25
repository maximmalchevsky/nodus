package fixture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func isFortyHex(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func TestGitOpsDisabledWithoutOptIn(t *testing.T) {
	f := &FakeK8sServer{Token: "fixture-token"}
	f.EnableAPIDiscoveryScenarios()

	req := httptest.NewRequest(http.MethodGet, "/apis", nil)
	req.Header.Set("Authorization", "Bearer "+f.Token)
	rec := httptest.NewRecorder()
	f.handleK8sRoot(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /apis: expected 200, got %d: %s", rec.Code, rec.Body)
	}
	var groupList struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &groupList); err != nil {
		t.Fatal(err)
	}
	for _, g := range groupList.Groups {
		switch g.Name {
		case argoGroup, fluxKustomizeGroup, fluxHelmGroup, fluxSourceGroup:
			t.Fatalf("unexpected GitOps group %q without opt-in", g.Name)
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/apis/argoproj.io/v1alpha1/namespaces/apps/applications", nil)
	req.Header.Set("Authorization", "Bearer "+f.Token)
	rec = httptest.NewRecorder()
	f.handleK8sRoot(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 without opt-in, got %d", rec.Code)
	}
}

func TestGitOpsDiscoveryListGetAndPatch(t *testing.T) {
	f := &FakeK8sServer{Token: "fixture-token"}
	f.EnableGitOpsScenarios()
	// Idempotent repeat call.
	f.EnableGitOpsScenarios()

	call := func(method, path, contentType, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.Token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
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

	// Verify preferredVersion for non-v1 groups and advertised verbs.
	groups := call(http.MethodGet, "/apis", "", "", http.StatusOK)["groups"].([]any)
	wantPreferred := map[string]string{
		argoGroup:          "v1alpha1",
		fluxKustomizeGroup: "v1",
		fluxHelmGroup:      "v2",
		fluxSourceGroup:    "v1",
	}
	seenPreferred := map[string]string{}
	for _, raw := range groups {
		g := raw.(map[string]any)
		name := g["name"].(string)
		if _, ok := wantPreferred[name]; ok {
			pref := g["preferredVersion"].(map[string]any)
			seenPreferred[name] = pref["version"].(string)
		}
	}
	if !reflect.DeepEqual(seenPreferred, wantPreferred) {
		t.Fatalf("preferred versions mismatch: got %v want %v", seenPreferred, wantPreferred)
	}

	for _, r := range []struct {
		gv, name, kind string
	}{
		{"argoproj.io/v1alpha1", "applications", "Application"},
		{"kustomize.toolkit.fluxcd.io/v1", "kustomizations", "Kustomization"},
		{"helm.toolkit.fluxcd.io/v2", "helmreleases", "HelmRelease"},
		{"source.toolkit.fluxcd.io/v1", "gitrepositories", "GitRepository"},
	} {
		list := call(http.MethodGet, "/apis/"+r.gv, "", "", http.StatusOK)["resources"].([]any)
		if len(list) != 1 {
			t.Fatalf("%s: expected 1 resource, got %d", r.gv, len(list))
		}
		res := list[0].(map[string]any)
		if res["name"] != r.name || res["kind"] != r.kind || res["namespaced"] != true {
			t.Fatalf("%s: unexpected resource metadata %v", r.gv, res)
		}
		gotVerbs := []string{}
		for _, v := range res["verbs"].([]any) {
			gotVerbs = append(gotVerbs, v.(string))
		}
		if !reflect.DeepEqual(gotVerbs, []string{"get", "list", "patch"}) {
			t.Fatalf("%s: unexpected verbs %v", r.gv, gotVerbs)
		}
	}

	// Verify list plain JSON with ?limit=100 and pagination with ?limit=2.
	appList := call(http.MethodGet, "/apis/argoproj.io/v1alpha1/applications?limit=100", "", "", http.StatusOK)
	if appList["kind"] != "ApplicationList" {
		t.Fatalf("expected ApplicationList, got %v", appList["kind"])
	}
	items := appList["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 applications, got %d", len(items))
	}
	seenNS := map[string]bool{}
	seenHealthy, seenDegraded, seenStale := false, false, false
	for _, raw := range items {
		app := raw.(map[string]any)
		meta := app["metadata"].(map[string]any)
		spec := app["spec"].(map[string]any)
		status := app["status"].(map[string]any)
		seenNS[meta["namespace"].(string)] = true

		src := spec["source"].(map[string]any)
		if src["repoURL"] == "" || src["path"] == "" || src["targetRevision"] == "" {
			t.Fatalf("incomplete spec.source in %v", meta["name"])
		}
		if spec["destination"] == nil {
			t.Fatalf("missing spec.destination in %v", meta["name"])
		}
		sync := status["sync"].(map[string]any)
		if !isFortyHex(sync["revision"].(string)) {
			t.Fatalf("revision is not 40-char hex in %v: %v", meta["name"], sync["revision"])
		}
		health := status["health"].(map[string]any)["status"].(string)
		if sync["status"] == "Synced" && health == "Healthy" {
			seenHealthy = true
		}
		if sync["status"] == "OutOfSync" && health == "Degraded" {
			seenDegraded = true
		}
		if meta["generation"].(float64) > status["observedGeneration"].(float64) {
			seenStale = true
		}
		if _, ok := status["conditions"].([]any); !ok {
			t.Fatalf("missing status.conditions slice in %v", meta["name"])
		}
	}
	if !seenNS["apps"] || !seenNS["default"] || !seenHealthy || !seenDegraded || !seenStale {
		t.Fatalf("missing expected Argo CD states: ns=%v healthy=%v degraded=%v stale=%v", seenNS, seenHealthy, seenDegraded, seenStale)
	}

	page1 := call(http.MethodGet, "/apis/argoproj.io/v1alpha1/applications?limit=2", "", "", http.StatusOK)
	cont := page1["metadata"].(map[string]any)["continue"].(string)
	if len(page1["items"].([]any)) != 2 || cont == "" {
		t.Fatalf("expected 2 items and continue token on page 1, got %v", page1["metadata"])
	}
	page2 := call(http.MethodGet, "/apis/argoproj.io/v1alpha1/applications?limit=2&continue="+cont, "", "", http.StatusOK)
	if len(page2["items"].([]any)) != 1 || page2["metadata"].(map[string]any)["continue"] != "" {
		t.Fatalf("expected 1 item and empty continue on page 2, got %v", page2["metadata"])
	}

	// Verify Flux resources contain required fields and suspended/unhealthy/stale states.
	kList := call(http.MethodGet, "/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations?limit=100", "", "", http.StatusOK)["items"].([]any)
	hrList := call(http.MethodGet, "/apis/helm.toolkit.fluxcd.io/v2/helmreleases?limit=100", "", "", http.StatusOK)["items"].([]any)
	grList := call(http.MethodGet, "/apis/source.toolkit.fluxcd.io/v1/gitrepositories?limit=100", "", "", http.StatusOK)["items"].([]any)
	if len(kList) != 3 || len(hrList) != 3 || len(grList) != 3 {
		t.Fatalf("expected 3 items per Flux kind, got %d/%d/%d", len(kList), len(hrList), len(grList))
	}
	for _, raw := range hrList {
		status := raw.(map[string]any)["status"].(map[string]any)
		if len(status["history"].([]any)) == 0 || status["lastAttemptedRevision"] == "" {
			t.Fatalf("HelmRelease missing history or lastAttemptedRevision: %v", raw)
		}
	}
	for _, raw := range grList {
		status := raw.(map[string]any)["status"].(map[string]any)
		if status["artifact"] == nil {
			t.Fatalf("GitRepository missing status.artifact: %v", raw)
		}
	}

	// Verify merge-patch preconditions, dryRun=All non-persistence, and RV change on commit.
	const mergePatch = "application/merge-patch+json"
	const appPath = "/apis/argoproj.io/v1alpha1/namespaces/apps/applications/checkout-worker"
	app := call(http.MethodGet, appPath, "", "", http.StatusOK)
	appMeta := app["metadata"].(map[string]any)
	origRV := appMeta["resourceVersion"].(string)

	call(http.MethodPatch, appPath, "application/json", `{}`, http.StatusUnsupportedMediaType)
	call(http.MethodPatch, appPath, mergePatch, `{"operation":{"sync":{"prune":true}}}`, http.StatusBadRequest)
	call(http.MethodPatch, appPath, mergePatch, `{"metadata":{"uid":"wrong","resourceVersion":"`+origRV+`"},"operation":{"sync":{"prune":true}}}`, http.StatusConflict)
	call(http.MethodPatch, appPath, mergePatch, `{"metadata":{"uid":"`+appMeta["uid"].(string)+`","resourceVersion":"`+origRV+`"},"spec":{"suspend":true}}`, http.StatusUnprocessableEntity)
	call(http.MethodPost, "/apis/argoproj.io/v1alpha1/namespaces/apps/applications", mergePatch, `{}`, http.StatusMethodNotAllowed)

	syncBody := `{"metadata":{"uid":"` + appMeta["uid"].(string) + `","resourceVersion":"` + origRV + `","annotations":{"argocd.argoproj.io/refresh":"hard"}},"operation":{"sync":{"revision":"` + gitopsCommitD + `","prune":true}}}`
	dry := call(http.MethodPatch, appPath+"?dryRun=All", mergePatch, syncBody, http.StatusOK)
	if dry["apiVersion"] != "argoproj.io/v1alpha1" || dry["kind"] != "Application" || dry["operation"] == nil {
		t.Fatalf("unexpected dry-run response: %v", dry)
	}
	afterDry := call(http.MethodGet, appPath, "", "", http.StatusOK)
	if afterDry["metadata"].(map[string]any)["resourceVersion"] != origRV || afterDry["operation"] != nil {
		t.Fatalf("dry-run modified persisted state: %v", afterDry)
	}

	committed := call(http.MethodPatch, appPath, mergePatch, syncBody, http.StatusOK)
	newRV := committed["metadata"].(map[string]any)["resourceVersion"].(string)
	if newRV == origRV {
		t.Fatalf("expected resourceVersion to change after commit, stayed %q", newRV)
	}
	if committed["metadata"].(map[string]any)["annotations"].(map[string]any)["argocd.argoproj.io/refresh"] != "hard" {
		t.Fatalf("expected annotation to persist: %v", committed["metadata"])
	}
	call(http.MethodPatch, appPath, mergePatch, syncBody, http.StatusConflict)

	// Verify Flux suspend + resume + annotation delete.
	const kPath = "/apis/kustomize.toolkit.fluxcd.io/v1/namespaces/apps/kustomizations/platform-core"
	k := call(http.MethodGet, kPath, "", "", http.StatusOK)
	kMeta := k["metadata"].(map[string]any)
	kGen := kMeta["generation"].(float64)
	kRV := kMeta["resourceVersion"].(string)

	call(http.MethodPatch, kPath, mergePatch, `{"metadata":{"uid":"`+kMeta["uid"].(string)+`","resourceVersion":"`+kRV+`"},"operation":{"sync":{"prune":true}}}`, http.StatusUnprocessableEntity)

	suspendBody := `{"metadata":{"uid":"` + kMeta["uid"].(string) + `","resourceVersion":"` + kRV + `","annotations":{"reconcile.fluxcd.io/requestedAt":"2026-12-20T00:00:00Z"}},"spec":{"suspend":true}}`
	call(http.MethodPatch, kPath+"?dryRun=All", mergePatch, suspendBody, http.StatusOK)
	if call(http.MethodGet, kPath, "", "", http.StatusOK)["spec"].(map[string]any)["suspend"] != false {
		t.Fatal("dry-run suspend modified persisted state")
	}

	suspended := call(http.MethodPatch, kPath, mergePatch, suspendBody, http.StatusOK)
	sMeta := suspended["metadata"].(map[string]any)
	if suspended["spec"].(map[string]any)["suspend"] != true {
		t.Fatalf("expected spec.suspend=true, got %v", suspended["spec"])
	}
	if sMeta["resourceVersion"] == kRV || sMeta["generation"].(float64) != kGen+1 {
		t.Fatalf("expected RV and generation to bump on suspend: before=%v/%v after=%v/%v", kRV, kGen, sMeta["resourceVersion"], sMeta["generation"])
	}

	resumeBody := `{"metadata":{"uid":"` + sMeta["uid"].(string) + `","resourceVersion":"` + sMeta["resourceVersion"].(string) + `","annotations":{"reconcile.fluxcd.io/requestedAt":null}},"spec":{"suspend":false}}`
	resumed := call(http.MethodPatch, kPath, mergePatch, resumeBody, http.StatusOK)
	rMeta := resumed["metadata"].(map[string]any)
	if resumed["spec"].(map[string]any)["suspend"] != false {
		t.Fatalf("expected spec.suspend=false, got %v", resumed["spec"])
	}
	if _, hasAnn := rMeta["annotations"]; hasAnn {
		t.Fatalf("expected null annotation merge to remove annotations, got %v", rMeta["annotations"])
	}
	if rMeta["resourceVersion"] == sMeta["resourceVersion"] {
		t.Fatalf("expected RV to change on second commit")
	}
}
