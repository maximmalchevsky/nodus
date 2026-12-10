package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"nodus/internal/security"
)

const metricsVersionPath = "/apis/metrics.k8s.io/v1beta1"

type UsageValue struct {
	Value   float64  `json:"value"`
	Percent *float64 `json:"percent,omitempty"`
}
type ResourceUsage struct {
	Name   string      `json:"name,omitempty"`
	CPU    *UsageValue `json:"cpu,omitempty"`
	Memory *UsageValue `json:"memory,omitempty"`
}
type ResourceMetrics struct {
	Timestamp  time.Time       `json:"timestamp"`
	Window     string          `json:"window"`
	Usage      ResourceUsage   `json:"usage"`
	Containers []ResourceUsage `json:"containers,omitempty"`
	Partial    bool            `json:"partial"`
}
type metricsSample struct {
	APIVersion string
	Kind       string
	Metadata   metav1.ObjectMeta
	Timestamp  time.Time
	Window     string
	Usage      map[corev1.ResourceName]*resource.Quantity
	Containers []struct {
		Name  string
		Usage map[corev1.ResourceName]*resource.Quantity
	}
}

func telemetryError(status int, code, message string) error {
	return security.NewAPIError(status, security.ErrorCode(code), message)
}
func telemetryIdentityChanged() error {
	return telemetryError(409, "RESOURCE_CHANGED", "Resource identity changed; reopen the resource")
}
func invalidMetrics() error {
	return telemetryError(502, "INVALID_METRICS", "Metrics API returned an invalid sample")
}

func (c *K8sClient) telemetryHTTP() (*http.Client, error) {
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 10 * time.Second
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return hc, nil
}

func (c *K8sClient) metricsGET(ctx context.Context, hc *http.Client, path string) ([]byte, int, error) {
	u, err := url.Parse(c.restConfig.Host)
	if err != nil {
		return nil, 0, err
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, res.StatusCode, nil
	}
	const maxBody = 512 * 1024
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if len(body) > maxBody {
		return nil, res.StatusCode, invalidMetrics()
	}
	return body, res.StatusCode, nil
}

type telemetryObject struct {
	meta        metav1.Object
	allocatable corev1.ResourceList
	regular     map[string]corev1.ResourceList
	init        map[string]corev1.ResourceList
}

func (c *K8sClient) readTelemetryObject(ctx context.Context, ns, name, uid string) (telemetryObject, error) {
	var out telemetryObject
	if !safePathSegment(name) || uid == "" || len(uid) > 128 || (ns != "" && (!safePathSegment(ns) || ns == "*" || ns == "_cluster")) {
		return out, telemetryError(400, "INVALID_REQUEST", "Invalid telemetry target")
	}
	if ns == "" {
		n, err := c.unaryClientset.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return out, err
		}
		out.meta = n
		out.allocatable = n.Status.Allocatable
	} else {
		p, err := c.GetPod(ctx, ns, name)
		if err != nil {
			return out, err
		}
		out.meta = p
		out.regular = make(map[string]corev1.ResourceList)
		out.init = make(map[string]corev1.ResourceList)
		for _, container := range p.Spec.Containers {
			out.regular[container.Name] = container.Resources.Limits
		}
		for _, container := range p.Spec.InitContainers {
			out.init[container.Name] = container.Resources.Limits
		}
	}
	if out.meta.GetName() != name || out.meta.GetNamespace() != ns || string(out.meta.GetUID()) != uid {
		return telemetryObject{}, telemetryIdentityChanged()
	}
	return out, nil
}

func metricValue(usage map[corev1.ResourceName]*resource.Quantity, limits corev1.ResourceList, key corev1.ResourceName, unit float64) (*UsageValue, error) {
	q := usage[key]
	if q == nil {
		return nil, nil
	}
	value := q.AsApproximateFloat64() / unit
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, invalidMetrics()
	}
	out := &UsageValue{Value: value}
	if limit, ok := limits[key]; ok && limit.Sign() > 0 {
		n := limit.AsApproximateFloat64() / unit
		p := 100 * (value / n)
		if n > 0 && !math.IsInf(n, 0) && !math.IsNaN(p) && !math.IsInf(p, 0) {
			out.Percent = &p
		}
	}
	return out, nil
}

func metricUsage(name string, usage map[corev1.ResourceName]*resource.Quantity, limits corev1.ResourceList) (ResourceUsage, error) {
	cpu, err := metricValue(usage, limits, corev1.ResourceCPU, 1)
	if err != nil {
		return ResourceUsage{}, err
	}
	mem, err := metricValue(usage, limits, corev1.ResourceMemory, 1024*1024)
	if err != nil {
		return ResourceUsage{}, err
	}
	return ResourceUsage{Name: name, CPU: cpu, Memory: mem}, nil
}

func metricsProjection(sample metricsSample, object telemetryObject, ns string) (ResourceMetrics, error) {
	out := ResourceMetrics{Timestamp: sample.Timestamp, Window: sample.Window}
	window, err := time.ParseDuration(sample.Window)
	created := object.meta.GetCreationTimestamp()
	kind := "NodeMetrics"
	if ns != "" {
		kind = "PodMetrics"
	}
	if sample.APIVersion != "metrics.k8s.io/v1beta1" || sample.Kind != kind || sample.Metadata.Name != object.meta.GetName() || sample.Metadata.Namespace != ns || sample.Timestamp.IsZero() || err != nil || window <= 0 {
		return out, invalidMetrics()
	}
	if (sample.Metadata.UID != "" && sample.Metadata.UID != object.meta.GetUID()) || (!created.IsZero() && sample.Timestamp.Before(created.Time)) {
		return out, telemetryIdentityChanged()
	}
	if ns == "" {
		out.Usage, err = metricUsage("", sample.Usage, object.allocatable)
		out.Partial = out.Usage.CPU == nil || out.Usage.Memory == nil
		return out, err
	}
	seen := make(map[string]bool)
	for _, container := range sample.Containers {
		limits, ok := object.regular[container.Name]
		if !ok {
			limits, ok = object.init[container.Name]
		}
		if !ok || seen[container.Name] {
			return out, invalidMetrics()
		}
		seen[container.Name] = true
		row, err := metricUsage(container.Name, container.Usage, limits)
		if err != nil {
			return out, err
		}
		out.Containers = append(out.Containers, row)
		if row.CPU == nil || row.Memory == nil {
			out.Partial = true
		}
		for _, pair := range []struct {
			dst **UsageValue
			src *UsageValue
		}{{&out.Usage.CPU, row.CPU}, {&out.Usage.Memory, row.Memory}} {
			if pair.src == nil {
				continue
			}
			if *pair.dst == nil {
				*pair.dst = &UsageValue{}
			}
			(*pair.dst).Value += pair.src.Value
			if math.IsInf((*pair.dst).Value, 0) {
				return out, invalidMetrics()
			}
		}
	}
	for name := range object.regular {
		if !seen[name] {
			out.Partial = true
		}
	}
	if out.Usage.CPU == nil || out.Usage.Memory == nil {
		out.Partial = true
	}
	// A Pod total combines measured regular/init containers; no overall percentage
	// is inferred from per-container limits with different lifetimes.
	return out, nil
}

func (c *K8sClient) GetResourceMetrics(ctx context.Context, ns, name, uid string) (ResourceMetrics, error) {
	var out ResourceMetrics
	_, err := c.readTelemetryObject(ctx, ns, name, uid)
	if err != nil {
		return out, err
	}
	hc, err := c.telemetryHTTP()
	if err != nil {
		return out, err
	}
	path := metricsVersionPath + "/nodes/" + name
	if ns != "" {
		path = metricsVersionPath + "/namespaces/" + ns + "/pods/" + name
	}
	body, status, err := c.metricsGET(ctx, hc, path)
	if err != nil {
		return out, metricsTransportError(err)
	}
	if status == 404 {
		discovery, status, err := c.metricsGET(ctx, hc, metricsVersionPath)
		if err != nil {
			return out, metricsTransportError(err)
		}
		if status == 404 {
			return out, telemetryError(404, "METRICS_API_MISSING", "Resource Metrics API is not available")
		}
		if status != 200 {
			return out, metricsHTTPError(status)
		}
		var group metav1.APIResourceList
		if json.Unmarshal(discovery, &group) != nil || group.Kind != "APIResourceList" || group.GroupVersion != "metrics.k8s.io/v1beta1" {
			return out, invalidMetrics()
		}
		return out, telemetryError(404, "METRICS_SAMPLE_MISSING", "No metrics sample for this resource")
	}
	if status != 200 {
		return out, metricsHTTPError(status)
	}
	var sample metricsSample
	if json.Unmarshal(body, &sample) != nil {
		return out, invalidMetrics()
	}
	current, err := c.readTelemetryObject(ctx, ns, name, uid)
	if err != nil {
		return out, err
	}
	return metricsProjection(sample, current, ns)
}

func metricsTransportError(err error) error {
	var safe *security.APIError
	if errors.As(err, &safe) {
		return safe
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return telemetryError(502, "METRICS_UNAVAILABLE", "Resource Metrics API is unreachable")
}
func metricsHTTPError(status int) error {
	switch status {
	case 401:
		return telemetryError(401, "UNAUTHORIZED", "Kubernetes authentication failed")
	case 403:
		return telemetryError(403, "FORBIDDEN", "Insufficient permission to read Resource Metrics API")
	case 429:
		return telemetryError(429, "LIMIT_EXCEEDED", "Resource Metrics API is rate limiting requests")
	default:
		return telemetryError(502, "METRICS_UNAVAILABLE", "Resource Metrics API did not return a usable response")
	}
}
