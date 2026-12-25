package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nodus/internal/fixture"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func getGitOps(t *testing.T, s *Server, session *security.Session, query string, want int) kube.GitOpsResult {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/gitops"+query, nil)
	r.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	res, err := s.App().Test(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" || strings.Contains(string(body), "Readiness probe failed") {
		t.Fatalf("GET gitops%s: want %d/no-store without controller messages, got %d (err=%v): %s", query, want, res.StatusCode, err, body)
	}
	var out kube.GitOpsResult
	if want == 200 && json.Unmarshal(body, &out) != nil {
		t.Fatalf("invalid GitOps JSON: %s", body)
	}
	return out
}

func rawGitOpsObject(t *testing.T, f *fixture.FakeK8sServer, item kube.GitOpsItem) map[string]any {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("%s/apis/%s/%s/namespaces/%s/%s/%s", f.URL, item.Group, item.Version, item.Namespace, item.Resource, item.Name), nil)
	req.Header.Set("Authorization", "Bearer "+f.Token)
	res, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var obj map[string]any
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&obj) != nil {
		t.Fatalf("raw GET %s: status %d", item.Name, res.StatusCode)
	}
	return obj
}

func findGitOps(t *testing.T, items []kube.GitOpsItem, kind, ns, name string) kube.GitOpsItem {
	t.Helper()
	i := slices.IndexFunc(items, func(it kube.GitOpsItem) bool { return it.Kind == kind && it.Namespace == ns && it.Name == name })
	if i < 0 {
		t.Fatalf("missing %s %s/%s", kind, ns, name)
	}
	return items[i]
}

func gitOpsIntent(it kube.GitOpsItem, action string) kube.GitOpsIntent {
	return kube.GitOpsIntent{ResourceTarget: it.ResourceTarget, Action: action, Namespace: it.Namespace, Name: it.Name, UID: it.UID, ResourceVersion: it.ResourceVersion}
}

func nestedMap(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		m, _ = m[k].(map[string]any)
	}
	return m
}

func errCode(res map[string]any) string {
	code, _ := nestedMap(res, "error")["code"].(string)
	return code
}

func TestGitOpsReadScopesAndState(t *testing.T) {
	s, session, f := helmServer(t, "")
	f.EnableGitOpsScenarios()
	wantTypes := []string{"Application", "Kustomization", "HelmRelease", "GitRepository"}
	all := getGitOps(t, s, session, "", 200)
	if !slices.Equal(all.Installed, wantTypes) || len(all.Issues) != 0 || len(all.Items) != 12 {
		t.Fatalf("unexpected all result: installed=%v issues=%v items=%d", all.Installed, all.Issues, len(all.Items))
	}
	checkout := findGitOps(t, all.Items, "Application", "apps", "checkout-worker")
	if checkout.Stale || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(checkout.Revision) || !slices.Equal(checkout.Actions, []string{"refresh", "sync"}) {
		t.Fatalf("unexpected checkout-worker: %+v", checkout)
	}
	portal := findGitOps(t, all.Items, "Application", "default", "demo-portal")
	if !portal.Stale || !slices.Equal(portal.Actions, []string{"refresh"}) {
		t.Fatalf("unexpected demo-portal: %+v", portal)
	}
	apps := getGitOps(t, s, session, "?namespace=apps", 200)
	if !slices.Equal(apps.Installed, wantTypes) || len(apps.Issues) != 0 || len(apps.Items) != 8 || slices.ContainsFunc(apps.Items, func(it kube.GitOpsItem) bool { return it.Namespace != "apps" }) {
		t.Fatalf("unexpected apps result: %+v", apps)
	}
	forbidden := getGitOps(t, s, session, "?namespace=forbidden", 200)
	if !slices.Equal(forbidden.Installed, wantTypes) || len(forbidden.Items) != 0 || len(forbidden.Issues) != 4 || slices.ContainsFunc(forbidden.Issues, func(it kube.GitOpsIssue) bool { return it.Code != "FORBIDDEN" }) {
		t.Fatalf("unexpected forbidden partial result: %+v", forbidden)
	}
	getGitOps(t, s, session, "?namespace=..", 400)
	if f.MutationCount() != 0 {
		t.Fatal("GET requests mutated cluster")
	}
}

func TestGitOpsPreviewCommitAndGuards(t *testing.T) {
	const origin = "http://localhost"
	s, session, f := helmServer(t, "")
	f.EnableGitOpsScenarios()
	items := getGitOps(t, s, session, "", 200).Items
	checkout, payments := findGitOps(t, items, "Application", "apps", "checkout-worker"), findGitOps(t, items, "Application", "apps", "payments-api")
	kustom, helmRel := findGitOps(t, items, "Kustomization", "apps", "platform-core"), findGitOps(t, items, "HelmRelease", "apps", "ingress-nginx")
	preview := func(i kube.GitOpsIntent, want int) map[string]any {
		return requestAction(t, s, session, origin, "gitops/preview", i, want)
	}
	commit := func(sess *security.Session, i kube.GitOpsIntent, id string, want int) map[string]any {
		return requestAction(t, s, sess, origin, "gitops/commit", gitOpsCommit{Intent: i, PreviewID: id, TypedName: i.Name, Confirmed: true}, want)
	}
	for _, tc := range []struct {
		item   kube.GitOpsItem
		action string
	}{{checkout, "sync"}, {kustom, "reconcile"}, {helmRel, "suspend"}, {findGitOps(t, items, "GitRepository", "apps", "platform-repo"), "reconcile"}} {
		before := rawGitOpsObject(t, f, tc.item)
		if p := preview(gitOpsIntent(tc.item, tc.action), 200); p["previewId"] == nil || p["previewId"] == "" || p["after"] == nil || p["after"] == "" || !reflect.DeepEqual(before, rawGitOpsObject(t, f, tc.item)) {
			t.Fatalf("preview %s/%s invalid or persisted changes", tc.item.Kind, tc.action)
		}
	}
	requestAction(t, s, session, "", "gitops/preview", gitOpsIntent(checkout, "refresh"), 403)
	for _, bad := range []kube.GitOpsIntent{gitOpsIntent(findGitOps(t, items, "Application", "default", "demo-portal"), "sync"), gitOpsIntent(payments, "sync"), gitOpsIntent(checkout, "delete"), gitOpsIntent(checkout, "suspend"), gitOpsIntent(kustom, "sync")} {
		preview(bad, 400)
	}
	bad := gitOpsIntent(checkout, "refresh")
	bad.Version = "v9"
	preview(bad, 400)
	bad.Version, bad.ResourceVersion = checkout.Version, "stale"
	if errCode(preview(bad, 409)) != "RESOURCE_CHANGED" {
		t.Fatal("expected RESOURCE_CHANGED on stale preview RV")
	}
	syncIntent := gitOpsIntent(checkout, "sync")
	syncID := preview(syncIntent, 200)["previewId"].(string)
	for _, req := range []gitOpsCommit{{Intent: syncIntent, PreviewID: syncID, TypedName: checkout.Name}, {Intent: syncIntent, PreviewID: syncID, TypedName: "wrong", Confirmed: true}, {Intent: syncIntent, PreviewID: syncID, Confirmed: true}, {Intent: syncIntent, TypedName: checkout.Name, Confirmed: true}} {
		requestAction(t, s, session, origin, "gitops/commit", req, 400)
	}
	swappedRV := syncIntent
	swappedRV.ResourceVersion = "gitops-object-99"
	if errCode(commit(s.cfg.Sessions.CreateSession(), syncIntent, syncID, 409)) != "PREVIEW_INVALID" ||
		errCode(commit(session, gitOpsIntent(checkout, "refresh"), syncID, 409)) != "PREVIEW_INVALID" ||
		errCode(commit(session, swappedRV, syncID, 409)) != "PREVIEW_INVALID" ||
		commit(session, syncIntent, syncID, 200)["accepted"] != true ||
		errCode(commit(session, syncIntent, syncID, 409)) != "PREVIEW_INVALID" {
		t.Fatal("session, intent, commit, or replay guard failed")
	}
	if synced := rawGitOpsObject(t, f, checkout); nestedMap(synced, "operation", "sync")["revision"] != checkout.Revision || nestedMap(synced, "operation", "sync")["prune"] != false || nestedMap(synced, "operation", "sync", "syncStrategy", "hook")["force"] != false {
		t.Fatalf("unexpected Argo sync patch: %v", synced["operation"])
	}
	payIntent := gitOpsIntent(payments, "refresh")
	staleID, freshID := preview(payIntent, 200)["previewId"].(string), preview(payIntent, 200)["previewId"].(string)
	commit(session, payIntent, freshID, 200)
	if nestedMap(rawGitOpsObject(t, f, payments), "metadata", "annotations")["argocd.argoproj.io/refresh"] != "normal" || errCode(commit(session, payIntent, staleID, 409)) != "RESOURCE_CHANGED" {
		t.Fatal("Argo refresh annotation or RV conflict guard failed")
	}
	kIntent := gitOpsIntent(kustom, "reconcile")
	kp := preview(kIntent, 200)
	wantTS := strings.TrimPrefix(kp["after"].(string), "metadata.annotations[reconcile.fluxcd.io/requestedAt]: ")
	if _, err := time.Parse(time.RFC3339Nano, wantTS); err != nil {
		t.Fatalf("bad reconcile timestamp %q: %v", wantTS, err)
	}
	commit(session, kIntent, kp["previewId"].(string), 200)
	if got := nestedMap(rawGitOpsObject(t, f, kustom), "metadata", "annotations")["reconcile.fluxcd.io/requestedAt"]; got != wantTS {
		t.Fatalf("reconcile annotation: got %v want %s", got, wantTS)
	}
	commit(session, gitOpsIntent(helmRel, "suspend"), preview(gitOpsIntent(helmRel, "suspend"), 200)["previewId"].(string), 200)
	helmRel = findGitOps(t, getGitOps(t, s, session, "?namespace=apps", 200).Items, "HelmRelease", "apps", "ingress-nginx")
	if nestedMap(rawGitOpsObject(t, f, helmRel), "spec")["suspend"] != true || !helmRel.Suspended || !slices.Equal(helmRel.Actions, []string{"resume"}) {
		t.Fatalf("unexpected suspended HelmRelease: %+v", helmRel)
	}
	commit(session, gitOpsIntent(helmRel, "resume"), preview(gitOpsIntent(helmRel, "resume"), 200)["previewId"].(string), 200)
	if nestedMap(rawGitOpsObject(t, f, helmRel), "spec")["suspend"] != false {
		t.Fatal("expected resumed HelmRelease")
	}
}

func TestGitOpsDisabledGate(t *testing.T) {
	s, session, f := helmServer(t, "")
	f.EnableGitOpsScenarios()
	cfg := s.cfg
	cfg.EnableResourceActions = false
	disabled, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	res := getGitOps(t, disabled, session, "", 200)
	if len(res.Items) != 12 || slices.ContainsFunc(res.Items, func(it kube.GitOpsItem) bool { return len(it.Actions) != 0 }) {
		t.Fatalf("expected 12 read-only items when disabled, got %d", len(res.Items))
	}
	intent := gitOpsIntent(res.Items[0], "refresh")
	requestAction(t, disabled, session, "http://localhost", "gitops/preview", intent, 403)
	requestAction(t, disabled, session, "http://localhost", "gitops/commit", gitOpsCommit{Intent: intent, PreviewID: "id", TypedName: intent.Name, Confirmed: true}, 403)
	if f.MutationCount() != 0 {
		t.Fatal("disabled gate mutated cluster")
	}
}
