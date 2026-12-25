package fixture

import (
	"net/http"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// EnableAccessScenarios adds opt-in synthetic NetworkPolicies, Pod ServiceAccounts,
// and read-only rbac.authorization.k8s.io/v1 lists for NetworkPolicy and RBAC visibility.
// Additive and idempotent with existing scenarios.
func (f *FakeK8sServer) EnableAccessScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accessScenarios.Store(true)

	now := metav1.Now()
	if len(f.pods) > 0 && !f.pods[0].CreationTimestamp.IsZero() {
		now = f.pods[0].CreationTimestamp
	}

	for i := range f.pods {
		if f.pods[i].Namespace != "apps" {
			continue
		}
		switch f.pods[i].Name {
		case "web-frontend-7f98d":
			f.pods[i].Spec.ServiceAccountName = "frontend-sa"
		case "backend-api-54a8b":
			f.pods[i].Spec.ServiceAccountName = "backend-sa"
		}
	}

	addPolicyIfMissing := func(np networkingv1.NetworkPolicy) {
		if slices.ContainsFunc(f.networkPolicies, func(existing networkingv1.NetworkPolicy) bool {
			return existing.Namespace == np.Namespace && existing.Name == np.Name
		}) {
			return
		}
		f.networkPolicies = append(f.networkPolicies, np)
	}

	tcp := corev1.ProtocolTCP
	port8080 := intstr.FromInt32(8080)
	port443 := intstr.FromInt32(443)

	// matchExpressions selecting backend-api-54a8b, allowing TCP/8080 from frontend Pods.
	addPolicyIfMissing(networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "allow-backend-ingress",
			Namespace:         "apps",
			UID:               "netpol-uid-02",
			CreationTimestamp: now,
			ResourceVersion:   "1602",
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{
						Key:      "app",
						Operator: metav1.LabelSelectorOpIn,
						Values:   []string{"backend"},
					},
				},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From: []networkingv1.NetworkPolicyPeer{
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: map[string]string{"app": "frontend"},
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &port8080},
					},
				},
			},
		},
	})

	// Frontend egress policy selecting web-frontend-7f98d only.
	addPolicyIfMissing(networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "frontend-egress",
			Namespace:         "apps",
			UID:               "netpol-uid-03",
			CreationTimestamp: now,
			ResourceVersion:   "1603",
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{"app": "frontend"},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: map[string]string{"app": "backend"},
							},
						},
						{
							NamespaceSelector: &metav1.LabelSelector{
								MatchExpressions: []metav1.LabelSelectorRequirement{
									{
										Key:      "kubernetes.io/metadata.name",
										Operator: metav1.LabelSelectorOpIn,
										Values:   []string{"apps"},
									},
								},
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &port8080},
						{Protocol: &tcp, Port: &port443},
					},
				},
			},
		},
	})
}

func (f *FakeK8sServer) handleAccessFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.accessScenarios.Load() {
		return false
	}
	const prefix = "/apis/rbac.authorization.k8s.io/v1/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return true
	}

	rel := strings.TrimPrefix(r.URL.Path, prefix)
	switch rel {
	case "clusterroles":
		apiFixtureJSON(w, syntheticClusterRoles())
		return true
	case "clusterrolebindings":
		apiFixtureJSON(w, syntheticClusterRoleBindings())
		return true
	}

	if strings.HasPrefix(rel, "namespaces/") {
		parts := strings.Split(strings.TrimPrefix(rel, "namespaces/"), "/")
		if len(parts) == 2 {
			ns, res := parts[0], parts[1]
			if ns == "forbidden" && (res == "roles" || res == "rolebindings") {
				apiFixtureStatus(w, http.StatusForbidden)
				return true
			}
			switch res {
			case "roles":
				apiFixtureJSON(w, syntheticRoles(ns))
				return true
			case "rolebindings":
				apiFixtureJSON(w, syntheticRoleBindings(ns))
				return true
			}
		}
	}

	return false
}

func syntheticRoles(ns string) rbacv1.RoleList {
	all := []rbacv1.Role{
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
			ObjectMeta: metav1.ObjectMeta{Name: "frontend-config-reader", Namespace: "apps", UID: "role-uid-fe-01", ResourceVersion: "1701"},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"configmaps"}, ResourceNames: []string{"web-config"}, Verbs: []string{"get"}},
				{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"get", "list"}},
			},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
			ObjectMeta: metav1.ObjectMeta{Name: "unrelated-role", Namespace: "apps", UID: "role-uid-unrel-01", ResourceVersion: "1702"},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}},
			},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
			ObjectMeta: metav1.ObjectMeta{Name: "default-pod-reader", Namespace: "default", UID: "role-uid-def-01", ResourceVersion: "1703"},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}},
			},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
			ObjectMeta: metav1.ObjectMeta{Name: "apps-workloads-editor", Namespace: "apps", UID: "role-uid-workloads-01", ResourceVersion: "1704"},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"pods", "pods/log"}, ResourceNames: []string{"web-frontend-7f98d"}, Verbs: []string{"get", "list"}},
				{APIGroups: []string{"apps"}, Resources: []string{"deployments", "deployments/scale"}, Verbs: []string{"get", "patch"}},
			},
		},
	}
	items := make([]rbacv1.Role, 0)
	for _, r := range all {
		if r.Namespace == ns {
			items = append(items, r)
		}
	}
	return rbacv1.RoleList{
		TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "1703"},
		Items:    items,
	}
}

func syntheticRoleBindings(ns string) rbacv1.RoleBindingList {
	all := []rbacv1.RoleBinding{
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "frontend-config-rb", Namespace: "apps", UID: "rb-uid-fe-01", ResourceVersion: "1711"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "frontend-config-reader"},
			Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "frontend-sa", Namespace: "apps"}},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "backend-metrics-rb", Namespace: "apps", UID: "rb-uid-be-01", ResourceVersion: "1712"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "apps-metrics-reader"},
			Subjects:   []rbacv1.Subject{{Kind: "User", Name: "system:serviceaccount:apps:backend-sa"}},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "unrelated-rb", Namespace: "apps", UID: "rb-uid-unrel-01", ResourceVersion: "1713"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "unrelated-role"},
			Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "other-sa", Namespace: "apps"}},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "default-group-rb", Namespace: "default", UID: "rb-uid-def-01", ResourceVersion: "1714"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "default-pod-reader"},
			Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "system:serviceaccounts:default"}},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "alice-apps-editor-rb", Namespace: "apps", UID: "rb-uid-alice-01", ResourceVersion: "1715"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "apps-workloads-editor"},
			Subjects: []rbacv1.Subject{
				{Kind: "User", Name: "alice@example.com"},
				{Kind: "User", Name: "bob@example.com"},
			},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "dangling-alice-rb", Namespace: "apps", UID: "rb-uid-alice-02", ResourceVersion: "1716"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "deleted-role"},
			Subjects:   []rbacv1.Subject{{Kind: "User", Name: "alice@example.com"}},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "platform-group-rb", Namespace: "apps", UID: "rb-uid-plat-01", ResourceVersion: "1717"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "apps-workloads-editor"},
			Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "platform-team"}},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: "ops-deployer-rb", Namespace: "apps", UID: "rb-uid-ops-01", ResourceVersion: "1718"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "apps-metrics-reader"},
			Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "deployer-sa", Namespace: "ops"}},
		},
	}
	items := make([]rbacv1.RoleBinding, 0)
	for _, rb := range all {
		if rb.Namespace == ns {
			items = append(items, rb)
		}
	}
	return rbacv1.RoleBindingList{
		TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBindingList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "1714"},
		Items:    items,
	}
}

func syntheticClusterRoles() rbacv1.ClusterRoleList {
	return rbacv1.ClusterRoleList{
		TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "1723"},
		Items: []rbacv1.ClusterRole{
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
				ObjectMeta: metav1.ObjectMeta{Name: "apps-metrics-reader", UID: "cr-uid-metrics-01", ResourceVersion: "1721"},
				Rules: []rbacv1.PolicyRule{
					{APIGroups: []string{"metrics.k8s.io"}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}},
					{NonResourceURLs: []string{"/metrics"}, Verbs: []string{"get"}},
				},
			},
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
				ObjectMeta: metav1.ObjectMeta{Name: "cluster-sa-viewer", UID: "cr-uid-viewer-01", ResourceVersion: "1722"},
				Rules: []rbacv1.PolicyRule{
					{APIGroups: []string{""}, Resources: []string{"services"}, Verbs: []string{"get", "list"}},
					{NonResourceURLs: []string{"/healthz"}, Verbs: []string{"get"}},
				},
			},
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
				ObjectMeta: metav1.ObjectMeta{Name: "unrelated-cluster-role", UID: "cr-uid-unrel-01", ResourceVersion: "1723"},
				Rules: []rbacv1.PolicyRule{
					{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}},
				},
			},
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
				ObjectMeta: metav1.ObjectMeta{Name: "cluster-alice-reader", UID: "cr-uid-alice-01", ResourceVersion: "1724"},
				Rules: []rbacv1.PolicyRule{
					{APIGroups: []string{""}, Resources: []string{"namespaces"}, Verbs: []string{"get", "list"}},
					{NonResourceURLs: []string{"/readyz"}, Verbs: []string{"get"}},
				},
			},
		},
	}
}

func syntheticClusterRoleBindings() rbacv1.ClusterRoleBindingList {
	return rbacv1.ClusterRoleBindingList{
		TypeMeta: metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBindingList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "1732"},
		Items: []rbacv1.ClusterRoleBinding{
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding"},
				ObjectMeta: metav1.ObjectMeta{Name: "apps-serviceaccounts-view", UID: "crb-uid-apps-01", ResourceVersion: "1731"},
				RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-sa-viewer"},
				Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "system:serviceaccounts:apps"}},
			},
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding"},
				ObjectMeta: metav1.ObjectMeta{Name: "unrelated-crb", UID: "crb-uid-unrel-01", ResourceVersion: "1732"},
				RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "unrelated-cluster-role"},
				Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "ghost-sa", Namespace: "kube-system"}},
			},
			{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding"},
				ObjectMeta: metav1.ObjectMeta{Name: "alice-cluster-crb", UID: "crb-uid-alice-01", ResourceVersion: "1733"},
				RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-alice-reader"},
				Subjects: []rbacv1.Subject{
					{Kind: "User", Name: "alice@example.com"},
					{Kind: "User", Name: "charlie@example.com"},
				},
			},
		},
	}
}
