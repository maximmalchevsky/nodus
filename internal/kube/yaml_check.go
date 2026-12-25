package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	yamlv3 "go.yaml.in/yaml/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"

	"nodus/internal/security"
)

const MaxYAMLCheckSize = 256 * 1024

var yamlKindPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

type YAMLCheckResult struct {
	APIVersion   string   `json:"apiVersion"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"` // available | missing | unknown
	Alternatives []string `json:"alternatives"`
}

func invalidYAMLCheck() error {
	return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Provide a single valid YAML manifest with apiVersion and kind")
}

// ParseYAMLCheckHeader parses strictly one YAML mapping document and extracts
// validated apiVersion and kind without echoing content or expanding aliases.
func ParseYAMLCheckHeader(input string) (apiVersion, group, version, kind string, err error) {
	if len(input) > MaxYAMLCheckSize {
		return "", "", "", "", security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "YAML exceeds 256 KiB")
	}
	if strings.TrimSpace(input) == "" {
		return "", "", "", "", invalidYAMLCheck()
	}
	var doc yamlv3.Node
	dec := yamlv3.NewDecoder(strings.NewReader(input))
	if dec.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yamlv3.MappingNode {
		return "", "", "", "", invalidYAMLCheck()
	}
	if err := dec.Decode(new(yamlv3.Node)); err != io.EOF {
		return "", "", "", "", invalidYAMLCheck()
	}
	if !safeActionYAML(&doc, 0) {
		return "", "", "", "", invalidYAMLCheck()
	}

	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode, valNode := root.Content[i], root.Content[i+1]
		if keyNode.Kind != yamlv3.ScalarNode || keyNode.Tag != "!!str" {
			return "", "", "", "", invalidYAMLCheck()
		}
		switch keyNode.Value {
		case "apiVersion":
			if valNode.Kind != yamlv3.ScalarNode || valNode.Tag != "!!str" {
				return "", "", "", "", invalidYAMLCheck()
			}
			apiVersion = valNode.Value
		case "kind":
			if valNode.Kind != yamlv3.ScalarNode || valNode.Tag != "!!str" {
				return "", "", "", "", invalidYAMLCheck()
			}
			kind = valNode.Value
		}
	}

	if apiVersion == "" || kind == "" || len(kind) > 128 || !yamlKindPattern.MatchString(kind) {
		return "", "", "", "", invalidYAMLCheck()
	}
	if strings.Contains(apiVersion, "/") {
		g, v, ok := strings.Cut(apiVersion, "/")
		if !ok || strings.Contains(v, "/") || g == "" || v == "" || !validPart(g) || !validPart(v) {
			return "", "", "", "", invalidYAMLCheck()
		}
		return apiVersion, g, v, kind, nil
	}
	if !validPart(apiVersion) {
		return "", "", "", "", invalidYAMLCheck()
	}
	return apiVersion, "", apiVersion, kind, nil
}

// CheckYAMLManifest validates a single YAML document's apiVersion and kind
// against the target cluster's full discovery catalog without applying or storing it.
func (c *K8sClient) CheckYAMLManifest(ctx context.Context, input string) (YAMLCheckResult, error) {
	apiVer, group, version, kind, err := ParseYAMLCheckHeader(input)
	if err != nil {
		return YAMLCheckResult{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 20 * time.Second
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return YAMLCheckResult{}, err
	}
	hc.Transport = contextTransport{ctx, hc.Transport}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	dc, err := discovery.NewDiscoveryClientForConfigAndClient(cfg, hc)
	if err != nil {
		return YAMLCheckResult{}, err
	}

	_, lists, err := dc.ServerGroupsAndResources()
	var partial *discovery.ErrGroupDiscoveryFailed
	isPartial := false
	if err != nil {
		if errors.As(err, &partial) {
			isPartial = true
		} else if apierrors.IsNotFound(err) {
			return YAMLCheckResult{
				APIVersion:   apiVer,
				Kind:         kind,
				Status:       "unknown",
				Alternatives: []string{},
			}, nil
		} else {
			return YAMLCheckResult{}, err
		}
	}

	found := false
	altSet := make(map[string]struct{})
	for _, list := range lists {
		if list == nil || list.GroupVersion == "" {
			continue
		}
		listGroup, listVersion := "", list.GroupVersion
		if g, v, ok := strings.Cut(list.GroupVersion, "/"); ok {
			if strings.Contains(v, "/") {
				continue
			}
			listGroup, listVersion = g, v
		}
		if (listGroup != "" && !validPart(listGroup)) || !validPart(listVersion) {
			continue
		}
		for _, r := range list.APIResources {
			if strings.Contains(r.Name, "/") || r.Kind == "" {
				continue
			}
			if listGroup == group && r.Kind == kind {
				if listVersion == version {
					found = true
				} else {
					altSet[list.GroupVersion] = struct{}{}
				}
			}
		}
	}

	alts := make([]string, 0, len(altSet))
	for av := range altSet {
		alts = append(alts, av)
	}
	slices.Sort(alts)

	status := "missing"
	if found {
		status = "available"
	} else if isPartial {
		status = "unknown"
	}

	return YAMLCheckResult{
		APIVersion:   apiVer,
		Kind:         kind,
		Status:       status,
		Alternatives: alts,
	}, nil
}
