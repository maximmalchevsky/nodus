package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

const policyTraceMaxOutputBytes = 4 << 20

var (
	policyTraceMaxPods       = 5000
	policyTraceMaxNamespaces = 2000
	policyTraceMaxPolicies   = 2000
	policyTraceNow           = time.Now
)

type PolicyTraceSources struct {
	Pods       IncidentSource `json:"pods"`
	Namespaces IncidentSource `json:"namespaces"`
	Policies   IncidentSource `json:"policies"`
}

type PolicyTracePolicyResult struct {
	Name         string `json:"name"`
	MatchedRules []int  `json:"matchedRules"`
	UnknownRules []int  `json:"unknownRules"`
}

type PolicyTraceDirection struct {
	Status   string                    `json:"status"` // unisolated | matched | no-match | unknown
	Policies []PolicyTracePolicyResult `json:"policies"`
}

type PolicyTraceRequest struct {
	FromNamespace string
	FromPod       string
	ToNamespace   string
	ToPod         string
	Port          int
}

type PolicyTraceSnapshot struct {
	AsOf          int64                `json:"asOf"`
	FromNamespace string               `json:"fromNamespace"`
	FromPod       string               `json:"fromPod"`
	ToNamespace   string               `json:"toNamespace"`
	ToPod         string               `json:"toPod"`
	Port          int                  `json:"port"`
	Sources       PolicyTraceSources   `json:"sources"`
	Ingress       PolicyTraceDirection `json:"ingress"`
	Egress        PolicyTraceDirection `json:"egress"`
}

type traceMatch int

const (
	traceMatchNo traceMatch = iota
	traceMatchYes
	traceMatchUnknown
)

func addPolicyTraceOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > policyTraceMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Policy trace output exceeds the size limit")
	}
	*total += delta
	return nil
}

func worstIncidentSource(a, b IncidentSource) IncidentSource {
	rank := func(s IncidentSource) int {
		switch s {
		case IncidentSourceOK:
			return 0
		case IncidentSourceLimit:
			return 1
		case IncidentSourceForbidden:
			return 2
		default:
			return 3
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

func policyAppliesDirection(pol *networkingv1.NetworkPolicy, wantIngress bool) bool {
	if len(pol.Spec.PolicyTypes) == 0 {
		if wantIngress {
			return true
		}
		return len(pol.Spec.Egress) > 0
	}
	want := networkingv1.PolicyTypeEgress
	if wantIngress {
		want = networkingv1.PolicyTypeIngress
	}
	for _, pt := range pol.Spec.PolicyTypes {
		if pt == want {
			return true
		}
	}
	return false
}

func matchTCPTargetPort(ports []networkingv1.NetworkPolicyPort, toPod *corev1.Pod, targetPort int) traceMatch {
	if len(ports) == 0 {
		return traceMatchYes
	}
	anyUnknown := false
	for _, p := range ports {
		proto := corev1.ProtocolTCP
		if p.Protocol != nil && *p.Protocol != "" {
			proto = *p.Protocol
		}
		if proto != corev1.ProtocolTCP {
			continue
		}
		if p.Port == nil {
			return traceMatchYes
		}
		if p.Port.Type == intstr.Int {
			start := int(p.Port.IntVal)
			end := start
			if p.EndPort != nil && int(*p.EndPort) > start {
				end = int(*p.EndPort)
			}
			if targetPort >= start && targetPort <= end {
				return traceMatchYes
			}
			continue
		}
		// Named target port resolved against destination Pod containers and restartable init containers.
		if p.EndPort != nil {
			anyUnknown = true
			continue
		}
		name := p.Port.StrVal
		if name == "" {
			anyUnknown = true
			continue
		}
		matched := false
		checkPorts := func(cPorts []corev1.ContainerPort) {
			for _, cp := range cPorts {
				cpProto := cp.Protocol
				if cpProto == "" {
					cpProto = corev1.ProtocolTCP
				}
				if cpProto == corev1.ProtocolTCP && cp.Name == name && int(cp.ContainerPort) == targetPort {
					matched = true
					return
				}
			}
		}
		for i := range toPod.Spec.InitContainers {
			ic := &toPod.Spec.InitContainers[i]
			if ic.RestartPolicy != nil && *ic.RestartPolicy == corev1.ContainerRestartPolicyAlways {
				checkPorts(ic.Ports)
			}
		}
		if !matched {
			for i := range toPod.Spec.Containers {
				checkPorts(toPod.Spec.Containers[i].Ports)
				if matched {
					break
				}
			}
		}
		if matched {
			return traceMatchYes
		}
	}
	if anyUnknown {
		return traceMatchUnknown
	}
	return traceMatchNo
}

func matchPolicyPeer(
	peer networkingv1.NetworkPolicyPeer,
	policyNS string,
	peerNS string,
	peerPod *corev1.Pod,
	nsSrc IncidentSource,
	nsByName map[string]*corev1.Namespace,
) traceMatch {
	if peer.IPBlock != nil {
		return traceMatchUnknown
	}
	if peer.PodSelector == nil && peer.NamespaceSelector == nil {
		return traceMatchUnknown
	}
	nsMatch := traceMatchYes
	if peer.NamespaceSelector != nil {
		if nsSrc != IncidentSourceOK {
			nsMatch = traceMatchUnknown
		} else {
			nsObj, ok := nsByName[peerNS]
			if !ok {
				nsMatch = traceMatchUnknown
			} else {
				sel, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
				if err != nil {
					nsMatch = traceMatchUnknown
				} else if !sel.Matches(labels.Set(nsObj.Labels)) {
					nsMatch = traceMatchNo
				}
			}
		}
	}
	podMatch := traceMatchYes
	if peer.PodSelector != nil {
		if peer.NamespaceSelector == nil && peerNS != policyNS {
			podMatch = traceMatchNo
		} else {
			sel, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
			if err != nil {
				podMatch = traceMatchUnknown
			} else if !sel.Matches(labels.Set(peerPod.Labels)) {
				podMatch = traceMatchNo
			}
		}
	}
	if nsMatch == traceMatchNo || podMatch == traceMatchNo {
		return traceMatchNo
	}
	if nsMatch == traceMatchYes && podMatch == traceMatchYes {
		return traceMatchYes
	}
	return traceMatchUnknown
}

func evaluatePolicyDirection(
	wantIngress bool,
	subjectPod *corev1.Pod,
	peerPod *corev1.Pod,
	toPod *corev1.Pod,
	targetPort int,
	polSrc IncidentSource,
	policies []networkingv1.NetworkPolicy,
	nsSrc IncidentSource,
	nsByName map[string]*corev1.Namespace,
) PolicyTraceDirection {
	unknownDir := PolicyTraceDirection{Status: "unknown", Policies: make([]PolicyTracePolicyResult, 0)}
	if polSrc != IncidentSourceOK || subjectPod == nil || peerPod == nil || toPod == nil {
		return unknownDir
	}
	if subjectPod.Spec.HostNetwork || peerPod.Spec.HostNetwork {
		return unknownDir
	}

	sorted := make([]*networkingv1.NetworkPolicy, len(policies))
	for i := range policies {
		sorted[i] = &policies[i]
	}
	slices.SortFunc(sorted, func(a, b *networkingv1.NetworkPolicy) int {
		return strings.Compare(a.Name, b.Name)
	})

	results := make([]PolicyTracePolicyResult, 0)
	hasInvalidPolicy := false
	anyMatched := false
	anyUnknown := false

	for _, pol := range sorted {
		if !policyAppliesDirection(pol, wantIngress) {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(&pol.Spec.PodSelector)
		if err != nil {
			hasInvalidPolicy = true
			continue
		}
		if !sel.Matches(labels.Set(subjectPod.Labels)) {
			continue
		}

		matchedRules := make([]int, 0)
		unknownRules := make([]int, 0)

		if wantIngress {
			for i, rule := range pol.Spec.Ingress {
				portM := matchTCPTargetPort(rule.Ports, toPod, targetPort)
				peerM := matchPolicyPeers(rule.From, pol.Namespace, peerPod.Namespace, peerPod, nsSrc, nsByName)
				classifyRuleMatch(i+1, peerM, portM, &matchedRules, &unknownRules)
			}
		} else {
			for i, rule := range pol.Spec.Egress {
				portM := matchTCPTargetPort(rule.Ports, toPod, targetPort)
				peerM := matchPolicyPeers(rule.To, pol.Namespace, peerPod.Namespace, peerPod, nsSrc, nsByName)
				classifyRuleMatch(i+1, peerM, portM, &matchedRules, &unknownRules)
			}
		}
		if len(matchedRules) > 0 {
			anyMatched = true
		}
		if len(unknownRules) > 0 {
			anyUnknown = true
		}
		results = append(results, PolicyTracePolicyResult{
			Name:         safeBudgetToken(pol.Name, validation.DNS1123SubdomainMaxLength),
			MatchedRules: matchedRules,
			UnknownRules: unknownRules,
		})
	}

	if len(results) == 0 {
		if hasInvalidPolicy {
			return unknownDir
		}
		return PolicyTraceDirection{Status: "unisolated", Policies: results}
	}
	status := "no-match"
	if anyMatched {
		status = "matched"
	} else if anyUnknown || hasInvalidPolicy {
		status = "unknown"
	}
	return PolicyTraceDirection{Status: status, Policies: results}
}

func matchPolicyPeers(
	peers []networkingv1.NetworkPolicyPeer,
	policyNS, peerNS string,
	peerPod *corev1.Pod,
	nsSrc IncidentSource,
	nsByName map[string]*corev1.Namespace,
) traceMatch {
	if len(peers) == 0 {
		return traceMatchYes
	}
	anyUnknown := false
	for _, peer := range peers {
		switch matchPolicyPeer(peer, policyNS, peerNS, peerPod, nsSrc, nsByName) {
		case traceMatchYes:
			return traceMatchYes
		case traceMatchUnknown:
			anyUnknown = true
		}
	}
	if anyUnknown {
		return traceMatchUnknown
	}
	return traceMatchNo
}

func classifyRuleMatch(ruleIdx int, peerM, portM traceMatch, matched, unknown *[]int) {
	if peerM == traceMatchNo || portM == traceMatchNo {
		return
	}
	if peerM == traceMatchYes && portM == traceMatchYes {
		*matched = append(*matched, ruleIdx)
		return
	}
	*unknown = append(*unknown, ruleIdx)
}

func (c *K8sClient) listTracePods(ctx context.Context, ns string) ([]corev1.Pod, IncidentSource, error) {
	return listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: policyTraceMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, ns) },
	})
}

func (c *K8sClient) listTracePolicies(ctx context.Context, ns string) ([]networkingv1.NetworkPolicy, IncidentSource, error) {
	return listIncidentSource(ctx, incidentSourceAdapter[networkingv1.NetworkPolicy]{
		maxItems: policyTraceMaxPolicies,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]networkingv1.NetworkPolicy, string, error) {
			list, err := c.unaryClientset.NetworkingV1().NetworkPolicies(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *networkingv1.NetworkPolicy) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, ns)
		},
	})
}

// TraceNetworkPolicy statically evaluates declared TCP NetworkPolicy ingress
// and egress rules between two Pods without claiming runtime reachability.
func (c *K8sClient) TraceNetworkPolicy(ctx context.Context, req PolicyTraceRequest) (PolicyTraceSnapshot, error) {
	if len(validation.IsDNS1123Label(req.FromNamespace)) != 0 ||
		len(validation.IsDNS1123Subdomain(req.FromPod)) != 0 ||
		len(validation.IsDNS1123Label(req.ToNamespace)) != 0 ||
		len(validation.IsDNS1123Subdomain(req.ToPod)) != 0 ||
		req.Port < 1 || req.Port > 65535 {
		return PolicyTraceSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Valid source/target namespaces, pods, and TCP port (1-65535) are required")
	}

	fromPods, fromPodSrc, err := c.listTracePods(ctx, req.FromNamespace)
	if err != nil {
		return PolicyTraceSnapshot{}, err
	}
	toPods, toPodSrc := fromPods, fromPodSrc
	if req.ToNamespace != req.FromNamespace {
		toPods, toPodSrc, err = c.listTracePods(ctx, req.ToNamespace)
		if err != nil {
			return PolicyTraceSnapshot{}, err
		}
	}
	podSrc := worstIncidentSource(fromPodSrc, toPodSrc)

	nsList, nsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Namespace]{
		maxItems: policyTraceMaxNamespaces,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Namespace, string, error) {
			list, err := c.unaryClientset.CoreV1().Namespaces().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Namespace) (string, bool) {
			if item.Name == "" {
				return "", false
			}
			return item.Name, true
		},
	})
	if err != nil {
		return PolicyTraceSnapshot{}, err
	}

	fromPols, fromPolSrc, err := c.listTracePolicies(ctx, req.FromNamespace)
	if err != nil {
		return PolicyTraceSnapshot{}, err
	}
	toPols, toPolSrc := fromPols, fromPolSrc
	if req.ToNamespace != req.FromNamespace {
		toPols, toPolSrc, err = c.listTracePolicies(ctx, req.ToNamespace)
		if err != nil {
			return PolicyTraceSnapshot{}, err
		}
	}
	polSrc := worstIncidentSource(fromPolSrc, toPolSrc)

	var fromPod, toPod *corev1.Pod
	if fromPodSrc == IncidentSourceOK {
		for i := range fromPods {
			if fromPods[i].Name == req.FromPod {
				fromPod = &fromPods[i]
				break
			}
		}
		if fromPod == nil {
			return PolicyTraceSnapshot{}, telemetryError(http.StatusNotFound, "NOT_FOUND", "Source Pod not found")
		}
	}
	if toPodSrc == IncidentSourceOK {
		for i := range toPods {
			if toPods[i].Name == req.ToPod {
				toPod = &toPods[i]
				break
			}
		}
		if toPod == nil {
			return PolicyTraceSnapshot{}, telemetryError(http.StatusNotFound, "NOT_FOUND", "Target Pod not found")
		}
	}

	nsByName := make(map[string]*corev1.Namespace)
	if nsSrc == IncidentSourceOK {
		for i := range nsList {
			nsByName[nsList[i].Name] = &nsList[i]
		}
	}

	egress := evaluatePolicyDirection(false, fromPod, toPod, toPod, req.Port, fromPolSrc, fromPols, nsSrc, nsByName)
	ingress := evaluatePolicyDirection(true, toPod, fromPod, toPod, req.Port, toPolSrc, toPols, nsSrc, nsByName)

	totalBytes := 0
	if err := addPolicyTraceOutputBytes(&totalBytes, 320+
		estimateJSONStringBytes(req.FromNamespace)+estimateJSONStringBytes(req.FromPod)+
		estimateJSONStringBytes(req.ToNamespace)+estimateJSONStringBytes(req.ToPod)); err != nil {
		return PolicyTraceSnapshot{}, err
	}
	for _, dir := range []*PolicyTraceDirection{&ingress, &egress} {
		for _, p := range dir.Policies {
			cost := 96 + estimateJSONStringBytes(p.Name) + 12*(len(p.MatchedRules)+len(p.UnknownRules))
			if err := addPolicyTraceOutputBytes(&totalBytes, cost); err != nil {
				return PolicyTraceSnapshot{}, err
			}
		}
	}

	return PolicyTraceSnapshot{
		AsOf:          policyTraceNow().UTC().UnixMilli(),
		FromNamespace: req.FromNamespace,
		FromPod:       req.FromPod,
		ToNamespace:   req.ToNamespace,
		ToPod:         req.ToPod,
		Port:          req.Port,
		Sources: PolicyTraceSources{
			Pods:       podSrc,
			Namespaces: nsSrc,
			Policies:   polSrc,
		},
		Ingress: ingress,
		Egress:  egress,
	}, nil
}
