package kube

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8sresource "k8s.io/component-helpers/resource"

	"nodus/internal/security"
)

const (
	capacityMaxPages              = 200
	capacityMetricsMaxAge         = 2 * time.Minute
	memoryBytesPerMiB     float64 = 1024 * 1024
)

var (
	capacityPageLimit int64 = 500
	capacityMaxNodes        = 5000
	capacityMaxPods         = 50000
	capacityNow             = time.Now
)

type CapacityBudget struct {
	Requests        float64 `json:"requests"`
	Limits          float64 `json:"limits"`
	MissingRequests int     `json:"missingRequests"`
	MissingLimits   int     `json:"missingLimits"`
}

type CapacityNodeBudget struct {
	Requests        float64  `json:"requests"`
	Limits          float64  `json:"limits"`
	MissingRequests int      `json:"missingRequests"`
	MissingLimits   int      `json:"missingLimits"`
	Allocatable     *float64 `json:"allocatable,omitempty"`
	Usage           *float64 `json:"usage,omitempty"`
}

type CapacityGroup struct {
	Pods   int            `json:"pods"`
	CPU    CapacityBudget `json:"cpu"`
	Memory CapacityBudget `json:"memory"`
}

type CapacityNodeRow struct {
	Name          string             `json:"name"`
	Ready         bool               `json:"ready"`
	Unschedulable bool               `json:"unschedulable"`
	Pods          int                `json:"pods"`
	CPU           CapacityNodeBudget `json:"cpu"`
	Memory        CapacityNodeBudget `json:"memory"`
}

type CapacityNamespaceRow struct {
	Name   string         `json:"name"`
	Pods   int            `json:"pods"`
	CPU    CapacityBudget `json:"cpu"`
	Memory CapacityBudget `json:"memory"`
}

type CapacitySnapshot struct {
	AsOf       int64                  `json:"asOf"`
	Metrics    string                 `json:"metrics"`
	Nodes      []CapacityNodeRow      `json:"nodes"`
	Namespaces []CapacityNamespaceRow `json:"namespaces"`
	Unassigned CapacityGroup          `json:"unassigned"`
}

type budgetAcc struct {
	pods          int
	cpuReq        resource.Quantity
	cpuLim        resource.Quantity
	memReq        resource.Quantity
	memLim        resource.Quantity
	missingCPUReq int
	missingCPULim int
	missingMemReq int
	missingMemLim int
}

type podBudget struct {
	cpuReq        resource.Quantity
	cpuLim        resource.Quantity
	memReq        resource.Quantity
	memLim        resource.Quantity
	missingCPUReq bool
	missingCPULim bool
	missingMemReq bool
	missingMemLim bool
}

func computePodBudget(pod *corev1.Pod) podBudget {
	reqs := k8sresource.PodRequests(pod, k8sresource.PodResourcesOptions{})
	lims := k8sresource.PodLimits(pod, k8sresource.PodResourcesOptions{})
	var b podBudget
	if q, ok := reqs[corev1.ResourceCPU]; ok && q.Sign() > 0 {
		b.cpuReq = q
	}
	if q, ok := lims[corev1.ResourceCPU]; ok && q.Sign() > 0 {
		b.cpuLim = q
	}
	if q, ok := reqs[corev1.ResourceMemory]; ok && q.Sign() > 0 {
		b.memReq = q
	}
	if q, ok := lims[corev1.ResourceMemory]; ok && q.Sign() > 0 {
		b.memLim = q
	}
	b.missingCPUReq = podMissingResource(pod, corev1.ResourceCPU, false)
	b.missingCPULim = podMissingResource(pod, corev1.ResourceCPU, true)
	b.missingMemReq = podMissingResource(pod, corev1.ResourceMemory, false)
	b.missingMemLim = podMissingResource(pod, corev1.ResourceMemory, true)
	return b
}

func (a *budgetAcc) add(b podBudget) {
	a.pods++
	if b.cpuReq.Sign() > 0 {
		a.cpuReq.Add(b.cpuReq)
	}
	if b.cpuLim.Sign() > 0 {
		a.cpuLim.Add(b.cpuLim)
	}
	if b.memReq.Sign() > 0 {
		a.memReq.Add(b.memReq)
	}
	if b.memLim.Sign() > 0 {
		a.memLim.Add(b.memLim)
	}
	if b.missingCPUReq {
		a.missingCPUReq++
	}
	if b.missingCPULim {
		a.missingCPULim++
	}
	if b.missingMemReq {
		a.missingMemReq++
	}
	if b.missingMemLim {
		a.missingMemLim++
	}
}

func (a *budgetAcc) toBudgets() (cpu, mem CapacityBudget) {
	cpu = CapacityBudget{
		Requests:        quantityToUnit(a.cpuReq, 1),
		Limits:          quantityToUnit(a.cpuLim, 1),
		MissingRequests: a.missingCPUReq,
		MissingLimits:   a.missingCPULim,
	}
	mem = CapacityBudget{
		Requests:        quantityToUnit(a.memReq, memoryBytesPerMiB),
		Limits:          quantityToUnit(a.memLim, memoryBytesPerMiB),
		MissingRequests: a.missingMemReq,
		MissingLimits:   a.missingMemLim,
	}
	return cpu, mem
}

func podMissingResource(pod *corev1.Pod, key corev1.ResourceName, isLimit bool) bool {
	if pod.Spec.Resources != nil {
		podMap := pod.Spec.Resources.Requests
		if isLimit {
			podMap = pod.Spec.Resources.Limits
		}
		if _, ok := podMap[key]; ok {
			return false
		}
	}
	for _, container := range pod.Spec.Containers {
		m := container.Resources.Requests
		if isLimit {
			m = container.Resources.Limits
		}
		if _, ok := m[key]; !ok {
			return true
		}
	}
	for _, container := range pod.Spec.InitContainers {
		m := container.Resources.Requests
		if isLimit {
			m = container.Resources.Limits
		}
		if _, ok := m[key]; !ok {
			return true
		}
	}
	return false
}

func quantityToUnit(q resource.Quantity, unit float64) float64 {
	v := q.AsApproximateFloat64() / unit
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return v
}

func allocatableValue(list corev1.ResourceList, key corev1.ResourceName, unit float64) *float64 {
	q, ok := list[key]
	if !ok || q.Sign() < 0 {
		return nil
	}
	v := q.AsApproximateFloat64() / unit
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	if v == 0 {
		v = 0
	}
	return &v
}

func isNodeReady(node *corev1.Node) bool {
	for _, cond := range node.Status.Conditions {
		if cond.Type == corev1.NodeReady {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

func isTerminalPod(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

type capacityNode struct {
	name          string
	uid           types.UID
	created       metav1.Time
	ready         bool
	unschedulable bool
	cpuAlloc      *float64
	memAlloc      *float64
	acc           budgetAcc
}

func (c *K8sClient) listAllNodesForCapacity(ctx context.Context) (map[string]*capacityNode, error) {
	nodes := make(map[string]*capacityNode)
	seenContinue := make(map[string]struct{})
	cont := ""
	for page := 0; page < capacityMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		list, err := c.unaryClientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{
			Limit:    capacityPageLimit,
			Continue: cont,
		})
		if err != nil {
			return nil, err
		}
		if len(nodes)+len(list.Items) > capacityMaxNodes {
			return nil, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Cluster node count exceeds the capacity summary limit")
		}
		for i := range list.Items {
			node := &list.Items[i]
			if node.Name == "" {
				return nil, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes returned a node without a name")
			}
			if _, dup := nodes[node.Name]; dup {
				return nil, telemetryError(http.StatusConflict, "RESOURCE_CHANGED", "Node inventory changed during pagination; retry")
			}
			nodes[node.Name] = &capacityNode{
				name:          node.Name,
				uid:           node.UID,
				created:       node.CreationTimestamp,
				ready:         isNodeReady(node),
				unschedulable: node.Spec.Unschedulable,
				cpuAlloc:      allocatableValue(node.Status.Allocatable, corev1.ResourceCPU, 1),
				memAlloc:      allocatableValue(node.Status.Allocatable, corev1.ResourceMemory, memoryBytesPerMiB),
			}
		}
		if list.Continue == "" {
			return nodes, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes returned a repeated pagination token")
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Cluster node inventory exceeded pagination limit")
}

func (c *K8sClient) accumulateAllPodsForCapacity(ctx context.Context, nodes map[string]*capacityNode) (map[string]*budgetAcc, budgetAcc, error) {
	nsAcc := make(map[string]*budgetAcc)
	var unassignedAcc budgetAcc
	seenPods := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	totalPods := 0
	cont := ""
	for page := 0; page < capacityMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, budgetAcc{}, err
		}
		list, err := c.unaryClientset.CoreV1().Pods(corev1.NamespaceAll).List(ctx, metav1.ListOptions{
			Limit:    capacityPageLimit,
			Continue: cont,
		})
		if err != nil {
			return nil, budgetAcc{}, err
		}
		if totalPods+len(list.Items) > capacityMaxPods {
			return nil, budgetAcc{}, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Cluster pod count exceeds the capacity summary limit")
		}
		for i := range list.Items {
			pod := &list.Items[i]
			if pod.Namespace == "" || pod.Name == "" {
				return nil, budgetAcc{}, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes returned a pod with missing identity")
			}
			key := pod.Namespace + "/" + pod.Name
			if _, dup := seenPods[key]; dup {
				return nil, budgetAcc{}, telemetryError(http.StatusConflict, "RESOURCE_CHANGED", "Pod inventory changed during pagination; retry")
			}
			seenPods[key] = struct{}{}
			totalPods++
			if isTerminalPod(pod) {
				continue
			}
			budget := computePodBudget(pod)
			nsEntry, ok := nsAcc[pod.Namespace]
			if !ok {
				nsEntry = &budgetAcc{}
				nsAcc[pod.Namespace] = nsEntry
			}
			nsEntry.add(budget)

			if target, exists := nodes[pod.Spec.NodeName]; pod.Spec.NodeName != "" && exists {
				target.acc.add(budget)
			} else {
				unassignedAcc.add(budget)
			}
		}
		if list.Continue == "" {
			return nsAcc, unassignedAcc, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, budgetAcc{}, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes returned a repeated pagination token")
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, budgetAcc{}, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Cluster pod inventory exceeded pagination limit")
}

type nodeUsagePair struct {
	cpu    *float64
	memory *float64
}

func projectNodeMetricsForCapacity(nodes map[string]*capacityNode, list ResourceMetricsList, listErr error, now time.Time) (string, map[string]nodeUsagePair, error) {
	if listErr != nil {
		if errors.Is(listErr, context.Canceled) {
			return "", nil, listErr
		}
		apiErr := security.SanitizeK8sError(listErr)
		if apiErr.Status == http.StatusForbidden {
			return "forbidden", nil, nil
		}
		return "unavailable", nil, nil
	}
	if !list.Available {
		return "unavailable", nil, nil
	}
	if len(nodes) == 0 {
		return "available", nil, nil
	}

	seen := make(map[string]int, len(list.Items))
	samples := make(map[string]ResourceMetricsItem, len(list.Items))
	for _, item := range list.Items {
		if _, ok := nodes[item.Name]; !ok {
			continue
		}
		seen[item.Name]++
		if seen[item.Name] > 1 {
			delete(samples, item.Name)
			continue
		}
		samples[item.Name] = item
	}

	out := make(map[string]nodeUsagePair, len(samples))
	completeCount := 0
	anyPresent := false
	for name, sample := range samples {
		node := nodes[name]
		if sample.UID != "" && node.uid != "" && sample.UID != string(node.uid) {
			continue
		}
		if !node.created.IsZero() && sample.Timestamp.Before(node.created.Time) {
			continue
		}
		if sample.Timestamp.IsZero() || sample.Timestamp.After(now) || now.Sub(sample.Timestamp) > capacityMetricsMaxAge {
			continue
		}
		var pair nodeUsagePair
		if sample.Usage.CPU != nil {
			v := sample.Usage.CPU.Value
			if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
				if v == 0 {
					v = 0
				}
				pair.cpu = &v
			}
		}
		if sample.Usage.Memory != nil {
			v := sample.Usage.Memory.Value
			if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
				if v == 0 {
					v = 0
				}
				pair.memory = &v
			}
		}
		if pair.cpu == nil && pair.memory == nil {
			continue
		}
		anyPresent = true
		if pair.cpu != nil && pair.memory != nil {
			completeCount++
		}
		out[name] = pair
	}

	switch {
	case completeCount == len(nodes):
		return "available", out, nil
	case anyPresent:
		return "partial", out, nil
	default:
		return "unavailable", out, nil
	}
}

// GetCapacitySnapshot collects a read-only, cluster-wide snapshot of node allocatable
// capacity, effective Pod resource requests/limits (via k8s.io/component-helpers/resource),
// and optional live node metrics from metrics.k8s.io. Each inventory page is folded into
// aggregates immediately so full Pod and Node objects are not retained in memory.
func (c *K8sClient) GetCapacitySnapshot(ctx context.Context) (CapacitySnapshot, error) {
	nodes, err := c.listAllNodesForCapacity(ctx)
	if err != nil {
		return CapacitySnapshot{}, err
	}
	nsAcc, unassignedAcc, err := c.accumulateAllPodsForCapacity(ctx, nodes)
	if err != nil {
		return CapacitySnapshot{}, err
	}
	metricsList, metricsErr := c.GetClusterMetricsList(ctx, "nodes", "")
	asOf := capacityNow().UTC()

	metricsState, nodeUsage, err := projectNodeMetricsForCapacity(nodes, metricsList, metricsErr, asOf)
	if err != nil {
		return CapacitySnapshot{}, err
	}

	nodeRows := make([]CapacityNodeRow, 0, len(nodes))
	for _, n := range nodes {
		cpuB, memB := n.acc.toBudgets()
		usage := nodeUsage[n.name]
		nodeRows = append(nodeRows, CapacityNodeRow{
			Name:          n.name,
			Ready:         n.ready,
			Unschedulable: n.unschedulable,
			Pods:          n.acc.pods,
			CPU: CapacityNodeBudget{
				Requests:        cpuB.Requests,
				Limits:          cpuB.Limits,
				MissingRequests: cpuB.MissingRequests,
				MissingLimits:   cpuB.MissingLimits,
				Allocatable:     n.cpuAlloc,
				Usage:           usage.cpu,
			},
			Memory: CapacityNodeBudget{
				Requests:        memB.Requests,
				Limits:          memB.Limits,
				MissingRequests: memB.MissingRequests,
				MissingLimits:   memB.MissingLimits,
				Allocatable:     n.memAlloc,
				Usage:           usage.memory,
			},
		})
	}
	slices.SortFunc(nodeRows, func(a, b CapacityNodeRow) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		default:
			return 0
		}
	})

	nsRows := make([]CapacityNamespaceRow, 0, len(nsAcc))
	for nsName, acc := range nsAcc {
		cpuB, memB := acc.toBudgets()
		nsRows = append(nsRows, CapacityNamespaceRow{
			Name:   nsName,
			Pods:   acc.pods,
			CPU:    cpuB,
			Memory: memB,
		})
	}
	slices.SortFunc(nsRows, func(a, b CapacityNamespaceRow) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		default:
			return 0
		}
	})

	unassignedCPU, unassignedMem := unassignedAcc.toBudgets()
	return CapacitySnapshot{
		AsOf:       asOf.UnixMilli(),
		Metrics:    metricsState,
		Nodes:      nodeRows,
		Namespaces: nsRows,
		Unassigned: CapacityGroup{
			Pods:   unassignedAcc.pods,
			CPU:    unassignedCPU,
			Memory: unassignedMem,
		},
	}, nil
}
