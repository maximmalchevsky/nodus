package kube

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"nodus/internal/security"
)

type ResourceTarget struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
}
type DiscoveredResource struct {
	ResourceTarget
	Kind              string   `json:"kind"`
	Namespaced        bool     `json:"namespaced"`
	Verbs             []string `json:"verbs"`
	CanonicalResource string   `json:"canonicalResource,omitempty"`
}
type DiscoveryFailure struct {
	Group   string `json:"group"`
	Version string `json:"version"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
type DiscoveryResponse struct {
	Resources []DiscoveredResource `json:"resources"`
	FetchedAt time.Time            `json:"fetchedAt"`
	Partial   bool                 `json:"partial"`
	Failures  []DiscoveryFailure   `json:"failures"`
}
type discoveryCache struct {
	mu        sync.Mutex
	data      *DiscoveryResponse
	err       error
	attempted time.Time
	loading   chan struct{}
}

var apiPart = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

func validPart(s string) bool { return apiPart.MatchString(s) && !strings.Contains(s, "..") }
func CanonicalResource(t ResourceTarget) string {
	for key, d := range CanonicalDescriptors {
		if t.Group == d.Group && t.Resource == key {
			return key
		}
	}
	return ""
}
func ValidateGenericTarget(t ResourceTarget) error {
	if (t.Group != "" && !validPart(t.Group)) || !validPart(t.Version) || !validPart(t.Resource) || strings.HasSuffix(t.Resource, ".") {
		return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid API resource target")
	}
	if CanonicalResource(t) != "" {
		return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Use the canonical resource API for this type")
	}
	if excludedAPIGroup(t.Group) {
		return security.NewAPIError(400, security.ErrCodeInvalidRequest, "This API group is outside the read-only catalog")
	}
	return nil
}
func excludedAPIGroup(group string) bool {
	return group == "metrics.k8s.io" || group == "custom.metrics.k8s.io" || group == "external.metrics.k8s.io"
}
func hasVerb(d DiscoveredResource, verb string) bool {
	for _, v := range d.Verbs {
		if v == verb {
			return true
		}
	}
	return false
}
func copyDiscovery(d *DiscoveryResponse) *DiscoveryResponse {
	if d == nil {
		return nil
	}
	out := *d
	out.Resources = append([]DiscoveredResource{}, d.Resources...)
	for i := range out.Resources {
		out.Resources[i].Verbs = append([]string{}, out.Resources[i].Verbs...)
	}
	out.Failures = append([]DiscoveryFailure{}, d.Failures...)
	return &out
}

type contextTransport struct {
	context context.Context
	base    http.RoundTripper
}

func (t contextTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.base.RoundTrip(r.Clone(t.context))
}

func (c *K8sClient) Discover(ctx context.Context, refresh bool) (*DiscoveryResponse, error) {
	for {
		c.discovery.mu.Lock()
		if pending := c.discovery.loading; pending != nil {
			c.discovery.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-pending:
			}
			refresh = false
			continue
		}
		recent := time.Since(c.discovery.attempted) < 5*time.Second
		if c.discovery.data != nil && ((!refresh && time.Since(c.discovery.data.FetchedAt) < 60*time.Second) || recent) {
			out := copyDiscovery(c.discovery.data)
			c.discovery.mu.Unlock()
			return out, nil
		}
		if recent && c.discovery.err != nil {
			err := c.discovery.err
			c.discovery.mu.Unlock()
			return nil, err
		}
		pending := make(chan struct{})
		c.discovery.loading = pending
		c.discovery.attempted = time.Now()
		c.discovery.mu.Unlock()
		out, err := c.fetchDiscovery(ctx)
		c.discovery.mu.Lock()
		c.discovery.data = out
		c.discovery.err = err
		c.discovery.loading = nil
		close(pending)
		c.discovery.mu.Unlock()
		return copyDiscovery(out), err
	}
}
func (c *K8sClient) fetchDiscovery(ctx context.Context) (*DiscoveryResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 20 * time.Second
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	hc.Transport = contextTransport{ctx, hc.Transport}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	dc, err := discovery.NewDiscoveryClientForConfigAndClient(cfg, hc)
	if err != nil {
		return nil, err
	}
	lists, err := dc.ServerPreferredResources()
	var partial *discovery.ErrGroupDiscoveryFailed
	if err != nil && !errors.As(err, &partial) {
		return nil, err
	}
	out := &DiscoveryResponse{Resources: []DiscoveredResource{}, Failures: []DiscoveryFailure{}, FetchedAt: time.Now().UTC()}
	if partial != nil {
		out.Partial = true
		for gv, e := range partial.Groups {
			safe := security.SanitizeK8sError(e)
			out.Failures = append(out.Failures, DiscoveryFailure{gv.Group, gv.Version, string(safe.Code), safe.Message})
		}
	}
	seen := map[ResourceTarget]bool{}
	for _, list := range lists {
		if list == nil {
			continue
		}
		parts := strings.Split(list.GroupVersion, "/")
		group, version := "", parts[0]
		if len(parts) == 2 {
			group, version = parts[0], parts[1]
		} else if len(parts) != 1 {
			continue
		}
		for _, r := range list.APIResources {
			t := ResourceTarget{group, version, r.Name}
			if (group != "" && !validPart(group)) || !validPart(version) || !validPart(r.Name) || excludedAPIGroup(group) || r.Kind == "" {
				continue
			}
			d := DiscoveredResource{ResourceTarget: t, Kind: r.Kind, Namespaced: r.Namespaced, Verbs: append([]string{}, r.Verbs...), CanonicalResource: CanonicalResource(t)}
			if !hasVerb(d, "list") || seen[t] {
				continue
			}
			seen[t] = true
			sort.Strings(d.Verbs)
			out.Resources = append(out.Resources, d)
			if len(out.Resources) > 5000 {
				return nil, security.NewAPIError(502, security.ErrCodeLimitExceeded, "Discovery catalog exceeds 5000 entries")
			}
		}
	}
	sort.Slice(out.Resources, func(i, j int) bool {
		a, b := out.Resources[i], out.Resources[j]
		if a.Group != b.Group {
			return a.Group < b.Group
		}
		if a.Resource != b.Resource {
			return a.Resource < b.Resource
		}
		return a.Version < b.Version
	})
	sort.Slice(out.Failures, func(i, j int) bool {
		a, b := out.Failures[i], out.Failures[j]
		return a.Group+"/"+a.Version < b.Group+"/"+b.Version
	})
	return out, nil
}
func (c *K8sClient) ResolveGeneric(ctx context.Context, t ResourceTarget, verb, namespace string, isGet bool) (DiscoveredResource, error) {
	if err := ValidateGenericTarget(t); err != nil {
		return DiscoveredResource{}, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		catalog, err := c.Discover(ctx, attempt == 1)
		if err != nil {
			return DiscoveredResource{}, err
		}
		for _, d := range catalog.Resources {
			if d.Group == t.Group && d.Resource == t.Resource && d.Version != t.Version {
				d, _, err = c.resolveCustom(ctx, t, verb)
				if err != nil {
					return DiscoveredResource{}, err
				}
			}
			if d.ResourceTarget == t {
				if !hasVerb(d, verb) {
					return d, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Operation is not supported by this API resource")
				}
				scope := ResourceDescriptor{Namespaced: d.Namespaced, Scope: ScopeCluster}
				if d.Namespaced {
					scope.Scope = ScopeNamespaced
				}
				if isGet && !d.Namespaced && namespace != "_cluster" {
					return d, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Cluster-scoped object requires _cluster")
				}
				if err := ValidateScope(scope, namespace, isGet); err != nil {
					return d, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid namespace scope")
				}
				if namespace != "" && namespace != "*" && namespace != "_cluster" && !safePathSegment(namespace) {
					return d, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid namespace")
				}
				return d, nil
			}
		}
		if attempt == 1 {
			for _, f := range catalog.Failures {
				if f.Group == t.Group && f.Version == t.Version {
					return DiscoveredResource{}, security.NewAPIError(503, "RESOURCE_TYPE_UNAVAILABLE", "API group could not be discovered")
				}
			}
		}
	}
	return DiscoveredResource{}, security.NewAPIError(404, "RESOURCE_TYPE_UNAVAILABLE", "API resource type is not present in current discovery")
}
