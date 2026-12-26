package main

import (
	"context"
	"errors"
	"sort"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
)

const (
	topologySourceOK          = "ok"
	topologySourceForbidden   = "forbidden"
	topologySourceUnavailable = "unavailable"
	topologySourceLimit       = "limit"

	topologyResourceIngresses   = "ingresses"
	topologyResourceServices    = "services"
	topologyResourceDeployments = "deployments"
	topologyResourceReplicaSets = "replicasets"
	topologyResourcePods        = "pods"

	topologyRelationOwner    = "owner"
	topologyRelationBackend  = "backend"
	topologyRelationEndpoint = "endpoint"

	topologyReadinessNone     = ""
	topologyReadinessReady    = "ready"
	topologyReadinessNotReady = "notReady"
	topologyReadinessUnknown  = "unknown"

	topologyMaxUIDLen = 128
)

var (
	topologyMaxNodes          = 2000
	topologyMaxEdges          = 5000
	topologyPageSize          = 500
	topologyMaxPages          = 16
	topologyMaxItemsPerSource = 2000
	topologyMaxTotalEndpoints = 20000
)

type TopologySources struct {
	Ingresses      string `json:"ingresses"`
	Services       string `json:"services"`
	EndpointSlices string `json:"endpointslices"`
	Deployments    string `json:"deployments"`
	ReplicaSets    string `json:"replicasets"`
	Pods           string `json:"pods"`
}

type TopologyNode struct {
	UID      string `json:"uid"`
	Name     string `json:"name"`
	Resource string `json:"resource"`
}

type TopologyEdge struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Relation  string `json:"relation"`
	Readiness string `json:"readiness"`
}

type TopologyGraph struct {
	Namespace string          `json:"namespace"`
	Sources   TopologySources `json:"sources"`
	Nodes     []TopologyNode  `json:"nodes"`
	Edges     []TopologyEdge  `json:"edges"`
	Truncated bool            `json:"truncated"`
}

type TopologyResponse struct {
	Topology TopologyGraph `json:"topology"`
}

type topologyEdgeKey struct {
	from     string
	to       string
	relation string
}

type topologyFetchResult[T any] struct {
	items     []T
	source    string
	truncated bool
	fatalErr  string
}

func runTopology(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Name != "" || req.UID != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Namespace == "" || len(validation.IsDNS1123Label(req.Namespace)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	return buildTopologyResponse(ctx, client, req.Namespace)
}

func fetchTopologySource[T any](
	ctx context.Context,
	namespace string,
	fetch func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error),
	metaOf func(item *T) *metav1.ObjectMeta,
) topologyFetchResult[T] {
	items := make([]T, 0)
	seenUID := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	continueToken := ""
	pages := 0
	truncated := false
	source := topologySourceOK

	for {
		if err := ctx.Err(); err != nil {
			return topologyFetchResult[T]{fatalErr: classifyError(err)}
		}
		if pages >= topologyMaxPages {
			source = topologySourceLimit
			truncated = true
			break
		}
		pages++

		remaining := topologyMaxItemsPerSource - len(items)
		if remaining <= 0 {
			source = topologySourceLimit
			truncated = true
			break
		}
		limit := int64(topologyPageSize)
		if int64(remaining) < limit {
			limit = int64(remaining)
		}

		pageItems, nextContinue, err := fetch(ctx, metav1.ListOptions{
			Limit:    limit,
			Continue: continueToken,
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return topologyFetchResult[T]{fatalErr: classifyError(err)}
			}
			if apierrors.IsUnauthorized(err) || classifyError(err) == errUnauthorized {
				return topologyFetchResult[T]{fatalErr: errUnauthorized}
			}
			if apierrors.IsForbidden(err) || classifyError(err) == errForbidden {
				return topologyFetchResult[T]{items: make([]T, 0), source: topologySourceForbidden}
			}
			return topologyFetchResult[T]{items: make([]T, 0), source: topologySourceUnavailable}
		}

		for i := range pageItems {
			meta := metaOf(&pageItems[i])
			if meta == nil || !validTopologyObjectMeta(meta, namespace) {
				continue
			}
			uid := string(meta.UID)
			if _, dup := seenUID[uid]; dup {
				continue
			}
			if len(items) >= topologyMaxItemsPerSource {
				source = topologySourceLimit
				truncated = true
				break
			}
			seenUID[uid] = struct{}{}
			items = append(items, pageItems[i])
		}

		if truncated || nextContinue == "" {
			break
		}
		if len(items) >= topologyMaxItemsPerSource {
			source = topologySourceLimit
			truncated = true
			break
		}
		if _, dup := seenContinue[nextContinue]; dup || nextContinue == continueToken {
			source = topologySourceLimit
			truncated = true
			break
		}
		seenContinue[nextContinue] = struct{}{}
		continueToken = nextContinue
	}

	return topologyFetchResult[T]{
		items:     items,
		source:    source,
		truncated: truncated,
	}
}

func validTopologyObjectMeta(meta *metav1.ObjectMeta, namespace string) bool {
	if meta.Namespace != namespace {
		return false
	}
	if meta.UID == "" || len(meta.UID) > topologyMaxUIDLen {
		return false
	}
	if meta.Name == "" || len(validation.IsDNS1123Subdomain(meta.Name)) > 0 {
		return false
	}
	return true
}

func buildTopologyResponse(ctx context.Context, client *kube.K8sClient, namespace string) any {
	cs := client.Clientset()

	depsRes := fetchTopologySource(ctx, namespace,
		func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := cs.AppsV1().Deployments(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		func(item *appsv1.Deployment) *metav1.ObjectMeta { return &item.ObjectMeta },
	)
	if depsRes.fatalErr != "" {
		return ErrorResponse{Error: depsRes.fatalErr}
	}

	rsRes := fetchTopologySource(ctx, namespace,
		func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
			list, err := cs.AppsV1().ReplicaSets(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		func(item *appsv1.ReplicaSet) *metav1.ObjectMeta { return &item.ObjectMeta },
	)
	if rsRes.fatalErr != "" {
		return ErrorResponse{Error: rsRes.fatalErr}
	}

	podsRes := fetchTopologySource(ctx, namespace,
		func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := cs.CoreV1().Pods(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		func(item *corev1.Pod) *metav1.ObjectMeta { return &item.ObjectMeta },
	)
	if podsRes.fatalErr != "" {
		return ErrorResponse{Error: podsRes.fatalErr}
	}

	svcsRes := fetchTopologySource(ctx, namespace,
		func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Service, string, error) {
			list, err := cs.CoreV1().Services(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		func(item *corev1.Service) *metav1.ObjectMeta { return &item.ObjectMeta },
	)
	if svcsRes.fatalErr != "" {
		return ErrorResponse{Error: svcsRes.fatalErr}
	}

	ingsRes := fetchTopologySource(ctx, namespace,
		func(ctx context.Context, opts metav1.ListOptions) ([]networkingv1.Ingress, string, error) {
			list, err := cs.NetworkingV1().Ingresses(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		func(item *networkingv1.Ingress) *metav1.ObjectMeta { return &item.ObjectMeta },
	)
	if ingsRes.fatalErr != "" {
		return ErrorResponse{Error: ingsRes.fatalErr}
	}

	slicesRes := fetchTopologySource(ctx, namespace,
		func(ctx context.Context, opts metav1.ListOptions) ([]discoveryv1.EndpointSlice, string, error) {
			list, err := cs.DiscoveryV1().EndpointSlices(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		func(item *discoveryv1.EndpointSlice) *metav1.ObjectMeta { return &item.ObjectMeta },
	)
	if slicesRes.fatalErr != "" {
		return ErrorResponse{Error: slicesRes.fatalErr}
	}

	// Deterministic ordering before enforcing the global node cap.
	sort.Slice(depsRes.items, func(i, j int) bool {
		return compareNameUID(depsRes.items[i].Name, string(depsRes.items[i].UID), depsRes.items[j].Name, string(depsRes.items[j].UID))
	})
	sort.Slice(rsRes.items, func(i, j int) bool {
		return compareNameUID(rsRes.items[i].Name, string(rsRes.items[i].UID), rsRes.items[j].Name, string(rsRes.items[j].UID))
	})
	sort.Slice(podsRes.items, func(i, j int) bool {
		return compareNameUID(podsRes.items[i].Name, string(podsRes.items[i].UID), podsRes.items[j].Name, string(podsRes.items[j].UID))
	})
	sort.Slice(svcsRes.items, func(i, j int) bool {
		return compareNameUID(svcsRes.items[i].Name, string(svcsRes.items[i].UID), svcsRes.items[j].Name, string(svcsRes.items[j].UID))
	})
	sort.Slice(ingsRes.items, func(i, j int) bool {
		return compareNameUID(ingsRes.items[i].Name, string(ingsRes.items[i].UID), ingsRes.items[j].Name, string(ingsRes.items[j].UID))
	})
	sort.Slice(slicesRes.items, func(i, j int) bool {
		return compareNameUID(slicesRes.items[i].Name, string(slicesRes.items[i].UID), slicesRes.items[j].Name, string(slicesRes.items[j].UID))
	})

	sources := TopologySources{
		Ingresses:      ingsRes.source,
		Services:       svcsRes.source,
		EndpointSlices: slicesRes.source,
		Deployments:    depsRes.source,
		ReplicaSets:    rsRes.source,
		Pods:           podsRes.source,
	}
	truncated := depsRes.truncated || rsRes.truncated || podsRes.truncated || svcsRes.truncated || ingsRes.truncated || slicesRes.truncated

	nodes := make([]TopologyNode, 0)
	nodeSeen := make(map[string]struct{})
	addNode := func(uid, name, resource string) bool {
		if _, dup := nodeSeen[uid]; dup {
			return false
		}
		if len(nodes) >= topologyMaxNodes {
			truncated = true
			return false
		}
		nodeSeen[uid] = struct{}{}
		nodes = append(nodes, TopologyNode{
			UID:      uid,
			Name:     name,
			Resource: resource,
		})
		return true
	}

	depByUID := make(map[string]*appsv1.Deployment, len(depsRes.items))
	for i := range depsRes.items {
		dep := &depsRes.items[i]
		if !addNode(string(dep.UID), dep.Name, topologyResourceDeployments) {
			sources.Deployments = topologySourceLimit
			continue
		}
		depByUID[string(dep.UID)] = dep
	}

	rsByUID := make(map[string]*appsv1.ReplicaSet, len(rsRes.items))
	keptRS := make([]*appsv1.ReplicaSet, 0, len(rsRes.items))
	for i := range rsRes.items {
		rs := &rsRes.items[i]
		if !addNode(string(rs.UID), rs.Name, topologyResourceReplicaSets) {
			sources.ReplicaSets = topologySourceLimit
			continue
		}
		rsByUID[string(rs.UID)] = rs
		keptRS = append(keptRS, rs)
	}

	podByUID := make(map[string]*corev1.Pod, len(podsRes.items))
	keptPods := make([]*corev1.Pod, 0, len(podsRes.items))
	for i := range podsRes.items {
		pod := &podsRes.items[i]
		if !addNode(string(pod.UID), pod.Name, topologyResourcePods) {
			sources.Pods = topologySourceLimit
			continue
		}
		podByUID[string(pod.UID)] = pod
		keptPods = append(keptPods, pod)
	}

	svcByName := make(map[string]*corev1.Service, len(svcsRes.items))
	ambiguousSvcName := make(map[string]bool)
	for i := range svcsRes.items {
		svc := &svcsRes.items[i]
		if !addNode(string(svc.UID), svc.Name, topologyResourceServices) {
			sources.Services = topologySourceLimit
			continue
		}
		if _, exists := svcByName[svc.Name]; exists {
			delete(svcByName, svc.Name)
			ambiguousSvcName[svc.Name] = true
			continue
		}
		if !ambiguousSvcName[svc.Name] {
			svcByName[svc.Name] = svc
		}
	}

	keptIngs := make([]*networkingv1.Ingress, 0, len(ingsRes.items))
	for i := range ingsRes.items {
		ing := &ingsRes.items[i]
		if !addNode(string(ing.UID), ing.Name, topologyResourceIngresses) {
			sources.Ingresses = topologySourceLimit
			continue
		}
		keptIngs = append(keptIngs, ing)
	}

	edges := make([]TopologyEdge, 0)
	edgeIndex := make(map[topologyEdgeKey]int)
	addEdge := func(from, to, relation, readiness string) {
		key := topologyEdgeKey{from: from, to: to, relation: relation}
		if idx, exists := edgeIndex[key]; exists {
			if relation == topologyRelationEndpoint && edges[idx].Readiness != readiness {
				edges[idx].Readiness = topologyReadinessUnknown
			}
			return
		}
		if len(edges) >= topologyMaxEdges {
			truncated = true
			return
		}
		edgeIndex[key] = len(edges)
		edges = append(edges, TopologyEdge{
			From:      from,
			To:        to,
			Relation:  relation,
			Readiness: readiness,
		})
	}

	// 1. Ingress -> Service via spec defaultBackend and rule HTTP backends.
	for _, ing := range keptIngs {
		ingUID := string(ing.UID)
		if db := ing.Spec.DefaultBackend; db != nil && db.Service != nil && db.Service.Name != "" {
			if svc, ok := svcByName[db.Service.Name]; ok && svc.Namespace == ing.Namespace {
				addEdge(ingUID, string(svc.UID), topologyRelationBackend, topologyReadinessNone)
			}
		}
		for i := range ing.Spec.Rules {
			httpRule := ing.Spec.Rules[i].HTTP
			if httpRule == nil {
				continue
			}
			for j := range httpRule.Paths {
				svcBackend := httpRule.Paths[j].Backend.Service
				if svcBackend == nil || svcBackend.Name == "" {
					continue
				}
				if svc, ok := svcByName[svcBackend.Name]; ok && svc.Namespace == ing.Namespace {
					addEdge(ingUID, string(svc.UID), topologyRelationBackend, topologyReadinessNone)
				}
			}
		}
	}

	// 2. Service -> Pod via EndpointSlice (trusted service label + owning Service UID/name + Pod targetRef UID/name/scope).
	totalEndpoints := 0
	for i := range slicesRes.items {
		slice := &slicesRes.items[i]
		if slice.DeletionTimestamp != nil || slice.Namespace != namespace {
			continue
		}
		svcName := slice.Labels[discoveryv1.LabelServiceName]
		if svcName == "" || len(validation.IsDNS1123Label(svcName)) > 0 {
			continue
		}
		svc, ok := svcByName[svcName]
		if !ok || svc.Spec.Type == corev1.ServiceTypeExternalName {
			continue
		}
		if !topologyOwnedEndpointSlice(slice, svc) {
			continue
		}
		for j := range slice.Endpoints {
			totalEndpoints++
			if totalEndpoints > topologyMaxTotalEndpoints {
				sources.EndpointSlices = topologySourceLimit
				truncated = true
				break
			}
			ep := &slice.Endpoints[j]
			ref := ep.TargetRef
			if ref == nil || ref.Kind != "Pod" || ref.Namespace != namespace {
				continue
			}
			if ref.APIVersion != "" && ref.APIVersion != "v1" {
				continue
			}
			if ref.UID == "" || len(ref.UID) > topologyMaxUIDLen || ref.Name == "" {
				continue
			}
			pod, ok := podByUID[string(ref.UID)]
			if !ok || pod.Namespace != namespace || pod.Name != ref.Name {
				continue
			}
			addEdge(string(svc.UID), string(pod.UID), topologyRelationEndpoint, topologyEndpointReadiness(ep.Conditions))
		}
		if totalEndpoints > topologyMaxTotalEndpoints {
			break
		}
	}

	// 3. Deployment -> ReplicaSet via controller ownerReferences.
	for _, rs := range keptRS {
		ctrl := topologyControllerRef(rs.OwnerReferences)
		if ctrl == nil || ctrl.Kind != "Deployment" || ctrl.APIVersion != "apps/v1" {
			continue
		}
		if len(ctrl.UID) > topologyMaxUIDLen {
			continue
		}
		dep, ok := depByUID[string(ctrl.UID)]
		if !ok || dep.Namespace != rs.Namespace || dep.Name != ctrl.Name {
			continue
		}
		addEdge(string(dep.UID), string(rs.UID), topologyRelationOwner, topologyReadinessNone)
	}

	// 4. ReplicaSet -> Pod via controller ownerReferences.
	for _, pod := range keptPods {
		ctrl := topologyControllerRef(pod.OwnerReferences)
		if ctrl == nil || ctrl.Kind != "ReplicaSet" || ctrl.APIVersion != "apps/v1" {
			continue
		}
		if len(ctrl.UID) > topologyMaxUIDLen {
			continue
		}
		rs, ok := rsByUID[string(ctrl.UID)]
		if !ok || rs.Namespace != pod.Namespace || rs.Name != ctrl.Name {
			continue
		}
		addEdge(string(rs.UID), string(pod.UID), topologyRelationOwner, topologyReadinessNone)
	}

	sort.Slice(nodes, func(i, j int) bool {
		if ri, rj := topologyResourceRank(nodes[i].Resource), topologyResourceRank(nodes[j].Resource); ri != rj {
			return ri < rj
		}
		return compareNameUID(nodes[i].Name, nodes[i].UID, nodes[j].Name, nodes[j].UID)
	})
	sort.Slice(edges, func(i, j int) bool {
		if ri, rj := topologyRelationRank(edges[i].Relation), topologyRelationRank(edges[j].Relation); ri != rj {
			return ri < rj
		}
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].To != edges[j].To {
			return edges[i].To < edges[j].To
		}
		return edges[i].Readiness < edges[j].Readiness
	})

	return TopologyResponse{
		Topology: TopologyGraph{
			Namespace: namespace,
			Sources:   sources,
			Nodes:     nodes,
			Edges:     edges,
			Truncated: truncated,
		},
	}
}

func topologyControllerRef(refs []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range refs {
		ref := &refs[i]
		if ref.Controller != nil && *ref.Controller && ref.UID != "" && ref.Kind != "" && ref.Name != "" {
			return ref
		}
	}
	return nil
}

func topologyOwnedEndpointSlice(slice *discoveryv1.EndpointSlice, svc *corev1.Service) bool {
	if slice.Namespace != svc.Namespace || slice.Labels[discoveryv1.LabelServiceName] != svc.Name || slice.DeletionTimestamp != nil {
		return false
	}
	for i := range slice.OwnerReferences {
		ref := &slice.OwnerReferences[i]
		if ref.APIVersion == "v1" && ref.Kind == "Service" && ref.Name == svc.Name && ref.UID == svc.UID {
			return true
		}
	}
	return false
}

func topologyEndpointReadiness(conditions discoveryv1.EndpointConditions) string {
	switch {
	case conditions.Terminating != nil && *conditions.Terminating:
		return topologyReadinessNotReady
	case conditions.Ready == nil:
		return topologyReadinessUnknown
	case *conditions.Ready:
		return topologyReadinessReady
	default:
		return topologyReadinessNotReady
	}
}

func compareNameUID(nameA, uidA, nameB, uidB string) bool {
	if nameA != nameB {
		return nameA < nameB
	}
	return uidA < uidB
}

func topologyResourceRank(res string) int {
	switch res {
	case topologyResourceIngresses:
		return 0
	case topologyResourceServices:
		return 1
	case topologyResourceDeployments:
		return 2
	case topologyResourceReplicaSets:
		return 3
	case topologyResourcePods:
		return 4
	default:
		return 5
	}
}

func topologyRelationRank(rel string) int {
	switch rel {
	case topologyRelationBackend:
		return 0
	case topologyRelationEndpoint:
		return 1
	case topologyRelationOwner:
		return 2
	default:
		return 3
	}
}
