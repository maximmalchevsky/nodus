package fixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	argoGroup             = "argoproj.io"
	argoVersion           = "v1alpha1"
	argoResource          = "applications"
	argoKind              = "Application"
	fluxKustomizeGroup    = "kustomize.toolkit.fluxcd.io"
	fluxKustomizeVersion  = "v1"
	fluxKustomizeResource = "kustomizations"
	fluxKustomizeKind     = "Kustomization"
	fluxHelmGroup         = "helm.toolkit.fluxcd.io"
	fluxHelmVersion       = "v2"
	fluxHelmResource      = "helmreleases"
	fluxHelmKind          = "HelmRelease"
	fluxSourceGroup       = "source.toolkit.fluxcd.io"
	fluxSourceVersion     = "v1"
	fluxSourceResource    = "gitrepositories"
	fluxSourceKind        = "GitRepository"

	gitopsCommitA = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
	gitopsCommitB = "b2c3d4e5f60718293a4b5c6d7e8f90123456789a"
	gitopsCommitC = "c3d4e5f60718293a4b5c6d7e8f90123456789ab0"
	gitopsCommitD = "d4e5f60718293a4b5c6d7e8f90123456789ab0c1"
	gitopsCommitE = "e5f60718293a4b5c6d7e8f90123456789ab0c1d2"
	gitopsCommitF = "f60718293a4b5c6d7e8f90123456789ab0c1d2e3"
)

func isGitOpsFixtureResource(item *apiFixtureResource) bool {
	switch fixtureAPIKey(item.group, item.version, item.name) {
	case fixtureAPIKey(argoGroup, argoVersion, argoResource),
		fixtureAPIKey(fluxKustomizeGroup, fluxKustomizeVersion, fluxKustomizeResource),
		fixtureAPIKey(fluxHelmGroup, fluxHelmVersion, fluxHelmResource),
		fixtureAPIKey(fluxSourceGroup, fluxSourceVersion, fluxSourceResource):
		return true
	default:
		return false
	}
}

func gitopsObject(group, version, kind, ns, name string, generation int64, created time.Time, spec, status map[string]any) map[string]any {
	return map[string]any{
		"apiVersion": group + "/" + version,
		"kind":       kind,
		"metadata": map[string]any{
			"name":              name,
			"namespace":         ns,
			"uid":               group + "-" + kind + "-" + ns + "-" + name,
			"resourceVersion":   "gitops-object-1",
			"generation":        generation,
			"creationTimestamp": created.UTC().Format(time.RFC3339),
		},
		"spec":   spec,
		"status": status,
	}
}

func newGitOpsResource(group, version, name, kind string, items []map[string]any) *apiFixtureResource {
	return &apiFixtureResource{
		group:      group,
		version:    version,
		name:       name,
		kind:       kind,
		namespaced: true,
		verbs:      []string{"get", "list", "patch"},
		items:      items,
		rv:         "gitops-snapshot-1",
		revision:   1,
	}
}

// EnableGitOpsScenarios enables API discovery and seeds synthetic Argo CD and Flux resources.
func (f *FakeK8sServer) EnableGitOpsScenarios() {
	f.EnableAPIDiscoveryScenarios()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.apiDiscovery.resources[fixtureAPIKey(argoGroup, argoVersion, argoResource)] != nil {
		return
	}

	now := time.Now().UTC()
	ts := func(d time.Duration) string {
		return now.Add(d).Format(time.RFC3339)
	}

	apps := []map[string]any{
		gitopsObject(argoGroup, argoVersion, argoKind, "apps", "payments-api", 3, now.Add(-72*time.Hour),
			map[string]any{
				"project": "default",
				"source": map[string]any{
					"repoURL":        "https://github.com/example/platform-gitops.git",
					"path":           "apps/payments-api/prod",
					"targetRevision": "main",
				},
				"destination": map[string]any{
					"server":    "https://kubernetes.default.svc",
					"namespace": "apps",
				},
			},
			map[string]any{
				"observedGeneration": int64(3),
				"reconciledAt":       ts(-2 * time.Minute),
				"sync": map[string]any{
					"status":   "Synced",
					"revision": gitopsCommitA,
					"comparedTo": map[string]any{
						"source": map[string]any{
							"repoURL":        "https://github.com/example/platform-gitops.git",
							"path":           "apps/payments-api/prod",
							"targetRevision": "main",
						},
						"destination": map[string]any{
							"server":    "https://kubernetes.default.svc",
							"namespace": "apps",
						},
					},
				},
				"health": map[string]any{
					"status": "Healthy",
				},
				"conditions": []any{},
			},
		),
		gitopsObject(argoGroup, argoVersion, argoKind, "apps", "checkout-worker", 5, now.Add(-96*time.Hour),
			map[string]any{
				"project": "default",
				"source": map[string]any{
					"repoURL":        "https://github.com/example/platform-gitops.git",
					"path":           "apps/checkout-worker/prod",
					"targetRevision": "release-2.4",
				},
				"destination": map[string]any{
					"server":    "https://kubernetes.default.svc",
					"namespace": "apps",
				},
			},
			map[string]any{
				"observedGeneration": int64(5),
				"reconciledAt":       ts(-12 * time.Minute),
				"sync": map[string]any{
					"status":   "OutOfSync",
					"revision": gitopsCommitB,
					"comparedTo": map[string]any{
						"source": map[string]any{
							"repoURL":        "https://github.com/example/platform-gitops.git",
							"path":           "apps/checkout-worker/prod",
							"targetRevision": "release-2.4",
						},
						"destination": map[string]any{
							"server":    "https://kubernetes.default.svc",
							"namespace": "apps",
						},
					},
				},
				"health": map[string]any{
					"status":  "Degraded",
					"message": "Deployment checkout-worker has 0/2 available replicas",
				},
				"conditions": []any{
					map[string]any{
						"type":               "SyncError",
						"message":            "Failed sync attempt to " + gitopsCommitB + ": Readiness probe failed",
						"lastTransitionTime": ts(-12 * time.Minute),
					},
				},
			},
		),
		gitopsObject(argoGroup, argoVersion, argoKind, "default", "demo-portal", 2, now.Add(-24*time.Hour),
			map[string]any{
				"project": "default",
				"source": map[string]any{
					"repoURL":        "https://github.com/example/platform-gitops.git",
					"path":           "apps/demo-portal/staging",
					"targetRevision": "main",
				},
				"destination": map[string]any{
					"server":    "https://kubernetes.default.svc",
					"namespace": "default",
				},
			},
			map[string]any{
				"observedGeneration": int64(1),
				"reconciledAt":       ts(-30 * time.Minute),
				"sync": map[string]any{
					"status":   "OutOfSync",
					"revision": gitopsCommitC,
					"comparedTo": map[string]any{
						"source": map[string]any{
							"repoURL":        "https://github.com/example/platform-gitops.git",
							"path":           "apps/demo-portal/staging",
							"targetRevision": "main",
						},
						"destination": map[string]any{
							"server":    "https://kubernetes.default.svc",
							"namespace": "default",
						},
					},
				},
				"health": map[string]any{
					"status": "Healthy",
				},
				"conditions": []any{
					map[string]any{
						"type":               "SharedResourceWarning",
						"message":            "Service default/demo-portal is also managed by another manifest",
						"lastTransitionTime": ts(-30 * time.Minute),
					},
				},
			},
		),
	}

	kustomizations := []map[string]any{
		gitopsObject(fluxKustomizeGroup, fluxKustomizeVersion, fluxKustomizeKind, "apps", "platform-core", 4, now.Add(-120*time.Hour),
			map[string]any{
				"interval": "5m",
				"path":     "./clusters/prod/core",
				"prune":    true,
				"suspend":  false,
				"sourceRef": map[string]any{
					"kind":      fluxSourceKind,
					"name":      "platform-repo",
					"namespace": "apps",
				},
			},
			map[string]any{
				"observedGeneration":    int64(4),
				"lastAppliedRevision":   "main@sha1:" + gitopsCommitD,
				"lastAttemptedRevision": "main@sha1:" + gitopsCommitD,
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "True",
						"reason":             "ReconciliationSucceeded",
						"message":            "Applied revision: main@sha1:" + gitopsCommitD,
						"observedGeneration": int64(4),
						"lastTransitionTime": ts(-5 * time.Minute),
					},
				},
			},
		),
		gitopsObject(fluxKustomizeGroup, fluxKustomizeVersion, fluxKustomizeKind, "apps", "billing-stack", 6, now.Add(-100*time.Hour),
			map[string]any{
				"interval": "5m",
				"path":     "./clusters/prod/billing",
				"prune":    true,
				"suspend":  false,
				"sourceRef": map[string]any{
					"kind":      fluxSourceKind,
					"name":      "platform-repo",
					"namespace": "apps",
				},
			},
			map[string]any{
				"observedGeneration":    int64(5),
				"lastAppliedRevision":   "main@sha1:" + gitopsCommitC,
				"lastAttemptedRevision": "main@sha1:" + gitopsCommitD,
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "False",
						"reason":             "HealthCheckFailed",
						"message":            "Deployment/apps/billing-api health check failed: deadline exceeded",
						"observedGeneration": int64(5),
						"lastTransitionTime": ts(-14 * time.Minute),
					},
				},
			},
		),
		gitopsObject(fluxKustomizeGroup, fluxKustomizeVersion, fluxKustomizeKind, "default", "sandbox-app", 2, now.Add(-48*time.Hour),
			map[string]any{
				"interval": "10m",
				"path":     "./clusters/sandbox",
				"prune":    false,
				"suspend":  true,
				"sourceRef": map[string]any{
					"kind":      fluxSourceKind,
					"name":      "sandbox-repo",
					"namespace": "default",
				},
			},
			map[string]any{
				"observedGeneration":    int64(1),
				"lastAppliedRevision":   "main@sha1:" + gitopsCommitE,
				"lastAttemptedRevision": "main@sha1:" + gitopsCommitE,
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "Unknown",
						"reason":             "Suspended",
						"message":            "Reconciliation is suspended",
						"observedGeneration": int64(1),
						"lastTransitionTime": ts(-2 * time.Hour),
					},
				},
			},
		),
	}

	helmReleases := []map[string]any{
		gitopsObject(fluxHelmGroup, fluxHelmVersion, fluxHelmKind, "apps", "ingress-nginx", 3, now.Add(-140*time.Hour),
			map[string]any{
				"interval": "10m",
				"suspend":  false,
				"chart": map[string]any{
					"spec": map[string]any{
						"chart":   "ingress-nginx",
						"version": "4.11.3",
						"sourceRef": map[string]any{
							"kind":      "HelmRepository",
							"name":      "ingress-nginx",
							"namespace": "apps",
						},
					},
				},
			},
			map[string]any{
				"observedGeneration":    int64(3),
				"storageNamespace":      "apps",
				"lastAppliedRevision":   "4.11.3",
				"lastAttemptedRevision": "4.11.3",
				"history": []any{
					map[string]any{
						"version":       int64(2),
						"name":          "ingress-nginx",
						"namespace":     "apps",
						"status":        "superseded",
						"chartName":     "ingress-nginx",
						"chartVersion":  "4.10.1",
						"appVersion":    "1.10.1",
						"digest":        "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"configDigest":  "sha256:1123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"firstDeployed": ts(-140 * time.Hour),
						"lastDeployed":  ts(-72 * time.Hour),
					},
					map[string]any{
						"version":       int64(3),
						"name":          "ingress-nginx",
						"namespace":     "apps",
						"status":        "deployed",
						"chartName":     "ingress-nginx",
						"chartVersion":  "4.11.3",
						"appVersion":    "1.11.3",
						"digest":        "sha256:2123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"configDigest":  "sha256:3123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"firstDeployed": ts(-140 * time.Hour),
						"lastDeployed":  ts(-6 * time.Hour),
					},
				},
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "True",
						"reason":             "UpgradeSucceeded",
						"message":            "Helm upgrade succeeded for release apps/ingress-nginx.v3 with chart ingress-nginx@4.11.3",
						"observedGeneration": int64(3),
						"lastTransitionTime": ts(-6 * time.Hour),
					},
				},
			},
		),
		gitopsObject(fluxHelmGroup, fluxHelmVersion, fluxHelmKind, "apps", "orders-worker", 4, now.Add(-110*time.Hour),
			map[string]any{
				"interval": "10m",
				"suspend":  false,
				"chart": map[string]any{
					"spec": map[string]any{
						"chart":   "worker",
						"version": "2.1.0",
						"sourceRef": map[string]any{
							"kind":      "HelmRepository",
							"name":      "internal-charts",
							"namespace": "apps",
						},
					},
				},
			},
			map[string]any{
				"observedGeneration":    int64(3),
				"storageNamespace":      "apps",
				"lastAppliedRevision":   "2.0.4",
				"lastAttemptedRevision": "2.1.0",
				"history": []any{
					map[string]any{
						"version":       int64(1),
						"name":          "orders-worker",
						"namespace":     "apps",
						"status":        "superseded",
						"chartName":     "worker",
						"chartVersion":  "2.0.4",
						"appVersion":    "2.0.4",
						"digest":        "sha256:4123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"configDigest":  "sha256:5123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"firstDeployed": ts(-110 * time.Hour),
						"lastDeployed":  ts(-36 * time.Hour),
					},
					map[string]any{
						"version":       int64(2),
						"name":          "orders-worker",
						"namespace":     "apps",
						"status":        "failed",
						"chartName":     "worker",
						"chartVersion":  "2.1.0",
						"appVersion":    "2.1.0",
						"digest":        "sha256:6123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"configDigest":  "sha256:7123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"firstDeployed": ts(-110 * time.Hour),
						"lastDeployed":  ts(-18 * time.Minute),
					},
				},
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "False",
						"reason":             "UpgradeFailed",
						"message":            "Helm upgrade failed for release apps/orders-worker with chart worker@2.1.0: timed out waiting for the condition",
						"observedGeneration": int64(3),
						"lastTransitionTime": ts(-18 * time.Minute),
					},
				},
			},
		),
		gitopsObject(fluxHelmGroup, fluxHelmVersion, fluxHelmKind, "default", "redis-cache", 2, now.Add(-60*time.Hour),
			map[string]any{
				"interval": "15m",
				"suspend":  true,
				"chart": map[string]any{
					"spec": map[string]any{
						"chart":   "redis",
						"version": "19.6.0",
						"sourceRef": map[string]any{
							"kind":      "HelmRepository",
							"name":      "bitnami",
							"namespace": "default",
						},
					},
				},
			},
			map[string]any{
				"observedGeneration":    int64(2),
				"storageNamespace":      "default",
				"lastAppliedRevision":   "19.6.0",
				"lastAttemptedRevision": "19.6.0",
				"history": []any{
					map[string]any{
						"version":       int64(1),
						"name":          "redis-cache",
						"namespace":     "default",
						"status":        "deployed",
						"chartName":     "redis",
						"chartVersion":  "19.6.0",
						"appVersion":    "7.2.5",
						"digest":        "sha256:8123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"configDigest":  "sha256:9123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"firstDeployed": ts(-60 * time.Hour),
						"lastDeployed":  ts(-10 * time.Hour),
					},
				},
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "Unknown",
						"reason":             "Suspended",
						"message":            "Reconciliation is suspended",
						"observedGeneration": int64(2),
						"lastTransitionTime": ts(-3 * time.Hour),
					},
				},
			},
		),
	}

	gitRepos := []map[string]any{
		gitopsObject(fluxSourceGroup, fluxSourceVersion, fluxSourceKind, "apps", "platform-repo", 2, now.Add(-150*time.Hour),
			map[string]any{
				"interval": "1m",
				"url":      "https://github.com/example/platform-gitops.git",
				"ref":      map[string]any{"branch": "main"},
				"suspend":  false,
			},
			map[string]any{
				"observedGeneration": int64(2),
				"artifact": map[string]any{
					"path":           "gitrepository/apps/platform-repo/" + gitopsCommitD + ".tar.gz",
					"url":            "http://source-controller.flux-system.svc.cluster.local./gitrepository/apps/platform-repo/" + gitopsCommitD + ".tar.gz",
					"revision":       "main@sha1:" + gitopsCommitD,
					"digest":         "sha256:a1b2c3d4e5f60718293a4b5c6d7e8f90123456789ab0c1d2e3f405162738495a",
					"lastUpdateTime": ts(-3 * time.Minute),
					"size":           int64(18432),
				},
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "True",
						"reason":             "Succeeded",
						"message":            "stored artifact for revision 'main@sha1:" + gitopsCommitD + "'",
						"observedGeneration": int64(2),
						"lastTransitionTime": ts(-3 * time.Minute),
					},
				},
			},
		),
		gitopsObject(fluxSourceGroup, fluxSourceVersion, fluxSourceKind, "apps", "vendor-manifests", 3, now.Add(-80*time.Hour),
			map[string]any{
				"interval": "5m",
				"url":      "https://github.com/example/vendor-manifests.git",
				"ref":      map[string]any{"tag": "v1.4.0"},
				"suspend":  false,
			},
			map[string]any{
				"observedGeneration": int64(2),
				"artifact": map[string]any{
					"path":           "gitrepository/apps/vendor-manifests/" + gitopsCommitF + ".tar.gz",
					"url":            "http://source-controller.flux-system.svc.cluster.local./gitrepository/apps/vendor-manifests/" + gitopsCommitF + ".tar.gz",
					"revision":       "v1.4.0@sha1:" + gitopsCommitF,
					"digest":         "sha256:b2c3d4e5f60718293a4b5c6d7e8f90123456789ab0c1d2e3f405162738495a6b",
					"lastUpdateTime": ts(-24 * time.Hour),
					"size":           int64(9216),
				},
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "False",
						"reason":             "GitOperationFailed",
						"message":            "failed to checkout reference 'v1.4.0': reference not found",
						"observedGeneration": int64(2),
						"lastTransitionTime": ts(-20 * time.Minute),
					},
				},
			},
		),
		gitopsObject(fluxSourceGroup, fluxSourceVersion, fluxSourceKind, "default", "sandbox-repo", 1, now.Add(-48*time.Hour),
			map[string]any{
				"interval": "5m",
				"url":      "https://github.com/example/sandbox-gitops.git",
				"ref":      map[string]any{"branch": "main"},
				"suspend":  true,
			},
			map[string]any{
				"observedGeneration": int64(1),
				"artifact": map[string]any{
					"path":           "gitrepository/default/sandbox-repo/" + gitopsCommitE + ".tar.gz",
					"url":            "http://source-controller.flux-system.svc.cluster.local./gitrepository/default/sandbox-repo/" + gitopsCommitE + ".tar.gz",
					"revision":       "main@sha1:" + gitopsCommitE,
					"digest":         "sha256:c3d4e5f60718293a4b5c6d7e8f90123456789ab0c1d2e3f405162738495a6b7c",
					"lastUpdateTime": ts(-2 * time.Hour),
					"size":           int64(6144),
				},
				"conditions": []any{
					map[string]any{
						"type":               "Ready",
						"status":             "Unknown",
						"reason":             "Suspended",
						"message":            "Reconciliation is suspended",
						"observedGeneration": int64(1),
						"lastTransitionTime": ts(-2 * time.Hour),
					},
				},
			},
		),
	}

	f.apiDiscovery.resources[fixtureAPIKey(argoGroup, argoVersion, argoResource)] = newGitOpsResource(argoGroup, argoVersion, argoResource, argoKind, apps)
	f.apiDiscovery.resources[fixtureAPIKey(fluxKustomizeGroup, fluxKustomizeVersion, fluxKustomizeResource)] = newGitOpsResource(fluxKustomizeGroup, fluxKustomizeVersion, fluxKustomizeResource, fluxKustomizeKind, kustomizations)
	f.apiDiscovery.resources[fixtureAPIKey(fluxHelmGroup, fluxHelmVersion, fluxHelmResource)] = newGitOpsResource(fluxHelmGroup, fluxHelmVersion, fluxHelmResource, fluxHelmKind, helmReleases)
	f.apiDiscovery.resources[fixtureAPIKey(fluxSourceGroup, fluxSourceVersion, fluxSourceResource)] = newGitOpsResource(fluxSourceGroup, fluxSourceVersion, fluxSourceResource, fluxSourceKind, gitRepos)
}

type gitopsPatchRequest struct {
	APIVersion string               `json:"apiVersion,omitempty"`
	Kind       string               `json:"kind,omitempty"`
	Metadata   *gitopsPatchMetadata `json:"metadata"`
	Spec       *gitopsPatchSpec     `json:"spec,omitempty"`
	Operation  *gitopsPatchOp       `json:"operation,omitempty"`
}

type gitopsPatchMetadata struct {
	Name            string          `json:"name,omitempty"`
	Namespace       string          `json:"namespace,omitempty"`
	UID             *string         `json:"uid"`
	ResourceVersion *string         `json:"resourceVersion"`
	Annotations     json.RawMessage `json:"annotations,omitempty"`
}

type gitopsPatchSpec struct {
	Suspend *bool `json:"suspend,omitempty"`
}

type gitopsPatchOp struct {
	Sync json.RawMessage `json:"sync,omitempty"`
}

func cloneFixtureObject(src map[string]any) map[string]any {
	b, _ := json.Marshal(src)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func gitopsMergeObject(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = map[string]any{}
	}
	for k, v := range src {
		if v == nil {
			delete(dst, k)
			continue
		}
		if subSrc, ok := v.(map[string]any); ok {
			subDst, _ := dst[k].(map[string]any)
			dst[k] = gitopsMergeObject(subDst, subSrc)
			continue
		}
		dst[k] = v
	}
	return dst
}

func (f *FakeK8sServer) handleGitOpsWrite(w http.ResponseWriter, r *http.Request, item *apiFixtureResource, ns, name string) {
	if r.Method != http.MethodPatch || name == "" {
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return
	}
	if len(validation.IsDNS1123Label(ns)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/merge-patch+json" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "v1",
			"kind":       "Status",
			"status":     "Failure",
			"code":       http.StatusUnsupportedMediaType,
			"reason":     "UnsupportedMediaType",
			"message":    "Synthetic API scenario",
		})
		return
	}
	dryRun := r.URL.Query()["dryRun"]
	for _, value := range dryRun {
		if value != metav1.DryRunAll {
			apiFixtureStatus(w, http.StatusBadRequest)
			return
		}
	}

	var patch gitopsPatchRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&patch) != nil || decoder.Decode(new(any)) != io.EOF {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	if patch.Metadata == nil || patch.Metadata.UID == nil || patch.Metadata.ResourceVersion == nil {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}

	expectedAV := item.group + "/" + item.version
	if (patch.APIVersion != "" && patch.APIVersion != expectedAV) ||
		(patch.Kind != "" && patch.Kind != item.kind) ||
		(patch.Metadata.Name != "" && patch.Metadata.Name != name) ||
		(patch.Metadata.Namespace != "" && patch.Metadata.Namespace != ns) {
		apiFixtureStatus(w, http.StatusUnprocessableEntity)
		return
	}

	if patch.Spec != nil && patch.Spec.Suspend != nil && item.group == argoGroup {
		apiFixtureStatus(w, http.StatusUnprocessableEntity)
		return
	}
	var syncPatch map[string]any
	if patch.Operation != nil {
		if item.group != argoGroup {
			apiFixtureStatus(w, http.StatusUnprocessableEntity)
			return
		}
		trimmedSync := bytes.TrimSpace(patch.Operation.Sync)
		if len(trimmedSync) == 0 || bytes.Equal(trimmedSync, []byte("null")) {
			apiFixtureStatus(w, http.StatusUnprocessableEntity)
			return
		}
		if err := json.Unmarshal(trimmedSync, &syncPatch); err != nil || syncPatch == nil {
			apiFixtureStatus(w, http.StatusBadRequest)
			return
		}
	}

	var clearAnnotations bool
	var annPatch map[string]*string
	trimmedAnn := bytes.TrimSpace(patch.Metadata.Annotations)
	if len(trimmedAnn) > 0 {
		if bytes.Equal(trimmedAnn, []byte("null")) {
			clearAnnotations = true
		} else if err := json.Unmarshal(trimmedAnn, &annPatch); err != nil {
			apiFixtureStatus(w, http.StatusBadRequest)
			return
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	index := slices.IndexFunc(item.items, func(raw map[string]any) bool {
		meta := raw["metadata"].(map[string]any)
		return meta["namespace"] == ns && meta["name"] == name
	})
	if index < 0 {
		apiFixtureStatus(w, http.StatusNotFound)
		return
	}
	currentMeta := item.items[index]["metadata"].(map[string]any)
	if *patch.Metadata.UID != currentMeta["uid"] || *patch.Metadata.ResourceVersion != currentMeta["resourceVersion"] {
		apiFixtureStatus(w, http.StatusConflict)
		return
	}

	updated := cloneFixtureObject(item.items[index])
	meta := updated["metadata"].(map[string]any)

	if clearAnnotations {
		delete(meta, "annotations")
	} else if len(trimmedAnn) > 0 {
		annotations, _ := meta["annotations"].(map[string]any)
		if annotations == nil {
			annotations = map[string]any{}
		}
		for k, v := range annPatch {
			if v == nil {
				delete(annotations, k)
			} else {
				annotations[k] = *v
			}
		}
		if len(annotations) == 0 {
			delete(meta, "annotations")
		} else {
			meta["annotations"] = annotations
		}
	}

	if patch.Spec != nil && patch.Spec.Suspend != nil {
		spec, _ := updated["spec"].(map[string]any)
		if spec == nil {
			spec = map[string]any{}
		}
		prevSuspend, _ := spec["suspend"].(bool)
		if prevSuspend != *patch.Spec.Suspend {
			gen, _ := meta["generation"].(float64)
			meta["generation"] = int64(gen) + 1
		}
		spec["suspend"] = *patch.Spec.Suspend
		updated["spec"] = spec
	}

	if patch.Operation != nil {
		op, _ := updated["operation"].(map[string]any)
		if op == nil {
			op = map[string]any{}
		}
		prevSync, _ := op["sync"].(map[string]any)
		op["sync"] = gitopsMergeObject(prevSync, syncPatch)
		updated["operation"] = op
	}

	next := item.revision + 1
	meta["resourceVersion"] = fmt.Sprintf("gitops-object-%d", next)
	if len(dryRun) == 0 {
		item.revision = next
		item.rv = fmt.Sprintf("gitops-snapshot-%d", next)
		item.items[index] = updated
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(updated)
}
