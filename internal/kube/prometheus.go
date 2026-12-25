package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/security"
)

const (
	prometheusMaxBody = 1 * 1024 * 1024
	prometheusLookbk  = 5 * time.Minute
)

var prometheusNow = time.Now

type ServiceLocator struct {
	Namespace string
	Name      string
	Port      uint16
}

type PrometheusService = ServiceLocator
type LokiService = ServiceLocator

// parseServiceLocator validates an optional namespace/service:port locator.
// Empty input disables the integration. URLs and extra path/query parts are rejected.
func parseServiceLocator(flagName, raw string) (ServiceLocator, error) {
	if raw == "" {
		return ServiceLocator{}, nil
	}
	ns, rest, ok := strings.Cut(raw, "/")
	if !ok || strings.Contains(rest, "/") {
		return ServiceLocator{}, fmt.Errorf("%s must use namespace/service:port", flagName)
	}
	name, portStr, ok := strings.Cut(rest, ":")
	if !ok || strings.Contains(portStr, ":") {
		return ServiceLocator{}, fmt.Errorf("%s must use namespace/service:port", flagName)
	}
	if len(validation.IsDNS1123Label(ns)) != 0 || len(validation.IsDNS1035Label(name)) != 0 {
		return ServiceLocator{}, fmt.Errorf("%s must contain a valid namespace and service name", flagName)
	}
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return ServiceLocator{}, fmt.Errorf("%s port must be a number in 1..65535", flagName)
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != portStr {
		return ServiceLocator{}, fmt.Errorf("%s port must be a number in 1..65535", flagName)
	}
	return ServiceLocator{Namespace: ns, Name: name, Port: uint16(port)}, nil
}

func (s ServiceLocator) Valid() bool {
	return s.Namespace != "" && s.Name != "" && s.Port > 0
}

func (s ServiceLocator) serviceProxyPrefix() string {
	return "/api/v1/namespaces/" + s.Namespace + "/services/" + s.Name + ":" + strconv.Itoa(int(s.Port)) + "/proxy"
}

// ParsePrometheusService validates an optional namespace/service:port locator.
// Empty input disables Prometheus history queries. URLs and extra path/query parts are rejected.
func ParsePrometheusService(raw string) (PrometheusService, error) {
	return parseServiceLocator("--prometheus-service", raw)
}

func (s PrometheusService) proxyPath() string {
	return s.serviceProxyPrefix() + "/api/v1/query_range"
}

type prometheusRangeSpec struct {
	name        string
	durationSec int64
	stepSec     int64
}

func lookupPrometheusRange(raw string) (prometheusRangeSpec, bool) {
	switch raw {
	case "1h":
		return prometheusRangeSpec{name: "1h", durationSec: 3600, stepSec: 30}, true
	case "6h":
		return prometheusRangeSpec{name: "6h", durationSec: 21600, stepSec: 180}, true
	case "24h":
		return prometheusRangeSpec{name: "24h", durationSec: 86400, stepSec: 600}, true
	default:
		return prometheusRangeSpec{}, false
	}
}

type HistoryPoint struct {
	Time   int64    `json:"time"`
	CPU    *float64 `json:"cpu,omitempty"`
	Memory *float64 `json:"memory,omitempty"`
}

type ResourceHistory struct {
	Source  string         `json:"source"`
	Range   string         `json:"range"`
	Start   int64          `json:"start"`
	End     int64          `json:"end"`
	Step    int64          `json:"step"`
	Points  []HistoryPoint `json:"points"`
	Partial bool           `json:"partial"`
}

func ceilToStep(t time.Time, stepSec int64) int64 {
	sec := t.Unix()
	if t.Nanosecond() > 0 {
		sec++
	}
	if rem := sec % stepSec; rem != 0 {
		if rem < 0 {
			rem += stepSec
		}
		sec += stepSec - rem
	}
	return sec
}

func prometheusWindow(now time.Time, spec prometheusRangeSpec) (startSec, endSec int64) {
	endSec = (now.UTC().Unix() / spec.stepSec) * spec.stepSec
	startSec = endSec - spec.durationSec
	return startSec, endSec
}

func prometheusQueries(ns, name string) (cpuQuery, memQuery string) {
	if ns == "" {
		quoted := strconv.Quote(name)
		return fmt.Sprintf("max(rate(node_cpu_usage_seconds_total{node=%s}[5m]))", quoted),
			fmt.Sprintf("max(node_memory_working_set_bytes{node=%s})", quoted)
	}
	qNS := strconv.Quote(ns)
	qPod := strconv.Quote(name)
	return fmt.Sprintf("max(rate(pod_cpu_usage_seconds_total{namespace=%s,pod=%s}[5m]))", qNS, qPod),
		fmt.Sprintf("max(pod_memory_working_set_bytes{namespace=%s,pod=%s})", qNS, qPod)
}

func (c *K8sClient) prometheusGET(ctx context.Context, hc *http.Client, svc PrometheusService, query string, startSec, endSec, stepSec int64) ([]byte, int, error) {
	u, err := url.Parse(c.restConfig.Host)
	if err != nil {
		return nil, 0, err
	}
	u.Path = strings.TrimRight(u.Path, "/") + svc.proxyPath()
	u.RawPath = ""
	params := url.Values{}
	params.Set("query", query)
	params.Set("start", strconv.FormatInt(startSec, 10))
	params.Set("end", strconv.FormatInt(endSec, 10))
	params.Set("step", strconv.FormatInt(stepSec, 10))
	u.RawQuery = params.Encode()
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
	body, err := io.ReadAll(io.LimitReader(res.Body, prometheusMaxBody+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if int64(len(body)) > prometheusMaxBody {
		return nil, res.StatusCode, invalidMetrics()
	}
	return body, res.StatusCode, nil
}

func prometheusTransportError(err error) error {
	var safe *security.APIError
	if errors.As(err, &safe) {
		return safe
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return telemetryError(http.StatusBadGateway, "PROMETHEUS_UNAVAILABLE", "Prometheus query is unreachable")
}

func prometheusHTTPError(status int) error {
	switch status {
	case http.StatusUnauthorized:
		return telemetryError(http.StatusUnauthorized, "UNAUTHORIZED", "Kubernetes authentication failed")
	case http.StatusForbidden:
		return telemetryError(http.StatusForbidden, "FORBIDDEN", "Insufficient permission to query Prometheus")
	case http.StatusTooManyRequests:
		return telemetryError(http.StatusTooManyRequests, "LIMIT_EXCEEDED", "Prometheus proxy is rate limiting requests")
	default:
		return telemetryError(http.StatusBadGateway, "PROMETHEUS_UNAVAILABLE", "Prometheus did not return a usable response")
	}
}

type decodedPrometheusSeries struct {
	values     map[int64]float64
	missing    bool
	hasWarning bool
}

func decodePrometheusMatrix(raw []byte, startSec, effectiveStart, endSec, stepSec int64, unitDiv float64) (decodedPrometheusSeries, error) {
	var out decodedPrometheusSeries
	var resp struct {
		Status string `json:"status"`
		Data   *struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Values []json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
		Warnings []json.RawMessage `json:"warnings"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&resp); err != nil || decoder.Decode(new(any)) != io.EOF {
		return out, invalidMetrics()
	}
	if resp.Status != "success" {
		return out, telemetryError(http.StatusBadGateway, "PROMETHEUS_UNAVAILABLE", "Prometheus did not return a usable response")
	}
	if resp.Data == nil || resp.Data.ResultType != "matrix" || resp.Data.Result == nil || len(resp.Data.Result) > 1 {
		return out, invalidMetrics()
	}
	out.hasWarning = len(resp.Warnings) > 0
	if len(resp.Data.Result) == 0 {
		out.missing = true
		return out, nil
	}
	rawValues := resp.Data.Result[0].Values
	if rawValues == nil {
		return out, invalidMetrics()
	}
	maxPoints := int((endSec-effectiveStart)/stepSec) + 1
	if len(rawValues) > maxPoints {
		return out, invalidMetrics()
	}
	out.values = make(map[int64]float64, len(rawValues))
	seen := make(map[int64]bool, len(rawValues))
	for _, entry := range rawValues {
		var pair []json.RawMessage
		if json.Unmarshal(entry, &pair) != nil || len(pair) != 2 {
			return out, invalidMetrics()
		}
		tsSec, err := decodePrometheusTimestamp(pair[0], startSec, effectiveStart, endSec, stepSec)
		if err != nil || seen[tsSec] {
			return out, invalidMetrics()
		}
		seen[tsSec] = true
		val, ok, err := decodePrometheusSampleValue(pair[1], unitDiv)
		if err != nil {
			return out, invalidMetrics()
		}
		if !ok {
			continue
		}
		out.values[tsSec] = val
	}
	if len(out.values) == 0 {
		out.missing = true
	}
	return out, nil
}

func decodePrometheusTimestamp(raw json.RawMessage, startSec, effectiveStart, endSec, stepSec int64) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '0' || trimmed[0] > '9' {
		return 0, invalidMetrics()
	}
	tsFloat, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil || math.IsNaN(tsFloat) || math.IsInf(tsFloat, 0) || math.Trunc(tsFloat) != tsFloat {
		return 0, invalidMetrics()
	}
	if tsFloat < float64(effectiveStart) || tsFloat > float64(endSec) {
		return 0, invalidMetrics()
	}
	tsSec := int64(tsFloat)
	if (tsSec-startSec)%stepSec != 0 {
		return 0, invalidMetrics()
	}
	return tsSec, nil
}

func decodePrometheusSampleValue(raw json.RawMessage, unitDiv float64) (float64, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return 0, false, invalidMetrics()
	}
	var s string
	if json.Unmarshal(trimmed, &s) != nil || s == "" || strings.ContainsAny(s, "_xXpP") {
		return 0, false, invalidMetrics()
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false, invalidMetrics()
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false, nil
	}
	if unitDiv > 1 {
		v /= unitDiv
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false, nil
		}
	}
	if v == 0 {
		v = 0
	}
	return v, true, nil
}

func mergeHistorySeries(cpu, mem decodedPrometheusSeries) []HistoryPoint {
	tsSet := make(map[int64]struct{}, len(cpu.values)+len(mem.values))
	for ts := range cpu.values {
		tsSet[ts] = struct{}{}
	}
	for ts := range mem.values {
		tsSet[ts] = struct{}{}
	}
	timestamps := make([]int64, 0, len(tsSet))
	for ts := range tsSet {
		timestamps = append(timestamps, ts)
	}
	slices.Sort(timestamps)
	points := make([]HistoryPoint, 0, len(timestamps))
	for _, ts := range timestamps {
		pt := HistoryPoint{Time: ts * 1000}
		if v, ok := cpu.values[ts]; ok {
			val := v
			pt.CPU = &val
		}
		if v, ok := mem.values[ts]; ok {
			val := v
			pt.Memory = &val
		}
		points = append(points, pt)
	}
	return points
}

// GetResourceHistory queries the configured cluster-local Prometheus service
// through the Kubernetes apiserver service proxy for historical CPU (cores)
// and memory (MiB) of the exact live Pod or Node identified by uid.
func (c *K8sClient) GetResourceHistory(ctx context.Context, svc PrometheusService, ns, name, uid, rawRange string) (ResourceHistory, error) {
	var out ResourceHistory
	if !svc.Valid() {
		return out, telemetryError(http.StatusForbidden, "FORBIDDEN", "Prometheus history is disabled")
	}
	spec, ok := lookupPrometheusRange(rawRange)
	if !ok {
		return out, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Expected range 1h, 6h or 24h")
	}
	if (ns != "" && len(validation.IsDNS1123Label(ns)) != 0) ||
		len(validation.IsDNS1123Subdomain(name)) != 0 ||
		!validObjectIdentityToken(uid, 128) {
		return out, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Invalid telemetry target")
	}
	initial, err := c.readTelemetryObject(ctx, ns, name, uid)
	if err != nil {
		return out, err
	}
	initialCreated := initial.meta.GetCreationTimestamp()
	if initialCreated.IsZero() {
		return out, invalidMetrics()
	}
	startSec, endSec := prometheusWindow(prometheusNow(), spec)
	out = ResourceHistory{
		Source: "prometheus",
		Range:  spec.name,
		Start:  startSec * 1000,
		End:    endSec * 1000,
		Step:   spec.stepSec * 1000,
		Points: []HistoryPoint{},
	}
	effectiveStart := startSec
	// Guard against sampling before creation or letting the 5m rate window span a previous object with the same name.
	if safeStart := ceilToStep(initialCreated.Time.Add(prometheusLookbk), spec.stepSec); safeStart > effectiveStart {
		effectiveStart = safeStart
	}
	if effectiveStart > endSec {
		return out, nil
	}
	hc, err := c.telemetryHTTP()
	if err != nil {
		return ResourceHistory{}, err
	}
	cpuQuery, memQuery := prometheusQueries(ns, name)
	cpuRaw, status, err := c.prometheusGET(ctx, hc, svc, cpuQuery, effectiveStart, endSec, spec.stepSec)
	if err != nil {
		return ResourceHistory{}, prometheusTransportError(err)
	}
	if status != http.StatusOK {
		return ResourceHistory{}, prometheusHTTPError(status)
	}
	cpuSeries, err := decodePrometheusMatrix(cpuRaw, startSec, effectiveStart, endSec, spec.stepSec, 1)
	if err != nil {
		return ResourceHistory{}, err
	}
	memRaw, status, err := c.prometheusGET(ctx, hc, svc, memQuery, effectiveStart, endSec, spec.stepSec)
	if err != nil {
		return ResourceHistory{}, prometheusTransportError(err)
	}
	if status != http.StatusOK {
		return ResourceHistory{}, prometheusHTTPError(status)
	}
	memSeries, err := decodePrometheusMatrix(memRaw, startSec, effectiveStart, endSec, spec.stepSec, 1024*1024)
	if err != nil {
		return ResourceHistory{}, err
	}
	current, err := c.readTelemetryObject(ctx, ns, name, uid)
	if err != nil {
		return ResourceHistory{}, err
	}
	currentCreated := current.meta.GetCreationTimestamp()
	if !currentCreated.Equal(&initialCreated) {
		return ResourceHistory{}, telemetryIdentityChanged()
	}
	out.Points = mergeHistorySeries(cpuSeries, memSeries)
	out.Partial = cpuSeries.missing || memSeries.missing || cpuSeries.hasWarning || memSeries.hasWarning
	return out, nil
}
