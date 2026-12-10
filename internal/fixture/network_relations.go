package fixture

import (
	"encoding/json"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func (f *FakeK8sServer) handleNetworkRelationFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.networkRelationScenarios.Load() || r.Method != http.MethodGet ||
		r.URL.Path != "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices" ||
		r.URL.Query().Get("labelSelector") != discoveryv1.LabelServiceName+"=web-service" {
		return false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	slice := discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "apps", Name: "web-service-ipv4",
			Labels: map[string]string{discoveryv1.LabelServiceName: "web-service"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1", Kind: "Service", Name: "web-service", UID: "svc-uid-01",
			}},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
	}
	for _, pod := range f.pods {
		if pod.Namespace != "apps" || pod.Labels["app"] != "frontend" {
			continue
		}
		ready := false
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodReady {
				ready = condition.Status == corev1.ConditionTrue
				break
			}
		}
		address := "192.0.2.31"
		if !ready {
			address = "192.0.2.32"
		}
		slice.Endpoints = append(slice.Endpoints, discoveryv1.Endpoint{
			Addresses:  []string{address},
			Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(ready)},
			TargetRef: &corev1.ObjectReference{
				Kind: "Pod", Namespace: pod.Namespace, UID: pod.UID, Name: pod.Name,
			},
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(discoveryv1.EndpointSliceList{
		TypeMeta: metav1.TypeMeta{APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSliceList"},
		Items:    []discoveryv1.EndpointSlice{slice},
	})
	return true
}
