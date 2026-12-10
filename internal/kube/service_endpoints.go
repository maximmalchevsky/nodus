package kube

import (
	"context"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/security"
)

const (
	serviceEndpointPageLimit = 64
	serviceEndpointMaxPages  = 4
	serviceEndpointMaxItems  = 4000
)

type endpointReadiness string

const (
	endpointReady       endpointReadiness = "ready"
	endpointNotReady    endpointReadiness = "not-ready"
	endpointTerminating endpointReadiness = "terminating"
	endpointUnknown     endpointReadiness = "unknown"
)

type ServiceEndpointEvidence struct {
	Pods                     map[string]endpointReadiness `json:"pods"`
	Truncated                bool                         `json:"truncated"`
	PublishNotReadyAddresses bool                         `json:"publishNotReadyAddresses"`
}

func endpointConditionState(conditions discoveryv1.EndpointConditions) endpointReadiness {
	switch {
	case conditions.Terminating != nil && *conditions.Terminating:
		return endpointTerminating
	case conditions.Ready == nil:
		return endpointUnknown
	case *conditions.Ready:
		return endpointReady
	default:
		return endpointNotReady
	}
}

// ServiceEndpoints reads declared EndpointSlice conditions, without exposing
// addresses or asserting that traffic reaches a Pod.
func (c *K8sClient) ServiceEndpoints(ctx context.Context, namespace, name, uid string) (ServiceEndpointEvidence, error) {
	out := ServiceEndpointEvidence{Pods: make(map[string]endpointReadiness)}
	if len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Label(name)) != 0 ||
		uid == "" || len(uid) > 128 {
		return out, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid Service target")
	}
	service, err := c.unaryClientset.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return out, err
	}
	if service.Namespace != namespace || service.Name != name || string(service.UID) != uid {
		return out, security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Service identity changed; reopen the resource")
	}
	out.PublishNotReadyAddresses = service.Spec.PublishNotReadyAddresses
	if service.Spec.Type == corev1.ServiceTypeExternalName || len(service.Spec.Selector) == 0 {
		return out, nil
	}

	options := metav1.ListOptions{
		LabelSelector: labels.Set{discoveryv1.LabelServiceName: service.Name}.String(),
		Limit:         serviceEndpointPageLimit,
	}
	seenTokens := make(map[string]struct{})
	seenEndpoints := 0
	for range serviceEndpointMaxPages {
		page, err := c.unaryClientset.DiscoveryV1().EndpointSlices(namespace).List(ctx, options)
		if apierrors.IsNotFound(err) {
			return out, security.NewAPIError(http.StatusNotFound, "ENDPOINT_SLICES_UNAVAILABLE", "EndpointSlice API unavailable")
		}
		if err != nil {
			return out, err
		}
		if len(page.Items) > serviceEndpointPageLimit {
			out.Truncated = true
			return out, nil
		}
		for i := range page.Items {
			slice := &page.Items[i]
			if !ownedServiceEndpointSlice(slice, service) {
				continue
			}
			for _, endpoint := range slice.Endpoints {
				seenEndpoints++
				if seenEndpoints > serviceEndpointMaxItems {
					out.Truncated = true
					return out, nil
				}
				ref := endpoint.TargetRef
				if ref == nil || ref.Kind != "Pod" || ref.Namespace != namespace ||
					(ref.APIVersion != "" && ref.APIVersion != "v1") || ref.UID == "" || len(ref.UID) > 128 {
					continue
				}
				state := endpointConditionState(endpoint.Conditions)
				if prior, exists := out.Pods[string(ref.UID)]; exists && prior != state {
					state = endpointUnknown
				}
				out.Pods[string(ref.UID)] = state
			}
		}
		if page.Continue == "" {
			return out, nil
		}
		if _, repeated := seenTokens[page.Continue]; repeated {
			break
		}
		seenTokens[page.Continue] = struct{}{}
		options.Continue = page.Continue
	}
	out.Truncated = true
	return out, nil
}
