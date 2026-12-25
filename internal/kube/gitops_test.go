package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

const (
	testSHA1   = "0123456789abcdef0123456789abcdef01234567"
	testSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func testGitOpsResource(group, version, resource, kind string, verbs ...string) DiscoveredResource {
	if len(verbs) == 0 {
		verbs = []string{"get", "list", "patch"}
	}
	return DiscoveredResource{
		ResourceTarget: ResourceTarget{Group: group, Version: version, Resource: resource},
		Kind:           kind,
		Namespaced:     true,
		Verbs:          verbs,
	}
}

func projectGitOpsJSON(t *testing.T, d DiscoveredResource, ns string, enabled bool, raw string) (GitOpsItem, error) {
	t.Helper()
	var obj gitOpsObject
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return GitOpsItem{}, err
	}
	return obj.project(d, ns, enabled)
}

func mustProjectGitOpsJSON(t *testing.T, d DiscoveredResource, ns string, enabled bool, raw string) GitOpsItem {
	t.Helper()
	item, err := projectGitOpsJSON(t, d, ns, enabled, raw)
	if err != nil {
		t.Fatalf("unexpected projection error: %v", err)
	}
	return item
}

func TestGitOpsLocationSanitized(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"https credentials query fragment", "https://oauth2:glpat-secret@gitlab.example.com/group/sub/repo.git?token=abc#frag", "gitlab.example.com/group/sub/repo"},
		{"https trailing slash after git", "HTTPS://user:pass@github.com/org/repo.git/", "github.com/org/repo"},
		{"http token and port", "http://tok@git.internal:8080/org/repo.git?auth=1", "git.internal:8080/org/repo"},
		{"ssh url userinfo and port", "ssh://git@github.com:2222/org/repo.git?ref=main#x", "github.com:2222/org/repo"},
		{"scp ssh", "git@github.com:org/repo.git", "github.com/org/repo"},
		{"scp double at and leading slash", "user:secret@proxy@github.com:/org/repo.git?token=1#frag", "github.com/org/repo"},
		{"git scheme", "git://git.example.com/org/repo.git", "git.example.com/org/repo"},
		{"oci scheme", "oci://user:token@ghcr.io/org/chart:1.2.3?token=xyz#sha", "ghcr.io/org/chart:1.2.3"},
		{"destination server trailing slash", "https://user:secret@cluster.example.com:6443/?token=abc#frag", "cluster.example.com:6443"},
		{"empty", "", ""},
		{"file scheme", "file:///etc/passwd", ""},
		{"javascript scheme", "javascript:alert(1)", ""},
		{"missing scheme", "github.com/org/repo.git", ""},
		{"whitespace smuggling", "https://github.com/org/repo token=secret", ""},
		{"control char smuggling", "https://github.com/org/repo\nsecret=1", ""},
		{"backslash confusion", "https://user:secret\\@github.com/org/repo.git", ""},
		{"scp slash in host", "foo@bar/baz:org/repo.git", ""},
		{"scp query in host", "git@github.com?token=secret:org/repo.git", ""},
		{"scp empty host", "git@:org/repo.git", ""},
		{"https empty host", "https://secret@", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gitOpsLocation(tc.raw); got != tc.want {
				t.Fatalf("gitOpsLocation(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestGitOpsFieldAllowlistAndMalformedStatus(t *testing.T) {
	argo := testGitOpsResource("argoproj.io", "v1alpha1", "applications", "Application")
	argoRaw := `{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind": "Application",
		"metadata": {
			"namespace": "argocd",
			"name": "payments",
			"uid": "uid-argo",
			"resourceVersion": "10",
			"generation": 2,
			"annotations": {
				"argocd.argoproj.io/refresh": "normal",
				"secret-note": "ANNOTATION_SECRET"
			}
		},
		"spec": {
			"project": "default?token=PROJECT_SECRET",
			"source": {
				"repoURL": "https://USER_SECRET:TOKEN_SECRET@github.com/org/app.git?token=QUERY_SECRET#FRAG_SECRET",
				"path": "apps/prod?token=PATH_SECRET",
				"helm": {
					"values": "HELM_SECRET",
					"valuesObject": {"password": "HELM_OBJ_SECRET"},
					"parameters": [{"name": "token", "value": "HELM_PARAM_SECRET"}]
				},
				"plugin": {"env": [{"name": "SECRET", "value": "PLUGIN_SECRET"}]}
			},
			"destination": {
				"name": "bad?token=DEST_SECRET",
				"server": "https://USER_SECRET:TOKEN_SECRET@cluster.example.com:6443/?token=QUERY_SECRET",
				"namespace": "prod?token=DEST_NS_SECRET"
			}
		},
		"status": {
			"sync": {
				"status": "Synced STATUS_SECRET",
				"revision": "main?token=REV_SECRET",
				"comparedTo": {
					"source": {
						"repoURL": "https://USER_SECRET:TOKEN_SECRET@github.com/org/app.git?token=QUERY_SECRET#FRAG_SECRET",
						"path": "apps/prod?token=PATH_SECRET",
						"helm": {"values": "COMPARED_HELM_SECRET"}
					}
				}
			},
			"health": {"status": "Healthy HEALTH_SECRET"},
			"reconciledAt": "not-a-timestamp TIME_SECRET",
			"operationState": {"phase": "Failed", "message": "OP_MSG_SECRET"},
			"conditions": [
				null,
				{"type": "bad type TYPE_SECRET", "status": "True", "message": "COND_MSG_SECRET"},
				{"type": "Ready", "status": "True", "message": "COND_MSG_SECRET"},
				{"type": "ComparisonError", "reason": "Failed REASON_SECRET", "message": "COND_MSG_SECRET", "lastTransitionTime": "bad TIME_SECRET"}
			]
		}
	}`
	item := mustProjectGitOpsJSON(t, argo, "argocd", true, argoRaw)
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(data)
	secrets := []string{
		"USER_SECRET", "TOKEN_SECRET", "QUERY_SECRET", "FRAG_SECRET",
		"ANNOTATION_SECRET", "HELM_SECRET", "HELM_OBJ_SECRET", "HELM_PARAM_SECRET",
		"PLUGIN_SECRET", "COMPARED_HELM_SECRET", "COND_MSG_SECRET", "OP_MSG_SECRET",
		"REASON_SECRET", "TIME_SECRET", "STATUS_SECRET", "HEALTH_SECRET",
		"PATH_SECRET", "PROJECT_SECRET", "DEST_SECRET", "DEST_NS_SECRET",
		"TYPE_SECRET", "REV_SECRET", "lastRequest",
	}
	for _, secret := range secrets {
		if strings.Contains(encoded, secret) {
			t.Fatalf("projected Argo item leaked %q: %s", secret, encoded)
		}
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{
		"group", "version", "resource", "kind", "provider", "namespace", "name",
		"uid", "resourceVersion", "sync", "health", "ready", "revision", "source",
		"path", "destination", "project", "updated", "suspended", "stale",
		"conditions", "actions",
	}
	if len(fields) != len(wantKeys) {
		t.Fatalf("unexpected field count %d in %v", len(fields), fields)
	}
	for _, key := range wantKeys {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing expected key %q", key)
		}
	}
	if item.Source != "github.com/org/app" || item.Project != "" || item.Path != "" || item.Destination != "" {
		t.Fatalf("unexpected sanitized Argo fields: %+v", item)
	}
	if item.Sync != "Unknown" || item.Health != "Unknown" || item.Ready != "" || item.Revision != "" || item.Updated != "" {
		t.Fatalf("malformed Argo status leaked or synthesized success: %+v", item)
	}
	if len(item.Conditions) != 2 || item.Conditions[1].Type != "ComparisonError" || item.Conditions[1].Status != "" || item.Conditions[1].Reason != "" || item.Conditions[1].Updated != "" {
		t.Fatalf("unexpected Argo conditions: %+v", item.Conditions)
	}
	if len(item.Actions) != 0 {
		t.Fatalf("expected no actions for refreshed malformed Argo app, got %v", item.Actions)
	}

	kustomization := testGitOpsResource("kustomize.toolkit.fluxcd.io", "v1", "kustomizations", "Kustomization")
	fluxRaw := `{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1",
		"kind": "Kustomization",
		"metadata": {
			"namespace": "apps",
			"name": "web",
			"uid": "uid-ks",
			"resourceVersion": "5",
			"generation": 2,
			"annotations": {
				"reconcile.fluxcd.io/requestedAt": "RAW_REQ_SECRET",
				"other": "OTHER_ANN_SECRET"
			}
		},
		"spec": {
			"sourceRef": {"kind": "Secret", "namespace": "apps", "name": "creds"},
			"path": "./deploy?token=FLUX_PATH_SECRET",
			"targetNamespace": "bad_ns",
			"postBuild": {"substitute": {"API_KEY": "SUB_SECRET"}}
		},
		"status": {
			"observedGeneration": 2,
			"lastAppliedRevision": "main?token=FLUX_REV_SECRET",
			"lastAttemptedRevision": "main@sha1:` + testSHA1 + `",
			"conditions": [
				{"type": "Ready", "status": "Maybe FLUX_COND_SECRET", "reason": "Err: FLUX_REASON_SECRET", "message": "FLUX_MSG_SECRET", "lastTransitionTime": "not-a-time"}
			]
		}
	}`
	fluxItem := mustProjectGitOpsJSON(t, kustomization, "apps", true, fluxRaw)
	if fluxItem.lastRequest != "…" {
		t.Fatalf("expected redacted lastRequest placeholder, got %q", fluxItem.lastRequest)
	}
	fluxJSON, err := json.Marshal(fluxItem)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"RAW_REQ_SECRET", "OTHER_ANN_SECRET", "FLUX_PATH_SECRET", "SUB_SECRET", "FLUX_REV_SECRET", "FLUX_COND_SECRET", "FLUX_REASON_SECRET", "FLUX_MSG_SECRET", "creds"} {
		if strings.Contains(string(fluxJSON), secret) {
			t.Fatalf("projected Flux item leaked %q: %s", secret, string(fluxJSON))
		}
	}
	if fluxItem.Source != "" || fluxItem.Path != "" || fluxItem.Destination != "" || fluxItem.Revision != "" || fluxItem.Ready != "Unknown" {
		t.Fatalf("unexpected malformed Flux projection: %+v", fluxItem)
	}

	malformedPayloads := []struct {
		name string
		d    DiscoveredResource
		raw  string
	}{
		{"status string", argo, `{"apiVersion":"argoproj.io/v1alpha1","kind":"Application","metadata":{"namespace":"argocd","name":"a","uid":"u","resourceVersion":"1"},"status":"healthy"}`},
		{"conditions string", kustomization, `{"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization","metadata":{"namespace":"apps","name":"a","uid":"u","resourceVersion":"1"},"status":{"conditions":"bad"}}`},
		{"sync string", argo, `{"apiVersion":"argoproj.io/v1alpha1","kind":"Application","metadata":{"namespace":"argocd","name":"a","uid":"u","resourceVersion":"1"},"status":{"sync":"Synced"}}`},
		{"observedGeneration string", kustomization, `{"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization","metadata":{"namespace":"apps","name":"a","uid":"u","resourceVersion":"1"},"status":{"observedGeneration":"2"}}`},
		{"negative generation", kustomization, `{"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization","metadata":{"namespace":"apps","name":"a","uid":"u","resourceVersion":"1","generation":-1}}`},
		{"sources non-object", argo, `{"apiVersion":"argoproj.io/v1alpha1","kind":"Application","metadata":{"namespace":"argocd","name":"a","uid":"u","resourceVersion":"1"},"spec":{"sources":["bad"]}}`},
		{"wrong kind", argo, `{"apiVersion":"argoproj.io/v1alpha1","kind":"Wrong","metadata":{"namespace":"argocd","name":"a","uid":"u","resourceVersion":"1"}}`},
		{"wrong apiVersion", argo, `{"apiVersion":"argoproj.io/v1beta1","kind":"Application","metadata":{"namespace":"argocd","name":"a","uid":"u","resourceVersion":"1"}}`},
		{"wrong namespace", argo, `{"apiVersion":"argoproj.io/v1alpha1","kind":"Application","metadata":{"namespace":"other","name":"a","uid":"u","resourceVersion":"1"}}`},
		{"missing uid", argo, `{"apiVersion":"argoproj.io/v1alpha1","kind":"Application","metadata":{"namespace":"argocd","name":"a","resourceVersion":"1"}}`},
	}
	for _, tc := range malformedPayloads {
		t.Run(tc.name, func(t *testing.T) {
			ns := "argocd"
			if tc.d.Kind == "Kustomization" {
				ns = "apps"
			}
			if _, err := projectGitOpsJSON(t, tc.d, ns, true, tc.raw); err == nil {
				t.Fatalf("expected error for malformed payload %q", tc.name)
			}
		})
	}
}

func TestGitOpsArgoSourceStaleAndBlockedSync(t *testing.T) {
	argo := testGitOpsResource("argoproj.io", "v1alpha1", "applications", "Application")
	build := func(spec, status, operation, annotations string) string {
		if operation == "" {
			operation = "null"
		}
		if annotations == "" {
			annotations = "{}"
		}
		return `{
			"apiVersion": "argoproj.io/v1alpha1",
			"kind": "Application",
			"metadata": {"namespace":"argocd","name":"web","uid":"u1","resourceVersion":"7","generation":3,"annotations":` + annotations + `},
			"spec": ` + spec + `,
			"status": ` + status + `,
			"operation": ` + operation + `
		}`
	}
	baseSpec := `{"project":"platform","source":{"repoURL":"https://github.com/org/web.git","path":"deploy","targetRevision":"main"},"destination":{"server":"https://kubernetes.default.svc/","namespace":"prod"}}`
	baseCompared := `{"source":{"repoURL":"https://github.com/org/web.git","path":"deploy","targetRevision":"main"},"destination":{"server":"https://kubernetes.default.svc/","namespace":"prod"}}`
	baseStatus := `{"sync":{"status":"OutOfSync","revision":"` + testSHA1 + `","comparedTo":` + baseCompared + `},"health":{"status":"Healthy"},"reconciledAt":"2026-12-20T00:00:00Z","operationState":{"phase":"Succeeded"}}`

	item := mustProjectGitOpsJSON(t, argo, "argocd", true, build(baseSpec, baseStatus, "", ""))
	if item.Stale || item.Destination != "kubernetes.default.svc/prod" || item.Project != "platform" || !slices.Equal(item.Actions, []string{"refresh", "sync"}) {
		t.Fatalf("expected fresh syncable Argo app, got %+v", item)
	}

	sha256Status := strings.Replace(baseStatus, testSHA1, testSHA256, 1)
	if got := mustProjectGitOpsJSON(t, argo, "argocd", true, build(baseSpec, sha256Status, "", "")); !slices.Contains(got.Actions, "sync") {
		t.Fatalf("expected sha256 revision to allow sync, got %v", got.Actions)
	}

	cases := []struct {
		name        string
		spec        string
		status      string
		operation   string
		annotations string
		wantStale   bool
		wantActions []string
	}{
		{
			name:        "changed source repoURL",
			spec:        strings.Replace(baseSpec, "org/web.git", "org/new.git", 1),
			status:      baseStatus,
			wantStale:   true,
			wantActions: []string{"refresh"},
		},
		{
			name:        "changed source targetRevision",
			spec:        strings.Replace(baseSpec, `"main"`, `"v2"`, 1),
			status:      baseStatus,
			wantStale:   true,
			wantActions: []string{"refresh"},
		},
		{
			name:        "changed destination",
			spec:        strings.Replace(baseSpec, `"prod"`, `"staging"`, 1),
			status:      baseStatus,
			wantStale:   true,
			wantActions: []string{"refresh"},
		},
		{
			name:        "multi-source matching comparedTo still blocks sync",
			spec:        `{"sources":[{"repoURL":"https://github.com/org/a.git","path":"a"}],"destination":{"name":"in-cluster","namespace":"prod"}}`,
			status:      `{"sync":{"status":"OutOfSync","revision":"` + testSHA1 + `","comparedTo":{"sources":[{"repoURL":"https://github.com/org/a.git","path":"a"}],"destination":{"name":"in-cluster","namespace":"prod"}}}}`,
			wantStale:   false,
			wantActions: []string{"refresh"},
		},
		{
			name:        "multi-source stale comparedTo",
			spec:        `{"sources":[{"repoURL":"https://github.com/org/a.git","path":"a"},{"repoURL":"https://github.com/org/b.git","path":"b"}],"destination":{"name":"in-cluster","namespace":"prod"}}`,
			status:      `{"sync":{"status":"OutOfSync","revision":"` + testSHA1 + `","comparedTo":{"sources":[{"repoURL":"https://github.com/org/a.git","path":"a"}],"destination":{"name":"in-cluster","namespace":"prod"}}}}`,
			wantStale:   true,
			wantActions: []string{"refresh"},
		},
		{
			name:        "switched from multi-source to single-source",
			spec:        baseSpec,
			status:      `{"sync":{"status":"OutOfSync","revision":"` + testSHA1 + `","comparedTo":{"sources":[{"repoURL":"https://github.com/org/old.git","path":"old"}]}}}`,
			wantStale:   true,
			wantActions: []string{"refresh"},
		},
		{
			name:        "missing SHA",
			spec:        baseSpec,
			status:      strings.Replace(baseStatus, testSHA1, "", 1),
			wantActions: []string{"refresh"},
		},
		{
			name:        "branch name instead of SHA",
			spec:        baseSpec,
			status:      strings.Replace(baseStatus, testSHA1, "main", 1),
			wantActions: []string{"refresh"},
		},
		{
			name:        "short SHA",
			spec:        baseSpec,
			status:      strings.Replace(baseStatus, testSHA1, "0123456", 1),
			wantActions: []string{"refresh"},
		},
		{
			name:        "pending operation",
			spec:        baseSpec,
			status:      baseStatus,
			operation:   `{"sync":{"revision":"` + testSHA1 + `"}}`,
			wantActions: []string{"refresh"},
		},
		{
			name:        "running operation phase",
			spec:        baseSpec,
			status:      strings.Replace(baseStatus, `"Succeeded"`, `"Running"`, 1),
			wantActions: []string{"refresh"},
		},
		{
			name:        "terminating operation phase",
			spec:        baseSpec,
			status:      strings.Replace(baseStatus, `"Succeeded"`, `"Terminating"`, 1),
			wantActions: []string{"refresh"},
		},
		{
			name:        "unrecognized operation phase fails closed",
			spec:        baseSpec,
			status:      strings.Replace(baseStatus, `"Succeeded"`, `"InProgress"`, 1),
			wantActions: []string{"refresh"},
		},
		{
			name:        "helm chart source blocks sync",
			spec:        `{"source":{"repoURL":"https://charts.example.com","chart":"nginx","targetRevision":"1.2.3"},"destination":{"name":"in-cluster","namespace":"prod"}}`,
			status:      `{"sync":{"status":"OutOfSync","revision":"` + testSHA1 + `","comparedTo":{"source":{"repoURL":"https://charts.example.com","chart":"nginx","targetRevision":"1.2.3"},"destination":{"name":"in-cluster","namespace":"prod"}}}}`,
			wantActions: []string{"refresh"},
		},
		{
			name:        "missing repoURL blocks sync",
			spec:        `{"source":{"repoURL":"file:///repo","path":"deploy"},"destination":{"name":"in-cluster","namespace":"prod"}}`,
			status:      `{"sync":{"status":"OutOfSync","revision":"` + testSHA1 + `"}}`,
			wantActions: []string{"refresh"},
		},
		{
			name:        "missing sync status does not synthesize success",
			spec:        baseSpec,
			status:      `{"health":{"status":"Healthy"}}`,
			wantActions: []string{"refresh"},
		},
		{
			name:        "refresh annotation suppresses refresh only",
			spec:        baseSpec,
			status:      baseStatus,
			annotations: `{"argocd.argoproj.io/refresh":"hard"}`,
			wantActions: []string{"sync"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mustProjectGitOpsJSON(t, argo, "argocd", true, build(tc.spec, tc.status, tc.operation, tc.annotations))
			if got.Stale != tc.wantStale {
				t.Fatalf("Stale = %v, want %v", got.Stale, tc.wantStale)
			}
			if !slices.Equal(got.Actions, tc.wantActions) {
				t.Fatalf("Actions = %v, want %v", got.Actions, tc.wantActions)
			}
			if tc.name == "missing sync status does not synthesize success" && got.Sync != "" {
				t.Fatalf("expected empty Sync when missing, got %q", got.Sync)
			}
		})
	}

	readOnly := mustProjectGitOpsJSON(t, argo, "argocd", false, build(baseSpec, baseStatus, "", ""))
	if len(readOnly.Actions) != 0 {
		t.Fatalf("expected no actions when disabled, got %v", readOnly.Actions)
	}
	noPatch := testGitOpsResource("argoproj.io", "v1alpha1", "applications", "Application", "get", "list")
	if got := mustProjectGitOpsJSON(t, noPatch, "argocd", true, build(baseSpec, baseStatus, "", "")); len(got.Actions) != 0 {
		t.Fatalf("expected no actions without patch verb, got %v", got.Actions)
	}
}

func TestGitOpsFluxSourcesStaleAndSuspended(t *testing.T) {
	ks := testGitOpsResource("kustomize.toolkit.fluxcd.io", "v1", "kustomizations", "Kustomization")
	hr := testGitOpsResource("helm.toolkit.fluxcd.io", "v2", "helmreleases", "HelmRelease")
	gr := testGitOpsResource("source.toolkit.fluxcd.io", "v1", "gitrepositories", "GitRepository")

	ksRaw := `{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1",
		"kind": "Kustomization",
		"metadata": {
			"namespace": "apps",
			"name": "api",
			"uid": "u-ks",
			"resourceVersion": "3",
			"generation": 2,
			"annotations": {"reconcile.fluxcd.io/requestedAt": "2026-12-20T02:00:00+02:00"}
		},
		"spec": {
			"sourceRef": {"kind": "GitRepository", "name": "podinfo"},
			"path": "./kustomize",
			"targetNamespace": "payments"
		},
		"status": {
			"observedGeneration": 2,
			"lastAppliedRevision": "main@sha1:` + testSHA1 + `",
			"conditions": [
				{"type": "Ready", "status": "True", "reason": "ReconciliationSucceeded", "lastTransitionTime": "2026-12-20T01:00:00Z", "observedGeneration": 2}
			]
		}
	}`
	ksItem := mustProjectGitOpsJSON(t, ks, "apps", true, ksRaw)
	if ksItem.Source != "GitRepository/apps/podinfo" || ksItem.Path != "./kustomize" || ksItem.Destination != "payments" || ksItem.Ready != "True" || ksItem.Stale || ksItem.lastRequest != "2026-12-20T00:00:00Z" || !slices.Equal(ksItem.Actions, []string{"reconcile", "suspend"}) {
		t.Fatalf("unexpected Kustomization projection: %+v (lastRequest=%q)", ksItem, ksItem.lastRequest)
	}

	ksFallback := mustProjectGitOpsJSON(t, ks, "apps", true, `{
		"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization",
		"metadata":{"namespace":"apps","name":"api","uid":"u-ks2","resourceVersion":"4","generation":2},
		"spec":{"sourceRef":{"kind":"GitRepository","name":"podinfo"}},
		"status":{"lastAttemptedRevision":"main@sha1:`+testSHA1+`"}
	}`)
	if ksFallback.Ready != "Unknown" || !ksFallback.Stale || ksFallback.Revision != "main@sha1:"+testSHA1 {
		t.Fatalf("unexpected missing-status Kustomization: %+v", ksFallback)
	}

	ksMissingObs := mustProjectGitOpsJSON(t, ks, "apps", true, `{
		"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization",
		"metadata":{"namespace":"apps","name":"api","uid":"u-ks3","resourceVersion":"5","generation":2},
		"spec":{"sourceRef":{"name":"podinfo"}},
		"status":{"conditions":[{"type":"Ready","status":"True"}]}
	}`)
	if !ksMissingObs.Stale || ksMissingObs.Source != "" {
		t.Fatalf("expected stale and empty source when observedGeneration and kind are missing: %+v", ksMissingObs)
	}

	ksCondObsOnly := mustProjectGitOpsJSON(t, ks, "apps", true, `{
		"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization",
		"metadata":{"namespace":"apps","name":"api","uid":"u-ks4","resourceVersion":"6","generation":2},
		"spec":{"sourceRef":{"kind":"OCIRepository","namespace":"flux-system","name":"manifests"}},
		"status":{"conditions":[{"type":"Ready","status":"True","observedGeneration":2}]}
	}`)
	if ksCondObsOnly.Stale || ksCondObsOnly.Source != "OCIRepository/flux-system/manifests" {
		t.Fatalf("unexpected condition-observedGeneration Kustomization: %+v", ksCondObsOnly)
	}

	ksStale := mustProjectGitOpsJSON(t, ks, "apps", true, `{
		"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization",
		"metadata":{"namespace":"apps","name":"api","uid":"u-ks5","resourceVersion":"7","generation":2,"deletionTimestamp":"2026-12-20T01:00:00Z"},
		"spec":{"suspend":true,"sourceRef":{"kind":"GitRepository","name":"podinfo"}},
		"status":{"observedGeneration":3,"conditions":[{"type":"Ready","status":"True","observedGeneration":2}]}
	}`)
	if !ksStale.Stale || !ksStale.Suspended || len(ksStale.Actions) != 0 {
		t.Fatalf("expected stale suspended deleting Kustomization with no actions: %+v", ksStale)
	}

	hrChartRef := mustProjectGitOpsJSON(t, hr, "apps", true, `{
		"apiVersion":"helm.toolkit.fluxcd.io/v2","kind":"HelmRelease",
		"metadata":{"namespace":"apps","name":"ingress","uid":"u-hr","resourceVersion":"1","generation":1},
		"spec":{
			"suspend":true,
			"targetNamespace":"ingress-system",
			"chartRef":{"kind":"OCIRepository","name":"ingress-chart"},
			"chart":{"spec":{"chart":"ignored","sourceRef":{"kind":"HelmRepository","name":"ignored"}}}
		},
		"status":{
			"observedGeneration":1,
			"history":[{"chartVersion":"4.11.0","lastDeployed":"2026-12-20T03:00:00Z"}],
			"conditions":[{"type":"Ready","status":"True","observedGeneration":1}]
		}
	}`)
	if hrChartRef.Source != "OCIRepository/apps/ingress-chart" || hrChartRef.Path != "" || hrChartRef.Destination != "ingress-system" || hrChartRef.Revision != "4.11.0" || hrChartRef.Updated != "2026-12-20T03:00:00Z" || !hrChartRef.Suspended || !slices.Equal(hrChartRef.Actions, []string{"resume"}) {
		t.Fatalf("unexpected suspended HelmRelease chartRef: %+v", hrChartRef)
	}

	hrInvalidChartRef := mustProjectGitOpsJSON(t, hr, "apps", true, `{
		"apiVersion":"helm.toolkit.fluxcd.io/v2","kind":"HelmRelease",
		"metadata":{"namespace":"apps","name":"bad","uid":"u-hr2","resourceVersion":"2","generation":1},
		"spec":{
			"chartRef":{"kind":"Secret","name":"creds"},
			"chart":{"spec":{"chart":"nginx","sourceRef":{"kind":"HelmRepository","name":"bitnami"}}}
		},
		"status":{"observedGeneration":1,"history":[{"chartVersion":"1.0.0 bad"}],"lastAttemptedRevision":"1.0.0"}
	}`)
	if hrInvalidChartRef.Source != "" || hrInvalidChartRef.Path != "" || hrInvalidChartRef.Revision != "" {
		t.Fatalf("invalid chartRef or chartVersion should not fall back or leak: %+v", hrInvalidChartRef)
	}

	hrLegacy := mustProjectGitOpsJSON(t, hr, "apps", true, `{
		"apiVersion":"helm.toolkit.fluxcd.io/v2","kind":"HelmRelease",
		"metadata":{"namespace":"apps","name":"legacy","uid":"u-hr3","resourceVersion":"3","generation":1},
		"spec":{"chart":{"spec":{"chart":"nginx","sourceRef":{"kind":"HelmRepository","namespace":"flux-system","name":"bitnami"}}}},
		"status":{"observedGeneration":1,"lastAttemptedRevision":"18.1.0"}
	}`)
	if hrLegacy.Source != "HelmRepository/flux-system/bitnami" || hrLegacy.Path != "nginx" || hrLegacy.Revision != "18.1.0" || hrLegacy.Ready != "Unknown" {
		t.Fatalf("unexpected legacy HelmRelease: %+v", hrLegacy)
	}

	grItem := mustProjectGitOpsJSON(t, gr, "apps", true, `{
		"apiVersion":"source.toolkit.fluxcd.io/v1","kind":"GitRepository",
		"metadata":{"namespace":"apps","name":"repo","uid":"u-gr","resourceVersion":"1","generation":1},
		"spec":{
			"suspend":true,
			"url":"ssh://git@github.com:22/org/repo.git?token=secret#frag",
			"targetNamespace":"ignored"
		},
		"status":{
			"observedGeneration":1,
			"lastAttemptedRevision":"ignored-rev",
			"artifact":{"revision":"main@sha1:`+testSHA1+`","lastUpdateTime":"2026-12-20T04:00:00Z"},
			"conditions":[{"type":"Ready","status":"True","observedGeneration":1}]
		}
	}`)
	if grItem.Source != "github.com:22/org/repo" || grItem.Destination != "" || grItem.Revision != "main@sha1:"+testSHA1 || grItem.Updated != "2026-12-20T04:00:00Z" || !grItem.Suspended || !slices.Equal(grItem.Actions, []string{"resume"}) {
		t.Fatalf("unexpected GitRepository projection: %+v", grItem)
	}
}

func TestGitOpsDiscoveryUnrecognizedTypes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIVersions", "apiVersion": "v1", "versions": []string{"v1"}})
		case "/api/v1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "v1", "resources": []any{}})
		case "/apis":
			json.NewEncoder(w).Encode(map[string]any{
				"kind":       "APIGroupList",
				"apiVersion": "v1",
				"groups": []any{
					map[string]any{
						"name":             "example.test",
						"versions":         []any{map[string]any{"groupVersion": "example.test/v1alpha1", "version": "v1alpha1"}},
						"preferredVersion": map[string]any{"groupVersion": "example.test/v1alpha1", "version": "v1alpha1"},
					},
					map[string]any{
						"name":             "argoproj.io",
						"versions":         []any{map[string]any{"groupVersion": "argoproj.io/v1beta1", "version": "v1beta1"}},
						"preferredVersion": map[string]any{"groupVersion": "argoproj.io/v1beta1", "version": "v1beta1"},
					},
					map[string]any{
						"name":             "kustomize.toolkit.fluxcd.io",
						"versions":         []any{map[string]any{"groupVersion": "kustomize.toolkit.fluxcd.io/v1", "version": "v1"}},
						"preferredVersion": map[string]any{"groupVersion": "kustomize.toolkit.fluxcd.io/v1", "version": "v1"},
					},
					map[string]any{
						"name":             "helm.toolkit.fluxcd.io",
						"versions":         []any{map[string]any{"groupVersion": "helm.toolkit.fluxcd.io/v2", "version": "v2"}},
						"preferredVersion": map[string]any{"groupVersion": "helm.toolkit.fluxcd.io/v2", "version": "v2"},
					},
					map[string]any{
						"name":             "source.toolkit.fluxcd.io",
						"versions":         []any{map[string]any{"groupVersion": "source.toolkit.fluxcd.io/v1", "version": "v1"}},
						"preferredVersion": map[string]any{"groupVersion": "source.toolkit.fluxcd.io/v1", "version": "v1"},
					},
				},
			})
		case "/apis/example.test/v1alpha1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "example.test/v1alpha1", "resources": []any{map[string]any{"name": "applications", "kind": "Application", "namespaced": true, "verbs": []string{"get", "list"}}}})
		case "/apis/argoproj.io/v1beta1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "argoproj.io/v1beta1", "resources": []any{map[string]any{"name": "applications", "kind": "Application", "namespaced": true, "verbs": []string{"get", "list"}}}})
		case "/apis/kustomize.toolkit.fluxcd.io/v1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "kustomize.toolkit.fluxcd.io/v1", "resources": []any{map[string]any{"name": "kustomizations", "kind": "WrongKind", "namespaced": true, "verbs": []string{"get", "list"}}}})
		case "/apis/helm.toolkit.fluxcd.io/v2":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "helm.toolkit.fluxcd.io/v2", "resources": []any{map[string]any{"name": "helmreleases", "kind": "HelmRelease", "namespaced": false, "verbs": []string{"get", "list"}}}})
		case "/apis/source.toolkit.fluxcd.io/v1":
			json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "source.toolkit.fluxcd.io/v1", "resources": []any{map[string]any{"name": "gitrepositories", "kind": "GitRepository", "namespaced": true, "verbs": []string{"get", "list", "patch"}}}})
		case "/apis/source.toolkit.fluxcd.io/v1/namespaces/apps/gitrepositories":
			json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "source.toolkit.fluxcd.io/v1",
				"kind":       "GitRepositoryList",
				"metadata":   map[string]any{"resourceVersion": "9"},
				"items": []any{map[string]any{
					"apiVersion": "source.toolkit.fluxcd.io/v1",
					"kind":       "GitRepository",
					"metadata":   map[string]any{"namespace": "apps", "name": "repo", "uid": "u-1", "resourceVersion": "9", "generation": 1},
					"spec":       map[string]any{"url": "https://user:pass@github.com/org/repo.git?token=x"},
					"status":     map[string]any{"observedGeneration": 1, "artifact": map[string]any{"revision": "main@sha1:" + testSHA1}},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := &K8sClient{restConfig: &rest.Config{Host: server.URL}}
	res, err := c.GitOps(context.Background(), "apps", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Installed, []string{"GitRepository"}) {
		t.Fatalf("Installed = %v, want [GitRepository]", res.Installed)
	}
	wantIssues := []GitOpsIssue{
		{Kind: "Application", Code: "DISCOVERY_FAILED"},
		{Kind: "Kustomization", Code: "DISCOVERY_FAILED"},
		{Kind: "HelmRelease", Code: "DISCOVERY_FAILED"},
	}
	if !slices.Equal(res.Issues, wantIssues) {
		t.Fatalf("Issues = %+v, want %+v", res.Issues, wantIssues)
	}
	if len(res.Items) != 1 || res.Items[0].Source != "github.com/org/repo" || res.Items[0].Ready != "Unknown" || res.Items[0].Stale {
		t.Fatalf("unexpected Items: %+v", res.Items)
	}
}
