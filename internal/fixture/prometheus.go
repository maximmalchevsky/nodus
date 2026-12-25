package fixture

import (
	"math"
	"net/http"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const prometheusProxyPath = "/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query_range"

const (
	promFrontendCPUQuery = `max(rate(pod_cpu_usage_seconds_total{namespace="apps",pod="web-frontend-7f98d"}[5m]))`
	promFrontendMemQuery = `max(pod_memory_working_set_bytes{namespace="apps",pod="web-frontend-7f98d"})`
	promWorker1CPUQuery  = `max(rate(node_cpu_usage_seconds_total{node="node-worker-1"}[5m]))`
	promWorker1MemQuery  = `max(node_memory_working_set_bytes{node="node-worker-1"})`
	promBackendCPUQuery  = `max(rate(pod_cpu_usage_seconds_total{namespace="apps",pod="backend-api-54a8b"}[5m]))`
	promBackendMemQuery  = `max(pod_memory_working_set_bytes{namespace="apps",pod="backend-api-54a8b"})`
	promWorker2CPUQuery  = `max(rate(node_cpu_usage_seconds_total{node="node-worker-2"}[5m]))`
	promWorker2MemQuery  = `max(node_memory_working_set_bytes{node="node-worker-2"})`
)

// EnablePrometheusScenarios enables synthetic GET-only Prometheus query_range responses
// via the Kubernetes monitoring/prometheus:9090 service proxy and ages fixture objects
// beyond 24h so historical queries cover the full window. Additive with other scenarios.
func (f *FakeK8sServer) EnablePrometheusScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prometheusScenarios.Store(true)
	cutoff := time.Now().UTC().Add(-25 * time.Hour)
	aged := metav1.NewTime(time.Now().UTC().Add(-48 * time.Hour))

	for i := range f.nodes {
		switch f.nodes[i].Name {
		case "node-worker-1":
			if f.nodes[i].UID == "" {
				f.nodes[i].UID = "telemetry-node-worker-1"
			}
			if f.nodes[i].CreationTimestamp.IsZero() || f.nodes[i].CreationTimestamp.Time.After(cutoff) {
				f.nodes[i].CreationTimestamp = aged
			}
		case "node-worker-2":
			if f.nodes[i].UID == "" {
				f.nodes[i].UID = "telemetry-node-worker-2"
			}
			if f.nodes[i].CreationTimestamp.IsZero() || f.nodes[i].CreationTimestamp.Time.After(cutoff) {
				f.nodes[i].CreationTimestamp = aged
			}
		}
	}

	for i := range f.pods {
		if f.pods[i].Namespace != "apps" {
			continue
		}
		switch f.pods[i].Name {
		case "web-frontend-7f98d":
			if f.pods[i].UID == "" {
				f.pods[i].UID = "pod-uid-frontend-01"
			}
			if f.pods[i].CreationTimestamp.IsZero() || f.pods[i].CreationTimestamp.Time.After(cutoff) {
				f.pods[i].CreationTimestamp = aged
			}
		case "backend-api-54a8b":
			if f.pods[i].UID == "" {
				f.pods[i].UID = "pod-uid-backend-02"
			}
			if f.pods[i].CreationTimestamp.IsZero() || f.pods[i].CreationTimestamp.Time.After(cutoff) {
				f.pods[i].CreationTimestamp = aged
			}
		}
	}
}

func (f *FakeK8sServer) handlePrometheusFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.prometheusScenarios.Load() || r.URL.Path != prometheusProxyPath {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return true
	}

	q := r.URL.Query()
	expr := q.Get("query")
	start, okStart := parsePositiveUnixSeconds(q.Get("start"))
	end, okEnd := parsePositiveUnixSeconds(q.Get("end"))
	step, okStep := parsePositiveUnixSeconds(q.Get("step"))
	if expr == "" || !okStart || !okEnd || !okStep || end <= start || (end-start)/step > 5000 {
		apiFixtureStatus(w, http.StatusBadRequest)
		return true
	}

	values := buildPrometheusMatrixValues(expr, start, end, step)
	result := []map[string]any{}
	if len(values) > 0 {
		result = append(result, map[string]any{
			"metric": map[string]string{},
			"values": values,
		})
	}
	apiFixtureJSON(w, map[string]any{
		"status": "success",
		"data": map[string]any{
			"resultType": "matrix",
			"result":     result,
		},
	})
	return true
}

func parsePositiveUnixSeconds(raw string) (float64, bool) {
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return v, true
}

func buildPrometheusMatrixValues(expr string, start, end, step float64) [][2]any {
	var emit func(idx int, ts float64) (string, bool)

	switch expr {
	case promFrontendCPUQuery:
		emit = func(idx int, ts float64) (string, bool) {
			if idx%11 == 4 || idx%17 == 9 {
				return "", false
			}
			cores := 0.145 + 0.075*math.Sin(ts/900.0) + 0.028*math.Cos(ts/310.0)
			return strconv.FormatFloat(cores, 'f', 4, 64), true
		}
	case promFrontendMemQuery:
		emit = func(idx int, ts float64) (string, bool) {
			if idx%13 == 6 || idx%17 == 9 {
				return "", false
			}
			const base = 68.0 * 1024 * 1024
			bytes := int64(math.Round(base + (12.0*1024*1024)*math.Sin(ts/1800.0) + (3.5*1024*1024)*math.Cos(ts/420.0)))
			return strconv.FormatInt(bytes, 10), true
		}
	case promWorker1CPUQuery:
		emit = func(idx int, ts float64) (string, bool) {
			if idx%12 == 5 || idx%19 == 8 {
				return "", false
			}
			cores := 0.92 + 0.36*math.Sin(ts/1200.0) + 0.14*math.Cos(ts/370.0)
			return strconv.FormatFloat(cores, 'f', 4, 64), true
		}
	case promWorker1MemQuery:
		emit = func(idx int, ts float64) (string, bool) {
			if idx%14 == 7 || idx%19 == 8 {
				return "", false
			}
			const base = 1536.0 * 1024 * 1024
			bytes := int64(math.Round(base + (240.0*1024*1024)*math.Sin(ts/2100.0) + (48.0*1024*1024)*math.Cos(ts/540.0)))
			return strconv.FormatInt(bytes, 10), true
		}
	case promBackendCPUQuery:
		// Partial fixture case: backend-api-54a8b emits CPU series only; memory is intentionally empty.
		emit = func(idx int, ts float64) (string, bool) {
			if idx%10 == 3 {
				return "", false
			}
			cores := 0.085 + 0.042*math.Sin(ts/780.0) + 0.015*math.Cos(ts/260.0)
			return strconv.FormatFloat(cores, 'f', 4, 64), true
		}
	case promBackendMemQuery, promWorker2CPUQuery, promWorker2MemQuery:
		return nil
	default:
		return nil
	}

	first := math.Ceil(start/step) * step
	values := make([][2]any, 0)
	for idx := 0; ; idx++ {
		ts := first + float64(idx)*step
		if ts > end+1e-6 {
			break
		}
		if ts < start-1e-6 {
			continue
		}
		if rawVal, ok := emit(idx, ts); ok {
			var encodedTime any = ts
			if math.Trunc(ts) == ts {
				encodedTime = int64(ts)
			}
			values = append(values, [2]any{encodedTime, rawVal})
		}
	}
	return values
}
