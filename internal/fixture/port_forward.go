package fixture

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	constants "k8s.io/apimachinery/pkg/util/portforward"
	clientforward "k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"
	"k8s.io/utils/ptr"
)

func (f *FakeK8sServer) EnablePortForwardScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := metav1.Now()
	for _, name := range []string{"forward-echo", "forward-denied"} {
		f.pods = append(f.pods, corev1.Pod{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"}, ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", UID: types.UID("fixture-" + name), ResourceVersion: "399", CreationTimestamp: now, Labels: map[string]string{"app": name}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "test", Image: "fixture.invalid/echo", Ports: []corev1.ContainerPort{{Name: "tcp", ContainerPort: 8080, Protocol: corev1.ProtocolTCP}}}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}})
	}
	f.services = append(f.services, corev1.Service{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}, ObjectMeta: metav1.ObjectMeta{Name: "forward-echo", Namespace: "apps", UID: "fixture-forward-service", CreationTimestamp: now, ResourceVersion: "999"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "192.0.2.30", Selector: map[string]string{"app": "forward-echo"}, Ports: []corev1.ServicePort{{Name: "tcp", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromString("tcp")}}}})
	f.portForwardScenarios.Store(true)
}

// ReplacePortForwardFixturePod changes only the synthetic Pod's identity.
func (f *FakeK8sServer) ReplacePortForwardFixturePod() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.pods {
		if f.pods[i].Namespace == "apps" && f.pods[i].Name == "forward-echo" {
			f.pods[i].UID = "fixture-replacement"
		}
	}
}

func (f *FakeK8sServer) handlePortForwardFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.portForwardScenarios.Load() || r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices":
		w.Header().Set("Content-Type", "application/json")
		slice := discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "fixture-echo", Labels: map[string]string{discoveryv1.LabelServiceName: "forward-echo"}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: "forward-echo", UID: "fixture-forward-service"}}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: ptr.To("tcp"), Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(int32(8080))}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.31"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}, TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "apps", Name: "forward-echo", UID: "fixture-forward-echo"}}}}
		_ = json.NewEncoder(w).Encode(discoveryv1.EndpointSliceList{TypeMeta: metav1.TypeMeta{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSliceList"}, Items: []discoveryv1.EndpointSlice{slice}})
		return true
	case "/api/v1/namespaces/apps/pods/forward-denied/portforward":
		http.Error(w, "Synthetic denial", http.StatusForbidden)
		return true
	case "/api/v1/namespaces/apps/pods/forward-echo/portforward":
		upgrader := websocket.Upgrader{Subprotocols: []string{constants.WebsocketsSPDYTunnelingPortForwardV1}}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return true
		}
		tunnel := clientforward.NewTunnelingConnection("fixture", ws)
		defer tunnel.Close()
		conn, err := spdy.NewServerConnection(tunnel, func(stream httpstream.Stream, replied <-chan struct{}) error {
			go func() {
				<-replied
				defer stream.Close()
				if stream.Headers().Get(corev1.StreamType) == corev1.StreamTypeData && stream.Headers().Get(corev1.PortHeader) == "8080" {
					_, _ = io.Copy(stream, stream)
				}
			}()
			return nil
		})
		if err == nil {
			<-conn.CloseChan()
			_ = conn.Close()
		}
		return true
	default:
		return false
	}
}
