package main

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
	"nodus/internal/security"
)

type DiscoveredResource struct {
	Group             string   `json:"group"`
	Version           string   `json:"version"`
	Resource          string   `json:"resource"`
	Kind              string   `json:"kind"`
	Namespaced        bool     `json:"namespaced"`
	Verbs             []string `json:"verbs"`
	CanonicalResource string   `json:"canonicalResource,omitempty"`
	Browsable         bool     `json:"browsable"`
}

type DiscoveryResult struct {
	Resources []DiscoveredResource    `json:"resources"`
	FetchedAt time.Time               `json:"fetchedAt"`
	Partial   bool                    `json:"partial"`
	Failures  []kube.DiscoveryFailure `json:"failures"`
}

type DiscoveryActionResponse struct {
	Discovery DiscoveryResult `json:"discovery"`
}

type CustomResourceItem struct {
	UID       string `json:"uid"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	CreatedAt int64  `json:"createdAt"`
}

type CustomResourcesResult struct {
	Target     kube.ResourceTarget  `json:"target"`
	Kind       string               `json:"kind"`
	Namespaced bool                 `json:"namespaced"`
	Items      []CustomResourceItem `json:"items"`
	Truncated  bool                 `json:"truncated"`
}

type CustomResourcesResponse struct {
	CustomResources CustomResourcesResult `json:"customResources"`
}

var reservedAPIGroups = map[string]struct{}{
	"admissionregistration.k8s.io": {},
	"apiextensions.k8s.io":         {},
	"apiregistration.k8s.io":       {},
	"auditregistration.k8s.io":     {},
	"authentication.k8s.io":        {},
	"authorization.k8s.io":         {},
	"certificates.k8s.io":          {},
	"client.authentication.k8s.io": {},
	"coordination.k8s.io":          {},
	"custom.metrics.k8s.io":        {},
	"discovery.k8s.io":             {},
	"events.k8s.io":                {},
	"external.metrics.k8s.io":      {},
	"flowcontrol.apiserver.k8s.io": {},
	"imagepolicy.k8s.io":           {},
	"internal.apiserver.k8s.io":    {},
	"k8s.io":                       {},
	"kubernetes.io":                {},
	"meta.k8s.io":                  {},
	"metrics.k8s.io":               {},
	"networking.k8s.io":            {},
	"node.k8s.io":                  {},
	"rbac.authorization.k8s.io":    {},
	"resource.k8s.io":              {},
	"scheduling.k8s.io":            {},
	"settings.k8s.io":              {},
	"storage.k8s.io":               {},
	"storagemigration.k8s.io":      {},
}

// validDiscoveryRequest reports whether req is a valid "discovery",
// "customResources", or "customSchema" request. Kubeconfig validity is checked
// before dispatch so missing or malformed kubeconfigs return errInvalidConfig.
func validDiscoveryRequest(req Request) bool {
	switch req.Action {
	case "discovery":
		return req.Resource == "" &&
			req.Namespace == "" &&
			req.Name == "" &&
			req.UID == "" &&
			req.Container == ""
	case "customResources":
		if req.Name != "" || req.UID != "" || req.Container != "" {
			return false
		}
		if validateOptionalNamespace(req.Namespace) != "" {
			return false
		}
		_, ok := parseCustomResourceTarget(req.Resource)
		return ok
	case "customSchema":
		if req.Namespace != "" || req.Name != "" || req.UID != "" || req.Container != "" {
			return false
		}
		_, ok := parseCustomResourceTarget(req.Resource)
		return ok
	default:
		return false
	}
}

func handleDiscovery(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if !validDiscoveryRequest(req) {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if parsed == nil {
		return ErrorResponse{Error: errInvalidConfig}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	switch req.Action {
	case "discovery":
		return runDiscoveryCatalog(ctx, client)
	case "customResources":
		target, ok := parseCustomResourceTarget(req.Resource)
		if !ok {
			return ErrorResponse{Error: errInvalidRequest}
		}
		return runCustomResources(ctx, client, target, req.Namespace)
	case "customSchema":
		target, ok := parseCustomResourceTarget(req.Resource)
		if !ok {
			return ErrorResponse{Error: errInvalidRequest}
		}
		return runCustomSchema(ctx, client, target)
	default:
		return ErrorResponse{Error: errInvalidRequest}
	}
}

func runDiscoveryCatalog(ctx context.Context, client *kube.K8sClient) any {
	catalog, err := client.Discover(ctx, false)
	if err != nil {
		return ErrorResponse{Error: classifyDiscoveryError(err)}
	}
	return DiscoveryActionResponse{
		Discovery: sanitizeDiscoveryResponse(catalog),
	}
}

func runCustomResources(ctx context.Context, client *kube.K8sClient, target kube.ResourceTarget, namespace string) any {
	discovered, err := client.ResolveGeneric(ctx, target, "list", namespace, false)
	if err != nil {
		return ErrorResponse{Error: classifyDiscoveryError(err)}
	}

	items := make([]CustomResourceItem, 0)
	seenUID := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	continueToken := ""
	limitReached := false
	truncated := false
	pages := 0

	for len(items) < maxListItems {
		if err := ctx.Err(); err != nil {
			return ErrorResponse{Error: classifyDiscoveryError(err)}
		}
		if pages >= maxListPages {
			truncated = true
			break
		}
		pages++

		page, err := client.ListGeneric(ctx, target, namespace, "metadata", continueToken)
		if err != nil {
			return ErrorResponse{Error: classifyDiscoveryError(err)}
		}

		for i := range page.Rows {
			item, ok := mapCustomResourceRow(page.Rows[i], discovered.Namespaced)
			if !ok {
				truncated = true
				continue
			}
			if _, dup := seenUID[item.UID]; dup {
				truncated = true
				continue
			}
			if len(items) >= maxListItems {
				truncated = true
				limitReached = true
				break
			}
			seenUID[item.UID] = struct{}{}
			items = append(items, item)
		}

		if limitReached || page.Continue == "" {
			break
		}
		if len(items) >= maxListItems {
			truncated = true
			break
		}
		if _, dup := seenContinue[page.Continue]; dup || page.Continue == continueToken {
			truncated = true
			break
		}
		seenContinue[page.Continue] = struct{}{}
		continueToken = page.Continue
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].UID < items[j].UID
	})

	return CustomResourcesResponse{
		CustomResources: CustomResourcesResult{
			Target:     target,
			Kind:       discovered.Kind,
			Namespaced: discovered.Namespaced,
			Items:      items,
			Truncated:  truncated,
		},
	}
}

func parseCustomResourceTarget(raw string) (kube.ResourceTarget, bool) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return kube.ResourceTarget{}, false
	}
	parts := strings.Split(raw, "/")
	if len(parts) != 3 {
		return kube.ResourceTarget{}, false
	}
	group, version, plural := parts[0], parts[1], parts[2]
	if group == "" || group == "_core" || !strings.Contains(group, ".") {
		return kube.ResourceTarget{}, false
	}
	if _, reserved := reservedAPIGroups[group]; reserved {
		return kube.ResourceTarget{}, false
	}
	if len(validation.IsDNS1123Subdomain(group)) > 0 ||
		len(validation.IsDNS1035Label(version)) > 0 ||
		len(validation.IsDNS1123Label(plural)) > 0 {
		return kube.ResourceTarget{}, false
	}
	target := kube.ResourceTarget{
		Group:    group,
		Version:  version,
		Resource: plural,
	}
	if kube.CanonicalResource(target) != "" || kube.ValidateGenericTarget(target) != nil {
		return kube.ResourceTarget{}, false
	}
	return target, true
}

func isBrowsableResource(r kube.DiscoveredResource) bool {
	if r.Group == "" {
		return false
	}
	if _, ok := parseCustomResourceTarget(r.Group + "/" + r.Version + "/" + r.Resource); !ok {
		return false
	}
	for _, v := range r.Verbs {
		if v == "list" {
			return true
		}
	}
	return false
}

func sanitizeDiscoveryResponse(src *kube.DiscoveryResponse) DiscoveryResult {
	if src == nil {
		return DiscoveryResult{
			Resources: make([]DiscoveredResource, 0),
			Failures:  make([]kube.DiscoveryFailure, 0),
		}
	}

	resources := make([]DiscoveredResource, 0, len(src.Resources))
	for _, r := range src.Resources {
		verbs := make([]string, len(r.Verbs))
		copy(verbs, r.Verbs)
		resources = append(resources, DiscoveredResource{
			Group:             r.Group,
			Version:           r.Version,
			Resource:          r.Resource,
			Kind:              r.Kind,
			Namespaced:        r.Namespaced,
			Verbs:             verbs,
			CanonicalResource: r.CanonicalResource,
			Browsable:         isBrowsableResource(r),
		})
	}

	failures := make([]kube.DiscoveryFailure, 0, len(src.Failures))
	for _, f := range src.Failures {
		if !validDiscoveryFailureGV(f.Group, f.Version) {
			continue
		}
		code, msg := sanitizeFailureCode(f.Code)
		failures = append(failures, kube.DiscoveryFailure{
			Group:   f.Group,
			Version: f.Version,
			Code:    code,
			Message: msg,
		})
	}

	return DiscoveryResult{
		Resources: resources,
		FetchedAt: src.FetchedAt,
		Partial:   src.Partial,
		Failures:  failures,
	}
}

func validDiscoveryFailureGV(group, version string) bool {
	if version == "" || len(validation.IsDNS1035Label(version)) > 0 {
		return false
	}
	if group != "" && len(validation.IsDNS1123Subdomain(group)) > 0 {
		return false
	}
	return true
}

func sanitizeFailureCode(raw string) (string, string) {
	switch security.ErrorCode(raw) {
	case security.ErrCodeUnauthorized:
		return string(security.ErrCodeUnauthorized), "Kubernetes authentication failed"
	case security.ErrCodeForbidden:
		return string(security.ErrCodeForbidden), "Forbidden: insufficient permissions"
	case security.ErrCodeNotFound:
		return string(security.ErrCodeNotFound), "Resource not found"
	case security.ErrCodeTLSError:
		return string(security.ErrCodeTLSError), "TLS certificate verification failed"
	case security.ErrCodeUnreachable:
		return string(security.ErrCodeUnreachable), "Kubernetes API server is unreachable"
	case security.ErrCodeLimitExceeded:
		return string(security.ErrCodeLimitExceeded), "Kubernetes API limit exceeded"
	case security.ErrCodeInvalidRequest:
		return string(security.ErrCodeInvalidRequest), "Invalid API discovery request"
	case security.ErrCodeResourceChanged:
		return string(security.ErrCodeResourceChanged), "API resource changed"
	case security.ErrCodeInternal:
		return string(security.ErrCodeInternal), "API group could not be discovered"
	default:
		return string(security.ErrCodeUnreachable), "API group could not be discovered"
	}
}

func classifyDiscoveryError(err error) string {
	var apiErr *security.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case security.ErrorCode("RESOURCE_TYPE_UNAVAILABLE"):
			if apiErr.Status == http.StatusNotFound {
				return errNotFound
			}
			return errUnreachable
		case security.ErrorCode("INVALID_UPSTREAM_RESPONSE"):
			return errUnreachable
		}
	}
	return classifyError(err)
}

func validCustomResourceUID(uid string) bool {
	if uid == "" || len(uid) > 128 {
		return false
	}
	for i := 0; i < len(uid); i++ {
		c := uid[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlnum && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func mapCustomResourceRow(row kube.GenericRow, namespaced bool) (CustomResourceItem, bool) {
	uid, _ := row.Metadata["uid"].(string)
	if !validCustomResourceUID(uid) {
		return CustomResourceItem{}, false
	}
	name, _ := row.Metadata["name"].(string)
	if name == "" {
		return CustomResourceItem{}, false
	}
	namespace, _ := row.Metadata["namespace"].(string)
	if namespaced {
		if namespace == "" {
			return CustomResourceItem{}, false
		}
	} else {
		namespace = ""
	}
	return CustomResourceItem{
		UID:       uid,
		Name:      name,
		Namespace: namespace,
		CreatedAt: parseCreationTimestamp(row.Metadata),
	}, true
}

func parseCreationTimestamp(meta map[string]any) int64 {
	raw, ok := meta["creationTimestamp"].(string)
	if !ok || raw == "" {
		return 0
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0
	}
	return ts.Unix()
}
