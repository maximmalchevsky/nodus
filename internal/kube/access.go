package kube

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

type AccessSourceStatus string

const (
	AccessSourceOK          AccessSourceStatus = "ok"
	AccessSourceForbidden   AccessSourceStatus = "forbidden"
	AccessSourceUnavailable AccessSourceStatus = "unavailable"
	AccessSourceLimit       AccessSourceStatus = "limit"
)

const (
	accessMaxPages               = 100
	accessMaxRulesPerDirection   = 100
	accessMaxPeersPerRule        = 200
	accessMaxPortsPerRule        = 200
	accessMaxOutputPolicies      = 200
	accessMaxOutputBindings      = 200
	accessMaxRulesPerRole        = 200
	accessMaxValuesPerRuleField  = 100
	accessMaxTotalResolvedGrants = 2000
)

var (
	accessPageLimit         int64 = 500
	accessMaxPods                 = 5000
	accessMaxPolicies             = 500
	accessMaxRoleBindings         = 2000
	accessMaxClusterBind          = 5000
	accessMaxRoles                = 2000
	accessMaxClusterRoles         = 2000
	accessMaxOutputBytes          = 8 * 1024 * 1024
	accessNow                     = time.Now
	errAccessLimit                = errors.New("access source limit exceeded")
	errAccessInvalidPayload       = errors.New("access source payload invalid")
)

type AccessSources struct {
	Policies            AccessSourceStatus `json:"policies"`
	RoleBindings        AccessSourceStatus `json:"roleBindings"`
	ClusterRoleBindings AccessSourceStatus `json:"clusterRoleBindings"`
	Roles               AccessSourceStatus `json:"roles"`
	ClusterRoles        AccessSourceStatus `json:"clusterRoles"`
}

type AccessPod struct {
	Name           string   `json:"name"`
	ServiceAccount string   `json:"serviceAccount"`
	HostNetwork    bool     `json:"hostNetwork"`
	Ingress        []string `json:"ingress"`
	Egress         []string `json:"egress"`
}

type AccessPolicyRule struct {
	Peers []string `json:"peers"`
	Ports []string `json:"ports"`
}

type AccessPolicy struct {
	Name     string             `json:"name"`
	Selector string             `json:"selector"`
	Types    []string           `json:"types"`
	Ingress  []AccessPolicyRule `json:"ingress"`
	Egress   []AccessPolicyRule `json:"egress"`
}

type AccessGrant struct {
	Verbs           []string `json:"verbs"`
	APIGroups       []string `json:"apiGroups"`
	Resources       []string `json:"resources"`
	ResourceNames   []string `json:"resourceNames"`
	NonResourceURLs []string `json:"nonResourceURLs"`
}

type AccessBinding struct {
	Name     string        `json:"name"`
	Kind     string        `json:"kind"`
	RoleKind string        `json:"roleKind"`
	RoleName string        `json:"roleName"`
	Subjects []string      `json:"subjects"`
	Resolved bool          `json:"resolved"`
	Rules    []AccessGrant `json:"rules"`
}

type AccessSnapshot struct {
	Namespace string          `json:"namespace"`
	AsOf      int64           `json:"asOf"`
	Pods      []AccessPod     `json:"pods"`
	Policies  []AccessPolicy  `json:"policies"`
	Bindings  []AccessBinding `json:"bindings"`
	Sources   AccessSources   `json:"sources"`
}

type accessPodInfo struct {
	name           string
	serviceAccount string
	hostNetwork    bool
	labels         labels.Set
	ingressSet     map[string]struct{}
	egressSet      map[string]struct{}
}

func classifyOptionalAccessErr(err error) (AccessSourceStatus, error) {
	if errors.Is(err, context.Canceled) {
		return "", err
	}
	if errors.Is(err, errAccessLimit) {
		return AccessSourceLimit, nil
	}
	if apierrors.IsForbidden(err) {
		return AccessSourceForbidden, nil
	}
	return AccessSourceUnavailable, nil
}

func (c *K8sClient) listAccessPods(ctx context.Context, namespace string) ([]accessPodInfo, map[string]struct{}, error) {
	pods := make([]accessPodInfo, 0)
	usedSAs := make(map[string]struct{})
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	totalPods := 0
	cont := ""
	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		list, err := c.unaryClientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			return nil, nil, err
		}
		if totalPods+len(list.Items) > accessMaxPods {
			return nil, nil, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Namespace pod count exceeds the access summary limit")
		}
		for i := range list.Items {
			pod := &list.Items[i]
			if pod.Name == "" || (pod.Namespace != "" && pod.Namespace != namespace) {
				return nil, nil, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes returned a pod with invalid identity")
			}
			if _, dup := seenNames[pod.Name]; dup {
				return nil, nil, telemetryError(http.StatusConflict, "RESOURCE_CHANGED", "Pod inventory changed during pagination; retry")
			}
			seenNames[pod.Name] = struct{}{}
			totalPods++
			if isTerminalPod(pod) {
				continue
			}
			sa := pod.Spec.ServiceAccountName
			if sa == "" {
				sa = pod.Spec.DeprecatedServiceAccount
			}
			if sa == "" {
				sa = "default"
			}
			usedSAs[sa] = struct{}{}
			var lbls labels.Set
			if len(pod.Labels) > 0 {
				lbls = make(labels.Set, len(pod.Labels))
				for k, v := range pod.Labels {
					lbls[k] = v
				}
			}
			pods = append(pods, accessPodInfo{
				name:           pod.Name,
				serviceAccount: sa,
				hostNetwork:    pod.Spec.HostNetwork,
				labels:         lbls,
				ingressSet:     make(map[string]struct{}),
				egressSet:      make(map[string]struct{}),
			})
		}
		if list.Continue == "" {
			return pods, usedSAs, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, nil, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Kubernetes returned a repeated pagination token")
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, nil, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Namespace pod inventory exceeded pagination limit")
}

type parsedNetworkPolicy struct {
	policy     AccessPolicy
	selector   labels.Selector
	hasIngress bool
	hasEgress  bool
}

func formatLabelSelectorExpr(sel labels.Selector) string {
	if sel.Empty() {
		return "*"
	}
	return sel.String()
}

func formatNetworkPolicyPeer(namespace string, peer networkingv1.NetworkPolicyPeer) (string, error) {
	if peer.IPBlock != nil {
		if peer.PodSelector != nil || peer.NamespaceSelector != nil {
			return "", errAccessInvalidPayload
		}
		if _, err := netip.ParsePrefix(peer.IPBlock.CIDR); err != nil {
			return "", errAccessInvalidPayload
		}
		if len(peer.IPBlock.Except) == 0 {
			return "ip:" + peer.IPBlock.CIDR, nil
		}
		excepts := make([]string, 0, len(peer.IPBlock.Except))
		for _, ex := range peer.IPBlock.Except {
			if _, err := netip.ParsePrefix(ex); err != nil {
				return "", errAccessInvalidPayload
			}
			excepts = append(excepts, ex)
		}
		return "ip:" + peer.IPBlock.CIDR + " except " + strings.Join(excepts, ", "), nil
	}
	if peer.NamespaceSelector == nil && peer.PodSelector == nil {
		return "", errAccessInvalidPayload
	}
	if peer.NamespaceSelector != nil && peer.PodSelector != nil {
		nsSel, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
		if err != nil {
			return "", errAccessInvalidPayload
		}
		podSel, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
		if err != nil {
			return "", errAccessInvalidPayload
		}
		return "ns:" + formatLabelSelectorExpr(nsSel) + " AND pod:" + formatLabelSelectorExpr(podSel), nil
	}
	if peer.NamespaceSelector != nil {
		nsSel, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
		if err != nil {
			return "", errAccessInvalidPayload
		}
		return "ns:" + formatLabelSelectorExpr(nsSel), nil
	}
	podSel, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
	if err != nil {
		return "", errAccessInvalidPayload
	}
	return "ns:" + namespace + " AND pod:" + formatLabelSelectorExpr(podSel), nil
}

func formatNetworkPolicyPort(port networkingv1.NetworkPolicyPort) (string, error) {
	proto := string(corev1.ProtocolTCP)
	if port.Protocol != nil && *port.Protocol != "" {
		switch *port.Protocol {
		case corev1.ProtocolTCP, corev1.ProtocolUDP, corev1.ProtocolSCTP:
			proto = string(*port.Protocol)
		default:
			return "", errAccessInvalidPayload
		}
	}
	if port.Port == nil {
		if port.EndPort != nil {
			return "", errAccessInvalidPayload
		}
		return proto + "/any", nil
	}
	if port.Port.Type == intstr.String {
		if port.EndPort != nil || port.Port.StrVal == "" {
			return "", errAccessInvalidPayload
		}
		return proto + "/" + port.Port.StrVal, nil
	}
	if port.Port.IntVal < 1 || port.Port.IntVal > 65535 {
		return "", errAccessInvalidPayload
	}
	if port.EndPort != nil {
		if *port.EndPort < port.Port.IntVal || *port.EndPort > 65535 {
			return "", errAccessInvalidPayload
		}
		if *port.EndPort > port.Port.IntVal {
			return proto + "/" + strconv.Itoa(int(port.Port.IntVal)) + "-" + strconv.Itoa(int(*port.EndPort)), nil
		}
	}
	return proto + "/" + strconv.Itoa(int(port.Port.IntVal)), nil
}

func convertNetworkPolicyRule(namespace string, rawPeers []networkingv1.NetworkPolicyPeer, rawPorts []networkingv1.NetworkPolicyPort) (AccessPolicyRule, error) {
	if len(rawPeers) > accessMaxPeersPerRule || len(rawPorts) > accessMaxPortsPerRule {
		return AccessPolicyRule{}, errAccessLimit
	}
	peers := make([]string, 0, len(rawPeers))
	for _, p := range rawPeers {
		expr, err := formatNetworkPolicyPeer(namespace, p)
		if err != nil {
			return AccessPolicyRule{}, err
		}
		peers = append(peers, expr)
	}
	ports := make([]string, 0, len(rawPorts))
	for _, p := range rawPorts {
		expr, err := formatNetworkPolicyPort(p)
		if err != nil {
			return AccessPolicyRule{}, err
		}
		ports = append(ports, expr)
	}
	return AccessPolicyRule{Peers: peers, Ports: ports}, nil
}

func parseNetworkPolicy(namespace string, np *networkingv1.NetworkPolicy) (parsedNetworkPolicy, error) {
	if np.Name == "" || (np.Namespace != "" && np.Namespace != namespace) {
		return parsedNetworkPolicy{}, errAccessInvalidPayload
	}
	sel, err := metav1.LabelSelectorAsSelector(&np.Spec.PodSelector)
	if err != nil {
		return parsedNetworkPolicy{}, errAccessInvalidPayload
	}
	var hasIngress, hasEgress bool
	if len(np.Spec.PolicyTypes) == 0 {
		hasIngress = true
		if len(np.Spec.Egress) > 0 {
			hasEgress = true
		}
	} else {
		for _, pt := range np.Spec.PolicyTypes {
			switch pt {
			case networkingv1.PolicyTypeIngress:
				hasIngress = true
			case networkingv1.PolicyTypeEgress:
				hasEgress = true
			default:
				return parsedNetworkPolicy{}, errAccessInvalidPayload
			}
		}
	}
	typesList := make([]string, 0, 2)
	if hasIngress {
		typesList = append(typesList, string(networkingv1.PolicyTypeIngress))
	}
	if hasEgress {
		typesList = append(typesList, string(networkingv1.PolicyTypeEgress))
	}
	ingressRules := make([]AccessPolicyRule, 0)
	if hasIngress {
		if len(np.Spec.Ingress) > accessMaxRulesPerDirection {
			return parsedNetworkPolicy{}, errAccessLimit
		}
		ingressRules = make([]AccessPolicyRule, 0, len(np.Spec.Ingress))
		for _, r := range np.Spec.Ingress {
			rule, err := convertNetworkPolicyRule(namespace, r.From, r.Ports)
			if err != nil {
				return parsedNetworkPolicy{}, err
			}
			ingressRules = append(ingressRules, rule)
		}
	}
	egressRules := make([]AccessPolicyRule, 0)
	if hasEgress {
		if len(np.Spec.Egress) > accessMaxRulesPerDirection {
			return parsedNetworkPolicy{}, errAccessLimit
		}
		egressRules = make([]AccessPolicyRule, 0, len(np.Spec.Egress))
		for _, r := range np.Spec.Egress {
			rule, err := convertNetworkPolicyRule(namespace, r.To, r.Ports)
			if err != nil {
				return parsedNetworkPolicy{}, err
			}
			egressRules = append(egressRules, rule)
		}
	}
	selText := sel.String()
	if sel.Empty() {
		selText = "all pods"
	}
	return parsedNetworkPolicy{
		policy: AccessPolicy{
			Name:     np.Name,
			Selector: selText,
			Types:    typesList,
			Ingress:  ingressRules,
			Egress:   egressRules,
		},
		selector:   sel,
		hasIngress: hasIngress,
		hasEgress:  hasEgress,
	}, nil
}

func (c *K8sClient) listAccessPolicies(ctx context.Context, namespace string) ([]parsedNetworkPolicy, AccessSourceStatus, error) {
	parsed := make([]parsedNetworkPolicy, 0)
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	total := 0
	cont := ""
	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, status, cerr
		}
		list, err := c.unaryClientset.NetworkingV1().NetworkPolicies(namespace).List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, status, cerr
		}
		if total+len(list.Items) > accessMaxPolicies || total+len(list.Items) > accessMaxOutputPolicies {
			return nil, AccessSourceLimit, nil
		}
		for i := range list.Items {
			np := &list.Items[i]
			p, err := parseNetworkPolicy(namespace, np)
			if err != nil {
				status, cerr := classifyOptionalAccessErr(err)
				return nil, status, cerr
			}
			if _, dup := seenNames[p.policy.Name]; dup {
				return nil, AccessSourceUnavailable, nil
			}
			seenNames[p.policy.Name] = struct{}{}
			parsed = append(parsed, p)
			total++
		}
		if list.Continue == "" {
			return parsed, AccessSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, AccessSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, AccessSourceLimit, nil
}

func matchedServiceAccounts(namespace string, isRoleBinding bool, subjects []rbacv1.Subject, usedSAs map[string]struct{}) []string {
	if len(usedSAs) == 0 || len(subjects) == 0 {
		return nil
	}
	matched := make(map[string]struct{})
	userPrefix := "system:serviceaccount:" + namespace + ":"
	nsGroup := "system:serviceaccounts:" + namespace

	for _, subj := range subjects {
		switch subj.Kind {
		case rbacv1.ServiceAccountKind:
			if subj.APIGroup != "" || subj.Name == "" {
				continue
			}
			subjNS := subj.Namespace
			if subjNS == "" && isRoleBinding {
				subjNS = namespace
			}
			if subjNS == namespace {
				if _, ok := usedSAs[subj.Name]; ok {
					matched[subj.Name] = struct{}{}
				}
			}
		case rbacv1.UserKind:
			if (subj.APIGroup != "" && subj.APIGroup != rbacv1.GroupName) || subj.Namespace != "" {
				continue
			}
			if saName, ok := strings.CutPrefix(subj.Name, userPrefix); ok && saName != "" {
				if _, used := usedSAs[saName]; used {
					matched[saName] = struct{}{}
				}
			}
		case rbacv1.GroupKind:
			if (subj.APIGroup != "" && subj.APIGroup != rbacv1.GroupName) || subj.Namespace != "" {
				continue
			}
			if subj.Name == "system:authenticated" || subj.Name == "system:serviceaccounts" || subj.Name == nsGroup {
				for sa := range usedSAs {
					matched[sa] = struct{}{}
				}
			}
		}
	}
	if len(matched) == 0 {
		return nil
	}
	out := make([]string, 0, len(matched))
	for sa := range matched {
		out = append(out, sa)
	}
	slices.Sort(out)
	return out
}

func (c *K8sClient) listAccessRoleBindings(ctx context.Context, namespace string, usedSAs map[string]struct{}) ([]AccessBinding, map[string]struct{}, map[string]struct{}, AccessSourceStatus, error) {
	bindings := make([]AccessBinding, 0)
	refRoles := make(map[string]struct{})
	refClusterRoles := make(map[string]struct{})
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	total := 0
	cont := ""
	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, nil, nil, status, cerr
		}
		list, err := c.unaryClientset.RbacV1().RoleBindings(namespace).List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, nil, nil, status, cerr
		}
		if total+len(list.Items) > accessMaxRoleBindings {
			return nil, nil, nil, AccessSourceLimit, nil
		}
		for i := range list.Items {
			rb := &list.Items[i]
			if rb.Name == "" || (rb.Namespace != "" && rb.Namespace != namespace) {
				return nil, nil, nil, AccessSourceUnavailable, nil
			}
			if _, dup := seenNames[rb.Name]; dup {
				return nil, nil, nil, AccessSourceUnavailable, nil
			}
			seenNames[rb.Name] = struct{}{}
			total++
			if rb.RoleRef.APIGroup != rbacv1.GroupName || rb.RoleRef.Name == "" || (rb.RoleRef.Kind != "Role" && rb.RoleRef.Kind != "ClusterRole") {
				continue
			}
			subjects := matchedServiceAccounts(namespace, true, rb.Subjects, usedSAs)
			if len(subjects) == 0 {
				continue
			}
			if len(bindings) >= accessMaxOutputBindings {
				return nil, nil, nil, AccessSourceLimit, nil
			}
			if rb.RoleRef.Kind == "Role" {
				refRoles[rb.RoleRef.Name] = struct{}{}
			} else {
				refClusterRoles[rb.RoleRef.Name] = struct{}{}
			}
			bindings = append(bindings, AccessBinding{
				Name:     rb.Name,
				Kind:     "RoleBinding",
				RoleKind: rb.RoleRef.Kind,
				RoleName: rb.RoleRef.Name,
				Subjects: subjects,
				Resolved: false,
				Rules:    []AccessGrant{},
			})
		}
		if list.Continue == "" {
			return bindings, refRoles, refClusterRoles, AccessSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, nil, nil, AccessSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, nil, nil, AccessSourceLimit, nil
}

func (c *K8sClient) listAccessClusterRoleBindings(ctx context.Context, namespace string, usedSAs map[string]struct{}) ([]AccessBinding, map[string]struct{}, AccessSourceStatus, error) {
	bindings := make([]AccessBinding, 0)
	refClusterRoles := make(map[string]struct{})
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	total := 0
	cont := ""
	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, nil, status, cerr
		}
		list, err := c.unaryClientset.RbacV1().ClusterRoleBindings().List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, nil, status, cerr
		}
		if total+len(list.Items) > accessMaxClusterBind {
			return nil, nil, AccessSourceLimit, nil
		}
		for i := range list.Items {
			crb := &list.Items[i]
			if crb.Name == "" {
				return nil, nil, AccessSourceUnavailable, nil
			}
			if _, dup := seenNames[crb.Name]; dup {
				return nil, nil, AccessSourceUnavailable, nil
			}
			seenNames[crb.Name] = struct{}{}
			total++
			if crb.RoleRef.APIGroup != rbacv1.GroupName || crb.RoleRef.Name == "" || crb.RoleRef.Kind != "ClusterRole" {
				continue
			}
			subjects := matchedServiceAccounts(namespace, false, crb.Subjects, usedSAs)
			if len(subjects) == 0 {
				continue
			}
			if len(bindings) >= accessMaxOutputBindings {
				return nil, nil, AccessSourceLimit, nil
			}
			refClusterRoles[crb.RoleRef.Name] = struct{}{}
			bindings = append(bindings, AccessBinding{
				Name:     crb.Name,
				Kind:     "ClusterRoleBinding",
				RoleKind: "ClusterRole",
				RoleName: crb.RoleRef.Name,
				Subjects: subjects,
				Resolved: false,
				Rules:    []AccessGrant{},
			})
		}
		if list.Continue == "" {
			return bindings, refClusterRoles, AccessSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, nil, AccessSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, nil, AccessSourceLimit, nil
}

func cloneStringSlice(src []string) ([]string, error) {
	if len(src) > accessMaxValuesPerRuleField {
		return nil, errAccessLimit
	}
	out := make([]string, len(src))
	copy(out, src)
	return out, nil
}

func convertPolicyRules(rules []rbacv1.PolicyRule, allowNonResource bool) ([]AccessGrant, error) {
	if len(rules) > accessMaxRulesPerRole {
		return nil, errAccessLimit
	}
	out := make([]AccessGrant, 0, len(rules))
	for _, r := range rules {
		verbs, err := cloneStringSlice(r.Verbs)
		if err != nil {
			return nil, err
		}
		apiGroups, err := cloneStringSlice(r.APIGroups)
		if err != nil {
			return nil, err
		}
		resources, err := cloneStringSlice(r.Resources)
		if err != nil {
			return nil, err
		}
		resourceNames, err := cloneStringSlice(r.ResourceNames)
		if err != nil {
			return nil, err
		}
		nonResourceURLs := []string{}
		if allowNonResource {
			nonResourceURLs, err = cloneStringSlice(r.NonResourceURLs)
			if err != nil {
				return nil, err
			}
		}
		if !allowNonResource && len(resources) == 0 && len(r.NonResourceURLs) > 0 {
			continue
		}
		out = append(out, AccessGrant{
			Verbs:           verbs,
			APIGroups:       apiGroups,
			Resources:       resources,
			ResourceNames:   resourceNames,
			NonResourceURLs: nonResourceURLs,
		})
	}
	return out, nil
}

func (c *K8sClient) listAccessRoles(ctx context.Context, namespace string, wanted map[string]struct{}) (map[string][]rbacv1.PolicyRule, AccessSourceStatus, error) {
	kept := make(map[string][]rbacv1.PolicyRule, len(wanted))
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	total := 0
	cont := ""
	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, status, cerr
		}
		list, err := c.unaryClientset.RbacV1().Roles(namespace).List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, status, cerr
		}
		if total+len(list.Items) > accessMaxRoles {
			return nil, AccessSourceLimit, nil
		}
		for i := range list.Items {
			role := &list.Items[i]
			if role.Name == "" || (role.Namespace != "" && role.Namespace != namespace) {
				return nil, AccessSourceUnavailable, nil
			}
			if _, dup := seenNames[role.Name]; dup {
				return nil, AccessSourceUnavailable, nil
			}
			seenNames[role.Name] = struct{}{}
			total++
			if _, need := wanted[role.Name]; need {
				if len(role.Rules) > accessMaxRulesPerRole {
					return nil, AccessSourceLimit, nil
				}
				kept[role.Name] = role.Rules
			}
		}
		if list.Continue == "" {
			return kept, AccessSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, AccessSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, AccessSourceLimit, nil
}

func (c *K8sClient) listAccessClusterRoles(ctx context.Context, wanted map[string]struct{}) (map[string][]rbacv1.PolicyRule, AccessSourceStatus, error) {
	kept := make(map[string][]rbacv1.PolicyRule, len(wanted))
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	total := 0
	cont := ""
	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, status, cerr
		}
		list, err := c.unaryClientset.RbacV1().ClusterRoles().List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return nil, status, cerr
		}
		if total+len(list.Items) > accessMaxClusterRoles {
			return nil, AccessSourceLimit, nil
		}
		for i := range list.Items {
			cr := &list.Items[i]
			if cr.Name == "" {
				return nil, AccessSourceUnavailable, nil
			}
			if _, dup := seenNames[cr.Name]; dup {
				return nil, AccessSourceUnavailable, nil
			}
			seenNames[cr.Name] = struct{}{}
			total++
			if _, need := wanted[cr.Name]; need {
				if len(cr.Rules) > accessMaxRulesPerRole {
					return nil, AccessSourceLimit, nil
				}
				kept[cr.Name] = cr.Rules
			}
		}
		if list.Continue == "" {
			return kept, AccessSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, AccessSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return nil, AccessSourceLimit, nil
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func estimateJSONStringBytes(s string) int {
	n := 2 // surrounding quotes
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '"' || b == '\\':
				n += 2
			case b < 0x20 || b == 0x7f || b == '<' || b == '>' || b == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || r == '\u2028' || r == '\u2029' {
			n += 6
		} else {
			n += size
		}
		i += size
	}
	return n
}

func estimateStringSliceBytes(ss []string) int {
	n := 2 // []
	for _, s := range ss {
		n += estimateJSONStringBytes(s) + 1
	}
	return n
}

func estimatePolicyBytes(p AccessPolicy) int {
	n := 64 + estimateJSONStringBytes(p.Name) + estimateJSONStringBytes(p.Selector) + estimateStringSliceBytes(p.Types)
	for _, r := range p.Ingress {
		n += 24 + estimateStringSliceBytes(r.Peers) + estimateStringSliceBytes(r.Ports)
	}
	for _, r := range p.Egress {
		n += 24 + estimateStringSliceBytes(r.Peers) + estimateStringSliceBytes(r.Ports)
	}
	return n
}

func estimateBindingBaseBytes(b AccessBinding) int {
	return 96 + estimateJSONStringBytes(b.Name) + estimateJSONStringBytes(b.Kind) + estimateJSONStringBytes(b.RoleKind) + estimateJSONStringBytes(b.RoleName) + estimateStringSliceBytes(b.Subjects)
}

func estimateGrantsBytes(grants []AccessGrant) int {
	n := 0
	for _, g := range grants {
		n += 88 + estimateStringSliceBytes(g.Verbs) + estimateStringSliceBytes(g.APIGroups) + estimateStringSliceBytes(g.Resources) + estimateStringSliceBytes(g.ResourceNames) + estimateStringSliceBytes(g.NonResourceURLs)
	}
	return n
}

func addAccessOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > accessMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Access snapshot exceeds the response size limit")
	}
	*total += delta
	return nil
}

// GetAccessSnapshot collects a read-only snapshot of NetworkPolicy selection and
// declared RBAC Role/ClusterRole bindings matching non-terminal Pods in a single namespace.
func (c *K8sClient) GetAccessSnapshot(ctx context.Context, namespace string) (AccessSnapshot, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return AccessSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}
	podInfos, usedSAs, err := c.listAccessPods(ctx, namespace)
	if err != nil {
		return AccessSnapshot{}, err
	}

	estimatedBytes := 0
	if err := addAccessOutputBytes(&estimatedBytes, 256+estimateJSONStringBytes(namespace)); err != nil {
		return AccessSnapshot{}, err
	}
	for i := range podInfos {
		p := &podInfos[i]
		if err := addAccessOutputBytes(&estimatedBytes, 80+estimateJSONStringBytes(p.name)+estimateJSONStringBytes(p.serviceAccount)); err != nil {
			return AccessSnapshot{}, err
		}
	}

	sources := AccessSources{
		Policies:            AccessSourceUnavailable,
		RoleBindings:        AccessSourceUnavailable,
		ClusterRoleBindings: AccessSourceUnavailable,
		Roles:               AccessSourceUnavailable,
		ClusterRoles:        AccessSourceUnavailable,
	}

	parsedPolicies, polStatus, err := c.listAccessPolicies(ctx, namespace)
	if err != nil {
		return AccessSnapshot{}, err
	}
	sources.Policies = polStatus

	policiesOut := make([]AccessPolicy, 0, len(parsedPolicies))
	if polStatus == AccessSourceOK {
		for _, pp := range parsedPolicies {
			if err := addAccessOutputBytes(&estimatedBytes, estimatePolicyBytes(pp.policy)); err != nil {
				return AccessSnapshot{}, err
			}
			policiesOut = append(policiesOut, pp.policy)
			matchCost := estimateJSONStringBytes(pp.policy.Name) + 1
			for i := range podInfos {
				if pp.selector.Matches(podInfos[i].labels) {
					if pp.hasIngress {
						if err := addAccessOutputBytes(&estimatedBytes, matchCost); err != nil {
							return AccessSnapshot{}, err
						}
						podInfos[i].ingressSet[pp.policy.Name] = struct{}{}
					}
					if pp.hasEgress {
						if err := addAccessOutputBytes(&estimatedBytes, matchCost); err != nil {
							return AccessSnapshot{}, err
						}
						podInfos[i].egressSet[pp.policy.Name] = struct{}{}
					}
				}
			}
		}
		slices.SortFunc(policiesOut, func(a, b AccessPolicy) int {
			return strings.Compare(a.Name, b.Name)
		})
	}

	rbList, refRoles, refCRFromRB, rbStatus, err := c.listAccessRoleBindings(ctx, namespace, usedSAs)
	if err != nil {
		return AccessSnapshot{}, err
	}
	sources.RoleBindings = rbStatus

	crbList, refCRFromCRB, crbStatus, err := c.listAccessClusterRoleBindings(ctx, namespace, usedSAs)
	if err != nil {
		return AccessSnapshot{}, err
	}
	sources.ClusterRoleBindings = crbStatus

	wantedCR := make(map[string]struct{}, len(refCRFromRB)+len(refCRFromCRB))
	for name := range refCRFromRB {
		wantedCR[name] = struct{}{}
	}
	for name := range refCRFromCRB {
		wantedCR[name] = struct{}{}
	}

	rolesMap, rolesStatus, err := c.listAccessRoles(ctx, namespace, refRoles)
	if err != nil {
		return AccessSnapshot{}, err
	}
	sources.Roles = rolesStatus

	clusterRolesMap, crStatus, err := c.listAccessClusterRoles(ctx, wantedCR)
	if err != nil {
		return AccessSnapshot{}, err
	}
	sources.ClusterRoles = crStatus

	bindingsOut := make([]AccessBinding, 0, len(rbList)+len(crbList))
	if rbStatus == AccessSourceOK {
		bindingsOut = append(bindingsOut, rbList...)
	}
	if crbStatus == AccessSourceOK {
		bindingsOut = append(bindingsOut, crbList...)
	}
	for i := range bindingsOut {
		if err := addAccessOutputBytes(&estimatedBytes, estimateBindingBaseBytes(bindingsOut[i])); err != nil {
			return AccessSnapshot{}, err
		}
	}

	// Convert referenced Role and ClusterRole rules with separate source limit tracking.
	roleGrants := make(map[string][]AccessGrant, len(rolesMap))
	roleGrantBytes := make(map[string]int, len(rolesMap))
	if sources.Roles == AccessSourceOK {
		for name, rules := range rolesMap {
			grants, err := convertPolicyRules(rules, false)
			if err != nil {
				sources.Roles = AccessSourceLimit
				roleGrants = nil
				break
			}
			roleGrants[name] = grants
			roleGrantBytes[name] = estimateGrantsBytes(grants)
		}
	}

	crGrantsForCRB := make(map[string][]AccessGrant, len(clusterRolesMap))
	crGrantsForRB := make(map[string][]AccessGrant, len(clusterRolesMap))
	crGrantBytesCRB := make(map[string]int, len(clusterRolesMap))
	crGrantBytesRB := make(map[string]int, len(clusterRolesMap))
	if sources.ClusterRoles == AccessSourceOK {
		for name, rules := range clusterRolesMap {
			grantsCRB, err := convertPolicyRules(rules, true)
			if err != nil {
				sources.ClusterRoles = AccessSourceLimit
				crGrantsForCRB = nil
				crGrantsForRB = nil
				break
			}
			grantsRB, err := convertPolicyRules(rules, false)
			if err != nil {
				sources.ClusterRoles = AccessSourceLimit
				crGrantsForCRB = nil
				crGrantsForRB = nil
				break
			}
			crGrantsForCRB[name] = grantsCRB
			crGrantsForRB[name] = grantsRB
			crGrantBytesCRB[name] = estimateGrantsBytes(grantsCRB)
			crGrantBytesRB[name] = estimateGrantsBytes(grantsRB)
		}
	}

	totalRoleGrants := 0
	totalCRGrants := 0
	for i := range bindingsOut {
		b := &bindingsOut[i]
		b.Resolved = false
		b.Rules = []AccessGrant{}
		if b.RoleKind == "Role" && sources.Roles == AccessSourceOK {
			if grants, ok := roleGrants[b.RoleName]; ok {
				totalRoleGrants += len(grants)
				if totalRoleGrants > accessMaxTotalResolvedGrants {
					sources.Roles = AccessSourceLimit
					continue
				}
				if err := addAccessOutputBytes(&estimatedBytes, roleGrantBytes[b.RoleName]); err != nil {
					return AccessSnapshot{}, err
				}
				b.Resolved = true
				b.Rules = grants
			}
		} else if b.RoleKind == "ClusterRole" && sources.ClusterRoles == AccessSourceOK {
			var grants []AccessGrant
			var grantBytes int
			var ok bool
			if b.Kind == "RoleBinding" {
				grants, ok = crGrantsForRB[b.RoleName]
				grantBytes = crGrantBytesRB[b.RoleName]
			} else {
				grants, ok = crGrantsForCRB[b.RoleName]
				grantBytes = crGrantBytesCRB[b.RoleName]
			}
			if ok {
				totalCRGrants += len(grants)
				if totalCRGrants > accessMaxTotalResolvedGrants {
					sources.ClusterRoles = AccessSourceLimit
					continue
				}
				if err := addAccessOutputBytes(&estimatedBytes, grantBytes); err != nil {
					return AccessSnapshot{}, err
				}
				b.Resolved = true
				b.Rules = grants
			}
		}
	}
	// Ensure no partial resolution remains if a source hit the total output grants cap mid-loop.
	if sources.Roles != AccessSourceOK || sources.ClusterRoles != AccessSourceOK {
		for i := range bindingsOut {
			b := &bindingsOut[i]
			if (b.RoleKind == "Role" && sources.Roles != AccessSourceOK) ||
				(b.RoleKind == "ClusterRole" && sources.ClusterRoles != AccessSourceOK) {
				b.Resolved = false
				b.Rules = []AccessGrant{}
			}
		}
	}
	slices.SortFunc(bindingsOut, func(a, b AccessBinding) int {
		if cmp := strings.Compare(a.Kind, b.Kind); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	podsOut := make([]AccessPod, 0, len(podInfos))
	for i := range podInfos {
		p := &podInfos[i]
		podsOut = append(podsOut, AccessPod{
			Name:           p.name,
			ServiceAccount: p.serviceAccount,
			HostNetwork:    p.hostNetwork,
			Ingress:        sortedKeys(p.ingressSet),
			Egress:         sortedKeys(p.egressSet),
		})
	}
	slices.SortFunc(podsOut, func(a, b AccessPod) int {
		return strings.Compare(a.Name, b.Name)
	})

	return AccessSnapshot{
		Namespace: namespace,
		AsOf:      accessNow().UTC().UnixMilli(),
		Pods:      podsOut,
		Policies:  policiesOut,
		Bindings:  bindingsOut,
		Sources:   sources,
	}, nil
}
