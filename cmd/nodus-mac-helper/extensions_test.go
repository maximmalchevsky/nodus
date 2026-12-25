package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func makeHelmSecret(t *testing.T, ns, name string, rev int, uid, rv, status, chart, chartVer, appVer, updated, canary string) corev1.Secret {
	t.Helper()
	payload := map[string]any{
		"name":      name,
		"namespace": ns,
		"version":   rev,
		"chart": map[string]any{
			"metadata": map[string]any{
				"name":       chart,
				"version":    chartVer,
				"appVersion": appVer,
			},
		},
		"info": map[string]any{
			"status":        status,
			"last_deployed": updated,
			"description":   "CANARY_DESC_" + canary,
			"notes":         "CANARY_NOTES_" + canary,
		},
		"config":   map[string]any{"password": "CANARY_VALUES_" + canary},
		"manifest": "apiVersion: v1\nkind: Secret\ndata:\n  key: CANARY_MANIFEST_" + canary,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(rawJSON); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(gzBuf.Bytes())
	return corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       ns,
			Name:            fmt.Sprintf("sh.helm.release.v1.%s.v%d", name, rev),
			UID:             types.UID(uid),
			ResourceVersion: rv,
			Labels: map[string]string{
				"owner":   "helm",
				"name":    name,
				"version": fmt.Sprintf("%d", rev),
				"status":  status,
			},
		},
		Type: "helm.sh/release.v1",
		Data: map[string][]byte{"release": []byte(encoded)},
	}
}

func TestHelmAndHelmHistoryActions(t *testing.T) {
	t.Run("validation-rejects-unexpected-fields-and-wildcards", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		invalid := []map[string]any{
			{"action": "helm", "kubeconfig": kc, "namespace": "*"},
			{"action": "helm", "kubeconfig": kc, "name": "api"},
			{"action": "helm", "kubeconfig": kc, "uid": "u-1"},
			{"action": "helm", "kubeconfig": kc, "resource": "secrets"},
			{"action": "helm", "kubeconfig": kc, "container": "api"},
			{"action": "helm", "kubeconfig": kc, "namespace": "BAD/NS"},
			{"action": "helmHistory", "kubeconfig": kc, "namespace": "apps", "name": "api"},
			{"action": "helmHistory", "kubeconfig": kc, "namespace": "apps", "name": "api", "uid": "u-2", "resource": "secrets"},
			{"action": "helmHistory", "kubeconfig": kc, "namespace": "apps", "name": "api", "uid": "u-2", "container": "c"},
			{"action": "helmHistory", "kubeconfig": kc, "namespace": "*", "name": "api", "uid": "u-2"},
			{"action": "helmHistory", "kubeconfig": kc, "namespace": "apps", "name": strings.Repeat("a", 54), "uid": "u-2"},
		}
		for _, req := range invalid {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("list-history-stale-uid-and-no-values-manifest-leak", func(t *testing.T) {
		var seenPath string
		rev1 := makeHelmSecret(t, "apps", "api", 1, "u-r1", "10", "superseded", "api", "1.0.0", "1.0", "2026-01-01T00:00:00Z", "REV1")
		rev2 := makeHelmSecret(t, "apps", "api", 2, "u-r2", "20", "deployed", "api", "1.1.0", "1.1", "2026-01-02T00:00:00Z", "REV2")
		broken := corev1.Secret{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: metav1.ObjectMeta{Namespace: "ops", Name: "sh.helm.release.v1.broken.v1", UID: "u-bad", ResourceVersion: "1", Labels: map[string]string{"owner": "helm", "name": "broken", "version": "1", "status": "deployed"}},
			Type:       "helm.sh/release.v1",
			Data:       map[string][]byte{"release": []byte("not-valid-base64!!!")},
		}

		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
			}
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			items := []corev1.Secret{rev1, rev2}
			if r.URL.Query().Get("labelSelector") == "owner=helm" {
				items = append(items, broken)
			}
			_ = json.NewEncoder(w).Encode(corev1.SecretList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"},
				Items:    items,
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		// All-namespace list maps empty namespace to "*" internally -> /api/v1/secrets.
		_, listRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "helm", "kubeconfig": kc,
		}), 5*time.Second)
		if seenPath != "/api/v1/secrets" {
			t.Fatalf("expected /api/v1/secrets, got %q", seenPath)
		}
		for _, canary := range []string{"CANARY_DESC", "CANARY_NOTES", "CANARY_VALUES", "CANARY_MANIFEST", "null"} {
			if strings.Contains(listRaw, canary) {
				t.Fatalf("leaked %q in helm list: %s", canary, listRaw)
			}
		}
		var listResp HelmResponse
		if err := json.Unmarshal([]byte(listRaw), &listResp); err != nil {
			t.Fatal(err)
		}
		if listResp.Skipped != 1 || len(listResp.Helm) != 1 || listResp.Helm[0].UID != "u-r2" || listResp.Helm[0].Revision != 2 || listResp.Helm[0].ChartVersion != "1.1.0" {
			t.Fatalf("unexpected helm list response: %+v", listResp)
		}

		// History with matching newest UID succeeds and returns descending revisions.
		_, histRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "helmHistory", "kubeconfig": kc, "namespace": "apps", "name": "api", "uid": "u-r2",
		}), 5*time.Second)
		if seenPath != "/api/v1/namespaces/apps/secrets" {
			t.Fatalf("expected namespaced secrets path, got %q", seenPath)
		}
		for _, canary := range []string{"CANARY_DESC", "CANARY_NOTES", "CANARY_VALUES", "CANARY_MANIFEST", "null"} {
			if strings.Contains(histRaw, canary) {
				t.Fatalf("leaked %q in helm history: %s", canary, histRaw)
			}
		}
		var histResp HelmResponse
		if err := json.Unmarshal([]byte(histRaw), &histResp); err != nil {
			t.Fatal(err)
		}
		if len(histResp.Helm) != 2 || histResp.Helm[0].UID != "u-r2" || histResp.Helm[1].UID != "u-r1" {
			t.Fatalf("unexpected helm history response: %+v", histResp)
		}

		// Stale UID (matches older revision, not newest) returns changed.
		staleResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "helmHistory", "kubeconfig": kc, "namespace": "apps", "name": "api", "uid": "u-r1",
		}), 5*time.Second)
		assertErrorCode(t, staleResp, errChanged)
	})
}

func TestGitOpsAction(t *testing.T) {
	t.Run("validation-rejects-unexpected-fields", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		for _, req := range []map[string]any{
			{"action": "gitOps", "kubeconfig": kc, "namespace": "*"},
			{"action": "gitOps", "kubeconfig": kc, "name": "app"},
			{"action": "gitOps", "kubeconfig": kc, "uid": "u-1"},
			{"action": "gitOps", "kubeconfig": kc, "resource": "applications"},
			{"action": "gitOps", "kubeconfig": kc, "container": "c"},
		} {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, req), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid requests, got %d", hits.Load())
		}
	})

	t.Run("read-only-no-actions-non-null-and-no-secrets", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/apis":
				_ = json.NewEncoder(w).Encode(metav1.APIGroupList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIGroupList"},
					Groups: []metav1.APIGroup{
						{
							Name:             "argoproj.io",
							Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "argoproj.io/v1alpha1", Version: "v1alpha1"}},
							PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "argoproj.io/v1alpha1", Version: "v1alpha1"},
						},
					},
				})
			case "/apis/argoproj.io/v1alpha1":
				_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
					TypeMeta:     metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"},
					GroupVersion: "argoproj.io/v1alpha1",
					APIResources: []metav1.APIResource{
						{Name: "applications", Kind: "Application", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "patch"}},
					},
				})
			case "/apis/argoproj.io/v1alpha1/applications":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"apiVersion": "argoproj.io/v1alpha1",
					"kind":       "ApplicationList",
					"metadata":   map[string]any{"resourceVersion": "42"},
					"items": []any{
						map[string]any{
							"apiVersion": "argoproj.io/v1alpha1",
							"kind":       "Application",
							"metadata": map[string]any{
								"namespace":       "argocd",
								"name":            "shop",
								"uid":             "go-1",
								"resourceVersion": "42",
								"generation":      1,
								"annotations":     map[string]any{"note": "CANARY_GO_ANN"},
							},
							"spec": map[string]any{
								"project": "default",
								"source": map[string]any{
									"repoURL": "https://user:CANARY_REPO_PASS@git.example.test/org/shop.git?token=CANARY_QS",
									"path":    "deploy",
								},
								"destination": map[string]any{
									"name":      "in-cluster",
									"namespace": "apps",
								},
							},
							"status": map[string]any{
								"sync":         map[string]any{"status": "OutOfSync", "revision": "0123456789abcdef0123456789abcdef01234567"},
								"health":       map[string]any{"status": "Healthy"},
								"reconciledAt": "2026-01-02T03:04:05Z",
								"conditions": []any{
									map[string]any{"type": "Ready", "status": "True", "reason": "Synced", "message": "CANARY_GO_MSG"},
								},
							},
						},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action": "gitOps", "kubeconfig": kc,
		}), 5*time.Second)

		for _, canary := range []string{"CANARY_GO_ANN", "CANARY_REPO_PASS", "CANARY_QS", "CANARY_GO_MSG", "null"} {
			if strings.Contains(raw, canary) {
				t.Fatalf("leaked %q in gitOps response: %s", canary, raw)
			}
		}
		var resp GitOpsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.GitOps.Installed) != 1 || resp.GitOps.Installed[0] != "Application" {
			t.Fatalf("unexpected installed: %+v", resp.GitOps.Installed)
		}
		if len(resp.GitOps.Items) != 1 {
			t.Fatalf("unexpected items: %+v", resp.GitOps.Items)
		}
		item := resp.GitOps.Items[0]
		if item.UID != "go-1" || item.Provider != "Argo CD" || item.Sync != "OutOfSync" || item.Health != "Healthy" || item.Source != "git.example.test/org/shop" {
			t.Fatalf("unexpected gitOps item: %+v", item)
		}
		if len(item.Actions) != 0 {
			t.Fatalf("expected actions disabled, got %v", item.Actions)
		}
		if len(item.Conditions) != 1 || item.Conditions[0].Type != "Ready" {
			t.Fatalf("unexpected conditions: %+v", item.Conditions)
		}
	})
}
