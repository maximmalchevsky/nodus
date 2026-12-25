package kube

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCheckYAMLManifestDiscoveryAlternativesPartialAndValidation(t *testing.T) {
	var nonGetCalls int
	var failApps bool
	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGetCalls++
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			_ = json.NewEncoder(w).Encode(metav1.APIVersions{Versions: []string{"v1"}})
		case "/api/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "pods", Kind: "Pod"},
					{Name: "pods/log", Kind: "Pod"},
				},
			})
		case "/apis":
			_ = json.NewEncoder(w).Encode(metav1.APIGroupList{
				Groups: []metav1.APIGroup{
					{
						Name:             "apps",
						PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "apps/v1", Version: "v1"},
						Versions: []metav1.GroupVersionForDiscovery{
							{GroupVersion: "apps/v1", Version: "v1"},
							{GroupVersion: "apps/v1beta2", Version: "v1beta2"},
							{GroupVersion: "apps/v1beta1", Version: "v1beta1"},
						},
					},
				},
			})
		case "/apis/apps/v1":
			if failApps {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				GroupVersion: "apps/v1",
				APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment"}},
			})
		case "/apis/apps/v1beta1":
			if failApps {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				GroupVersion: "apps/v1beta1",
				APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment"}},
			})
		case "/apis/apps/v1beta2":
			if failApps {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				GroupVersion: "apps/v1beta2",
				APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Available exact match with sorted alternatives.
	res, err := client.CheckYAMLManifest(t.Context(), "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "available" || !slices.Equal(res.Alternatives, []string{"apps/v1beta1", "apps/v1beta2"}) {
		t.Fatalf("unexpected available result: %+v", res)
	}

	// Missing older version returns sorted alternatives.
	miss, err := client.CheckYAMLManifest(t.Context(), "apiVersion: extensions/v1beta1\nkind: Deployment\n")
	if err != nil {
		t.Fatal(err)
	}
	if miss.Status != "missing" || len(miss.Alternatives) != 0 {
		t.Fatalf("expected missing with empty alternatives for different group, got %+v", miss)
	}
	missSameGroup, err := client.CheckYAMLManifest(t.Context(), "apiVersion: apps/v2alpha1\nkind: Deployment\n")
	if err != nil {
		t.Fatal(err)
	}
	if missSameGroup.Status != "missing" || !slices.Equal(missSameGroup.Alternatives, []string{"apps/v1", "apps/v1beta1", "apps/v1beta2"}) {
		t.Fatalf("expected missing with sorted same-group alternatives, got %+v", missSameGroup)
	}

	// Partial discovery: missing apps group yields "unknown", while core v1 Pod stays "available".
	failApps = true
	partialMiss, err := client.CheckYAMLManifest(t.Context(), "apiVersion: apps/v1\nkind: Deployment\n")
	if err != nil {
		t.Fatal(err)
	}
	if partialMiss.Status != "unknown" {
		t.Fatalf("expected unknown on partial missing discovery, got %+v", partialMiss)
	}
	partialHit, err := client.CheckYAMLManifest(t.Context(), "apiVersion: v1\nkind: Pod\n")
	if err != nil {
		t.Fatal(err)
	}
	if partialHit.Status != "available" {
		t.Fatalf("expected available for core v1 Pod during partial discovery, got %+v", partialHit)
	}

	if nonGetCalls != 0 {
		t.Fatalf("yaml-check must never send non-GET requests, got %d", nonGetCalls)
	}

	// Reject malformed, multi-doc, anchors/aliases, duplicate keys, oversize, without echoing canary YAML.
	for _, bad := range []string{
		"",
		"# comment only\n",
		"apiVersion: v1\nkind: Pod\n---\napiVersion: v1\nkind: Service\n",
		"apiVersion: v1\nkind: Pod\n---\n",
		"- item1\n",
		"apiVersion: v1\nkind: Pod\nkind: Service\n",
		"apiVersion: &a v1\nkind: Pod\nmetadata:\n  name: canary-secret\n",
		"apiVersion: v1\nkind: Pod\nmetadata: canary-secret: [invalid\n",
		"apiVersion: v1/v2/v3\nkind: Pod\n",
		"apiVersion: v1\nkind: bad-kind\n",
		strings.Repeat("a", MaxYAMLCheckSize+1),
	} {
		_, err := client.CheckYAMLManifest(t.Context(), bad)
		if err == nil {
			t.Fatalf("expected error for invalid YAML %q", bad[:min(len(bad), 40)])
		}
		if strings.Contains(err.Error(), "canary-secret") {
			t.Fatalf("error echoed YAML input: %v", err)
		}
	}
}

func TestCheckYAMLManifestTopLevelDiscoveryNotFoundAndAuthErrors(t *testing.T) {
	notFoundClient := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":404,"reason":"NotFound","message":"not found"}`)
	})
	res, err := notFoundClient.CheckYAMLManifest(t.Context(), "apiVersion: apps/v1\nkind: Deployment\n")
	if err != nil {
		t.Fatalf("expected unknown result on discovery 404, got error: %v", err)
	}
	if res.APIVersion != "apps/v1" || res.Kind != "Deployment" || res.Status != "unknown" || res.Alternatives == nil || len(res.Alternatives) != 0 {
		t.Fatalf("unexpected 404 discovery result: %+v", res)
	}

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		errClient := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			reason := "Unauthorized"
			if status == http.StatusForbidden {
				reason = "Forbidden"
			}
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":%d,"reason":%q}`, status, reason)
		})
		if _, err := errClient.CheckYAMLManifest(t.Context(), "apiVersion: apps/v1\nkind: Deployment\n"); err == nil {
			t.Fatalf("expected error for discovery HTTP %d", status)
		} else if status == http.StatusUnauthorized && !apierrors.IsUnauthorized(err) {
			t.Fatalf("expected unauthorized error for 401, got %v", err)
		} else if status == http.StatusForbidden && !apierrors.IsForbidden(err) {
			t.Fatalf("expected forbidden error for 403, got %v", err)
		}
	}
}
