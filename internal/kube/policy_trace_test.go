package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestTraceNetworkPolicyStaticTCPNamedPortsEndPortIPBlockAndHostNetwork(t *testing.T) {
	origNow := policyTraceNow
	fixedNow := time.Date(2026, 12, 22, 22, 0, 0, 0, time.UTC)
	policyTraceNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { policyTraceNow = origNow })

	tcp := corev1.ProtocolTCP
	udp := corev1.ProtocolUDP
	httpsNamed := intstr.FromString("https")
	portRangeStart := intstr.FromInt32(440)
	portRangeEnd := int32(445)
	port80 := intstr.FromInt32(80)

	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rel-client", Namespace: "apps", Labels: map[string]string{"app": "rel-client"}},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rel-server", Namespace: "apps", Labels: map[string]string{"app": "rel-server"}},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name:  "srv",
					Ports: []corev1.ContainerPort{{Name: "https", ContainerPort: 443, Protocol: corev1.ProtocolTCP}},
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "host-pod", Namespace: "apps", Labels: map[string]string{"app": "host-pod"}},
			Spec:       corev1.PodSpec{HostNetwork: true},
		},
	}
	namespaces := []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "apps", Labels: map[string]string{"team": "core"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "other", Labels: map[string]string{"team": "ext"}}},
	}
	policies := []networkingv1.NetworkPolicy{
		{
			// Default policyTypes (empty) with Egress populated => applies to BOTH Ingress & Egress!
			ObjectMeta: metav1.ObjectMeta{Name: "egress-range", Namespace: "apps"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-client"}},
				Egress: []networkingv1.NetworkPolicyEgressRule{
					{
						// Rule 1: IPBlock on matching TCP range -> unknownRules: [1]
						To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}}},
						Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &portRangeStart, EndPort: &portRangeEnd}},
					},
					{
						// Rule 2: UDP only -> ignored for TCP trace
						Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: &portRangeStart, EndPort: &portRangeEnd}},
					},
					{
						// Rule 3: exact NS AND pod selector + named port https (443) -> matchedRules: [3]
						To: []networkingv1.NetworkPolicyPeer{{
							NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"team": "core"}},
							PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-server"}},
						}},
						Ports: []networkingv1.NetworkPolicyPort{{Port: &httpsNamed}},
					},
				},
			},
		},
		{
			// Ingress on rel-server: Rule 1 wrong port (80), Rule 2 ipBlock matching 443 -> unknown!
			ObjectMeta: metav1.ObjectMeta{Name: "ingress-server", Namespace: "apps"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-server"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{
					{
						From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-client"}}}},
						Ports: []networkingv1.NetworkPolicyPort{{Port: &port80}},
					},
					{
						From: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}}},
					},
				},
			},
		},
	}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/api/v1/namespaces":
			_ = json.NewEncoder(w).Encode(corev1.NamespaceList{Items: namespaces})
		case "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies":
			_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: policies})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := client.TraceNetworkPolicy(t.Context(), PolicyTraceRequest{
		FromNamespace: "apps", FromPod: "rel-client",
		ToNamespace: "apps", ToPod: "rel-server",
		Port: 443,
	})
	if err != nil {
		t.Fatal(err)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() {
		t.Fatalf("unexpected asOf: %d", snap.AsOf)
	}
	if snap.Egress.Status != "matched" || len(snap.Egress.Policies) != 1 ||
		!slices.Equal(snap.Egress.Policies[0].MatchedRules, []int{3}) ||
		!slices.Equal(snap.Egress.Policies[0].UnknownRules, []int{1}) {
		t.Fatalf("unexpected egress trace: %+v", snap.Egress)
	}
	if snap.Ingress.Status != "unknown" || len(snap.Ingress.Policies) != 1 ||
		len(snap.Ingress.Policies[0].MatchedRules) != 0 ||
		!slices.Equal(snap.Ingress.Policies[0].UnknownRules, []int{2}) {
		t.Fatalf("unexpected ingress trace: %+v", snap.Ingress)
	}

	// HostNetwork pod -> both directions unknown.
	hostSnap, err := client.TraceNetworkPolicy(t.Context(), PolicyTraceRequest{
		FromNamespace: "apps", FromPod: "host-pod",
		ToNamespace: "apps", ToPod: "rel-server",
		Port: 443,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hostSnap.Egress.Status != "unknown" || hostSnap.Ingress.Status != "unknown" {
		t.Fatalf("hostNetwork trace must be unknown, got egress=%+v ingress=%+v", hostSnap.Egress, hostSnap.Ingress)
	}

	// Missing pod returns 404.
	if _, err := client.TraceNetworkPolicy(t.Context(), PolicyTraceRequest{
		FromNamespace: "apps", FromPod: "missing",
		ToNamespace: "apps", ToPod: "rel-server",
		Port: 443,
	}); err == nil {
		t.Fatal("expected 404 for missing source pod")
	}

	// Validation, budget, 401, cancel.
	if _, err := client.TraceNetworkPolicy(t.Context(), PolicyTraceRequest{
		FromNamespace: "apps", FromPod: "a", ToNamespace: "apps", ToPod: "b", Port: 70000,
	}); err == nil {
		t.Fatal("expected error for invalid port")
	}
	total := policyTraceMaxOutputBytes - 1
	if err := addPolicyTraceOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.TraceNetworkPolicy(t.Context(), PolicyTraceRequest{
		FromNamespace: "apps", FromPod: "a", ToNamespace: "apps", ToPod: "b", Port: 443,
	}); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.TraceNetworkPolicy(ctx, PolicyTraceRequest{
		FromNamespace: "apps", FromPod: "a", ToNamespace: "apps", ToPod: "b", Port: 443,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}

func TestTraceNetworkPolicyCrossNamespaceAndPartialSemantics(t *testing.T) {
	tcp := corev1.ProtocolTCP
	p8080 := intstr.FromInt32(8080)
	p8082 := int32(8082)

	nsAPods := []corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "ns-a", Labels: map[string]string{"role": "client"}},
	}}
	nsBPods := []corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "ns-b", Labels: map[string]string{"role": "server"}},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "srv", Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}}}},
		},
	}}
	namespaces := []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "ns-a", Labels: map[string]string{"env": "prod"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "ns-b", Labels: map[string]string{"env": "data"}}},
	}

	makeClient := func(nsForbidden, polBForbidden bool, polsA, polsB []networkingv1.NetworkPolicy) *K8sClient {
		return newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/namespaces/ns-a/pods":
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: nsAPods})
			case "/api/v1/namespaces/ns-b/pods":
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: nsBPods})
			case "/api/v1/namespaces":
				if nsForbidden {
					w.WriteHeader(http.StatusForbidden)
					_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
					return
				}
				_ = json.NewEncoder(w).Encode(corev1.NamespaceList{Items: namespaces})
			case "/apis/networking.k8s.io/v1/namespaces/ns-a/networkpolicies":
				_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: polsA})
			case "/apis/networking.k8s.io/v1/namespaces/ns-b/networkpolicies":
				if polBForbidden {
					w.WriteHeader(http.StatusForbidden)
					_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
					return
				}
				_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{Items: polsB})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
	}

	req := PolicyTraceRequest{FromNamespace: "ns-a", FromPod: "app", ToNamespace: "ns-b", ToPod: "app", Port: 8080}

	t.Run("podSelector only cannot match remote namespace", func(t *testing.T) {
		polA := []networkingv1.NetworkPolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "egress-pod-only", Namespace: "ns-a"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}}}},
				}},
			},
		}}
		polB := []networkingv1.NetworkPolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "ingress-pod-only", Namespace: "ns-b"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{
					From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}}}},
				}},
			},
		}}
		snap, err := makeClient(false, false, polA, polB).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Egress.Status != "no-match" || snap.Ingress.Status != "no-match" {
			t.Fatalf("podSelector-only must not match remote ns, got egress=%+v ingress=%+v", snap.Egress, snap.Ingress)
		}
	})

	t.Run("namespaceSelector AND podSelector require both", func(t *testing.T) {
		makePols := func(nsVal, podVal string) ([]networkingv1.NetworkPolicy, []networkingv1.NetworkPolicy) {
			return []networkingv1.NetworkPolicy{{
					ObjectMeta: metav1.ObjectMeta{Name: "egress-both", Namespace: "ns-a"},
					Spec: networkingv1.NetworkPolicySpec{
						PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
						PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
						Egress: []networkingv1.NetworkPolicyEgressRule{{
							To: []networkingv1.NetworkPolicyPeer{{
								NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": nsVal}},
								PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": podVal}},
							}},
						}},
					},
				}}, []networkingv1.NetworkPolicy{{
					ObjectMeta: metav1.ObjectMeta{Name: "ingress-both", Namespace: "ns-b"},
					Spec: networkingv1.NetworkPolicySpec{
						PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}},
						PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
						Ingress: []networkingv1.NetworkPolicyIngressRule{{
							From: []networkingv1.NetworkPolicyPeer{{
								NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
								PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
							}},
						}},
					},
				}}
		}
		// Matching namespace, wrong pod -> egress no-match.
		polA, polB := makePols("data", "wrong")
		snap, err := makeClient(false, false, polA, polB).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Egress.Status != "no-match" || snap.Ingress.Status != "matched" {
			t.Fatalf("expected egress no-match (wrong pod) and ingress matched, got egress=%+v ingress=%+v", snap.Egress, snap.Ingress)
		}
		// Wrong namespace, matching pod -> egress no-match.
		polA, polB = makePols("wrong", "server")
		snap, err = makeClient(false, false, polA, polB).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Egress.Status != "no-match" || snap.Ingress.Status != "matched" {
			t.Fatalf("expected egress no-match (wrong ns) and ingress matched, got egress=%+v ingress=%+v", snap.Egress, snap.Ingress)
		}
		// Both match -> matched.
		polA, polB = makePols("data", "server")
		snap, err = makeClient(false, false, polA, polB).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Egress.Status != "matched" || snap.Ingress.Status != "matched" {
			t.Fatalf("expected both matched, got egress=%+v ingress=%+v", snap.Egress, snap.Ingress)
		}
	})

	t.Run("partial namespace RBAC distinguishes unknown vs known predicates", func(t *testing.T) {
		polA := []networkingv1.NetworkPolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "egress-ns-sel", Namespace: "ns-a"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "data"}},
						PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}},
					}},
				}},
			},
		}}
		// Egress with namespaceSelector + wrong podSelector: pod mismatch is known false -> no-match even if namespaces forbidden!
		polAKnownFalse := []networkingv1.NetworkPolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "egress-known-false", Namespace: "ns-a"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "data"}},
						PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": "wrong"}},
					}},
				}},
			},
		}}
		// Ingress with empty peers matches any peer without needing namespace labels -> matched!
		polB := []networkingv1.NetworkPolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "ingress-any-peer", Namespace: "ns-b"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
			},
		}}
		snap, err := makeClient(true, false, polA, polB).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Sources.Namespaces != IncidentSourceForbidden || snap.Egress.Status != "unknown" || snap.Ingress.Status != "matched" {
			t.Fatalf("expected namespaces forbidden, egress unknown, ingress matched, got %+v", snap)
		}
		snap2, err := makeClient(true, false, polAKnownFalse, polB).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap2.Egress.Status != "no-match" || snap2.Ingress.Status != "matched" {
			t.Fatalf("known false podSelector AND unknown namespaceSelector must evaluate no-match, got %+v", snap2)
		}
	})

	t.Run("unreadable policies on one side do not suppress readable side", func(t *testing.T) {
		polA := []networkingv1.NetworkPolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-egress", Namespace: "ns-a"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "data"}},
						PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}},
					}},
				}},
			},
		}}
		snap, err := makeClient(false, true, polA, nil).TraceNetworkPolicy(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Sources.Policies != IncidentSourceForbidden || snap.Egress.Status != "matched" || snap.Ingress.Status != "unknown" {
			t.Fatalf("readable ns-a egress must stay matched when ns-b policies forbidden, got %+v", snap)
		}
	})

	t.Run("inclusive port range boundaries and default-deny additive", func(t *testing.T) {
		polA := []networkingv1.NetworkPolicy{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "default-deny-egress", Namespace: "ns-a"},
				Spec: networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "allow-range", Namespace: "ns-a"},
				Spec: networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "client"}},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
					Egress: []networkingv1.NetworkPolicyEgressRule{{
						Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &p8080, EndPort: &p8082}},
					}},
				},
			},
		}
		polB := []networkingv1.NetworkPolicy{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "default-deny-ingress", Namespace: "ns-b"},
				Spec: networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "allow-range-in", Namespace: "ns-b"},
				Spec: networkingv1.NetworkPolicySpec{
					PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "server"}},
					PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
					Ingress: []networkingv1.NetworkPolicyIngressRule{{
						Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &p8080, EndPort: &p8082}},
					}},
				},
			},
		}
		client := makeClient(false, false, polA, polB)
		for _, tc := range []struct {
			port int
			want string
		}{
			{8079, "no-match"},
			{8080, "matched"},
			{8082, "matched"},
			{8083, "no-match"},
		} {
			r := req
			r.Port = tc.port
			snap, err := client.TraceNetworkPolicy(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			if snap.Egress.Status != tc.want || snap.Ingress.Status != tc.want {
				t.Fatalf("port %d: expected %s, got egress=%+v ingress=%+v", tc.port, tc.want, snap.Egress, snap.Ingress)
			}
			if tc.want == "matched" {
				if len(snap.Egress.Policies) != 2 || snap.Egress.Policies[0].Name != "allow-range" ||
					!slices.Equal(snap.Egress.Policies[0].MatchedRules, []int{1}) ||
					snap.Egress.Policies[1].Name != "default-deny-egress" || len(snap.Egress.Policies[1].MatchedRules) != 0 {
					t.Fatalf("port %d: default-deny additive egress mismatch: %+v", tc.port, snap.Egress)
				}
			}
		}
	})
}
