package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"nodus/internal/portforward"
	"nodus/internal/security"
)

const forwardSvcPath = "/api/v1/namespaces/apps/services/web"
const forwardSlicesPath = "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices"
const forwardPodPrefix = "/api/v1/namespaces/apps/pods/"

func forwardService() *corev1.Service {
	return &corev1.Service{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}, ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web", UID: "svc-1"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.1", Selector: map[string]string{"app": "demo"}, Ports: []corev1.ServicePort{{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromString("web")}}}}
}
func forwardPod(name, uid string, port int32) *corev1.Pod {
	return &corev1.Pod{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"}, ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: name, UID: types.UID(uid), Labels: map[string]string{"app": "demo"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Ports: []corev1.ContainerPort{{Name: "web", ContainerPort: port, Protocol: corev1.ProtocolTCP}, {ContainerPort: 1234, Protocol: corev1.ProtocolUDP}}}}, InitContainers: []corev1.Container{{Name: "setup", Ports: []corev1.ContainerPort{{ContainerPort: 4123}}}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
}
func forwardEndpoint(name, uid, ns string) discoveryv1.Endpoint {
	return discoveryv1.Endpoint{Addresses: []string{"192.0.2.20"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}, TargetRef: &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: ns, Name: name, UID: types.UID(uid)}}
}
func forwardSlice(owner string, port int32, eps ...discoveryv1.Endpoint) discoveryv1.EndpointSlice {
	return discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Labels: map[string]string{discoveryv1.LabelServiceName: "web"}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: "web", UID: types.UID(owner)}}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: ptr.To("http"), Port: ptr.To(port)}}, Endpoints: eps}
}
func forwardJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

var svcForwardTarget = portforward.Target{Resource: "services", Namespace: "apps", Name: "web", UID: "svc-1", Port: 80}

func TestPortForwardDirectPodIdentityAndRegularTCPPorts(t *testing.T) {
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != forwardPodPrefix+"one" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		forwardJSON(w, forwardPod("one", "pod-1", 8080))
	})
	target := portforward.Target{Resource: "pods", Namespace: "apps", Name: "one", UID: "pod-1", Port: 8080}
	resolved, err := c.ResolvePortForwardTarget(context.Background(), target, nil)
	if err != nil || resolved.Name != "one" || resolved.Port != 8080 {
		t.Fatalf("invalid resolution %+v: %v", resolved, err)
	}
	for _, port := range []uint16{8081, 1234, 4123} {
		bad := target
		bad.Port = port
		if _, err := c.ResolvePortForwardTarget(context.Background(), bad, nil); err == nil || security.SanitizeK8sError(err).Status != 400 {
			t.Fatalf("unexpected port accepted: %d", port)
		}
	}
	target.UID = "old-uid"
	if _, err := c.ResolvePortForwardTarget(context.Background(), target, nil); err == nil || security.SanitizeK8sError(err).Status != 409 {
		t.Fatalf("stale UID accepted: %v", err)
	}
}

func TestPortForwardServiceUsesVerifiedOwnerReadyPodsAndNamedTargetPorts(t *testing.T) {
	var invalidPodReads atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected write")
		}
		switch r.URL.Path {
		case forwardSvcPath:
			forwardJSON(w, forwardService())
		case forwardSlicesPath:
			if r.URL.Query().Get("labelSelector") != "kubernetes.io/service-name=web" {
				t.Error("service selector missing")
			}
			stale := forwardEndpoint("not-ready", "stale", "apps")
			stale.Conditions.Ready = ptr.To(false)
			gone := forwardEndpoint("gone", "gone", "apps")
			gone.Conditions.Terminating = ptr.To(true)
			invalidOwner := forwardSlice("old-service", 8080, forwardEndpoint("forged", "uid", "apps"))
			one := forwardEndpoint("one", "pod-1", "apps")
			one.TargetRef.APIVersion = "" // EndpointSlice controller leaves it unset.
			wrongVersion := forwardEndpoint("wrong-version", "uid", "apps")
			wrongVersion.TargetRef.APIVersion = "example.invalid/v1"
			first := forwardSlice("svc-1", 8080, one, stale, gone, wrongVersion, forwardEndpoint("other-ns", "uid", "another"), forwardEndpoint("not-selected", "pod-3", "apps"))
			second := forwardSlice("svc-1", 9080, forwardEndpoint("two", "pod-2", "apps"), forwardEndpoint("recreated", "old-uid", "apps"))
			forwardJSON(w, &discoveryv1.EndpointSliceList{TypeMeta: metav1.TypeMeta{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSliceList"}, Items: []discoveryv1.EndpointSlice{invalidOwner, first, second}})
		case forwardPodPrefix + "one":
			forwardJSON(w, forwardPod("one", "pod-1", 8080))
		case forwardPodPrefix + "two":
			forwardJSON(w, forwardPod("two", "pod-2", 9080))
		case forwardPodPrefix + "not-selected":
			p := forwardPod("not-selected", "pod-3", 8080)
			p.Labels["app"] = "different"
			forwardJSON(w, p)
		case forwardPodPrefix + "recreated":
			forwardJSON(w, forwardPod("recreated", "replacement", 9080))
		default:
			invalidPodReads.Add(1)
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	got, err := c.ListPortForwardCandidates(ctx, svcForwardTarget)
	want := []portforward.Pod{{Namespace: "apps", Name: "one", UID: "pod-1", Port: 8080}, {Namespace: "apps", Name: "two", UID: "pod-2", Port: 9080}}
	if err != nil || !reflect.DeepEqual(got, want) || invalidPodReads.Load() != 0 {
		t.Fatalf("unexpected candidates: %+v, err=%v, invalid=%d", got, err, invalidPodReads.Load())
	}
	requested, err := c.ResolvePortForwardTarget(ctx, svcForwardTarget, &PortForwardPodChoice{Name: "two", UID: "pod-2"})
	if err != nil || requested != want[1] {
		t.Fatalf("wrong explicitly chosen Pod %+v: %v", requested, err)
	}
	if _, err := c.ResolvePortForwardTarget(ctx, svcForwardTarget, &PortForwardPodChoice{Name: "two", UID: "stale-uid"}); err == nil || security.SanitizeK8sError(err).Status != 409 {
		t.Fatalf("unexpected implicit reassignment: %v", err)
	}
	if _, err := c.ResolvePortForwardTarget(ctx, svcForwardTarget, nil); err == nil || security.SanitizeK8sError(err).Status != 400 {
		t.Fatalf("missing explicit Pod was accepted: %v", err)
	}
}

func TestPortForwardUnsupportedServiceAndForbiddenDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*corev1.Service)
		code   int
		calls  int32
	}{
		{"headless", func(s *corev1.Service) { s.Spec.ClusterIP = corev1.ClusterIPNone }, 400, 0},
		{"selectorless", func(s *corev1.Service) { s.Spec.Selector = nil }, 400, 0},
		{"external-name", func(s *corev1.Service) { s.Spec.Type = corev1.ServiceTypeExternalName }, 400, 0},
		{"udp", func(s *corev1.Service) { s.Spec.Ports[0].Protocol = corev1.ProtocolUDP }, 400, 0},
		{"old service UID", func(s *corev1.Service) { s.UID = "new" }, 409, 0},
		{"forbidden", func(*corev1.Service) {}, 403, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == forwardSvcPath {
					s := forwardService()
					tc.mutate(s)
					forwardJSON(w, s)
					return
				}
				reads.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(403)
				_ = json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Code: 403, Reason: metav1.StatusReasonForbidden})
			})
			_, err := c.ListPortForwardCandidates(context.Background(), svcForwardTarget)
			if err == nil || security.SanitizeK8sError(err).Status != tc.code || reads.Load() != tc.calls {
				t.Fatalf("status=%d expected, err=%v reads=%d", tc.code, err, reads.Load())
			}
		})
	}
}
