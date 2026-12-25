package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func TestErrorSourceAttributionAndAmbiguous403(t *testing.T) {
	// Definite K8s StatusError 403 -> source: "kubernetes".
	k8sErr := apierrors.NewForbidden(corev1.Resource("pods"), "p1", errors.New("denied"))
	apiErr := security.SanitizeK8sError(k8sErr)
	if apiErr.Status != http.StatusForbidden || apiErr.Source != security.ErrorSourceKubernetes {
		t.Fatalf("expected kubernetes source on StatusError 403, got %+v", apiErr)
	}

	// Ambiguous plain error mentioning "403 forbidden" -> source must remain empty (omitted).
	ambig := security.SanitizeK8sError(errors.New("upstream proxy returned 403 forbidden"))
	if ambig.Status != http.StatusForbidden || ambig.Source != "" {
		t.Fatalf("expected empty source on ambiguous 403 error, got %+v", ambig)
	}

	s, sess, _, _ := newStage18To21Server(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden","message":"rbac denied"}`)
	})

	// Core resource list K8s 403 -> JSON includes "source":"kubernetes".
	st, body, _ := doAuthedJSON(t, s, sess, http.MethodGet, "http://localhost/api/v1/clusters/c1/resources/pods?namespace=apps", "", nil)
	if st != http.StatusForbidden || !strings.Contains(string(body), `"source":"kubernetes"`) {
		t.Fatalf("expected K8s 403 source=kubernetes, got %d body=%s", st, body)
	}

	// Missing CSRF -> source: "session".
	st, body, _ = doAuthedJSON(t, s, nil, http.MethodPost, "http://localhost/api/v1/clusters/c1/draft-check", "http://localhost", map[string]any{})
	if st != http.StatusForbidden || !strings.Contains(string(body), `"source":"session"`) {
		t.Fatalf("expected CSRF 403 source=session, got %d body=%s", st, body)
	}

	// Disallowed Origin -> source: "nodus".
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/draft-check", "http://evil.example", map[string]any{})
	if st != http.StatusForbidden || !strings.Contains(string(body), `"source":"nodus"`) {
		t.Fatalf("expected Origin 403 source=nodus, got %d body=%s", st, body)
	}
}

func TestDraftCheckAndExpectedResourceVersionGuard(t *testing.T) {
	var totalUpstream atomic.Int32
	var patchDryRuns atomic.Int32
	s, sess, _, _ := newStage18To21Server(t, func(w http.ResponseWriter, r *http.Request) {
		totalUpstream.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/namespaces/apps/configmaps/cfg" {
			if r.Method == http.MethodPatch {
				patchDryRuns.Add(1)
				_ = json.NewEncoder(w).Encode(corev1.ConfigMap{
					TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
					ObjectMeta: metav1.ObjectMeta{Name: "cfg", Namespace: "apps", UID: "cm-uid", ResourceVersion: "10"},
					Data:       map[string]string{"k": "v2"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(corev1.ConfigMap{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{Name: "cfg", Namespace: "apps", UID: "cm-uid", ResourceVersion: "10"},
				Data:       map[string]string{"k": "v1"},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	validYAML := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\n  namespace: apps\ndata:\n  k: v2\n"

	// Valid draft check: 200 {valid:true}, no-store, ZERO upstream requests!
	st, body, hdr := doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/draft-check", "http://localhost", map[string]string{
		"resource": "configmaps", "namespace": "apps", "name": "cfg", "yaml": validYAML,
	})
	if st != http.StatusOK || hdr.Get("Cache-Control") != "no-store" || string(body) != `{"valid":true}` {
		t.Fatalf("expected 200 valid draft-check, got %d cache=%q body=%s", st, hdr.Get("Cache-Control"), body)
	}

	// Secret target rejected -> 400.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/draft-check", "http://localhost", map[string]string{
		"resource": "secrets", "namespace": "apps", "name": "sec", "yaml": "apiVersion: v1\nkind: Secret\nmetadata:\n  name: sec\n  namespace: apps\n",
	})
	if st != http.StatusBadRequest {
		t.Fatalf("expected 400 for Secret draft-check, got %d", st)
	}

	// Multi-doc and mismatched YAML rejected without echoing canary.
	for _, bad := range []string{
		validYAML + "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: canary-secret\n  namespace: apps\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: canary-secret\n  namespace: apps\n",
	} {
		st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/draft-check", "http://localhost", map[string]string{
			"resource": "configmaps", "namespace": "apps", "name": "cfg", "yaml": bad,
		})
		if st != http.StatusBadRequest || strings.Contains(string(body), "canary-secret") {
			t.Fatalf("expected safe 400 for bad draft, got %d body=%s", st, body)
		}
	}

	// Oversize > 128 KiB rejected -> 413.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/draft-check", "http://localhost", map[string]string{
		"resource": "configmaps", "namespace": "apps", "name": "cfg", "yaml": strings.Repeat("a", kube.MaxActionManifestSize+1),
	})
	if st != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversize draft, got %d", st)
	}

	// Missing cluster -> 404.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/missing/draft-check", "http://localhost", map[string]string{
		"resource": "configmaps", "namespace": "apps", "name": "cfg", "yaml": validYAML,
	})
	if st != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cluster, got %d", st)
	}

	if totalUpstream.Load() != 0 {
		t.Fatalf("draft-check must not send Kubernetes requests, got %d", totalUpstream.Load())
	}

	// Edit preview with stale expectedResourceVersion -> 409 RESOURCE_CHANGED BEFORE dry-run PATCH!
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/preview", "http://localhost", map[string]any{
		"action": "edit", "resource": "configmaps", "namespace": "apps", "name": "cfg",
		"yaml": validYAML, "expectedUid": "cm-uid", "expectedResourceVersion": "9",
	})
	if st != http.StatusConflict || !strings.Contains(string(body), `"RESOURCE_CHANGED"`) {
		t.Fatalf("expected 409 RESOURCE_CHANGED on stale expectedResourceVersion, got %d body=%s", st, body)
	}
	if patchDryRuns.Load() != 0 {
		t.Fatalf("stale expectedResourceVersion must fail BEFORE server dry-run PATCH, got %d PATCH calls", patchDryRuns.Load())
	}

	// Non-edit action with expectedResourceVersion -> 400.
	st, _, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/preview", "http://localhost", map[string]any{
		"action": "scale", "resource": "deployments", "namespace": "apps", "name": "web",
		"replicas": 2, "expectedResourceVersion": "9",
	})
	if st != http.StatusBadRequest {
		t.Fatalf("expected 400 for expectedResourceVersion on non-edit action, got %d", st)
	}

	// Matching expectedResourceVersion + expectedUid -> 200 preview succeeds with dry-run PATCH!
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/preview", "http://localhost", map[string]any{
		"action": "edit", "resource": "configmaps", "namespace": "apps", "name": "cfg",
		"yaml": validYAML, "expectedUid": "cm-uid", "expectedResourceVersion": "10",
	})
	if st != http.StatusOK || patchDryRuns.Load() != 1 {
		t.Fatalf("expected matching edit preview 200 with 1 dry-run PATCH, got %d patches=%d body=%s", st, patchDryRuns.Load(), body)
	}

	// Old client omitting expectedResourceVersion still works.
	st, body, _ = doAuthedJSON(t, s, sess, http.MethodPost, "http://localhost/api/v1/clusters/c1/resource-actions/preview", "http://localhost", map[string]any{
		"action": "edit", "resource": "configmaps", "namespace": "apps", "name": "cfg",
		"yaml": validYAML,
	})
	if st != http.StatusOK {
		t.Fatalf("expected legacy edit preview without expectedResourceVersion to succeed, got %d body=%s", st, body)
	}
}
