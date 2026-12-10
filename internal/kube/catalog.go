package kube

import (
	"fmt"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ResourceScope defines cluster-wide or namespaced scope.
type ResourceScope string

const (
	ScopeCluster    ResourceScope = "cluster"
	ScopeNamespaced ResourceScope = "namespaced"
)

// ResourceDescriptor describes one of the 17 canonical Kubernetes resources.
type ResourceDescriptor struct {
	Key        string
	Group      string
	Version    string
	Kind       string
	Scope      ResourceScope
	Namespaced bool
}

// GroupVersionKind returns the schema.GroupVersionKind.
func (d ResourceDescriptor) GroupVersionKind() schema.GroupVersionKind {
	return schema.GroupVersionKind{
		Group:   d.Group,
		Version: d.Version,
		Kind:    d.Kind,
	}
}

// CanonicalDescriptors contains the 17 allowed resources per contract.
var CanonicalDescriptors = map[string]ResourceDescriptor{
	// Core v1 - Cluster scoped
	"nodes": {
		Key:        "nodes",
		Group:      "",
		Version:    "v1",
		Kind:       "Node",
		Scope:      ScopeCluster,
		Namespaced: false,
	},
	"namespaces": {
		Key:        "namespaces",
		Group:      "",
		Version:    "v1",
		Kind:       "Namespace",
		Scope:      ScopeCluster,
		Namespaced: false,
	},
	"persistentvolumes": {
		Key:        "persistentvolumes",
		Group:      "",
		Version:    "v1",
		Kind:       "PersistentVolume",
		Scope:      ScopeCluster,
		Namespaced: false,
	},

	// Core v1 - Namespaced
	"pods": {
		Key:        "pods",
		Group:      "",
		Version:    "v1",
		Kind:       "Pod",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"events": {
		Key:        "events",
		Group:      "",
		Version:    "v1",
		Kind:       "Event",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"services": {
		Key:        "services",
		Group:      "",
		Version:    "v1",
		Kind:       "Service",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"configmaps": {
		Key:        "configmaps",
		Group:      "",
		Version:    "v1",
		Kind:       "ConfigMap",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"secrets": {
		Key:        "secrets",
		Group:      "",
		Version:    "v1",
		Kind:       "Secret",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"persistentvolumeclaims": {
		Key:        "persistentvolumeclaims",
		Group:      "",
		Version:    "v1",
		Kind:       "PersistentVolumeClaim",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},

	// Apps v1 - Namespaced
	"deployments": {
		Key:        "deployments",
		Group:      "apps",
		Version:    "v1",
		Kind:       "Deployment",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"replicasets": {
		Key:        "replicasets",
		Group:      "apps",
		Version:    "v1",
		Kind:       "ReplicaSet",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"statefulsets": {
		Key:        "statefulsets",
		Group:      "apps",
		Version:    "v1",
		Kind:       "StatefulSet",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"daemonsets": {
		Key:        "daemonsets",
		Group:      "apps",
		Version:    "v1",
		Kind:       "DaemonSet",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},

	// Batch v1 - Namespaced
	"jobs": {
		Key:        "jobs",
		Group:      "batch",
		Version:    "v1",
		Kind:       "Job",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"cronjobs": {
		Key:        "cronjobs",
		Group:      "batch",
		Version:    "v1",
		Kind:       "CronJob",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},

	// Networking v1 - Namespaced
	"ingresses": {
		Key:        "ingresses",
		Group:      "networking.k8s.io",
		Version:    "v1",
		Kind:       "Ingress",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
	"networkpolicies": {
		Key:        "networkpolicies",
		Group:      "networking.k8s.io",
		Version:    "v1",
		Kind:       "NetworkPolicy",
		Scope:      ScopeNamespaced,
		Namespaced: true,
	},
}

// LookupDescriptor finds the resource descriptor by key.
func LookupDescriptor(resource string) (ResourceDescriptor, bool) {
	desc, ok := CanonicalDescriptors[strings.ToLower(resource)]
	return desc, ok
}

// ValidateScope checks if the given namespace is valid for the resource scope.
// For cluster-scoped: namespace must be "" or "_cluster".
// For namespaced:
// - in list context: "*" or "" means all namespaces, or a specific namespace. "_cluster" is forbidden.
// - in get context (isGet=true): must be a specific namespace (not empty, not "*", not "_cluster").
func ValidateScope(desc ResourceDescriptor, namespace string, isGet bool) error {
	if desc.Scope == ScopeCluster {
		if namespace != "" && namespace != "_cluster" {
			return fmt.Errorf("resource %q is cluster-scoped and cannot be scoped to namespace %q", desc.Key, namespace)
		}
		return nil
	}

	// Namespaced
	if namespace == "_cluster" {
		return fmt.Errorf("resource %q is namespaced and cannot use cluster scope", desc.Key)
	}

	if isGet {
		if namespace == "" || namespace == "*" {
			return fmt.Errorf("resource %q is namespaced; a specific namespace is required", desc.Key)
		}
	}

	return nil
}

// SecretMetadataAllowlist contains standard safe metadata fields for public Secret views.
type SecretMetadataAllowlist struct {
	Name              string                  `json:"name,omitempty"`
	Namespace         string                  `json:"namespace,omitempty"`
	UID               string                  `json:"uid,omitempty"`
	ResourceVersion   string                  `json:"resourceVersion,omitempty"`
	CreationTimestamp *metav1.Time            `json:"creationTimestamp,omitempty"`
	DeletionTimestamp *metav1.Time            `json:"deletionTimestamp,omitempty"`
	Generation        int64                   `json:"generation,omitempty"`
	Labels            map[string]string       `json:"labels,omitempty"`
	OwnerReferences   []metav1.OwnerReference `json:"ownerReferences,omitempty"`
}

// SecretPublicView represents the contract-mandated public view of a Secret.
// Whitelist metadata: name, namespace, uid, resourceVersion, creationTimestamp, deletionTimestamp, generation, labels, ownerReferences.
// ALL annotations and managedFields are stripped. data/stringData are omitted completely.
type SecretPublicView struct {
	APIVersion string                  `json:"apiVersion"`
	Kind       string                  `json:"kind"`
	Metadata   SecretMetadataAllowlist `json:"metadata"`
	Type       corev1.SecretType       `json:"type,omitempty"`
	Immutable  *bool                   `json:"immutable,omitempty"`
	DataKeys   []string                `json:"dataKeys"`
	Redacted   bool                    `json:"redacted"`
}

// ProjectSecret creates a safe public Secret projection from a typed corev1.Secret.
func ProjectSecret(s *corev1.Secret) *SecretPublicView {
	if s == nil {
		return nil
	}

	// Extract and sort data keys
	keySet := make(map[string]struct{})
	for k := range s.Data {
		keySet[k] = struct{}{}
	}
	for k := range s.StringData {
		keySet[k] = struct{}{}
	}

	dataKeys := make([]string, 0, len(keySet))
	for k := range keySet {
		dataKeys = append(dataKeys, k)
	}
	sort.Strings(dataKeys)

	// Copy labels to avoid shared mutation
	var labels map[string]string
	if len(s.Labels) > 0 {
		labels = make(map[string]string, len(s.Labels))
		for k, v := range s.Labels {
			labels[k] = v
		}
	}

	// Copy ownerReferences
	var ownerRefs []metav1.OwnerReference
	if len(s.OwnerReferences) > 0 {
		ownerRefs = make([]metav1.OwnerReference, len(s.OwnerReferences))
		copy(ownerRefs, s.OwnerReferences)
	}

	var creationTimestamp *metav1.Time
	if !s.CreationTimestamp.IsZero() {
		ts := s.CreationTimestamp
		creationTimestamp = &ts
	}

	var deletionTimestamp *metav1.Time
	if s.DeletionTimestamp != nil {
		ts := *s.DeletionTimestamp
		deletionTimestamp = &ts
	}

	var immutable *bool
	if s.Immutable != nil {
		val := *s.Immutable
		immutable = &val
	}

	return &SecretPublicView{
		APIVersion: "v1",
		Kind:       "Secret",
		Metadata: SecretMetadataAllowlist{
			Name:              s.Name,
			Namespace:         s.Namespace,
			UID:               string(s.UID),
			ResourceVersion:   s.ResourceVersion,
			CreationTimestamp: creationTimestamp,
			DeletionTimestamp: deletionTimestamp,
			Generation:        s.Generation,
			Labels:            labels,
			OwnerReferences:   ownerRefs,
		},
		Type:      s.Type,
		Immutable: immutable,
		DataKeys:  dataKeys,
		Redacted:  true,
	}
}

// NormalizeObject sets TypeMeta, strips managedFields, and deep copies if needed.
// If the object is a Secret, it returns the safe SecretPublicView projection.
func NormalizeObject(obj runtime.Object) any {
	if obj == nil {
		return nil
	}

	switch o := obj.(type) {
	case *corev1.Secret:
		return ProjectSecret(o)
	}

	// Deep copy to prevent mutating shared cache/objects
	copied := obj.DeepCopyObject()

	// Strip managedFields
	if accessor, ok := copied.(metav1.Object); ok {
		accessor.SetManagedFields(nil)
	}

	// Typed Kubernetes objects expose TypeMeta through runtime.ObjectKind.
	// They do not necessarily implement metav1.Type.
	if gvk := InferGVK(copied); gvk.Kind != "" {
		copied.GetObjectKind().SetGroupVersionKind(gvk)
	}

	return copied
}

// InferGVK determines the GroupVersionKind for known types if unset.
func InferGVK(obj runtime.Object) schema.GroupVersionKind {
	switch obj.(type) {
	// Core v1
	case *corev1.Node:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Node"}
	case *corev1.Namespace:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Namespace"}
	case *corev1.PersistentVolume:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolume"}
	case *corev1.Pod:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"}
	case *corev1.Event:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Event"}
	case *corev1.Service:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Service"}
	case *corev1.ConfigMap:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"}
	case *corev1.Secret:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Secret"}
	case *corev1.PersistentVolumeClaim:
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolumeClaim"}

	// Apps v1
	case *appsv1.Deployment:
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}
	case *appsv1.ReplicaSet:
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "ReplicaSet"}
	case *appsv1.StatefulSet:
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "StatefulSet"}
	case *appsv1.DaemonSet:
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "DaemonSet"}

	// Batch v1
	case *batchv1.Job:
		return schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: "Job"}
	case *batchv1.CronJob:
		return schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: "CronJob"}

	// Networking v1
	case *networkingv1.Ingress:
		return schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "Ingress"}
	case *networkingv1.NetworkPolicy:
		return schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy"}

	default:
		return obj.GetObjectKind().GroupVersionKind()
	}
}
