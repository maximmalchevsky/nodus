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
type ResourceMetricsItem struct {
	Name               string        `json:"name"`
	Namespace          string        `json:"namespace,omitempty"`
	UID                string        `json:"uid,omitempty"`
	Timestamp          time.Time     `json:"timestamp"`
	Window             string        `json:"window"`
	Usage              ResourceUsage `json:"usage"`
	Partial            bool          `json:"partial,omitempty"`
	MeasuredContainers []string      `json:"measuredContainers,omitempty"`
}
type ResourceMetricsList struct {
	Available bool                  `json:"available"`
	Items     []ResourceMetricsItem `json:"items"`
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
	return c.metricsGETBounded(ctx, hc, path, 512*1024)
}

func (c *K8sClient) metricsGETBounded(ctx context.Context, hc *http.Client, path string, maxBody int64) ([]byte, int, error) {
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
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if int64(len(body)) > maxBody {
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

func sumPodContainersUsage(sample metricsSample) (ResourceUsage, bool, []string, error) {
	var total ResourceUsage
	seen := make(map[string]bool)
	measured := make([]string, 0, len(sample.Containers))
	if len(sample.Containers) == 0 {
		return ResourceUsage{}, true, measured, nil
	}
	cpuCount := 0
	memCount := 0
	for _, container := range sample.Containers {
		if container.Name == "" || seen[container.Name] {
			return ResourceUsage{}, false, nil, invalidMetrics()
		}
		seen[container.Name] = true
		measured = append(measured, container.Name)
		row, err := metricUsage(container.Name, container.Usage, nil)
		if err != nil {
			return ResourceUsage{}, false, nil, err
		}
		if row.CPU != nil {
			cpuCount++
			if total.CPU == nil {
				total.CPU = &UsageValue{}
			}
			total.CPU.Value += row.CPU.Value
			if math.IsInf(total.CPU.Value, 0) {
				return ResourceUsage{}, false, nil, invalidMetrics()
			}
		}
		if row.Memory != nil {
			memCount++
			if total.Memory == nil {
				total.Memory = &UsageValue{}
			}
			total.Memory.Value += row.Memory.Value
			if math.IsInf(total.Memory.Value, 0) {
				return ResourceUsage{}, false, nil, invalidMetrics()
			}
		}
	}
	partial := false
	if cpuCount < len(sample.Containers) {
		total.CPU = nil
		partial = true
	}
	if memCount < len(sample.Containers) {
		total.Memory = nil
		partial = true
	}
	return total, partial, measured, nil
}

// GetClusterMetricsList fetches NodeMetricsList or PodMetricsList in a single upstream call.
func (c *K8sClient) GetClusterMetricsList(ctx context.Context, kind, ns string) (ResourceMetricsList, error) {
	out := ResourceMetricsList{Available: true, Items: []ResourceMetricsItem{}}
	if kind != "nodes" && kind != "pods" {
		return ResourceMetricsList{}, telemetryError(400, "INVALID_REQUEST", "Invalid telemetry resource kind")
	}
	if kind == "pods" && ns != "" && ns != "*" && (!safePathSegment(ns) || ns == "_cluster") {
		return ResourceMetricsList{}, telemetryError(400, "INVALID_REQUEST", "Invalid telemetry namespace")
	}
	hc, err := c.telemetryHTTP()
	if err != nil {
		return ResourceMetricsList{}, err
	}
	path := metricsVersionPath + "/nodes"
	expectedKind := "NodeMetricsList"
	if kind == "pods" {
		expectedKind = "PodMetricsList"
		if ns != "" && ns != "*" {
			path = metricsVersionPath + "/namespaces/" + ns + "/pods"
		} else {
			path = metricsVersionPath + "/pods"
		}
	}
	const maxListBody = 8 * 1024 * 1024
	body, status, err := c.metricsGETBounded(ctx, hc, path, maxListBody)
	if err != nil {
		return ResourceMetricsList{}, metricsTransportError(err)
	}
	if status == 404 {
		discovery, dStatus, dErr := c.metricsGET(ctx, hc, metricsVersionPath)
		if dErr != nil {
			return ResourceMetricsList{}, metricsTransportError(dErr)
		}
		if dStatus == 404 {
			return ResourceMetricsList{}, telemetryError(404, "METRICS_API_MISSING", "Resource Metrics API is not available")
		}
		if dStatus != 200 {
			return ResourceMetricsList{}, metricsHTTPError(dStatus)
		}
		var group metav1.APIResourceList
		if json.Unmarshal(discovery, &group) != nil || group.Kind != "APIResourceList" || group.GroupVersion != "metrics.k8s.io/v1beta1" {
			return ResourceMetricsList{}, invalidMetrics()
		}
		return out, nil
	}
	if status != 200 {
		return ResourceMetricsList{}, metricsHTTPError(status)
	}
	var list struct {
		APIVersion string          `json:"apiVersion"`
		Kind       string          `json:"kind"`
		Items      []metricsSample `json:"items"`
	}
	if json.Unmarshal(body, &list) != nil || list.APIVersion != "metrics.k8s.io/v1beta1" || list.Kind != expectedKind {
		return ResourceMetricsList{}, invalidMetrics()
	}
	for _, sample := range list.Items {
		window, err := time.ParseDuration(sample.Window)
		if sample.Metadata.Name == "" || sample.Timestamp.IsZero() || err != nil || window <= 0 {
			return ResourceMetricsList{}, invalidMetrics()
		}
		var usage ResourceUsage
		var partial bool
		var measured []string
		if kind == "nodes" {
			usage, err = metricUsage("", sample.Usage, nil)
			partial = usage.CPU == nil || usage.Memory == nil
		} else {
			usage, partial, measured, err = sumPodContainersUsage(sample)
		}
		if err != nil {
			return ResourceMetricsList{}, err
		}
		out.Items = append(out.Items, ResourceMetricsItem{
			Name:               sample.Metadata.Name,
			Namespace:          sample.Metadata.Namespace,
			UID:                string(sample.Metadata.UID),
			Timestamp:          sample.Timestamp,
			Window:             sample.Window,
			Usage:              usage,
			Partial:            partial,
			MeasuredContainers: measured,
		})
	}
	return out, nil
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
