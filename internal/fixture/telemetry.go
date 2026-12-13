package fixture

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func (f *FakeK8sServer) EnableTelemetryScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.telemetryScenarios = true
	for i := range f.nodes {
		if f.nodes[i].Name == "node-worker-1" {
			f.nodes[i].UID = "telemetry-node-worker-1"
			f.nodes[i].Status.Allocatable = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("3"), corev1.ResourceMemory: resource.MustParse("4Gi")}
		}
		if f.nodes[i].Name == "node-worker-2" {
			f.nodes[i].UID = "telemetry-node-worker-2"
		}
	}
	for i := range f.pods {
		if f.pods[i].Name == "web-frontend-7f98d" {
			f.pods[i].Spec.Containers[0].Resources.Limits = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("128Mi")}
		}
	}
}

func (f *FakeK8sServer) handleTelemetryFixture(w http.ResponseWriter, r *http.Request) bool {
	f.mu.RLock()
	enabled := f.telemetryScenarios
	f.mu.RUnlock()
	if !enabled || r.Method != http.MethodGet {
		return false
	}
	const metrics = "/apis/metrics.k8s.io/v1beta1"
	const logs = "/api/v1/namespaces/apps/pods/"
	if r.URL.Path == metrics {
		apiFixtureJSON(w, map[string]any{"apiVersion": "v1", "kind": "APIResourceList", "groupVersion": "metrics.k8s.io/v1beta1", "resources": []any{}})
		return true
	}
	if r.URL.Path == metrics+"/nodes" {
		now := time.Now().UTC()
		apiFixtureJSON(w, map[string]any{
			"apiVersion": "metrics.k8s.io/v1beta1",
			"kind":       "NodeMetricsList",
			"items": []any{
				map[string]any{
					"apiVersion": "metrics.k8s.io/v1beta1",
					"kind":       "NodeMetrics",
					"metadata":   map[string]string{"name": "node-worker-1"},
					"timestamp":  now,
					"window":     "30s",
					"usage":      map[string]string{"cpu": "750m", "memory": "256Mi"},
				},
			},
		})
		return true
	}
	if r.URL.Path == metrics+"/pods" || (strings.HasPrefix(r.URL.Path, metrics+"/namespaces/") && strings.HasSuffix(r.URL.Path, "/pods")) {
		now := time.Now().UTC()
		items := []any{}
		if r.URL.Path == metrics+"/pods" || r.URL.Path == metrics+"/namespaces/apps/pods" {
			items = append(items, map[string]any{
				"apiVersion": "metrics.k8s.io/v1beta1",
				"kind":       "PodMetrics",
				"metadata":   map[string]string{"name": "web-frontend-7f98d", "namespace": "apps"},
				"timestamp":  now,
				"window":     "30s",
				"containers": []any{map[string]any{"name": "frontend", "usage": map[string]string{"cpu": "125m", "memory": "64Mi"}}},
			})
		}
		apiFixtureJSON(w, map[string]any{
			"apiVersion": "metrics.k8s.io/v1beta1",
			"kind":       "PodMetricsList",
			"items":      items,
		})
		return true
	}
	if strings.HasPrefix(r.URL.Path, metrics+"/") {
		kind := ""
		meta := map[string]string{}
		sample := map[string]any{"apiVersion": "metrics.k8s.io/v1beta1", "timestamp": time.Now().UTC(), "window": "30s"}
		switch r.URL.Path {
		case metrics + "/nodes/node-worker-1":
			kind = "NodeMetrics"
			meta["name"] = "node-worker-1"
			sample["usage"] = map[string]string{"cpu": "750m", "memory": "256Mi"}
		case metrics + "/namespaces/apps/pods/web-frontend-7f98d":
			kind = "PodMetrics"
			meta["name"] = "web-frontend-7f98d"
			meta["namespace"] = "apps"
			sample["containers"] = []any{map[string]any{"name": "frontend", "usage": map[string]string{"cpu": "125m", "memory": "64Mi"}}}
		default:
			apiFixtureStatus(w, 404)
			return true
		}
		sample["kind"] = kind
		sample["metadata"] = meta
		apiFixtureJSON(w, sample)
		return true
	}
	query := r.URL.Query()
	if strings.HasPrefix(r.URL.Path, logs) && strings.HasSuffix(r.URL.Path, "/log") && query.Get("previous") == "true" {
		container := query.Get("container")
		frontend := r.URL.Path == logs+"web-frontend-7f98d/log" && container == "frontend"
		crashLoop := r.URL.Path == logs+"diag-crashloop/log" && container == "api"
		brokenFrontend := r.URL.Path == logs+"web-frontend-6b4c9-broken/log" && container == "frontend"
		if crashLoop {
			f.mu.RLock()
			crashLoop = slices.ContainsFunc(f.pods, func(p corev1.Pod) bool {
				return p.Namespace == "apps" && p.Name == "diag-crashloop"
			})
			f.mu.RUnlock()
		}
		if brokenFrontend {
			f.mu.RLock()
			brokenFrontend = slices.ContainsFunc(f.pods, func(p corev1.Pod) bool {
				return p.Namespace == "apps" && p.Name == "web-frontend-6b4c9-broken"
			})
			f.mu.RUnlock()
		}
		if !frontend && !crashLoop && !brokenFrontend {
			apiFixtureStatus(w, 404)
			return true
		}
		if query.Get("follow") == "true" || query.Get("limitBytes") != "524288" {
			apiFixtureStatus(w, 400)
			return true
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		now := time.Now().UTC().Format(time.RFC3339)
		if crashLoop {
			_, _ = fmt.Fprintf(w, "%s synthetic api startup\n%s synthetic api stopped with exit code 1\n", now, now)
		} else {
			_, _ = fmt.Fprintf(w, "%s synthetic previous startup\n%s synthetic previous shutdown\n", now, now)
		}
		return true
	}
	return false
}
