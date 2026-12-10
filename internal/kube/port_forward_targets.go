package kube

import (
	"context"
	"net/http"
	"sort"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/portforward"
	"nodus/internal/security"
)

const maxPortForwardSlices = 256
const maxPortForwardCandidates = 128

type PortForwardPodChoice struct {
	Name string `json:"podName"`
	UID  string `json:"podUid"`
}

func portForwardInvalid(message string) error {
	return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, message)
}
func portForwardChanged() error {
	return security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Port-forward target changed or is no longer available")
}
func portForwardCandidatesExceeded() error {
	return security.NewAPIError(http.StatusUnprocessableEntity, security.ErrCodeLimitExceeded, "Service has too many EndpointSlices or candidate Pods")
}
func validPortForwardTarget(target portforward.Target) bool {
	return (target.Resource == "pods" || target.Resource == "services") && target.Port != 0 && target.UID != "" && len(target.UID) <= 128 &&
		len(validation.IsDNS1123Label(target.Namespace)) == 0 && len(validation.IsDNS1123Subdomain(target.Name)) == 0
}
func isTCP(p corev1.Protocol) bool { return p == "" || p == corev1.ProtocolTCP }

// ResolvePortForwardTarget revalidates the requested identity. A Service choice
// is explicit; the resolver never silently chooses a replacement replica.
func (c *K8sClient) ResolvePortForwardTarget(ctx context.Context, target portforward.Target, choice *PortForwardPodChoice) (portforward.Pod, error) {
	if !validPortForwardTarget(target) {
		return portforward.Pod{}, portForwardInvalid("Invalid port-forward target")
	}
	if target.Resource == "pods" {
		if choice != nil {
			return portforward.Pod{}, portForwardInvalid("Pod target does not accept a second Pod")
		}
		candidate := portforward.Pod{Namespace: target.Namespace, Name: target.Name, UID: target.UID, Port: target.Port}
		pod, err := c.readForwardPod(ctx, candidate)
		if err != nil {
			return portforward.Pod{}, err
		}
		if !declaresForwardPort(pod, int32(target.Port), "") {
			return portforward.Pod{}, portForwardInvalid("Port is not declared as TCP by a regular container")
		}
		return candidate, nil
	}
	if choice == nil || len(validation.IsDNS1123Subdomain(choice.Name)) != 0 || choice.UID == "" || len(choice.UID) > 128 {
		return portforward.Pod{}, portForwardInvalid("Choose a Ready Pod and its UID")
	}
	candidates, err := c.forwardServicePods(ctx, target, choice)
	if err != nil {
		return portforward.Pod{}, err
	}
	if len(candidates) != 1 {
		return portforward.Pod{}, portForwardChanged()
	}
	return candidates[0], nil
}

// ListPortForwardCandidates returns only identities and declared TCP ports.
// Endpoint addresses never become network destinations.
func (c *K8sClient) ListPortForwardCandidates(ctx context.Context, target portforward.Target) ([]portforward.Pod, error) {
	if !validPortForwardTarget(target) || target.Resource != "services" {
		return nil, portForwardInvalid("Expected a Service port-forward target")
	}
	return c.forwardServicePods(ctx, target, nil)
}

func (c *K8sClient) readForwardPod(ctx context.Context, candidate portforward.Pod) (*corev1.Pod, error) {
	pod, err := c.GetPod(ctx, candidate.Namespace, candidate.Name)
	if apierrors.IsNotFound(err) {
		return nil, portForwardChanged()
	}
	if err != nil {
		return nil, err
	}
	if pod.Name != candidate.Name || pod.Namespace != candidate.Namespace || string(pod.UID) != candidate.UID || pod.Status.Phase != corev1.PodRunning || pod.DeletionTimestamp != nil {
		return nil, portForwardChanged()
	}
	return pod, nil
}

func declaresForwardPort(pod *corev1.Pod, port int32, name string) bool {
	for _, container := range pod.Spec.Containers {
		for _, p := range container.Ports {
			if isTCP(p.Protocol) && p.ContainerPort == port && (name == "" || p.Name == name) {
				return true
			}
		}
	}
	return false
}

func serviceForwardPort(svc *corev1.Service, port uint16) (corev1.ServicePort, error) {
	switch svc.Spec.Type {
	case "", corev1.ServiceTypeClusterIP, corev1.ServiceTypeNodePort, corev1.ServiceTypeLoadBalancer:
	default:
		return corev1.ServicePort{}, portForwardInvalid("Unsupported Service type")
	}
	if svc.Spec.ClusterIP == "" || svc.Spec.ClusterIP == corev1.ClusterIPNone || len(svc.Spec.Selector) == 0 {
		return corev1.ServicePort{}, portForwardInvalid("Service must not be headless and must have a selector")
	}
	var found *corev1.ServicePort
	for _, p := range svc.Spec.Ports {
		if p.Port != int32(port) || !isTCP(p.Protocol) {
			continue
		}
		if found != nil {
			return corev1.ServicePort{}, portForwardInvalid("Service TCP port is ambiguous")
		}
		found = &p
	}
	if found == nil {
		return corev1.ServicePort{}, portForwardInvalid("Selected Service TCP port is not present")
	}
	return *found, nil
}

func ownedServiceEndpointSlice(slice *discoveryv1.EndpointSlice, svc *corev1.Service) bool {
	if slice.Namespace != svc.Namespace || slice.Labels[discoveryv1.LabelServiceName] != svc.Name || slice.DeletionTimestamp != nil {
		return false
	}
	for _, ref := range slice.OwnerReferences {
		if ref.APIVersion == "v1" && ref.Kind == "Service" && ref.Name == svc.Name && ref.UID == svc.UID {
			return true
		}
	}
	return false
}

func sliceForwardPort(slice *discoveryv1.EndpointSlice, port corev1.ServicePort) uint16 {
	var selected uint16
	for _, p := range slice.Ports {
		name := ""
		if p.Name != nil {
			name = *p.Name
		}
		if name != port.Name || p.Protocol != nil && !isTCP(*p.Protocol) {
			continue
		}
		if selected != 0 || p.Port == nil || *p.Port < 1 || *p.Port > 65535 {
			return 0
		}
		selected = uint16(*p.Port)
	}
	return selected
}

func servicePodMatchesPort(pod *corev1.Pod, svcPort corev1.ServicePort, resolved uint16) bool {
	if svcPort.TargetPort.Type == intstr.Int {
		p := svcPort.TargetPort.IntVal
		if p == 0 {
			p = svcPort.Port
		}
		return p == int32(resolved) && declaresForwardPort(pod, p, "")
	}
	if svcPort.TargetPort.Type != intstr.String || svcPort.TargetPort.StrVal == "" {
		return false
	}
	matches := 0
	for _, container := range pod.Spec.Containers {
		for _, p := range container.Ports {
			if p.Name != svcPort.TargetPort.StrVal || !isTCP(p.Protocol) {
				continue
			}
			if p.ContainerPort != int32(resolved) {
				return false
			}
			matches++
		}
	}
	return matches == 1
}

func isForwardServicePodReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func (c *K8sClient) forwardServicePods(ctx context.Context, target portforward.Target, choice *PortForwardPodChoice) ([]portforward.Pod, error) {
	svc, err := c.unaryClientset.CoreV1().Services(target.Namespace).Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, portForwardChanged()
	}
	if err != nil {
		return nil, err
	}
	if svc.Name != target.Name || svc.Namespace != target.Namespace || string(svc.UID) != target.UID || svc.DeletionTimestamp != nil {
		return nil, portForwardChanged()
	}
	port, err := serviceForwardPort(svc, target.Port)
	if err != nil {
		return nil, err
	}
	selector := labels.SelectorFromSet(svc.Spec.Selector)
	options := metav1.ListOptions{LabelSelector: labels.Set{discoveryv1.LabelServiceName: svc.Name}.String(), Limit: 64}
	type key struct{ name, uid string }
	refs := make(map[key]uint16)
	seenSlices := 0
	for {
		page, err := c.unaryClientset.DiscoveryV1().EndpointSlices(target.Namespace).List(ctx, options)
		if err != nil {
			return nil, err
		}
		seenSlices += len(page.Items)
		if seenSlices > maxPortForwardSlices {
			return nil, portForwardCandidatesExceeded()
		}
		for _, slice := range page.Items {
			if !ownedServiceEndpointSlice(&slice, svc) {
				continue
			}
			number := sliceForwardPort(&slice, port)
			if number == 0 {
				continue
			}
			for _, ep := range slice.Endpoints {
				ref := ep.TargetRef
				if ep.Conditions.Ready == nil || !*ep.Conditions.Ready || ep.Conditions.Terminating != nil && *ep.Conditions.Terminating || ref == nil || ref.Kind != "Pod" || (ref.APIVersion != "" && ref.APIVersion != "v1") || ref.Namespace != target.Namespace || ref.UID == "" || len(ref.UID) > 128 || len(validation.IsDNS1123Subdomain(ref.Name)) != 0 {
					continue
				}
				if choice != nil && (choice.Name != ref.Name || choice.UID != string(ref.UID)) {
					continue
				}
				identity := key{ref.Name, string(ref.UID)}
				if prior, exists := refs[identity]; exists && prior != number {
					refs[identity] = 0
				} else {
					refs[identity] = number
				}
				if len(refs) > maxPortForwardCandidates {
					return nil, portForwardCandidatesExceeded()
				}
			}
		}
		if page.Continue == "" {
			break
		}
		if len(page.Items) == 0 || page.Continue == options.Continue || seenSlices >= maxPortForwardSlices {
			return nil, portForwardCandidatesExceeded()
		}
		options.Continue = page.Continue
	}
	out := make([]portforward.Pod, 0, len(refs))
	for key, number := range refs {
		if number == 0 {
			continue
		}
		candidate := portforward.Pod{Namespace: target.Namespace, Name: key.name, UID: key.uid, Port: number}
		pod, err := c.readForwardPod(ctx, candidate)
		if apiErr, ok := err.(*security.APIError); ok && apiErr.Code == security.ErrCodeResourceChanged {
			continue
		}
		if err != nil {
			return nil, err
		}
		if selector.Matches(labels.Set(pod.Labels)) && isForwardServicePodReady(pod) && servicePodMatchesPort(pod, port, number) {
			out = append(out, candidate)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].UID < out[j].UID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
