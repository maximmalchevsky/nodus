package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestServicesAction(t *testing.T) {
	created := metav1.NewTime(time.Unix(1700003000, 0))

	t.Run("mapping-loadbalancer-named-ports-selector-no-annotations", func(t *testing.T) {
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.ServiceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceList"},
				Items: []corev1.Service{
					{
						ObjectMeta: metav1.ObjectMeta{
							UID:               "s-1",
							Name:              "api",
							Namespace:         "apps",
							CreationTimestamp: created,
							Annotations:       map[string]string{"secret": "svc-secret-annotation"},
						},
						Spec: corev1.ServiceSpec{
							Type:        corev1.ServiceTypeLoadBalancer,
							ClusterIP:   "10.96.0.10",
							ExternalIPs: []string{"198.51.100.2", "198.51.100.1"},
							Selector:    map[string]string{"tier": "backend", "app": "api"},
							Ports: []corev1.ServicePort{
								{Name: "http", Port: 80, NodePort: 30080, Protocol: corev1.ProtocolTCP},
								{Port: 53, Protocol: corev1.ProtocolUDP},
								{Name: "metrics", Port: 9090},
							},
						},
						Status: corev1.ServiceStatus{
							LoadBalancer: corev1.LoadBalancerStatus{
								Ingress: []corev1.LoadBalancerIngress{
									{IP: "198.51.100.1"},
									{Hostname: "lb.example.test"},
								},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "s-2", Name: "ext", Namespace: "apps"},
						Spec: corev1.ServiceSpec{
							Type:         corev1.ServiceTypeExternalName,
							ExternalName: "db.internal.test",
						},
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "services",
			"kubeconfig": kc,
		}), 5*time.Second)

		if seenPath != "/api/v1/services" {
			t.Fatalf("expected /api/v1/services, got %q", seenPath)
		}
		if strings.Contains(raw, "svc-secret-annotation") || strings.Contains(raw, "null") {
			t.Fatalf("unexpected secret or null in services response: %s", raw)
		}

		var resp ServicesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || len(resp.Services) != 2 {
			t.Fatalf("unexpected services response: %+v", resp)
		}
		s0 := resp.Services[0]
		if s0.UID != "s-1" || s0.Type != "LoadBalancer" || s0.ClusterIP != "10.96.0.10" || s0.CreatedAt != 1700003000 {
			t.Fatalf("unexpected s0: %+v", s0)
		}
		if strings.Join(s0.ExternalIPs, ",") != "198.51.100.1,lb.example.test,198.51.100.2" {
			t.Fatalf("unexpected externalIPs: %v", s0.ExternalIPs)
		}
		if strings.Join(s0.Ports, ",") != "http 80:30080/TCP,53/UDP,metrics 9090/TCP" {
			t.Fatalf("unexpected ports: %v", s0.Ports)
		}
		if strings.Join(s0.Selector, ",") != "app=api,tier=backend" {
			t.Fatalf("expected sorted selector, got %v", s0.Selector)
		}
		s1 := resp.Services[1]
		if s1.Type != "ExternalName" || s1.ClusterIP != "None" || s1.ExternalName != "db.internal.test" {
			t.Fatalf("unexpected s1: %+v", s1)
		}
	})

	t.Run("namespace-validation-rbac-pagination-non-null", func(t *testing.T) {
		var hits atomic.Int32
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenPath = r.URL.Path
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.ServiceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceList"},
				ListMeta: metav1.ListMeta{Continue: "stuck-svc"},
				Items:    []corev1.Service{},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		badResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "services",
			"kubeconfig": kc,
			"namespace":  "BAD/NS",
		}), 5*time.Second)
		assertErrorCode(t, badResp, errInvalidRequest)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits on invalid namespace, got %d", hits.Load())
		}

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "services",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)
		if seenPath != "/api/v1/namespaces/apps/services" {
			t.Fatalf("expected namespaced services path, got %q", seenPath)
		}
		if !strings.Contains(raw, `"services":[]`) || !strings.Contains(raw, `"truncated":true`) || hits.Load() != 2 {
			t.Fatalf("unexpected duplicate-token/non-null result: raw=%s hits=%d", raw, hits.Load())
		}

		forbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Message:  "secret-svc-rbac",
			})
		}))
		defer forbSrv.Close()
		forbKC := makeKubeconfig(t, forbSrv.URL, serverCAPEM(t, forbSrv), "tok-1", false)
		forbResp, forbRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "services",
			"kubeconfig": forbKC,
		}), 5*time.Second)
		assertErrorCode(t, forbResp, errForbidden)
		if strings.Contains(forbRaw, "secret-svc-rbac") {
			t.Fatalf("raw RBAC message leaked: %s", forbRaw)
		}
	})
}

func TestIngressesAction(t *testing.T) {
	created := metav1.NewTime(time.Unix(1700004000, 0))
	className := "nginx"
	pathType := networkingv1.PathTypePrefix

	t.Run("mapping-wildcard-default-backend-tls-no-secrets-or-annotations", func(t *testing.T) {
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
			}
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(networkingv1.IngressList{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
				Items: []networkingv1.Ingress{
					{
						ObjectMeta: metav1.ObjectMeta{
							UID:               "i-1",
							Name:              "web",
							Namespace:         "apps",
							CreationTimestamp: created,
							Annotations:       map[string]string{"kubernetes.io/ingress.class": "must-ignore-annotation"},
						},
						Spec: networkingv1.IngressSpec{
							IngressClassName: &className,
							DefaultBackend: &networkingv1.IngressBackend{
								Service: &networkingv1.IngressServiceBackend{
									Name: "fallback",
									Port: networkingv1.ServiceBackendPort{Name: "http"},
								},
							},
							Rules: []networkingv1.IngressRule{
								{
									Host: "api.example.test",
									IngressRuleValue: networkingv1.IngressRuleValue{
										HTTP: &networkingv1.HTTPIngressRuleValue{
											Paths: []networkingv1.HTTPIngressPath{
												{
													Path:     "/v1",
													PathType: &pathType,
													Backend: networkingv1.IngressBackend{
														Service: &networkingv1.IngressServiceBackend{
															Name: "api",
															Port: networkingv1.ServiceBackendPort{Number: 8080},
														},
													},
												},
											},
										},
									},
								},
								{
									IngressRuleValue: networkingv1.IngressRuleValue{
										HTTP: &networkingv1.HTTPIngressRuleValue{
											Paths: []networkingv1.HTTPIngressPath{
												{
													Backend: networkingv1.IngressBackend{
														Resource: &corev1.TypedLocalObjectReference{Kind: "Bucket", Name: "assets"},
													},
												},
											},
										},
									},
								},
							},
							TLS: []networkingv1.IngressTLS{
								{Hosts: []string{"api.example.test", "api.example.test", "admin.example.test"}, SecretName: "tls-secret-name-must-not-leak"},
							},
						},
						Status: networkingv1.IngressStatus{
							LoadBalancer: networkingv1.IngressLoadBalancerStatus{
								Ingress: []networkingv1.IngressLoadBalancerIngress{
									{IP: "203.0.113.10"},
									{Hostname: "ing.example.test"},
								},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							UID:         "i-2",
							Name:        "empty",
							Namespace:   "apps",
							Annotations: map[string]string{"kubernetes.io/ingress.class": "legacy-ignored"},
						},
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "ingresses",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)

		if seenPath != "/apis/networking.k8s.io/v1/namespaces/apps/ingresses" {
			t.Fatalf("expected namespaced ingresses path, got %q", seenPath)
		}
		for _, forbidden := range []string{"tls-secret-name-must-not-leak", "must-ignore-annotation", "legacy-ignored", "null"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("unexpected %q leaked in ingresses response: %s", forbidden, raw)
			}
		}

		var resp IngressesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		i0 := resp.Ingresses[0]
		if i0.IngressClass != "nginx" || i0.CreatedAt != 1700004000 {
			t.Fatalf("unexpected i0: %+v", i0)
		}
		if strings.Join(i0.Hosts, ",") != "api.example.test,*" {
			t.Fatalf("unexpected hosts: %v", i0.Hosts)
		}
		if strings.Join(i0.Addresses, ",") != "203.0.113.10,ing.example.test" {
			t.Fatalf("unexpected addresses: %v", i0.Addresses)
		}
		if strings.Join(i0.Routes, "|") != "default -> fallback:http|api.example.test/v1 -> api:8080|*/ -> Bucket/assets" {
			t.Fatalf("unexpected routes: %v", i0.Routes)
		}
		if strings.Join(i0.TLSHosts, ",") != "api.example.test,admin.example.test" {
			t.Fatalf("unexpected tlsHosts: %v", i0.TLSHosts)
		}
		if resp.Ingresses[1].IngressClass != "" || len(resp.Ingresses[1].Hosts) != 0 {
			t.Fatalf("expected annotation class ignored on i-2, got %+v", resp.Ingresses[1])
		}
	})

	t.Run("rbac-and-pagination-cap", func(t *testing.T) {
		const total = 2010
		var pages atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pages.Add(1)
			offset := 0
			if c := r.URL.Query().Get("continue"); c != "" {
				_, _ = fmt.Sscanf(c, "off-%d", &offset)
			}
			limit := listPageSize
			_, _ = fmt.Sscanf(r.URL.Query().Get("limit"), "%d", &limit)
			end := offset + limit
			if end > total {
				end = total
			}
			items := make([]networkingv1.Ingress, 0, end-offset)
			for i := offset; i < end; i++ {
				items = append(items, networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{UID: types.UID(fmt.Sprintf("i-%d", i)), Name: fmt.Sprintf("ing-%d", i), Namespace: "apps"}})
			}
			next := ""
			if end < total {
				next = fmt.Sprintf("off-%d", end)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(networkingv1.IngressList{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
				ListMeta: metav1.ListMeta{Continue: next},
				Items:    items,
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "ingresses",
			"kubeconfig": kc,
		}), 5*time.Second)
		var resp IngressesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Ingresses) != maxListItems || !resp.Truncated || pages.Load() != 4 {
			t.Fatalf("unexpected paginated ingresses: len=%d truncated=%v pages=%d", len(resp.Ingresses), resp.Truncated, pages.Load())
		}

		forbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Message:  "secret-ing-rbac",
			})
		}))
		defer forbSrv.Close()
		forbKC := makeKubeconfig(t, forbSrv.URL, serverCAPEM(t, forbSrv), "tok-1", false)
		forbResp, forbRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "ingresses",
			"kubeconfig": forbKC,
		}), 5*time.Second)
		assertErrorCode(t, forbResp, errForbidden)
		if strings.Contains(forbRaw, "secret-ing-rbac") {
			t.Fatalf("raw RBAC message leaked: %s", forbRaw)
		}
	})
}

func TestEventsAction(t *testing.T) {
	tCreated := metav1.NewTime(time.Unix(1700005000, 0))
	tFirst := metav1.NewTime(time.Unix(1700005100, 0))
	tLast := metav1.NewTime(time.Unix(1700005200, 0))
	tEvent := metav1.NewMicroTime(time.Unix(1700005300, 0))
	tSeries := metav1.NewMicroTime(time.Unix(1700005400, 0))

	t.Run("series-eventtime-fallbacks-message-cap-sorted-no-annotations", func(t *testing.T) {
		longMsg := strings.Repeat("x", maxEventMessageBytes-2) + "😀trailing"
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/events" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.EventList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
				Items: []corev1.Event{
					{
						ObjectMeta:     metav1.ObjectMeta{UID: "e-legacy", Name: "ev-legacy", Namespace: "apps", CreationTimestamp: tCreated, Annotations: map[string]string{"secret": "ev-secret-ann"}},
						Type:           corev1.EventTypeWarning,
						Reason:         "BackOff",
						InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "api-0"},
						Source:         corev1.EventSource{Component: "kubelet", Host: "node-1"},
						Message:        longMsg,
						Count:          7,
						FirstTimestamp: tFirst,
						LastTimestamp:  tLast,
					},
					{
						ObjectMeta:          metav1.ObjectMeta{UID: "e-series", Name: "ev-series", Namespace: "apps", CreationTimestamp: tCreated},
						Reason:              "Pulled",
						InvolvedObject:      corev1.ObjectReference{Kind: "Pod", Name: "web-0"},
						ReportingController: "kubelet",
						ReportingInstance:   "node-2",
						EventTime:           tEvent,
						Series:              &corev1.EventSeries{Count: 12, LastObservedTime: tSeries},
						Message:             "image pulled",
					},
					{
						ObjectMeta:     metav1.ObjectMeta{UID: "e-eventtime", Name: "ev-time", Namespace: "ops"},
						InvolvedObject: corev1.ObjectReference{Kind: "Node"},
						EventTime:      tEvent,
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "events",
			"kubeconfig": kc,
		}), 5*time.Second)

		if strings.Contains(raw, "ev-secret-ann") || strings.Contains(raw, "null") {
			t.Fatalf("unexpected secret or null in events response: %s", raw)
		}

		var resp EventsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || len(resp.Events) != 3 {
			t.Fatalf("unexpected events response: %+v", resp)
		}
		// Sorted newest lastSeen first: e-series (5400), e-eventtime (5300), e-legacy (5200).
		e0 := resp.Events[0]
		if e0.UID != "e-series" || e0.Type != "Normal" || e0.Count != 12 || e0.LastSeen != 1700005400 || e0.FirstSeen != 1700005300 || e0.Source != "kubelet/node-2" {
			t.Fatalf("unexpected e0: %+v", e0)
		}
		e1 := resp.Events[1]
		if e1.UID != "e-eventtime" || e1.Object != "Node" || e1.Count != 1 || e1.LastSeen != 1700005300 || e1.FirstSeen != 1700005300 || e1.CreatedAt != 0 {
			t.Fatalf("unexpected e1: %+v", e1)
		}
		e2 := resp.Events[2]
		if e2.UID != "e-legacy" || e2.Type != "Warning" || e2.Object != "Pod/api-0" || e2.Source != "kubelet/node-1" || e2.Count != 7 || e2.FirstSeen != 1700005100 || e2.LastSeen != 1700005200 {
			t.Fatalf("unexpected e2: %+v", e2)
		}
		if len(e2.Message) != maxEventMessageBytes-2 || !utf8.ValidString(e2.Message) {
			t.Fatalf("expected UTF-8-safe capped message len %d, got len=%d", maxEventMessageBytes-2, len(e2.Message))
		}
	})

	t.Run("page-limit-and-rbac", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.EventList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
				ListMeta: metav1.ListMeta{Continue: fmt.Sprintf("ev-%d", n)},
				Items:    []corev1.Event{},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "events",
			"kubeconfig": kc,
		}), 5*time.Second)
		if !strings.Contains(raw, `"events":[]`) || !strings.Contains(raw, `"truncated":true`) || calls.Load() != maxListPages {
			t.Fatalf("unexpected page-limit events result: raw=%s calls=%d", raw, calls.Load())
		}

		forbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Message:  "secret-events-rbac",
			})
		}))
		defer forbSrv.Close()
		forbKC := makeKubeconfig(t, forbSrv.URL, serverCAPEM(t, forbSrv), "tok-1", false)
		forbResp, forbRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "events",
			"kubeconfig": forbKC,
			"namespace":  "apps",
		}), 5*time.Second)
		assertErrorCode(t, forbResp, errForbidden)
		if strings.Contains(forbRaw, "secret-events-rbac") {
			t.Fatalf("raw RBAC message leaked: %s", forbRaw)
		}
	})
}
