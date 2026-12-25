package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"nodus/internal/security"
	"sigs.k8s.io/yaml"
)

const genericPageLimit = 10 * 1024 * 1024
const genericYAMLLimit = 4 * 1024 * 1024

type GenericObject struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Metadata   map[string]any `json:"metadata"`
	Status     map[string]any `json:"status,omitempty"`
}
type GenericDetailResponse struct {
	Target ResourceTarget `json:"target"`
	Item   GenericObject  `json:"item"`
}

func badPayload() error {
	return security.NewAPIError(502, "INVALID_UPSTREAM_RESPONSE", "Unexpected Kubernetes API response")
}
func tooLarge() error {
	return security.NewAPIError(502, security.ErrCodeLimitExceeded, "Kubernetes API response exceeds the configured display limit")
}
func safePathSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\%?#") && !strings.ContainsFunc(s, func(r rune) bool { return r < 32 || r == 127 })
}
func apiVersion(t ResourceTarget) string {
	if t.Group == "" {
		return t.Version
	}
	return t.Group + "/" + t.Version
}
func genericPath(t ResourceTarget, ns, name string) string {
	prefix := "/apis/" + t.Group + "/" + t.Version
	if t.Group == "" {
		prefix = "/api/" + t.Version
	}
	if ns != "" && ns != "*" && ns != "_cluster" {
		prefix += "/namespaces/" + ns
	}
	prefix += "/" + t.Resource
	if name != "" {
		prefix += "/" + name
	}
	return prefix
}
func (c *K8sClient) genericGET(ctx context.Context, t ResourceTarget, ns, name, accept string, query url.Values) ([]byte, int, error) {
	return c.genericReadPath(ctx, genericPath(t, ns, name), accept, query)
}
func (c *K8sClient) genericReadPath(ctx context.Context, path, accept string, query url.Values) ([]byte, int, error) {
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 20 * time.Second
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, 0, err
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	u, err := url.Parse(cfg.Host)
	if err != nil {
		return nil, 0, err
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", accept)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, genericPageLimit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > genericPageLimit {
		return nil, resp.StatusCode, tooLarge()
	}
	switch resp.StatusCode {
	case 200:
		return body, 200, nil
	case 406:
		return nil, 406, nil
	case 401:
		return nil, 401, security.NewAPIError(401, security.ErrCodeUnauthorized, "Kubernetes authentication failed")
	case 403:
		return nil, 403, security.NewAPIError(403, security.ErrCodeForbidden, "Forbidden: insufficient permissions")
	case 404:
		return nil, 404, security.NewAPIError(404, security.ErrCodeNotFound, "Resource not found")
	case 410:
		return nil, 410, apierrors.NewResourceExpired("Kubernetes collection snapshot expired")
	case 429:
		return nil, 429, security.NewAPIError(429, security.ErrCodeLimitExceeded, "Kubernetes API rate limit reached")
	default:
		return nil, resp.StatusCode, badPayload()
	}
}
func ProjectGenericObject(d DiscoveredResource, obj map[string]any, namespace, name string, partial bool) (GenericObject, error) {
	gotVersion, _ := obj["apiVersion"].(string)
	gotKind, _ := obj["kind"].(string)
	if partial {
		if gotKind != "PartialObjectMetadata" || (gotVersion != "meta.k8s.io/v1" && gotVersion != "meta.k8s.io/v1beta1") {
			return GenericObject{}, badPayload()
		}
	} else if gotVersion != apiVersion(d.ResourceTarget) || gotKind != d.Kind {
		return GenericObject{}, badPayload()
	}
	meta, ok := obj["metadata"].(map[string]any)
	if !ok {
		return GenericObject{}, badPayload()
	}
	objectName, _ := meta["name"].(string)
	objectNS, _ := meta["namespace"].(string)
	if !safePathSegment(objectName) || (name != "" && objectName != name) {
		return GenericObject{}, badPayload()
	}
	if d.Namespaced {
		if !safePathSegment(objectNS) || (namespace != "" && namespace != "*" && objectNS != namespace) {
			return GenericObject{}, badPayload()
		}
	} else if objectNS != "" {
		return GenericObject{}, badPayload()
	}
	projected := map[string]any{}
	for _, key := range []string{"name", "namespace", "uid", "resourceVersion", "creationTimestamp", "deletionTimestamp", "labels", "ownerReferences"} {
		if v, ok := meta[key]; ok && v != nil {
			switch key {
			case "labels":
				labels, ok := v.(map[string]any)
				if !ok {
					return GenericObject{}, badPayload()
				}
				for _, value := range labels {
					if _, ok := value.(string); !ok {
						return GenericObject{}, badPayload()
					}
				}
			case "ownerReferences":
				encoded, err := json.Marshal(v)
				if err != nil {
					return GenericObject{}, badPayload()
				}
				var refs []metav1.OwnerReference
				if json.Unmarshal(encoded, &refs) != nil {
					return GenericObject{}, badPayload()
				}
				encoded, _ = json.Marshal(refs)
				var clean any
				_ = json.Unmarshal(encoded, &clean)
				projected[key] = clean
				continue
			default:
				if _, ok := v.(string); !ok {
					return GenericObject{}, badPayload()
				}
			}
			projected[key] = runtime.DeepCopyJSONValue(v)
		}
	}
	return GenericObject{APIVersion: apiVersion(d.ResourceTarget), Kind: d.Kind, Metadata: projected}, nil
}
func (c *K8sClient) GetGeneric(ctx context.Context, t ResourceTarget, namespace, name string) (GenericDetailResponse, error) {
	out := GenericDetailResponse{Target: t}
	d, err := c.ResolveGeneric(ctx, t, "get", namespace, true)
	if err != nil {
		return out, err
	}
	if !safePathSegment(name) {
		return out, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid object name")
	}
	body, _, err := c.genericGET(ctx, t, namespace, name, "application/json", nil)
	if err != nil {
		return out, err
	}
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return out, badPayload()
	}
	out.Item, err = ProjectGenericObject(d, obj, namespace, name, false)
	if err == nil {
		out.Item.Status = projectStatus(obj)
	}
	return out, err
}
func (c *K8sClient) GetGenericYAML(ctx context.Context, t ResourceTarget, namespace, name string) ([]byte, error) {
	d, err := c.ResolveGeneric(ctx, t, "get", namespace, true)
	if err != nil {
		return nil, err
	}
	if !safePathSegment(name) {
		return nil, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid object name")
	}
	body, _, err := c.genericGET(ctx, t, namespace, name, "application/json", nil)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	// Keep int64 spec fields exact when a user edits an unrelated field.
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&obj) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, badPayload()
	}
	if _, err = ProjectGenericObject(d, obj, namespace, name, false); err != nil {
		return nil, err
	}
	if meta, ok := obj["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
	}
	clean, err := json.Marshal(obj)
	if err != nil {
		return nil, badPayload()
	}
	output, err := yaml.JSONToYAML(clean)
	if err != nil {
		return nil, badPayload()
	}
	if len(output) > genericYAMLLimit {
		return nil, tooLarge()
	}
	return output, nil
}
func (c *K8sClient) WatchGeneric(ctx context.Context, t ResourceTarget, namespace, rv string) (watch.Interface, DiscoveredResource, error) {
	d, err := c.ResolveGeneric(ctx, t, "watch", namespace, false)
	if err != nil {
		return nil, d, err
	}
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 0
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, d, err
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	dc, err := dynamic.NewForConfigAndClient(cfg, hc)
	if err != nil {
		return nil, d, err
	}
	ri := dc.Resource(schema.GroupVersionResource{Group: t.Group, Version: t.Version, Resource: t.Resource})
	var target dynamic.ResourceInterface = ri
	if d.Namespaced {
		if namespace == "*" {
			namespace = ""
		}
		target = ri.Namespace(namespace)
	}
	w, err := target.Watch(ctx, metav1.ListOptions{ResourceVersion: rv, AllowWatchBookmarks: true})
	return w, d, err
}
func GenericEventObject(d DiscoveredResource, obj runtime.Object, namespace string, bookmark bool) (GenericObject, error) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return GenericObject{}, badPayload()
	}
	if bookmark {
		rv := u.GetResourceVersion()
		if rv == "" {
			return GenericObject{}, badPayload()
		}
		return GenericObject{APIVersion: apiVersion(d.ResourceTarget), Kind: d.Kind, Metadata: map[string]any{"resourceVersion": rv}}, nil
	}
	projected, err := ProjectGenericObject(d, u.Object, namespace, "", false)
	if err != nil {
		return projected, err
	}
	b, err := json.Marshal(projected)
	if err != nil {
		return projected, fmt.Errorf("project metadata: %w", err)
	}
	if len(b) > genericPageLimit {
		return projected, tooLarge()
	}
	return projected, nil
}
