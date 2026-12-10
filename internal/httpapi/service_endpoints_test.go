package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

func TestServiceEndpointEvidence(t *testing.T) {
	for _, tc := range []struct {
		name        string
		uid         string
		sliceStatus int
		noSelector  bool
		repeat      bool
		wantStatus  int
		wantCode    string
	}{
		{name: "paged conditions", uid: "svc-1", wantStatus: 200},
		{name: "repeated token", uid: "svc-1", repeat: true, wantStatus: 200},
		{name: "403", uid: "svc-1", sliceStatus: 403, wantStatus: 403, wantCode: "FORBIDDEN"},
		{name: "404", uid: "svc-1", sliceStatus: 404, wantStatus: 404, wantCode: "ENDPOINT_SLICES_UNAVAILABLE"},
		{name: "stale service", uid: "recreated", wantStatus: 409, wantCode: "RESOURCE_CHANGED"},
		{name: "no selector", uid: "svc-1", noSelector: true, wantStatus: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var slicesRead atomic.Int32
			server, _, _ := actionHTTPTestServer(t, false, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				const slicesPath = "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices"
				switch r.URL.Path {
				case "/api/v1/namespaces/apps/services/web":
					svc := corev1.Service{
						ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps", UID: "svc-1"},
						Spec:       corev1.ServiceSpec{ClusterIP: "None", PublishNotReadyAddresses: true},
					}
					if !tc.noSelector {
						svc.Spec.Selector = map[string]string{"app": "web"}
					}
					_ = json.NewEncoder(w).Encode(svc)
				case slicesPath:
					slicesRead.Add(1)
					if r.Method != http.MethodGet || r.URL.Query().Get("labelSelector") != "kubernetes.io/service-name=web" ||
						r.URL.Query().Get("limit") == "" {
						t.Errorf("unexpected upstream request %s %s", r.Method, r.URL)
					}
					if tc.sliceStatus != 0 {
						w.WriteHeader(tc.sliceStatus)
						_, _ = io.WriteString(w, `{"message":"upstream-private"}`)
						return
					}
					slice := func(owner string, endpoints ...discoveryv1.Endpoint) discoveryv1.EndpointSlice {
						return discoveryv1.EndpointSlice{
							ObjectMeta: metav1.ObjectMeta{
								Namespace: "apps", Labels: map[string]string{discoveryv1.LabelServiceName: "web"},
								OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: "web", UID: types.UID(owner)}},
							},
							Endpoints: endpoints,
						}
					}
					endpoint := func(uid, ns string, ready, terminating *bool) discoveryv1.Endpoint {
						return discoveryv1.Endpoint{
							Addresses:  []string{"192.0.2.90"},
							TargetRef:  &corev1.ObjectReference{Kind: "Pod", Namespace: ns, Name: "same-name", UID: types.UID(uid)},
							Conditions: discoveryv1.EndpointConditions{Ready: ready, Terminating: terminating},
						}
					}
					page := discoveryv1.EndpointSliceList{}
					switch r.URL.Query().Get("continue") {
					case "":
						page.Continue = "next"
						page.Items = []discoveryv1.EndpointSlice{
							slice("svc-1",
								endpoint("healthy", "apps", ptr.To(true), nil),
								endpoint("conflict", "apps", ptr.To(true), nil),
								endpoint("not-ready", "apps", ptr.To(false), nil),
								endpoint("terminating", "apps", ptr.To(true), ptr.To(true)),
								endpoint("unknown", "apps", nil, nil),
								endpoint("wrong-namespace", "other", ptr.To(true), nil),
							),
							slice("old-svc", endpoint("old-owner", "apps", ptr.To(true), nil)),
						}
					case "next":
						page.Items = []discoveryv1.EndpointSlice{slice("svc-1", endpoint("conflict", "apps", ptr.To(false), nil))}
						if tc.repeat {
							page.Continue = "next"
						}
					default:
						t.Errorf("unexpected continue token %q", r.URL.Query().Get("continue"))
					}
					_ = json.NewEncoder(w).Encode(page)
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/clusters/fixture/service-endpoints/apps/web?uid="+tc.uid, nil)
			resp, err := server.App().Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.wantStatus || resp.Header.Get("Cache-Control") != "no-store" ||
				strings.Contains(string(body), "192.0.2.90") || strings.Contains(string(body), "upstream-private") {
				t.Fatalf("status %d, headers %v, body %s", resp.StatusCode, resp.Header, body)
			}
			if tc.wantCode != "" {
				if !strings.Contains(string(body), tc.wantCode) {
					t.Fatalf("wanted %s, received %s", tc.wantCode, body)
				}
				if tc.wantStatus == 409 && slicesRead.Load() != 0 {
					t.Fatal("loaded slices for a replaced Service")
				}
				return
			}
			var result struct {
				Pods                     map[string]string
				Truncated                bool
				PublishNotReadyAddresses bool
			}
			if err := json.Unmarshal(body, &result); err != nil {
				t.Fatal(err)
			}
			wantPods := map[string]string{
				"healthy": "ready", "not-ready": "not-ready", "terminating": "terminating", "unknown": "unknown", "conflict": "unknown",
			}
			wantCalls := int32(2)
			if tc.noSelector {
				wantPods = map[string]string{}
				wantCalls = 0
			}
			if !reflect.DeepEqual(result.Pods, wantPods) || result.Truncated != tc.repeat ||
				!result.PublishNotReadyAddresses || slicesRead.Load() != wantCalls {
				t.Fatalf("unexpected evidence %s, upstream pages %d", body, slicesRead.Load())
			}
		})
	}
}
