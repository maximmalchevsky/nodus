package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestValidateRBACExplorerQuery(t *testing.T) {
	// Valid ServiceAccount defaulting subjectNamespace to target namespace.
	sa, err := ValidateRBACExplorerQuery(RBACExplorerQuery{
		Namespace: "apps",
		Kind:      "ServiceAccount",
		Name:      "frontend-sa",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sa.Namespace != "apps" || len(sa.BuiltinGroups) != 3 || !slices.Contains(sa.BuiltinGroups, "system:serviceaccounts:apps") {
		t.Fatalf("unexpected SA subject: %+v", sa)
	}

	// Valid cross-namespace ServiceAccount.
	crossSA, err := ValidateRBACExplorerQuery(RBACExplorerQuery{
		Namespace:        "apps",
		Kind:             "ServiceAccount",
		Name:             "deployer.ci",
		SubjectNamespace: "ops",
	})
	if err != nil {
		t.Fatalf("unexpected error for cross-ns SA: %v", err)
	}
	if crossSA.Namespace != "ops" || !slices.Contains(crossSA.BuiltinGroups, "system:serviceaccounts:ops") {
		t.Fatalf("unexpected cross-ns SA subject: %+v", crossSA)
	}

	// Valid User SA alias populates Alias and built-in SA groups.
	userAlias, err := ValidateRBACExplorerQuery(RBACExplorerQuery{
		Namespace: "apps",
		Kind:      "User",
		Name:      "system:serviceaccount:ops:deployer-sa",
	})
	if err != nil {
		t.Fatalf("unexpected error for SA user alias: %v", err)
	}
	if userAlias.Alias == nil || userAlias.Alias.Namespace != "ops" || userAlias.Alias.Name != "deployer-sa" {
		t.Fatalf("expected SA alias, got %+v", userAlias)
	}
	if !slices.Contains(userAlias.BuiltinGroups, "system:serviceaccounts:ops") {
		t.Fatalf("expected built-in SA groups for alias, got %+v", userAlias.BuiltinGroups)
	}

	// Regular User does NOT infer built-in or arbitrary groups.
	regularUser, err := ValidateRBACExplorerQuery(RBACExplorerQuery{
		Namespace: "apps",
		Kind:      "User",
		Name:      "alice@example.com",
	})
	if err != nil {
		t.Fatalf("unexpected error for regular user: %v", err)
	}
	if regularUser.Alias != nil || len(regularUser.BuiltinGroups) != 0 {
		t.Fatalf("regular user must not infer alias/groups: %+v", regularUser)
	}

	// Invalid queries rejected.
	invalid := []RBACExplorerQuery{
		{Namespace: "*", Kind: "User", Name: "alice"},
		{Namespace: "Apps", Kind: "User", Name: "alice"},
		{Namespace: "apps", Kind: "Pod", Name: "web"},
		{Namespace: "apps", Kind: "User", Name: ""},
		{Namespace: "apps", Kind: "User", Name: " alice"},
		{Namespace: "apps", Kind: "User", Name: "alice\n"},
		{Namespace: "apps", Kind: "User", Name: strings.Repeat("a", 513)},
		{Namespace: "apps", Kind: "User", Name: "alice", SubjectNamespace: "apps"},
		{Namespace: "apps", Kind: "Group", Name: "devs", SubjectNamespace: "apps"},
		{Namespace: "apps", Kind: "ServiceAccount", Name: "Bad_SA"},
		{Namespace: "apps", Kind: "ServiceAccount", Name: "good-sa", SubjectNamespace: "BAD"},
	}
	for _, q := range invalid {
		if _, err := ValidateRBACExplorerQuery(q); err == nil {
			t.Errorf("expected error for invalid query %+v", q)
		}
	}
}

func TestRBACExplorerCrossNamespaceSAAndAliasNoLeak(t *testing.T) {
	fixedNow := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	setAccessNow(t, fixedNow)

	var methods atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			methods.Add(1)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: []rbacv1.RoleBinding{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "explicit-ops-sa", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "metrics-and-url"},
					Subjects: []rbacv1.Subject{
						{Kind: "ServiceAccount", Name: "deployer-sa", Namespace: "ops"},
						{Kind: "User", Name: "secret-other-user"},
					},
				},
				{
					// Empty subject namespace in apps RoleBinding means apps/deployer-sa, NOT ops/deployer-sa.
					ObjectMeta: metav1.ObjectMeta{Name: "same-ns-defaulted", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "should-not-match"},
					Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "deployer-sa"}},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Name: "user-alias-rb", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "logs-reader"},
					Subjects:   []rbacv1.Subject{{Kind: "User", Name: "system:serviceaccount:ops:deployer-sa"}},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Name: "wrong-group-rb", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "should-not-match"},
					Subjects: []rbacv1.Subject{
						{Kind: "Group", Name: "system:serviceaccounts:apps"},
						{Kind: "Group", Name: "ops-admins"},
					},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Name: "bad-roleref-rb", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: "other.group", Kind: "Role", Name: "weird"},
					Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "deployer-sa", Namespace: "ops"}},
				},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: []rbacv1.ClusterRoleBinding{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "ops-sa-group-crb"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "metrics-and-url"},
					Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "system:serviceaccounts:ops"}},
				},
				{
					// Empty namespace SA in CRB must never match.
					ObjectMeta: metav1.ObjectMeta{Name: "invalid-empty-ns-crb"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "metrics-and-url"},
					Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "deployer-sa"}},
				},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleList{Items: []rbacv1.Role{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "logs-reader", Namespace: "apps"},
					Rules: []rbacv1.PolicyRule{
						{APIGroups: []string{""}, Resources: []string{"pods", "pods/log"}, ResourceNames: []string{"api-0"}, Verbs: []string{"get"}},
					},
				},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleList{Items: []rbacv1.ClusterRole{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "metrics-and-url"},
					Rules: []rbacv1.PolicyRule{
						{APIGroups: []string{"*"}, Resources: []string{"*/status"}, Verbs: []string{"get"}},
						{NonResourceURLs: []string{"/metrics/*"}, Verbs: []string{"get"}},
					},
				},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := c.GetRBACExplorerSnapshot(context.Background(), RBACExplorerQuery{
		Namespace:        "apps",
		Kind:             "ServiceAccount",
		Name:             "deployer-sa",
		SubjectNamespace: "ops",
	})
	if err != nil {
		t.Fatalf("GetRBACExplorerSnapshot failed: %v", err)
	}
	if methods.Load() != 0 {
		t.Fatalf("expected GET-only calls, saw %d non-GET", methods.Load())
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || !snap.HasWildcard || snap.Truncated || snap.SkippedRoleRefs != 1 {
		t.Fatalf("unexpected snapshot metadata: %+v", snap)
	}
	if !slices.Contains(snap.Disclaimers, "cross-namespace-subject") || !slices.Contains(snap.Disclaimers, "skipped-role-refs") {
		t.Fatalf("missing expected disclaimers: %+v", snap.Disclaimers)
	}

	byName := map[string]RBACExplorerBinding{}
	for _, b := range snap.Bindings {
		byName[b.Name] = b
	}
	if len(byName) != 3 {
		t.Fatalf("expected 3 matched bindings, got %+v", snap.Bindings)
	}

	// RoleBinding targeting ClusterRole stays namespace-scoped and ignores nonResourceURLs.
	exp := byName["explicit-ops-sa"]
	if exp.Scope != "namespace" || exp.Namespace != "apps" || !exp.Resolved || exp.IgnoredNonResourceRules != 1 || len(exp.Rules) != 1 {
		t.Fatalf("unexpected explicit-ops-sa binding: %+v", exp)
	}
	if len(exp.Rules[0].NonResourceURLs) != 0 || !exp.Rules[0].HasWildcard || !slices.Equal(exp.Rules[0].Subresources, []string{"*/status"}) {
		t.Fatalf("unexpected explicit-ops-sa rule: %+v", exp.Rules[0])
	}

	// User alias match on RoleBinding.
	ua := byName["user-alias-rb"]
	if ua.MatchedVia[0].Reason != RBACMatchUserAlias || !slices.Equal(ua.Rules[0].Subresources, []string{"pods/log"}) || ua.Rules[0].HasWildcard {
		t.Fatalf("unexpected user-alias-rb: %+v", ua)
	}

	// ClusterRoleBinding keeps cluster scope and nonResourceURLs.
	crb := byName["ops-sa-group-crb"]
	if crb.Scope != "cluster" || crb.Namespace != "" || crb.MatchedVia[0].Reason != RBACMatchBuiltinGroup || len(crb.Rules) != 2 || !slices.Equal(crb.Rules[1].NonResourceURLs, []string{"/metrics/*"}) {
		t.Fatalf("unexpected ops-sa-group-crb: %+v", crb)
	}

	// No leakage of unrelated subjects or bindings.
	raw, _ := json.Marshal(snap)
	for _, forbidden := range []string{"secret-other-user", "same-ns-defaulted", "wrong-group-rb", "should-not-match"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("snapshot leaked %q: %s", forbidden, raw)
		}
	}
}

func TestRBACExplorerPartialForbiddenMissingAndTruncation(t *testing.T) {
	prevMax := rbacExplorerMaxOutputBindings
	rbacExplorerMaxOutputBindings = 1
	t.Cleanup(func() { rbacExplorerMaxOutputBindings = prevMax })

	var rolesCalls atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: []rbacv1.RoleBinding{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "rb-1", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "missing-role"},
					Subjects:   []rbacv1.Subject{{Kind: "User", Name: "alice@example.com"}},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Name: "rb-2", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "other-role"},
					Subjects:   []rbacv1.Subject{{Kind: "User", Name: "alice@example.com"}},
				},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			rolesCalls.Add(1)
			_ = json.NewEncoder(w).Encode(rbacv1.RoleList{Items: []rbacv1.Role{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := c.GetRBACExplorerSnapshot(context.Background(), RBACExplorerQuery{
		Namespace: "apps",
		Kind:      "User",
		Name:      "alice@example.com",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !snap.Truncated || snap.Sources.RoleBindings != RBACSourceLimit || snap.Sources.ClusterRoleBindings != RBACSourceForbidden {
		t.Fatalf("unexpected sources/truncated: %+v truncated=%v", snap.Sources, snap.Truncated)
	}
	if snap.Sources.Roles != RBACSourceOK || snap.Sources.ClusterRoles != RBACSourceSkipped {
		t.Fatalf("unexpected role sources: %+v", snap.Sources)
	}
	if len(snap.Bindings) != 1 || snap.Bindings[0].Resolved || snap.Bindings[0].ResolutionStatus != RBACResolutionMissing {
		t.Fatalf("expected 1 unresolved missing-role binding, got %+v", snap.Bindings)
	}
	for _, disc := range []string{"partial-sources", "truncated", "missing-role"} {
		if !slices.Contains(snap.Disclaimers, disc) {
			t.Fatalf("expected disclaimer %q in %+v", disc, snap.Disclaimers)
		}
	}

	// Querying a user with zero matching bindings skips Role/ClusterRole list calls cleanly.
	rolesCalls.Store(0)
	c2 := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: []rbacv1.RoleBinding{}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: []rbacv1.ClusterRoleBinding{}})
		default:
			rolesCalls.Add(1)
			w.WriteHeader(http.StatusForbidden)
		}
	})
	emptySnap, err := c2.GetRBACExplorerSnapshot(context.Background(), RBACExplorerQuery{
		Namespace: "apps",
		Kind:      "Group",
		Name:      "nobody",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rolesCalls.Load() != 0 || emptySnap.Sources.Roles != RBACSourceSkipped || emptySnap.Sources.ClusterRoles != RBACSourceSkipped {
		t.Fatalf("expected Roles/ClusterRoles to be skipped when unreferenced: calls=%d sources=%+v", rolesCalls.Load(), emptySnap.Sources)
	}
}

func TestRBACExplorerUserSAAliasMatchesSAAndBuiltinGroups(t *testing.T) {
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: []rbacv1.RoleBinding{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "sa-empty-ns", Namespace: "apps"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "r1"},
					Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "backend-sa"}},
				},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: []rbacv1.ClusterRoleBinding{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "all-auth"},
					RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cr1"},
					Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "system:authenticated"}},
				},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleList{Items: []rbacv1.Role{
				{ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: "apps"}},
			}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden})
		}
	})

	snap, err := c.GetRBACExplorerSnapshot(context.Background(), RBACExplorerQuery{
		Namespace: "apps",
		Kind:      "User",
		Name:      "system:serviceaccount:apps:backend-sa",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Contains(snap.Disclaimers, "user-sa-alias") || !slices.Contains(snap.Disclaimers, "partial-sources") {
		t.Fatalf("expected alias/partial disclaimers, got %+v", snap.Disclaimers)
	}
	byName := map[string]RBACExplorerBinding{}
	for _, b := range snap.Bindings {
		byName[b.Name] = b
	}
	if byName["sa-empty-ns"].MatchedVia[0].Reason != RBACMatchSAAlias || !byName["sa-empty-ns"].Resolved {
		t.Fatalf("unexpected sa-empty-ns: %+v", byName["sa-empty-ns"])
	}
	if byName["all-auth"].ResolutionStatus != RBACResolutionForbidden || byName["all-auth"].MatchedVia[0].Reason != RBACMatchBuiltinGroup {
		t.Fatalf("unexpected all-auth: %+v", byName["all-auth"])
	}
}
