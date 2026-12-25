package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"nodus/internal/security"
)

func setAccessNow(t *testing.T, fixed time.Time) {
	t.Helper()
	prev := accessNow
	accessNow = func() time.Time { return fixed }
	t.Cleanup(func() { accessNow = prev })
}

func TestAccessNetworkPoliciesSelectorsPortsAndMatching(t *testing.T) {
	fixedNow := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	setAccessNow(t, fixedNow)

	tcp := corev1.ProtocolTCP
	udp := corev1.ProtocolUDP
	port443 := intstr.FromInt32(443)
	port8000 := intstr.FromInt32(8000)
	endPort8080 := int32(8080)
	namedHTTP := intstr.FromString("http")

	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "web-frontend-7f98d", Namespace: "apps", Labels: map[string]string{"app": "frontend"}},
			Spec:       corev1.PodSpec{ServiceAccountName: "frontend-sa", HostNetwork: false},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "backend-api-54a8b", Namespace: "apps", Labels: map[string]string{"app": "backend"}},
			Spec:       corev1.PodSpec{ServiceAccountName: "backend-sa", HostNetwork: true},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		},
		// Terminal pod excluded from output and usedSAs.
		{
			ObjectMeta: metav1.ObjectMeta{Name: "done-job-1", Namespace: "apps", Labels: map[string]string{"app": "done"}},
			Spec:       corev1.PodSpec{ServiceAccountName: "done-sa"},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
	}

	policies := []networkingv1.NetworkPolicy{
		// Default policyTypes omitted + empty egress => ["Ingress"] only; empty rules => no grants from this policy.
		{
			ObjectMeta: metav1.ObjectMeta{Name: "default-deny-ingress", Namespace: "apps"},
			Spec:       networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{}},
		},
		// Default policyTypes omitted + non-empty egress => ["Ingress", "Egress"].
		{
			ObjectMeta: metav1.ObjectMeta{Name: "frontend-egress", Namespace: "apps"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Egress: []networkingv1.NetworkPolicyEgressRule{
					{
						To: []networkingv1.NetworkPolicyPeer{
							{
								NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
								PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}},
							},
							{
								IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: []string{"10.0.0.0/8", "192.168.0.0/16"}},
							},
						},
						Ports: []networkingv1.NetworkPolicyPort{
							{Protocol: &tcp, Port: &port443},
							{Port: &port8000, EndPort: &endPort8080}, // default TCP + range
							{Protocol: &udp},                         // unspecified port
							{Protocol: &tcp, Port: &namedHTTP},       // named port
						},
					},
				},
			},
		},
		// Explicit Ingress selecting backend with same-ns podSelector and ns-only selector (OR between peers).
		{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-backend-ingress", Namespace: "apps"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "backend"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{
					{
						From: []networkingv1.NetworkPolicyPeer{
							{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}}},
							{NamespaceSelector: &metav1.LabelSelector{}},
						},
					},
				},
				// Unselected egress rule must NOT appear in Egress list.
				Egress: []networkingv1.NetworkPolicyEgressRule{{}},
			},
		},
	}

	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: policies})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: []rbacv1.RoleBinding{}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: []rbacv1.ClusterRoleBinding{}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleList{Items: []rbacv1.Role{}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleList{Items: []rbacv1.ClusterRole{}})
		default:
			http.NotFound(w, r)
		}
	})

	snap, err := c.GetAccessSnapshot(context.Background(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Namespace != "apps" || snap.AsOf != fixedNow.UnixMilli() || snap.Sources.Policies != AccessSourceOK || len(snap.Pods) != 2 || len(snap.Policies) != 3 {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}
	// Pods sorted by name: backend-api-54a8b, web-frontend-7f98d.
	be, fe := snap.Pods[0], snap.Pods[1]
	if be.Name != "backend-api-54a8b" || !be.HostNetwork || !reflect.DeepEqual(be.Ingress, []string{"allow-backend-ingress", "default-deny-ingress"}) || len(be.Egress) != 0 || be.Egress == nil {
		t.Fatalf("unexpected backend pod: %+v", be)
	}
	if fe.Name != "web-frontend-7f98d" || fe.HostNetwork || !reflect.DeepEqual(fe.Ingress, []string{"default-deny-ingress", "frontend-egress"}) || !reflect.DeepEqual(fe.Egress, []string{"frontend-egress"}) {
		t.Fatalf("unexpected frontend pod: %+v", fe)
	}

	// Policies sorted by name: allow-backend-ingress, default-deny-ingress, frontend-egress.
	pAllow, pDeny, pFE := snap.Policies[0], snap.Policies[1], snap.Policies[2]
	if pAllow.Name != "allow-backend-ingress" || !reflect.DeepEqual(pAllow.Types, []string{"Ingress"}) || len(pAllow.Egress) != 0 {
		t.Fatalf("unexpected allow-backend-ingress: %+v", pAllow)
	}
	if !reflect.DeepEqual(pAllow.Ingress[0].Peers, []string{"ns:apps AND pod:app=frontend", "ns:*"}) || len(pAllow.Ingress[0].Ports) != 0 {
		t.Fatalf("unexpected allow-backend-ingress peers/ports: %+v", pAllow.Ingress[0])
	}
	if pDeny.Selector != "all pods" || !reflect.DeepEqual(pDeny.Types, []string{"Ingress"}) || len(pDeny.Ingress) != 0 {
		t.Fatalf("unexpected default-deny-ingress: %+v", pDeny)
	}
	if !reflect.DeepEqual(pFE.Types, []string{"Ingress", "Egress"}) ||
		!reflect.DeepEqual(pFE.Egress[0].Peers, []string{"ns:env=prod AND pod:app=db", "ip:0.0.0.0/0 except 10.0.0.0/8, 192.168.0.0/16"}) ||
		!reflect.DeepEqual(pFE.Egress[0].Ports, []string{"TCP/443", "TCP/8000-8080", "UDP/any", "TCP/http"}) {
		t.Fatalf("unexpected frontend-egress: %+v", pFE)
	}
}

func TestAccessRBACScopingResolutionAndDegradation(t *testing.T) {
	pods := []corev1.Pod{
		{ObjectMeta: metav1.ObjectMeta{Name: "fe", Namespace: "apps"}, Spec: corev1.PodSpec{ServiceAccountName: "frontend-sa"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		{ObjectMeta: metav1.ObjectMeta{Name: "be", Namespace: "apps"}, Spec: corev1.PodSpec{ServiceAccountName: "backend-sa"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		{ObjectMeta: metav1.ObjectMeta{Name: "done", Namespace: "apps"}, Spec: corev1.PodSpec{ServiceAccountName: "done-sa"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
	}
	rbs := []rbacv1.RoleBinding{
		// Omitted SA namespace defaults to apps (matches frontend-sa); also includes unrelated user alice (must NOT leak!).
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rb-fe-role", Namespace: "apps"},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "app-reader"},
			Subjects: []rbacv1.Subject{
				{Kind: rbacv1.ServiceAccountKind, Name: "frontend-sa"},
				{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "alice@example.com"},
				{Kind: rbacv1.ServiceAccountKind, Namespace: "other", Name: "backend-sa"},
			},
		},
		// RoleBinding referencing ClusterRole -> strips nonResourceURLs rule completely.
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rb-be-cr", Namespace: "apps"},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "mixed-cr"},
			Subjects: []rbacv1.Subject{
				{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "system:serviceaccount:apps:backend-sa"},
				{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "system:serviceaccount:other:frontend-sa"},
			},
		},
		// Unrelated binding (done-sa is terminal, other-sa unused).
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rb-unrelated", Namespace: "apps"},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "secret-role"},
			Subjects: []rbacv1.Subject{
				{Kind: rbacv1.ServiceAccountKind, Name: "done-sa"},
				{Kind: rbacv1.ServiceAccountKind, Name: "unused-sa"},
			},
		},
	}
	crbs := []rbacv1.ClusterRoleBinding{
		// Omitted SA namespace in ClusterRoleBinding MUST NOT default to apps!
		{
			ObjectMeta: metav1.ObjectMeta{Name: "crb-omitted-ns"},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "mixed-cr"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "frontend-sa"}},
		},
		// Standard group matches all used SAs in apps and retains nonResourceURLs.
		{
			ObjectMeta: metav1.ObjectMeta{Name: "crb-group"},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "mixed-cr"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: "system:serviceaccounts:apps"}},
		},
		// Missing ClusterRole -> resolved:false, rules:[].
		{
			ObjectMeta: metav1.ObjectMeta{Name: "crb-missing-role"},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "does-not-exist"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: "system:authenticated"}},
		},
	}
	roles := []rbacv1.Role{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "app-reader", Namespace: "apps"},
			Rules:      []rbacv1.PolicyRule{{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"configmaps"}}},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "secret-role", Namespace: "apps"},
			Rules:      []rbacv1.PolicyRule{{Verbs: []string{"*"}, APIGroups: []string{""}, Resources: []string{"secrets"}}},
		},
	}
	clusterRoles := []rbacv1.ClusterRole{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "mixed-cr"},
			Rules: []rbacv1.PolicyRule{
				{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"pods"}},
				{Verbs: []string{"get"}, NonResourceURLs: []string{"/healthz"}},
			},
		},
	}

	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: rbs})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: crbs})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleList{Items: clusterRoles})
		default:
			http.NotFound(w, r)
		}
	})

	snap, err := c.GetAccessSnapshot(context.Background(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Sources.Policies != AccessSourceForbidden ||
		snap.Sources.RoleBindings != AccessSourceOK ||
		snap.Sources.ClusterRoleBindings != AccessSourceOK ||
		snap.Sources.Roles != AccessSourceForbidden ||
		snap.Sources.ClusterRoles != AccessSourceOK {
		t.Fatalf("unexpected source statuses: %+v", snap.Sources)
	}
	rawJSON, _ := json.Marshal(snap)
	for _, leak := range []string{"alice@example.com", "secret-role", "rb-unrelated", "crb-omitted-ns", "done-sa"} {
		if strings.Contains(string(rawJSON), leak) {
			t.Fatalf("response leaked %q: %s", leak, rawJSON)
		}
	}
	// Expect 4 bindings sorted by (Kind, Name): crb-group, crb-missing-role, rb-be-cr, rb-fe-role.
	if len(snap.Bindings) != 4 {
		t.Fatalf("expected 4 bindings, got %+v", snap.Bindings)
	}
	crbGroup, crbMissing, rbBE, rbFE := snap.Bindings[0], snap.Bindings[1], snap.Bindings[2], snap.Bindings[3]
	if crbGroup.Name != "crb-group" || !reflect.DeepEqual(crbGroup.Subjects, []string{"backend-sa", "frontend-sa"}) || !crbGroup.Resolved || len(crbGroup.Rules) != 2 || !reflect.DeepEqual(crbGroup.Rules[1].NonResourceURLs, []string{"/healthz"}) {
		t.Fatalf("unexpected crb-group: %+v", crbGroup)
	}
	if crbMissing.Name != "crb-missing-role" || crbMissing.Resolved || len(crbMissing.Rules) != 0 || crbMissing.Rules == nil {
		t.Fatalf("unexpected crb-missing-role: %+v", crbMissing)
	}
	// RoleBinding referencing ClusterRole keeps pods rule (with core "" apiGroup) and strips /healthz rule.
	if rbBE.Name != "rb-be-cr" || !reflect.DeepEqual(rbBE.Subjects, []string{"backend-sa"}) || !rbBE.Resolved || len(rbBE.Rules) != 1 || !reflect.DeepEqual(rbBE.Rules[0].APIGroups, []string{""}) || len(rbBE.Rules[0].NonResourceURLs) != 0 {
		t.Fatalf("unexpected rb-be-cr: %+v", rbBE)
	}
	// Unreadable roles leaves rb-fe-role listed with resolved:false, rules:[].
	if rbFE.Name != "rb-fe-role" || !reflect.DeepEqual(rbFE.Subjects, []string{"frontend-sa"}) || rbFE.Resolved || len(rbFE.Rules) != 0 {
		t.Fatalf("unexpected rb-fe-role: %+v", rbFE)
	}

	// Verify Role list works when allowed and unrelated secret-role is never emitted.
	rolesOK := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: []networkingv1.NetworkPolicy{}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleBindingList{Items: rbs})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: []rbacv1.ClusterRoleBinding{}})
		case "/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles":
			_ = json.NewEncoder(w).Encode(rbacv1.RoleList{Items: roles})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleList{Items: clusterRoles})
		default:
			http.NotFound(w, r)
		}
	})
	snapOK, err := rolesOK.GetAccessSnapshot(context.Background(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if !snapOK.Bindings[1].Resolved || !reflect.DeepEqual(snapOK.Bindings[1].Rules[0].Resources, []string{"configmaps"}) {
		t.Fatalf("expected resolved Role binding, got %+v", snapOK.Bindings[1])
	}
}

func TestAccessInvalidPolicyPaginationLimitsAndPodRBAC(t *testing.T) {
	// Invalid namespace rejected before upstream.
	for _, badNS := range []string{"", "*", "_cluster", "apps,default", "Apps"} {
		c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected upstream call for bad namespace %q", badNS)
			w.WriteHeader(http.StatusInternalServerError)
		})
		if _, err := c.GetAccessSnapshot(context.Background(), badNS); err == nil || security.SanitizeK8sError(err).Status != http.StatusBadRequest {
			t.Fatalf("expected 400 for namespace %q, got %v", badNS, err)
		}
	}

	// Missing pod list permission fails whole request with 403.
	podDenied := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden","message":"secret-pod-rbac"}`)
	})
	if _, err := podDenied.GetAccessSnapshot(context.Background(), "apps"); err == nil || string(security.SanitizeK8sError(err).Code) != "FORBIDDEN" || strings.Contains(security.SanitizeK8sError(err).Message, "secret-") {
		t.Fatalf("expected sanitized FORBIDDEN for pods, got %v", err)
	}

	// Invalid policy selector marks policies unavailable with zero partial policies.
	badPol := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "apps"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: []networkingv1.NetworkPolicy{
				{ObjectMeta: metav1.ObjectMeta{Name: "good", Namespace: "apps"}},
				{ObjectMeta: metav1.ObjectMeta{Name: "bad", Namespace: "apps"}, Spec: networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "k", Operator: "Bogus"}}},
				}},
			}})
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	})
	badSnap, err := badPol.GetAccessSnapshot(context.Background(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if badSnap.Sources.Policies != AccessSourceUnavailable || len(badSnap.Policies) != 0 || len(badSnap.Pods[0].Ingress) != 0 {
		t.Fatalf("expected policies unavailable with no partial data, got %+v", badSnap)
	}

	// Optional source pagination error on page 2 returns no partial data.
	prevLimit := accessPageLimit
	accessPageLimit = 1
	t.Cleanup(func() { accessPageLimit = prevLimit })
	latePolErr := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "apps"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			if r.URL.Query().Get("continue") == "" {
				_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []networkingv1.NetworkPolicy{{ObjectMeta: metav1.ObjectMeta{Name: "np1", Namespace: "apps"}}}})
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		}
	})
	lateSnap, err := latePolErr.GetAccessSnapshot(context.Background(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if lateSnap.Sources.Policies != AccessSourceUnavailable || len(lateSnap.Policies) != 0 {
		t.Fatalf("expected unavailable with no partial policies on page 2 error, got %+v", lateSnap)
	}

	// Exceeding max policy cap reports source limit with zero partial policies.
	prevMaxPol := accessMaxPolicies
	accessMaxPolicies = 1
	t.Cleanup(func() { accessMaxPolicies = prevMaxPol })
	limitClient := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{}})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: []networkingv1.NetworkPolicy{
				{ObjectMeta: metav1.ObjectMeta{Name: "np1", Namespace: "apps"}},
				{ObjectMeta: metav1.ObjectMeta{Name: "np2", Namespace: "apps"}},
			}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		}
	})
	limSnap, err := limitClient.GetAccessSnapshot(context.Background(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if limSnap.Sources.Policies != AccessSourceLimit || len(limSnap.Policies) != 0 {
		t.Fatalf("expected limit with no partial policies, got %+v", limSnap)
	}
}

func TestAccessOutputBudgetGuardsPodsPoliciesAndRepeatedRBAC(t *testing.T) {
	// 1. Estimator upper-bound check against actual json.Marshal output (including JSON-escaped chars & UTF-8).
	sample := AccessSnapshot{
		Namespace: "apps",
		AsOf:      1700000000000,
		Pods: []AccessPod{
			{Name: "pod-1", ServiceAccount: "sa-1", HostNetwork: true, Ingress: []string{"pol-1", "pol-2"}, Egress: []string{"pol-1"}},
		},
		Policies: []AccessPolicy{
			{Name: "pol-1", Selector: "all pods", Types: []string{"Ingress", "Egress"}, Ingress: []AccessPolicyRule{{Peers: []string{"ns:apps AND pod:a=b"}, Ports: []string{"TCP/443"}}}, Egress: []AccessPolicyRule{}},
		},
		Bindings: []AccessBinding{
			{Name: "b-1", Kind: "ClusterRoleBinding", RoleKind: "ClusterRole", RoleName: "cr-1", Subjects: []string{"sa-1"}, Resolved: true, Rules: []AccessGrant{
				{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"pods"}, ResourceNames: []string{"a<b>c&\"d\\\n"}, NonResourceURLs: []string{"/test-\u2028-я"}},
			}},
		},
		Sources: AccessSources{Policies: AccessSourceOK, RoleBindings: AccessSourceOK, ClusterRoleBindings: AccessSourceOK, Roles: AccessSourceOK, ClusterRoles: AccessSourceOK},
	}
	est := 256 + estimateJSONStringBytes(sample.Namespace)
	for _, p := range sample.Pods {
		est += 80 + estimateJSONStringBytes(p.Name) + estimateJSONStringBytes(p.ServiceAccount)
		for _, name := range p.Ingress {
			est += estimateJSONStringBytes(name) + 1
		}
		for _, name := range p.Egress {
			est += estimateJSONStringBytes(name) + 1
		}
	}
	for _, pol := range sample.Policies {
		est += estimatePolicyBytes(pol)
	}
	for _, b := range sample.Bindings {
		est += estimateBindingBaseBytes(b) + estimateGrantsBytes(b.Rules)
	}
	actual, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(actual) > est {
		t.Fatalf("estimator underestimated JSON size: actual=%d estimated=%d", len(actual), est)
	}

	// 2. 5000 pods x 200 policies (both Ingress & Egress with long names) exceeds default 8 MiB budget -> 502 LIMIT_EXCEEDED without partial output.
	manyPods := make([]corev1.Pod, 0, 5000)
	for i := 0; i < 5000; i++ {
		manyPods = append(manyPods, corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("workload-pod-%04d", i), Namespace: "apps"},
			Spec:       corev1.PodSpec{ServiceAccountName: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		})
	}
	manyPolicies := make([]networkingv1.NetworkPolicy, 0, 200)
	namePad := strings.Repeat("p", 40)
	for i := 0; i < 200; i++ {
		manyPolicies = append(manyPolicies, networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s-%03d", namePad, i), Namespace: "apps"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			},
		})
	}
	prevPageLimit := accessPageLimit
	accessPageLimit = 5000
	t.Cleanup(func() { accessPageLimit = prevPageLimit })

	polExplosion := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: manyPods})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: manyPolicies})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		}
	})
	if snap, err := polExplosion.GetAccessSnapshot(context.Background(), "apps"); err == nil || string(security.SanitizeK8sError(err).Code) != "LIMIT_EXCEEDED" || len(snap.Pods) != 0 || len(snap.Policies) != 0 {
		t.Fatalf("expected 502 LIMIT_EXCEEDED with empty snapshot for 5000x200 explosion, got pods=%d err=%v", len(snap.Pods), err)
	}

	// 3. Repeated huge RBAC grants across bindings exceeding 8 MiB budget -> 502 LIMIT_EXCEEDED without partial output.
	resNames := make([]string, 80)
	for i := range resNames {
		resNames[i] = fmt.Sprintf("resource-name-padding-%03d-%s", i, strings.Repeat("x", 40))
	}
	bigRule := rbacv1.PolicyRule{Verbs: []string{"get", "list"}, APIGroups: []string{""}, Resources: []string{"configmaps"}, ResourceNames: resNames}
	bigRules := make([]rbacv1.PolicyRule, 150)
	for i := range bigRules {
		bigRules[i] = bigRule
	}
	// 12 bindings * 150 rules = 1800 resolved grants (below 2000 grant cap!), ~9.5+ MiB of repeated ResourceNames.
	repeatedBindings := make([]rbacv1.ClusterRoleBinding, 12)
	for i := range repeatedBindings {
		repeatedBindings[i] = rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("crb-big-%02d", i)},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "big-cr"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: "system:authenticated"}},
		}
	}
	rbacExplosion := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "apps"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleBindingList{Items: repeatedBindings})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			_ = json.NewEncoder(w).Encode(rbacv1.ClusterRoleList{Items: []rbacv1.ClusterRole{{ObjectMeta: metav1.ObjectMeta{Name: "big-cr"}, Rules: bigRules}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		}
	})
	if snap, err := rbacExplosion.GetAccessSnapshot(context.Background(), "apps"); err == nil || string(security.SanitizeK8sError(err).Code) != "LIMIT_EXCEEDED" || len(snap.Bindings) != 0 {
		t.Fatalf("expected 502 LIMIT_EXCEEDED with empty snapshot for repeated RBAC payload, got bindings=%d err=%v", len(snap.Bindings), err)
	}
}
