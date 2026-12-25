package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"nodus/internal/security"
)

func setCapacityNow(t *testing.T, fixed time.Time) {
	t.Helper()
	prev := capacityNow
	capacityNow = func() time.Time { return fixed }
	t.Cleanup(func() { capacityNow = prev })
}

func makeCapNode(name, uid string, ready, unschedulable bool, cpuAlloc, memAlloc string, created time.Time) corev1.Node {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	alloc := corev1.ResourceList{}
	if cpuAlloc != "" {
		alloc[corev1.ResourceCPU] = resource.MustParse(cpuAlloc)
	}
	if memAlloc != "" {
		alloc[corev1.ResourceMemory] = resource.MustParse(memAlloc)
	}
	return corev1.Node{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			UID:               types.UID(uid),
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: corev1.NodeSpec{Unschedulable: unschedulable},
		Status: corev1.NodeStatus{
			Allocatable: alloc,
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}},
		},
	}
}

func TestCapacityEffectiveAccountingOverheadSidecarPodLevelAndMissing(t *testing.T) {
	fixedNow := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	setCapacityNow(t, fixedNow)
	created := fixedNow.Add(-time.Hour)
	always := corev1.ContainerRestartPolicyAlways
	delTime := metav1.NewTime(fixedNow.Add(-time.Minute))

	nodes := []corev1.Node{
		makeCapNode("node-a", "uid-a", true, false, "4", "4096Mi", created),
		makeCapNode("node-b", "uid-b", false, true, "0", "", created),
	}
	pods := []corev1.Pod{
		// 1. Restartable sidecar + regular init + regular container + overhead on node-a.
		// Requests: max(app 300m + sidecar 200m, init 600m + sidecar 200m) + overhead 100m = 900m (0.9)
		// Memory req: max(128 + 128, 256 + 128) + 64 = 448Mi
		// Limits: max(app 1 + sidecar 500m, init 400m + sidecar 500m) + overhead 100m = 1.6
		// Memory lim: max(512 + 256, 256 + 256) + 64 = 832Mi
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-sidecar", Namespace: "apps"},
			Spec: corev1.PodSpec{
				NodeName: "node-a",
				Overhead: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
				InitContainers: []corev1.Container{
					{Name: "sidecar", RestartPolicy: &always, Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
					}},
					{Name: "init", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("600m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("400m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
					}},
				},
				Containers: []corev1.Container{
					{Name: "app", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("300m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("512Mi")},
					}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		// 2. Pod-level resources override on node-a (no container resources set, so NOT missing).
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-podlevel", Namespace: "apps", DeletionTimestamp: &delTime},
			Spec: corev1.PodSpec{
				NodeName: "node-a",
				Resources: &corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("100Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("200Mi")},
				},
				Containers: []corev1.Container{{Name: "c1"}, {Name: "c2"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		// 3. Assigned Pending pod on node-b with explicit zero CPU req/lim (NOT missing CPU) and missing memory req/lim on init container (IS missing memory).
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-pending-assigned", Namespace: "apps"},
			Spec: corev1.PodSpec{
				NodeName: "node-b",
				InitContainers: []corev1.Container{
					{Name: "init-no-mem", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0")},
						Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0")},
					}},
				},
				Containers: []corev1.Container{
					{Name: "app", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0"), corev1.ResourceMemory: resource.MustParse("50Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0"), corev1.ResourceMemory: resource.MustParse("60Mi")},
					}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		// 4. Unscheduled pod in batch ns with 2 containers both missing CPU req/lim (counts as 1 missing Pod).
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-unscheduled", Namespace: "batch"},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "c1", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
					}},
					{Name: "c2", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("32Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
					}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		// 5. Assigned to missing node -> counted in unassigned AND namespace batch.
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-ghost-node", Namespace: "batch"},
			Spec: corev1.PodSpec{
				NodeName: "node-gone",
				Containers: []corev1.Container{
					{Name: "c1", Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
						Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
					}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodUnknown},
		},
		// 6 & 7. Terminal pods -> excluded everywhere.
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-succeeded", Namespace: "done"},
			Spec:       corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "c"}}},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "p-failed", Namespace: "apps", DeletionTimestamp: &delTime},
			Spec:       corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "c"}}},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		},
	}

	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: nodes})
		case "/api/v1/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case metricsVersionPath + "/nodes":
			// node-a has valid metrics, node-b has explicit 0 CPU and 0 Memory usage.
			_, _ = fmt.Fprintf(w, `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"NodeMetricsList","items":[{"metadata":{"name":"node-a","uid":"uid-a"},"timestamp":%q,"window":"30s","usage":{"cpu":"500m","memory":"1024Mi"}},{"metadata":{"name":"node-b","uid":"uid-b"},"timestamp":%q,"window":"30s","usage":{"cpu":"0","memory":"0"}}]}`, fixedNow.Add(-10*time.Second).Format(time.RFC3339), fixedNow.Add(-5*time.Second).Format(time.RFC3339))
		default:
			http.NotFound(w, r)
		}
	})

	snap, err := c.GetCapacitySnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.AsOf != fixedNow.UnixMilli() || snap.Metrics != "available" || len(snap.Nodes) != 2 || len(snap.Namespaces) != 2 {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}

	na := snap.Nodes[0]
	if na.Name != "node-a" || !na.Ready || na.Unschedulable || na.Pods != 2 ||
		na.CPU.Requests != 1.0 || na.CPU.Limits != 1.8 || na.CPU.MissingRequests != 0 || na.CPU.MissingLimits != 0 ||
		na.Memory.Requests != 548 || na.Memory.Limits != 1032 ||
		na.CPU.Allocatable == nil || *na.CPU.Allocatable != 4 || na.CPU.Usage == nil || *na.CPU.Usage != 0.5 ||
		na.Memory.Allocatable == nil || *na.Memory.Allocatable != 4096 || na.Memory.Usage == nil || *na.Memory.Usage != 1024 {
		t.Fatalf("unexpected node-a: %+v", na)
	}

	// node-b: allocatable CPU is explicit 0, allocatable Memory absent (nil), usage CPU/Mem explicit 0 (distinct from nil!).
	nb := snap.Nodes[1]
	if nb.Name != "node-b" || nb.Ready || !nb.Unschedulable || nb.Pods != 1 ||
		nb.CPU.Allocatable == nil || *nb.CPU.Allocatable != 0 || nb.Memory.Allocatable != nil ||
		nb.CPU.Usage == nil || *nb.CPU.Usage != 0 || nb.Memory.Usage == nil || *nb.Memory.Usage != 0 ||
		nb.CPU.MissingRequests != 0 || nb.CPU.MissingLimits != 0 || nb.Memory.MissingRequests != 1 || nb.Memory.MissingLimits != 1 {
		t.Fatalf("unexpected node-b: %+v", nb)
	}

	// Unassigned: p-unscheduled + p-ghost-node.
	if snap.Unassigned.Pods != 2 || snap.Unassigned.CPU.Requests != 0.25 || snap.Unassigned.CPU.Limits != 0.5 ||
		snap.Unassigned.CPU.MissingRequests != 1 || snap.Unassigned.CPU.MissingLimits != 1 ||
		snap.Unassigned.Memory.Requests != 112 || snap.Unassigned.Memory.Limits != 224 {
		t.Fatalf("unexpected unassigned group: %+v", snap.Unassigned)
	}

	// Namespaces sorted: apps (3 pods), batch (2 pods); terminal-only "done" excluded.
	if snap.Namespaces[0].Name != "apps" || snap.Namespaces[0].Pods != 3 ||
		snap.Namespaces[0].Memory.Requests != 598 || snap.Namespaces[0].Memory.MissingRequests != 1 ||
		snap.Namespaces[1].Name != "batch" || snap.Namespaces[1].Pods != 2 {
		t.Fatalf("unexpected namespaces: %+v", snap.Namespaces)
	}
}

func toCapacityNodesMap(nodes []corev1.Node) map[string]*capacityNode {
	out := make(map[string]*capacityNode, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		out[n.Name] = &capacityNode{
			name:          n.Name,
			uid:           n.UID,
			created:       n.CreationTimestamp,
			ready:         isNodeReady(n),
			unschedulable: n.Spec.Unschedulable,
			cpuAlloc:      allocatableValue(n.Status.Allocatable, corev1.ResourceCPU, 1),
			memAlloc:      allocatableValue(n.Status.Allocatable, corev1.ResourceMemory, memoryBytesPerMiB),
		}
	}
	return out
}

func TestCapacityMetricsFreshnessDuplicatesAndDegradation(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	created := now.Add(-10 * time.Minute)
	nodes := []corev1.Node{
		makeCapNode("n-ok", "u-ok", true, false, "2", "1Gi", created),
		makeCapNode("n-stale", "u-stale", true, false, "2", "1Gi", created),
		makeCapNode("n-future", "u-future", true, false, "2", "1Gi", created),
		makeCapNode("n-dup", "u-dup", true, false, "2", "1Gi", created),
		makeCapNode("n-uid", "u-new", true, false, "2", "1Gi", created),
		makeCapNode("n-pre", "u-pre", true, false, "2", "1Gi", created),
	}
	zero := 0.0
	one := 1.0
	list := ResourceMetricsList{
		Available: true,
		Items: []ResourceMetricsItem{
			{Name: "n-ok", UID: "u-ok", Timestamp: now.Add(-30 * time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: zero}, Memory: &UsageValue{Value: one}}},
			{Name: "n-stale", UID: "u-stale", Timestamp: now.Add(-2*time.Minute - time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
			{Name: "n-future", UID: "u-future", Timestamp: now.Add(time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
			{Name: "n-dup", UID: "u-dup", Timestamp: now.Add(-10 * time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
			{Name: "n-dup", UID: "u-dup", Timestamp: now.Add(-10 * time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
			{Name: "n-uid", UID: "u-old", Timestamp: now.Add(-10 * time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
			{Name: "n-pre", UID: "u-pre", Timestamp: created.Add(-time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
			{Name: "n-unknown", Timestamp: now.Add(-10 * time.Second), Usage: ResourceUsage{CPU: &UsageValue{Value: one}, Memory: &UsageValue{Value: one}}},
		},
	}
	state, usage, err := projectNodeMetricsForCapacity(toCapacityNodesMap(nodes), list, nil, now)
	if err != nil || state != "partial" {
		t.Fatalf("expected partial metrics, got state=%q err=%v", state, err)
	}
	if len(usage) != 1 || usage["n-ok"].cpu == nil || *usage["n-ok"].cpu != 0 || usage["n-ok"].memory == nil || *usage["n-ok"].memory != 1 {
		t.Fatalf("expected only n-ok valid with cpu=0 mem=1, got %+v", usage)
	}

	if st, _, err := projectNodeMetricsForCapacity(toCapacityNodesMap(nodes), ResourceMetricsList{}, telemetryError(403, "FORBIDDEN", "denied"), now); err != nil || st != "forbidden" {
		t.Fatalf("expected forbidden, got %q err=%v", st, err)
	}
	if st, _, err := projectNodeMetricsForCapacity(toCapacityNodesMap(nodes), ResourceMetricsList{}, telemetryError(404, "METRICS_API_MISSING", "missing"), now); err != nil || st != "unavailable" {
		t.Fatalf("expected unavailable on missing metrics api, got %q err=%v", st, err)
	}
	if st, _, err := projectNodeMetricsForCapacity(nil, ResourceMetricsList{Available: true}, nil, now); err != nil || st != "available" {
		t.Fatalf("expected available for empty node list, got %q err=%v", st, err)
	}
}

func TestCapacityPaginationErrorsAndRBAC(t *testing.T) {
	prevLimit := capacityPageLimit
	capacityPageLimit = 1
	t.Cleanup(func() { capacityPageLimit = prevLimit })
	created := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)

	// Multi-page Nodes and Pods assemble full snapshot.
	var nodePages, podPages atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		cont := r.URL.Query().Get("continue")
		switch r.URL.Path {
		case "/api/v1/nodes":
			nodePages.Add(1)
			if cont == "" {
				_ = json.NewEncoder(w).Encode(corev1.NodeList{ListMeta: metav1.ListMeta{Continue: "n2"}, Items: []corev1.Node{makeCapNode("n1", "u1", true, false, "1", "1Gi", created)}})
			} else if cont == "n2" {
				_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{makeCapNode("n2", "u2", true, false, "2", "2Gi", created)}})
			}
		case "/api/v1/pods":
			podPages.Add(1)
			if cont == "" {
				_ = json.NewEncoder(w).Encode(corev1.PodList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "a"}, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
			} else if cont == "p2" {
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "b"}, Spec: corev1.PodSpec{NodeName: "n2", Containers: []corev1.Container{{Name: "c"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	snap, err := c.GetCapacitySnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if nodePages.Load() != 2 || podPages.Load() != 2 || len(snap.Nodes) != 2 || len(snap.Namespaces) != 2 || snap.Metrics != "unavailable" {
		t.Fatalf("unexpected paginated snapshot: nodePages=%d podPages=%d snap=%+v", nodePages.Load(), podPages.Load(), snap)
	}

	// Failure cases: RBAC 403 on nodes/pods, repeated continue token, duplicate node across pages.
	for _, tc := range []struct {
		name     string
		handler  http.HandlerFunc
		wantCode string
	}{
		{
			name: "nodes_forbidden",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden","message":"secret-rbac-detail"}`)
			},
			wantCode: "FORBIDDEN",
		},
		{
			name: "pods_forbidden_page2",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/nodes" {
					_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{}})
					return
				}
				if r.URL.Query().Get("continue") == "" {
					_ = json.NewEncoder(w).Encode(corev1.PodList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Pod{}})
					return
				}
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden","message":"secret-rbac-detail"}`)
			},
			wantCode: "FORBIDDEN",
		},
		{
			name: "repeated_continue_token",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(corev1.NodeList{ListMeta: metav1.ListMeta{Continue: "loop"}, Items: []corev1.Node{}})
			},
			wantCode: "INVALID_UPSTREAM_RESPONSE",
		},
		{
			name: "duplicate_node_across_pages",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("continue") == "" {
					_ = json.NewEncoder(w).Encode(corev1.NodeList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Node{makeCapNode("n1", "u1", true, false, "1", "1Gi", created)}})
					return
				}
				_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{makeCapNode("n1", "u1", true, false, "1", "1Gi", created)}})
			},
			wantCode: "RESOURCE_CHANGED",
		},
		{
			name: "duplicate_pod_across_pages",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/nodes" {
					_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{makeCapNode("n1", "u1", true, false, "1", "1Gi", created)}})
					return
				}
				pod := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "a"}, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
				if r.URL.Query().Get("continue") == "" {
					_ = json.NewEncoder(w).Encode(corev1.PodList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Pod{pod}})
					return
				}
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{pod}})
			},
			wantCode: "RESOURCE_CHANGED",
		},
		{
			name: "pods_expired_page2",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/nodes" {
					_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{makeCapNode("n1", "u1", true, false, "1", "1Gi", created)}})
					return
				}
				if r.URL.Query().Get("continue") == "" {
					_ = json.NewEncoder(w).Encode(corev1.PodList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "a"}, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
					return
				}
				w.WriteHeader(http.StatusGone)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":410,"reason":"Expired","message":"secret-expired"}`)
			},
			wantCode: "EXPIRED",
		},
		{
			name: "pods_repeated_continue_token",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/nodes" {
					_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{}})
					return
				}
				_ = json.NewEncoder(w).Encode(corev1.PodList{ListMeta: metav1.ListMeta{Continue: "loop"}, Items: []corev1.Pod{}})
			},
			wantCode: "INVALID_UPSTREAM_RESPONSE",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := telemetryTestClient(t, tc.handler)
			snap, err := fc.GetCapacitySnapshot(context.Background())
			if err == nil {
				t.Fatalf("%s: expected error %s, got snapshot %+v", tc.name, tc.wantCode, snap)
			}
			if len(snap.Nodes) != 0 || len(snap.Namespaces) != 0 || snap.Unassigned.Pods != 0 {
				t.Fatalf("%s: returned partial snapshot on error: %+v", tc.name, snap)
			}
			if tc.wantCode == "EXPIRED" {
				if !apierrors.IsResourceExpired(err) {
					t.Fatalf("%s: expected ResourceExpired error, got %v", tc.name, err)
				}
				return
			}
			apiErr := security.SanitizeK8sError(err)
			if string(apiErr.Code) != tc.wantCode {
				t.Fatalf("%s: expected %s, got %+v", tc.name, tc.wantCode, apiErr)
			}
			if strings.Contains(apiErr.Message, "secret-") {
				t.Fatalf("%s: leaked upstream detail: %q", tc.name, apiErr.Message)
			}
		})
	}

	// Pod count cap on page 2 returns LIMIT_EXCEEDED and zero partial output.
	prevMaxPods := capacityMaxPods
	capacityMaxPods = 1
	t.Cleanup(func() { capacityMaxPods = prevMaxPods })
	capClient := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/nodes" {
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{makeCapNode("n1", "u1", true, false, "1", "1Gi", created)}})
			return
		}
		if r.URL.Query().Get("continue") == "" {
			_ = json.NewEncoder(w).Encode(corev1.PodList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "a"}, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "a"}, Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "c"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
	})
	if snap, err := capClient.GetCapacitySnapshot(context.Background()); err == nil || string(security.SanitizeK8sError(err).Code) != "LIMIT_EXCEEDED" || len(snap.Nodes) != 0 || len(snap.Namespaces) != 0 {
		t.Fatalf("expected LIMIT_EXCEEDED with empty snapshot on page 2 cap, got snap=%+v err=%v", snap, err)
	}
}
