package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"nodus/internal/kube"
)

const (
	maxYAMLBytes          = 2 * 1024 * 1024
	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
)

type ResourceYAMLResponse struct {
	YAML     string `json:"yaml"`
	Redacted bool   `json:"redacted"`
}

func validateResourceRequest(req Request) (kube.ResourceDescriptor, string) {
	desc, ok := kube.LookupDescriptor(req.Resource)
	if !ok || desc.Key != req.Resource {
		return kube.ResourceDescriptor{}, errInvalidRequest
	}
	if req.Name == "" || req.UID == "" {
		return kube.ResourceDescriptor{}, errInvalidRequest
	}
	if len(validation.IsDNS1123Subdomain(req.Name)) > 0 {
		return kube.ResourceDescriptor{}, errInvalidRequest
	}
	if desc.Scope == kube.ScopeCluster {
		if req.Namespace != "" {
			return kube.ResourceDescriptor{}, errInvalidRequest
		}
	} else if len(validation.IsDNS1123Label(req.Namespace)) > 0 {
		return kube.ResourceDescriptor{}, errInvalidRequest
	}
	if err := kube.ValidateScope(desc, req.Namespace, true); err != nil {
		return kube.ResourceDescriptor{}, errInvalidRequest
	}
	return desc, ""
}

func fetchVerifiedObject(ctx context.Context, client *kube.K8sClient, desc kube.ResourceDescriptor, req Request) (runtime.Object, string) {
	raw, err := client.GetRawResource(ctx, desc.Key, req.Namespace, req.Name)
	if err != nil {
		return nil, classifyError(err)
	}
	obj, ok := raw.(runtime.Object)
	if !ok {
		return nil, errUnreachable
	}
	meta, ok := obj.(metav1.Object)
	if !ok {
		return nil, errUnreachable
	}
	if string(meta.GetUID()) != req.UID || meta.GetName() != req.Name || meta.GetNamespace() != req.Namespace {
		return nil, errChanged
	}
	return obj, ""
}

func runResourceYAML(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	desc, errCode := validateResourceRequest(req)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	obj, errCode := fetchVerifiedObject(ctx, client, desc, req)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	var yamlText string
	var redacted bool
	var err error

	switch o := obj.(type) {
	case *corev1.Secret:
		yamlText, err = marshalRedactedSecretYAML(o)
		redacted = true
	case *corev1.ConfigMap:
		yamlText, err = marshalRedactedConfigMapYAML(o)
		redacted = true
	default:
		yamlText, err = marshalNormalizedYAML(obj)
		redacted = false
	}
	if err != nil {
		return ErrorResponse{Error: errUnreachable}
	}
	if len(yamlText) > maxYAMLBytes {
		return ErrorResponse{Error: errTooLarge}
	}

	return ResourceYAMLResponse{
		YAML:     yamlText,
		Redacted: redacted,
	}
}

func allowlistedObjectMeta(src metav1.ObjectMeta) metav1.ObjectMeta {
	var labels map[string]string
	if len(src.Labels) > 0 {
		labels = make(map[string]string, len(src.Labels))
		for k, v := range src.Labels {
			labels[k] = v
		}
	}
	var ownerRefs []metav1.OwnerReference
	if len(src.OwnerReferences) > 0 {
		ownerRefs = make([]metav1.OwnerReference, len(src.OwnerReferences))
		copy(ownerRefs, src.OwnerReferences)
	}
	return metav1.ObjectMeta{
		Name:              src.Name,
		Namespace:         src.Namespace,
		UID:               src.UID,
		ResourceVersion:   src.ResourceVersion,
		CreationTimestamp: src.CreationTimestamp,
		DeletionTimestamp: src.DeletionTimestamp,
		Generation:        src.Generation,
		Labels:            labels,
		OwnerReferences:   ownerRefs,
	}
}

func sanitizeCommentKey(k string) string {
	if strings.ContainsAny(k, "\r\n") {
		return strconv.Quote(k)
	}
	return k
}

func writeRedactedHeader(kind string, keys []string, body []byte) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Sanitized %s manifest (read-only view)\n", kind)
	fmt.Fprintf(&sb, "# %s values are redacted by Nodus for security.\n", kind)
	if len(keys) > 0 {
		sb.WriteString("# Keys present:\n")
		for _, k := range keys {
			fmt.Fprintf(&sb, "#   - %s\n", sanitizeCommentKey(k))
		}
	} else {
		sb.WriteString("# No data keys present.\n")
	}
	sb.WriteString("---\n")
	sb.Write(body)
	return sb.String()
}

func marshalRedactedSecretYAML(sec *corev1.Secret) (string, error) {
	view := kube.ProjectSecret(sec)
	safe := &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: allowlistedObjectMeta(sec.ObjectMeta),
		Type:       view.Type,
		Immutable:  view.Immutable,
	}
	body, err := yaml.Marshal(safe)
	if err != nil {
		return "", err
	}
	return writeRedactedHeader("Secret", view.DataKeys, body), nil
}

func marshalRedactedConfigMapYAML(cm *corev1.ConfigMap) (string, error) {
	seen := make(map[string]struct{}, len(cm.Data)+len(cm.BinaryData))
	sortedMapKeys(seen, cm.Data)
	sortedMapKeys(seen, cm.BinaryData)
	keys := keysSlice(seen)

	var immutable *bool
	if cm.Immutable != nil {
		val := *cm.Immutable
		immutable = &val
	}
	safe := &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: allowlistedObjectMeta(cm.ObjectMeta),
		Immutable:  immutable,
	}
	body, err := yaml.Marshal(safe)
	if err != nil {
		return "", err
	}
	return writeRedactedHeader("ConfigMap", keys, body), nil
}

func marshalNormalizedYAML(obj runtime.Object) (string, error) {
	norm := kube.NormalizeObject(obj)
	if meta, ok := norm.(metav1.Object); ok {
		if anns := meta.GetAnnotations(); len(anns) > 0 {
			if _, exists := anns[lastAppliedAnnotation]; exists {
				copied := make(map[string]string, len(anns)-1)
				for k, v := range anns {
					if k == lastAppliedAnnotation {
						continue
					}
					copied[k] = v
				}
				if len(copied) == 0 {
					meta.SetAnnotations(nil)
				} else {
					meta.SetAnnotations(copied)
				}
			}
		}
	}
	body, err := yaml.Marshal(norm)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func runResourceEvents(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	desc, errCode := validateResourceRequest(req)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	if _, errCode := fetchVerifiedObject(ctx, client, desc, req); errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	selector := fields.OneTermEqualSelector("involvedObject.uid", req.UID).String()
	eventNS := ""
	if desc.Scope == kube.ScopeNamespaced {
		eventNS = req.Namespace
	}

	items, truncated, errCode := listBounded(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Event, string, error) {
		opts.FieldSelector = selector
		list, err := client.Clientset().CoreV1().Events(eventNS).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		matched := make([]corev1.Event, 0, len(list.Items))
		for i := range list.Items {
			if string(list.Items[i].InvolvedObject.UID) == req.UID {
				matched = append(matched, list.Items[i])
			}
		}
		return matched, list.Continue, nil
	}, mapEvent)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].LastSeen != items[j].LastSeen {
			return items[i].LastSeen > items[j].LastSeen
		}
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].UID < items[j].UID
	})

	return EventsResponse{
		Events:    items,
		Truncated: truncated,
	}
}
