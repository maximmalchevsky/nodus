package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"unicode"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	rbacExplorerMaxUserGroupLen = 512
	rbacSAUserPrefix            = "system:serviceaccount:"
	rbacGroupAuthenticated      = "system:authenticated"
	rbacGroupAllServiceAccounts = "system:serviceaccounts"
	rbacGroupNSPrefix           = "system:serviceaccounts:"
)

var rbacExplorerMaxOutputBindings = accessMaxOutputBindings

// RBACSourceStatus describes the outcome of reading one RBAC source for the explorer.
type RBACSourceStatus string

const (
	RBACSourceOK          RBACSourceStatus = "ok"
	RBACSourceForbidden   RBACSourceStatus = "forbidden"
	RBACSourceUnavailable RBACSourceStatus = "unavailable"
	RBACSourceLimit       RBACSourceStatus = "limit"
	RBACSourceSkipped     RBACSourceStatus = "skipped"
)

// RBACMatchReason explains why a binding matched the queried identity.
type RBACMatchReason string

const (
	RBACMatchDirect       RBACMatchReason = "direct"
	RBACMatchUserAlias    RBACMatchReason = "user-alias"
	RBACMatchSAAlias      RBACMatchReason = "sa-alias"
	RBACMatchBuiltinGroup RBACMatchReason = "builtin-group"
)

// RBACResolutionStatus describes whether a binding's referenced role was resolved.
type RBACResolutionStatus string

const (
	RBACResolutionOK          RBACResolutionStatus = "resolved"
	RBACResolutionMissing     RBACResolutionStatus = "missing"
	RBACResolutionForbidden   RBACResolutionStatus = "forbidden"
	RBACResolutionUnavailable RBACResolutionStatus = "unavailable"
	RBACResolutionLimit       RBACResolutionStatus = "limit"
)

// RBACExplorerQuery defines the validated parameters for an RBAC subject projection.
type RBACExplorerQuery struct {
	Namespace        string
	Kind             string
	Name             string
	SubjectNamespace string
}

// RBACSubjectAlias represents the canonical ServiceAccount parsed from a User alias.
type RBACSubjectAlias struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// RBACExplorerSubject describes the exact queried identity and any built-in SA group expansion.
type RBACExplorerSubject struct {
	Kind          string            `json:"kind"`
	Name          string            `json:"name"`
	Namespace     string            `json:"namespace,omitempty"`
	Alias         *RBACSubjectAlias `json:"alias,omitempty"`
	BuiltinGroups []string          `json:"builtinGroups"`
}

// RBACMatchedVia records only the matching subject entry without exposing other identities on a binding.
type RBACMatchedVia struct {
	Kind      string          `json:"kind"`
	Name      string          `json:"name"`
	Namespace string          `json:"namespace,omitempty"`
	Reason    RBACMatchReason `json:"reason"`
}

// RBACExplorerRule is a single projected policy rule from a resolved Role or ClusterRole.
type RBACExplorerRule struct {
	Verbs           []string `json:"verbs"`
	APIGroups       []string `json:"apiGroups"`
	Resources       []string `json:"resources"`
	Subresources    []string `json:"subresources"`
	ResourceNames   []string `json:"resourceNames"`
	NonResourceURLs []string `json:"nonResourceURLs"`
	HasWildcard     bool     `json:"hasWildcard"`
}

// RBACExplorerBinding describes a single RoleBinding or ClusterRoleBinding matching the subject.
type RBACExplorerBinding struct {
	Name                    string               `json:"name"`
	Kind                    string               `json:"kind"`
	Scope                   string               `json:"scope"`
	Namespace               string               `json:"namespace,omitempty"`
	RoleKind                string               `json:"roleKind"`
	RoleName                string               `json:"roleName"`
	MatchedVia              []RBACMatchedVia     `json:"matchedVia"`
	Resolved                bool                 `json:"resolved"`
	ResolutionStatus        RBACResolutionStatus `json:"resolutionStatus"`
	HasWildcard             bool                 `json:"hasWildcard"`
	IgnoredNonResourceRules int                  `json:"ignoredNonResourceRules,omitempty"`
	Rules                   []RBACExplorerRule   `json:"rules"`
}

// RBACExplorerSources reports per-resource read status for the RBAC projection.
type RBACExplorerSources struct {
	RoleBindings        RBACSourceStatus `json:"roleBindings"`
	ClusterRoleBindings RBACSourceStatus `json:"clusterRoleBindings"`
	Roles               RBACSourceStatus `json:"roles"`
	ClusterRoles        RBACSourceStatus `json:"clusterRoles"`
}

// RBACExplorerSnapshot is the bounded, read-only local RBAC projection for one exact identity.
type RBACExplorerSnapshot struct {
	Namespace       string                `json:"namespace"`
	AsOf            int64                 `json:"asOf"`
	Subject         RBACExplorerSubject   `json:"subject"`
	Bindings        []RBACExplorerBinding `json:"bindings"`
	Sources         RBACExplorerSources   `json:"sources"`
	Truncated       bool                  `json:"truncated"`
	HasWildcard     bool                  `json:"hasWildcard"`
	SkippedRoleRefs int                   `json:"skippedRoleRefs"`
	Disclaimers     []string              `json:"disclaimers"`
}

func hasControlOrOuterSpace(s string) bool {
	if s == "" || s != strings.TrimSpace(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func parseServiceAccountUserAlias(name string) (ns string, sa string, ok bool) {
	rest, found := strings.CutPrefix(name, rbacSAUserPrefix)
	if !found {
		return "", "", false
	}
	nsPart, saPart, found := strings.Cut(rest, ":")
	if !found || strings.Contains(saPart, ":") {
		return "", "", false
	}
	if len(validation.IsDNS1123Label(nsPart)) != 0 || len(validation.IsDNS1123Subdomain(saPart)) != 0 {
		return "", "", false
	}
	return nsPart, saPart, true
}

func builtinServiceAccountGroups(namespace string) []string {
	return []string{
		rbacGroupAuthenticated,
		rbacGroupAllServiceAccounts,
		rbacGroupNSPrefix + namespace,
	}
}

// ValidateRBACExplorerQuery validates query parameters and returns the normalized exact subject.
func ValidateRBACExplorerQuery(q RBACExplorerQuery) (RBACExplorerSubject, error) {
	if len(validation.IsDNS1123Label(q.Namespace)) != 0 {
		return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}

	switch q.Kind {
	case rbacv1.ServiceAccountKind:
		if hasControlOrOuterSpace(q.Name) || len(validation.IsDNS1123Subdomain(q.Name)) != 0 {
			return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A valid ServiceAccount name is required")
		}
		subjNS := q.SubjectNamespace
		if subjNS == "" {
			subjNS = q.Namespace
		} else if len(validation.IsDNS1123Label(subjNS)) != 0 {
			return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "subjectNamespace must be a valid DNS-1123 label")
		}
		return RBACExplorerSubject{
			Kind:          rbacv1.ServiceAccountKind,
			Name:          q.Name,
			Namespace:     subjNS,
			BuiltinGroups: builtinServiceAccountGroups(subjNS),
		}, nil

	case rbacv1.UserKind:
		if q.SubjectNamespace != "" {
			return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "subjectNamespace is only allowed for ServiceAccount subjects")
		}
		if hasControlOrOuterSpace(q.Name) || len(q.Name) > rbacExplorerMaxUserGroupLen {
			return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A valid exact User name is required")
		}
		subj := RBACExplorerSubject{
			Kind:          rbacv1.UserKind,
			Name:          q.Name,
			BuiltinGroups: []string{},
		}
		if saNS, saName, ok := parseServiceAccountUserAlias(q.Name); ok {
			subj.Alias = &RBACSubjectAlias{
				Kind:      rbacv1.ServiceAccountKind,
				Name:      saName,
				Namespace: saNS,
			}
			subj.BuiltinGroups = builtinServiceAccountGroups(saNS)
		}
		return subj, nil

	case rbacv1.GroupKind:
		if q.SubjectNamespace != "" {
			return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "subjectNamespace is only allowed for ServiceAccount subjects")
		}
		if hasControlOrOuterSpace(q.Name) || len(q.Name) > rbacExplorerMaxUserGroupLen {
			return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A valid exact Group name is required")
		}
		return RBACExplorerSubject{
			Kind:          rbacv1.GroupKind,
			Name:          q.Name,
			BuiltinGroups: []string{},
		}, nil

	default:
		return RBACExplorerSubject{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "kind must be User, Group, or ServiceAccount")
	}
}

func isRBACUserOrGroupAPIGroup(apiGroup string) bool {
	return apiGroup == "" || apiGroup == rbacv1.GroupName
}

func matchRBACExplorerSubjects(targetNamespace string, isRoleBinding bool, subject RBACExplorerSubject, subjects []rbacv1.Subject) []RBACMatchedVia {
	if len(subjects) == 0 {
		return nil
	}
	matched := make(map[RBACMatchedVia]struct{})

	matchBuiltinGroup := func(name string, builtinGroups []string) bool {
		return slices.Contains(builtinGroups, name)
	}

	addMatch := func(m RBACMatchedVia) {
		matched[m] = struct{}{}
	}

	for _, subj := range subjects {
		switch subject.Kind {
		case rbacv1.ServiceAccountKind:
			switch subj.Kind {
			case rbacv1.ServiceAccountKind:
				if subj.APIGroup != "" || subj.Name != subject.Name {
					continue
				}
				subjNS := subj.Namespace
				if subjNS == "" && isRoleBinding {
					subjNS = targetNamespace
				}
				if subjNS == subject.Namespace {
					addMatch(RBACMatchedVia{
						Kind:      rbacv1.ServiceAccountKind,
						Name:      subj.Name,
						Namespace: subjNS,
						Reason:    RBACMatchDirect,
					})
				}
			case rbacv1.UserKind:
				if !isRBACUserOrGroupAPIGroup(subj.APIGroup) || subj.Namespace != "" {
					continue
				}
				alias := rbacSAUserPrefix + subject.Namespace + ":" + subject.Name
				if subj.Name == alias {
					addMatch(RBACMatchedVia{
						Kind:   rbacv1.UserKind,
						Name:   subj.Name,
						Reason: RBACMatchUserAlias,
					})
				}
			case rbacv1.GroupKind:
				if !isRBACUserOrGroupAPIGroup(subj.APIGroup) || subj.Namespace != "" {
					continue
				}
				if matchBuiltinGroup(subj.Name, subject.BuiltinGroups) {
					addMatch(RBACMatchedVia{
						Kind:   rbacv1.GroupKind,
						Name:   subj.Name,
						Reason: RBACMatchBuiltinGroup,
					})
				}
			}

		case rbacv1.UserKind:
			switch subj.Kind {
			case rbacv1.UserKind:
				if isRBACUserOrGroupAPIGroup(subj.APIGroup) && subj.Namespace == "" && subj.Name == subject.Name {
					addMatch(RBACMatchedVia{
						Kind:   rbacv1.UserKind,
						Name:   subj.Name,
						Reason: RBACMatchDirect,
					})
				}
			case rbacv1.ServiceAccountKind:
				if subject.Alias == nil || subj.APIGroup != "" || subj.Name != subject.Alias.Name {
					continue
				}
				subjNS := subj.Namespace
				if subjNS == "" && isRoleBinding {
					subjNS = targetNamespace
				}
				if subjNS == subject.Alias.Namespace {
					addMatch(RBACMatchedVia{
						Kind:      rbacv1.ServiceAccountKind,
						Name:      subj.Name,
						Namespace: subjNS,
						Reason:    RBACMatchSAAlias,
					})
				}
			case rbacv1.GroupKind:
				if subject.Alias == nil || !isRBACUserOrGroupAPIGroup(subj.APIGroup) || subj.Namespace != "" {
					continue
				}
				if matchBuiltinGroup(subj.Name, subject.BuiltinGroups) {
					addMatch(RBACMatchedVia{
						Kind:   rbacv1.GroupKind,
						Name:   subj.Name,
						Reason: RBACMatchBuiltinGroup,
					})
				}
			}

		case rbacv1.GroupKind:
			if subj.Kind == rbacv1.GroupKind && isRBACUserOrGroupAPIGroup(subj.APIGroup) && subj.Namespace == "" && subj.Name == subject.Name {
				addMatch(RBACMatchedVia{
					Kind:   rbacv1.GroupKind,
					Name:   subj.Name,
					Reason: RBACMatchDirect,
				})
			}
		}
	}

	if len(matched) == 0 {
		return nil
	}
	out := make([]RBACMatchedVia, 0, len(matched))
	for m := range matched {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b RBACMatchedVia) int {
		if c := strings.Compare(string(a.Reason), string(b.Reason)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func isWildcardResourceValue(res string) bool {
	if res == "*" {
		return true
	}
	if main, sub, ok := strings.Cut(res, "/"); ok {
		return main == "*" || sub == "*"
	}
	return false
}

func convertRBACExplorerRules(rules []rbacv1.PolicyRule, allowNonResource bool) ([]RBACExplorerRule, int, bool, error) {
	if len(rules) > accessMaxRulesPerRole {
		return nil, 0, false, errAccessLimit
	}
	out := make([]RBACExplorerRule, 0, len(rules))
	ignoredNonResource := 0
	anyWildcard := false

	for _, r := range rules {
		verbs, err := cloneStringSlice(r.Verbs)
		if err != nil {
			return nil, 0, false, err
		}
		apiGroups, err := cloneStringSlice(r.APIGroups)
		if err != nil {
			return nil, 0, false, err
		}
		resources, err := cloneStringSlice(r.Resources)
		if err != nil {
			return nil, 0, false, err
		}
		resourceNames, err := cloneStringSlice(r.ResourceNames)
		if err != nil {
			return nil, 0, false, err
		}

		nonResourceURLs := []string{}
		if allowNonResource {
			nonResourceURLs, err = cloneStringSlice(r.NonResourceURLs)
			if err != nil {
				return nil, 0, false, err
			}
		} else if len(r.NonResourceURLs) > 0 {
			ignoredNonResource++
			if len(resources) == 0 {
				continue
			}
		}

		subresources := make([]string, 0)
		hasWildcard := false
		for _, v := range verbs {
			if v == "*" {
				hasWildcard = true
			}
		}
		for _, g := range apiGroups {
			if g == "*" {
				hasWildcard = true
			}
		}
		for _, res := range resources {
			if strings.Contains(res, "/") {
				subresources = append(subresources, res)
			}
			if isWildcardResourceValue(res) {
				hasWildcard = true
			}
		}
		for _, u := range nonResourceURLs {
			if strings.Contains(u, "*") {
				hasWildcard = true
			}
		}
		if hasWildcard {
			anyWildcard = true
		}

		out = append(out, RBACExplorerRule{
			Verbs:           verbs,
			APIGroups:       apiGroups,
			Resources:       resources,
			Subresources:    subresources,
			ResourceNames:   resourceNames,
			NonResourceURLs: nonResourceURLs,
			HasWildcard:     hasWildcard,
		})
	}
	return out, ignoredNonResource, anyWildcard, nil
}

func estimateRBACExplorerBindingBaseBytes(b RBACExplorerBinding) int {
	n := 128 + estimateJSONStringBytes(b.Name) + estimateJSONStringBytes(b.Kind) + estimateJSONStringBytes(b.Scope) +
		estimateJSONStringBytes(b.Namespace) + estimateJSONStringBytes(b.RoleKind) + estimateJSONStringBytes(b.RoleName)
	for _, m := range b.MatchedVia {
		n += 48 + estimateJSONStringBytes(m.Kind) + estimateJSONStringBytes(m.Name) + estimateJSONStringBytes(m.Namespace) + estimateJSONStringBytes(string(m.Reason))
	}
	return n
}

func estimateRBACExplorerRulesBytes(rules []RBACExplorerRule) int {
	n := 0
	for _, r := range rules {
		n += 96 + estimateStringSliceBytes(r.Verbs) + estimateStringSliceBytes(r.APIGroups) +
			estimateStringSliceBytes(r.Resources) + estimateStringSliceBytes(r.Subresources) +
			estimateStringSliceBytes(r.ResourceNames) + estimateStringSliceBytes(r.NonResourceURLs)
	}
	return n
}

func toRBACSourceStatus(status AccessSourceStatus) RBACSourceStatus {
	switch status {
	case AccessSourceOK:
		return RBACSourceOK
	case AccessSourceForbidden:
		return RBACSourceForbidden
	case AccessSourceLimit:
		return RBACSourceLimit
	default:
		return RBACSourceUnavailable
	}
}

func toRBACResolutionStatus(status RBACSourceStatus) RBACResolutionStatus {
	switch status {
	case RBACSourceForbidden:
		return RBACResolutionForbidden
	case RBACSourceLimit:
		return RBACResolutionLimit
	case RBACSourceOK:
		return RBACResolutionMissing
	default:
		return RBACResolutionUnavailable
	}
}

func (c *K8sClient) listRBACExplorerRoleBindings(
	ctx context.Context,
	namespace string,
	subject RBACExplorerSubject,
) ([]RBACExplorerBinding, map[string]struct{}, map[string]struct{}, int, RBACSourceStatus, error) {
	bindings := make([]RBACExplorerBinding, 0)
	refRoles := make(map[string]struct{})
	refClusterRoles := make(map[string]struct{})
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	skippedRoleRefs := 0
	total := 0
	cont := ""

	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return bindings, refRoles, refClusterRoles, skippedRoleRefs, toRBACSourceStatus(status), cerr
		}
		list, err := c.unaryClientset.RbacV1().RoleBindings(namespace).List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return bindings, refRoles, refClusterRoles, skippedRoleRefs, toRBACSourceStatus(status), cerr
		}
		if total+len(list.Items) > accessMaxRoleBindings {
			return bindings, refRoles, refClusterRoles, skippedRoleRefs, RBACSourceLimit, nil
		}
		for i := range list.Items {
			rb := &list.Items[i]
			if rb.Name == "" || (rb.Namespace != "" && rb.Namespace != namespace) {
				return nil, nil, nil, skippedRoleRefs, RBACSourceUnavailable, nil
			}
			if _, dup := seenNames[rb.Name]; dup {
				return nil, nil, nil, skippedRoleRefs, RBACSourceUnavailable, nil
			}
			seenNames[rb.Name] = struct{}{}
			total++

			matched := matchRBACExplorerSubjects(namespace, true, subject, rb.Subjects)
			if len(matched) == 0 {
				continue
			}
			if rb.RoleRef.APIGroup != rbacv1.GroupName || rb.RoleRef.Name == "" || (rb.RoleRef.Kind != "Role" && rb.RoleRef.Kind != "ClusterRole") {
				skippedRoleRefs++
				continue
			}
			if len(bindings) >= rbacExplorerMaxOutputBindings {
				return bindings, refRoles, refClusterRoles, skippedRoleRefs, RBACSourceLimit, nil
			}
			if rb.RoleRef.Kind == "Role" {
				refRoles[rb.RoleRef.Name] = struct{}{}
			} else {
				refClusterRoles[rb.RoleRef.Name] = struct{}{}
			}
			bindings = append(bindings, RBACExplorerBinding{
				Name:             rb.Name,
				Kind:             "RoleBinding",
				Scope:            "namespace",
				Namespace:        namespace,
				RoleKind:         rb.RoleRef.Kind,
				RoleName:         rb.RoleRef.Name,
				MatchedVia:       matched,
				Resolved:         false,
				ResolutionStatus: RBACResolutionMissing,
				Rules:            []RBACExplorerRule{},
			})
		}
		if list.Continue == "" {
			return bindings, refRoles, refClusterRoles, skippedRoleRefs, RBACSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, nil, nil, skippedRoleRefs, RBACSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return bindings, refRoles, refClusterRoles, skippedRoleRefs, RBACSourceLimit, nil
}

func (c *K8sClient) listRBACExplorerClusterRoleBindings(
	ctx context.Context,
	targetNamespace string,
	subject RBACExplorerSubject,
) ([]RBACExplorerBinding, map[string]struct{}, int, RBACSourceStatus, error) {
	bindings := make([]RBACExplorerBinding, 0)
	refClusterRoles := make(map[string]struct{})
	seenNames := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	skippedRoleRefs := 0
	total := 0
	cont := ""

	for page := 0; page < accessMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return bindings, refClusterRoles, skippedRoleRefs, toRBACSourceStatus(status), cerr
		}
		list, err := c.unaryClientset.RbacV1().ClusterRoleBindings().List(ctx, metav1.ListOptions{
			Limit:    accessPageLimit,
			Continue: cont,
		})
		if err != nil {
			status, cerr := classifyOptionalAccessErr(err)
			return bindings, refClusterRoles, skippedRoleRefs, toRBACSourceStatus(status), cerr
		}
		if total+len(list.Items) > accessMaxClusterBind {
			return bindings, refClusterRoles, skippedRoleRefs, RBACSourceLimit, nil
		}
		for i := range list.Items {
			crb := &list.Items[i]
			if crb.Name == "" {
				return nil, nil, skippedRoleRefs, RBACSourceUnavailable, nil
			}
			if _, dup := seenNames[crb.Name]; dup {
				return nil, nil, skippedRoleRefs, RBACSourceUnavailable, nil
			}
			seenNames[crb.Name] = struct{}{}
			total++

			matched := matchRBACExplorerSubjects(targetNamespace, false, subject, crb.Subjects)
			if len(matched) == 0 {
				continue
			}
			if crb.RoleRef.APIGroup != rbacv1.GroupName || crb.RoleRef.Name == "" || crb.RoleRef.Kind != "ClusterRole" {
				skippedRoleRefs++
				continue
			}
			if len(bindings) >= rbacExplorerMaxOutputBindings {
				return bindings, refClusterRoles, skippedRoleRefs, RBACSourceLimit, nil
			}
			refClusterRoles[crb.RoleRef.Name] = struct{}{}
			bindings = append(bindings, RBACExplorerBinding{
				Name:             crb.Name,
				Kind:             "ClusterRoleBinding",
				Scope:            "cluster",
				RoleKind:         "ClusterRole",
				RoleName:         crb.RoleRef.Name,
				MatchedVia:       matched,
				Resolved:         false,
				ResolutionStatus: RBACResolutionMissing,
				Rules:            []RBACExplorerRule{},
			})
		}
		if list.Continue == "" {
			return bindings, refClusterRoles, skippedRoleRefs, RBACSourceOK, nil
		}
		if _, seen := seenContinue[list.Continue]; seen {
			return nil, nil, skippedRoleRefs, RBACSourceUnavailable, nil
		}
		seenContinue[list.Continue] = struct{}{}
		cont = list.Continue
	}
	return bindings, refClusterRoles, skippedRoleRefs, RBACSourceLimit, nil
}

// GetRBACExplorerSnapshot builds a bounded, read-only local RBAC projection for one exact
// User, Group, or ServiceAccount without impersonation or SubjectAccessReview calls.
func (c *K8sClient) GetRBACExplorerSnapshot(ctx context.Context, q RBACExplorerQuery) (RBACExplorerSnapshot, error) {
	subject, err := ValidateRBACExplorerQuery(q)
	if err != nil {
		return RBACExplorerSnapshot{}, err
	}

	sources := RBACExplorerSources{
		RoleBindings:        RBACSourceUnavailable,
		ClusterRoleBindings: RBACSourceUnavailable,
		Roles:               RBACSourceSkipped,
		ClusterRoles:        RBACSourceSkipped,
	}

	rbList, refRoles, refCRFromRB, rbSkipped, rbStatus, err := c.listRBACExplorerRoleBindings(ctx, q.Namespace, subject)
	if err != nil {
		return RBACExplorerSnapshot{}, err
	}
	sources.RoleBindings = rbStatus

	crbList, refCRFromCRB, crbSkipped, crbStatus, err := c.listRBACExplorerClusterRoleBindings(ctx, q.Namespace, subject)
	if err != nil {
		return RBACExplorerSnapshot{}, err
	}
	sources.ClusterRoleBindings = crbStatus

	wantedCR := make(map[string]struct{}, len(refCRFromRB)+len(refCRFromCRB))
	for name := range refCRFromRB {
		wantedCR[name] = struct{}{}
	}
	for name := range refCRFromCRB {
		wantedCR[name] = struct{}{}
	}

	var rolesMap map[string][]rbacv1.PolicyRule
	if len(refRoles) > 0 {
		rm, rStatus, err := c.listAccessRoles(ctx, q.Namespace, refRoles)
		if err != nil {
			return RBACExplorerSnapshot{}, err
		}
		rolesMap = rm
		sources.Roles = toRBACSourceStatus(rStatus)
	}

	var clusterRolesMap map[string][]rbacv1.PolicyRule
	if len(wantedCR) > 0 {
		crm, crStatus, err := c.listAccessClusterRoles(ctx, wantedCR)
		if err != nil {
			return RBACExplorerSnapshot{}, err
		}
		clusterRolesMap = crm
		sources.ClusterRoles = toRBACSourceStatus(crStatus)
	}

	bindings := make([]RBACExplorerBinding, 0, len(rbList)+len(crbList))
	if rbStatus == RBACSourceOK || rbStatus == RBACSourceLimit {
		bindings = append(bindings, rbList...)
	}
	if crbStatus == RBACSourceOK || crbStatus == RBACSourceLimit {
		bindings = append(bindings, crbList...)
	}

	slices.SortFunc(bindings, func(a, b RBACExplorerBinding) int {
		if cmp := strings.Compare(a.Kind, b.Kind); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	estimatedBytes := 256 + estimateJSONStringBytes(q.Namespace) + estimateJSONStringBytes(subject.Name)
	for i := range bindings {
		_ = addAccessOutputBytes(&estimatedBytes, estimateRBACExplorerBindingBaseBytes(bindings[i]))
	}

	type convertedRole struct {
		rules              []RBACExplorerRule
		ignoredNonResource int
		hasWildcard        bool
		bytes              int
	}

	roleCache := make(map[string]convertedRole, len(rolesMap))
	if sources.Roles == RBACSourceOK {
		for name, rawRules := range rolesMap {
			rules, ignored, wildcard, cerr := convertRBACExplorerRules(rawRules, false)
			if cerr != nil {
				sources.Roles = RBACSourceLimit
				roleCache = nil
				break
			}
			roleCache[name] = convertedRole{
				rules:              rules,
				ignoredNonResource: ignored,
				hasWildcard:        wildcard,
				bytes:              estimateRBACExplorerRulesBytes(rules),
			}
		}
	}

	crForCRBCache := make(map[string]convertedRole, len(clusterRolesMap))
	crForRBCache := make(map[string]convertedRole, len(clusterRolesMap))
	if sources.ClusterRoles == RBACSourceOK {
		for name, rawRules := range clusterRolesMap {
			rulesCRB, _, wildcardCRB, cerr := convertRBACExplorerRules(rawRules, true)
			if cerr != nil {
				sources.ClusterRoles = RBACSourceLimit
				crForCRBCache = nil
				crForRBCache = nil
				break
			}
			rulesRB, ignoredRB, wildcardRB, cerr := convertRBACExplorerRules(rawRules, false)
			if cerr != nil {
				sources.ClusterRoles = RBACSourceLimit
				crForCRBCache = nil
				crForRBCache = nil
				break
			}
			crForCRBCache[name] = convertedRole{
				rules:       rulesCRB,
				hasWildcard: wildcardCRB,
				bytes:       estimateRBACExplorerRulesBytes(rulesCRB),
			}
			crForRBCache[name] = convertedRole{
				rules:              rulesRB,
				ignoredNonResource: ignoredRB,
				hasWildcard:        wildcardRB,
				bytes:              estimateRBACExplorerRulesBytes(rulesRB),
			}
		}
	}

	truncated := rbStatus == RBACSourceLimit || crbStatus == RBACSourceLimit ||
		sources.Roles == RBACSourceLimit || sources.ClusterRoles == RBACSourceLimit
	totalGrants := 0
	anyWildcard := false
	hasMissingRole := false

	for i := range bindings {
		b := &bindings[i]
		b.Resolved = false
		b.Rules = []RBACExplorerRule{}
		b.HasWildcard = false
		b.IgnoredNonResourceRules = 0

		if b.RoleKind == "Role" {
			if sources.Roles != RBACSourceOK {
				b.ResolutionStatus = toRBACResolutionStatus(sources.Roles)
				continue
			}
			cr, ok := roleCache[b.RoleName]
			if !ok {
				b.ResolutionStatus = RBACResolutionMissing
				hasMissingRole = true
				continue
			}
			if totalGrants+len(cr.rules) > accessMaxTotalResolvedGrants || cr.bytes > accessMaxOutputBytes-estimatedBytes {
				b.ResolutionStatus = RBACResolutionLimit
				sources.Roles = RBACSourceLimit
				truncated = true
				continue
			}
			totalGrants += len(cr.rules)
			estimatedBytes += cr.bytes
			b.Resolved = true
			b.ResolutionStatus = RBACResolutionOK
			b.Rules = cr.rules
			b.HasWildcard = cr.hasWildcard
			b.IgnoredNonResourceRules = cr.ignoredNonResource
			if cr.hasWildcard {
				anyWildcard = true
			}
			continue
		}

		// ClusterRole (bound via RoleBinding or ClusterRoleBinding)
		if sources.ClusterRoles != RBACSourceOK {
			b.ResolutionStatus = toRBACResolutionStatus(sources.ClusterRoles)
			continue
		}
		var cr convertedRole
		var ok bool
		if b.Kind == "RoleBinding" {
			cr, ok = crForRBCache[b.RoleName]
		} else {
			cr, ok = crForCRBCache[b.RoleName]
		}
		if !ok {
			b.ResolutionStatus = RBACResolutionMissing
			hasMissingRole = true
			continue
		}
		if totalGrants+len(cr.rules) > accessMaxTotalResolvedGrants || cr.bytes > accessMaxOutputBytes-estimatedBytes {
			b.ResolutionStatus = RBACResolutionLimit
			sources.ClusterRoles = RBACSourceLimit
			truncated = true
			continue
		}
		totalGrants += len(cr.rules)
		estimatedBytes += cr.bytes
		b.Resolved = true
		b.ResolutionStatus = RBACResolutionOK
		b.Rules = cr.rules
		b.HasWildcard = cr.hasWildcard
		b.IgnoredNonResourceRules = cr.ignoredNonResource
		if cr.hasWildcard {
			anyWildcard = true
		}
	}

	skippedRoleRefs := 0
	if rbStatus == RBACSourceOK || rbStatus == RBACSourceLimit {
		skippedRoleRefs += rbSkipped
	}
	if crbStatus == RBACSourceOK || crbStatus == RBACSourceLimit {
		skippedRoleRefs += crbSkipped
	}

	disclaimers := []string{
		"local-projection",
		"no-access-review",
		"no-impersonation",
		"no-arbitrary-groups",
		"api-server-aggregation",
	}
	if subject.Kind == rbacv1.ServiceAccountKind && subject.Namespace != q.Namespace {
		disclaimers = append(disclaimers, "cross-namespace-subject")
	}
	if subject.Alias != nil {
		disclaimers = append(disclaimers, "user-sa-alias")
	}
	if rbStatus == RBACSourceForbidden || rbStatus == RBACSourceUnavailable ||
		crbStatus == RBACSourceForbidden || crbStatus == RBACSourceUnavailable ||
		sources.Roles == RBACSourceForbidden || sources.Roles == RBACSourceUnavailable ||
		sources.ClusterRoles == RBACSourceForbidden || sources.ClusterRoles == RBACSourceUnavailable {
		disclaimers = append(disclaimers, "partial-sources")
	}
	if truncated {
		disclaimers = append(disclaimers, "truncated")
	}
	if hasMissingRole {
		disclaimers = append(disclaimers, "missing-role")
	}
	if skippedRoleRefs > 0 {
		disclaimers = append(disclaimers, "skipped-role-refs")
	}

	return RBACExplorerSnapshot{
		Namespace:       q.Namespace,
		AsOf:            accessNow().UTC().UnixMilli(),
		Subject:         subject,
		Bindings:        bindings,
		Sources:         sources,
		Truncated:       truncated,
		HasWildcard:     anyWildcard,
		SkippedRoleRefs: skippedRoleRefs,
		Disclaimers:     disclaimers,
	}, nil
}
