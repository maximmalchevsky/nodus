package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"nodus/internal/security"
)

func setPrometheusNow(t *testing.T, fixed time.Time) {
	t.Helper()
	prev := prometheusNow
	prometheusNow = func() time.Time { return fixed }
	t.Cleanup(func() { prometheusNow = prev })
}

func telemetryPrefixClient(t *testing.T, prefix string, f http.HandlerFunc) *K8sClient {
	t.Helper()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	cfg := &rest.Config{Host: server.URL + prefix}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &K8sClient{restConfig: cfg, unaryClientset: client}
}

func TestParsePrometheusService(t *testing.T) {
	svc, err := ParsePrometheusService("")
	if err != nil || svc.Valid() {
		t.Fatalf("expected empty locator to disable Prometheus, got %+v err=%v", svc, err)
	}
	for _, valid := range []string{
		"monitoring/prometheus:9090",
		"kube-system/kube-prom-stack:1",
		"a/b:65535",
	} {
		parsed, err := ParsePrometheusService(valid)
		if err != nil || !parsed.Valid() {
			t.Fatalf("expected %q valid, got %+v err=%v", valid, parsed, err)
		}
	}
	for _, invalid := range []string{
		"http://monitoring/prometheus:9090",
		"https://monitoring/prometheus:9090",
		"monitoring/prometheus",
		"monitoring/prometheus:",
		"monitoring/prometheus:0",
		"monitoring/prometheus:65536",
		"monitoring/prometheus:09090",
		"monitoring/prometheus:http",
		"monitoring/prometheus:-1",
		"monitoring/prometheus:9090/extra",
		"monitoring/prometheus:9090?query=1",
		"monitoring/prometheus:9090#frag",
		" monitoring/prometheus:9090",
		"monitoring/prometheus:9090 ",
		"Monitoring/prometheus:9090",
		"monitoring/Prometheus:9090",
		"monitoring/1prom:9090",
		"monitoring/a.b:9090",
		"../prometheus:9090",
		"monitoring",
		":9090",
	} {
		if _, err := ParsePrometheusService(invalid); err == nil {
			t.Errorf("expected %q to be rejected", invalid)
		}
	}
}

func TestPrometheusHistoryPodAndNodeProjection(t *testing.T) {
	fixedNow := time.Unix(1700003617, 0).UTC() // aligns down to 1700003610 (30s), 1700003460 (180s), 1700003400 (600s)
	setPrometheusNow(t, fixedNow)
	svc, err := ParsePrometheusService("monitoring/prometheus:9090")
	if err != nil {
		t.Fatal(err)
	}

	const prefix = "/k8s/clusters/c-1"
	const proxySuffix = "/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query_range"

	for _, tc := range []struct {
		name     string
		ns, obj  string
		uid      string
		rng      string
		stepSec  int64
		durSec   int64
		wantCPUQ string
		wantMemQ string
	}{
		{
			name:     "pod_1h",
			ns:       "apps",
			obj:      "web-frontend-7f98d",
			uid:      "pod-uid-1",
			rng:      "1h",
			stepSec:  30,
			durSec:   3600,
			wantCPUQ: `max(rate(pod_cpu_usage_seconds_total{namespace="apps",pod="web-frontend-7f98d"}[5m]))`,
			wantMemQ: `max(pod_memory_working_set_bytes{namespace="apps",pod="web-frontend-7f98d"})`,
		},
		{
			name:     "node_6h",
			ns:       "",
			obj:      "node-worker-1.example.local",
			uid:      "node-uid-1",
			rng:      "6h",
			stepSec:  180,
			durSec:   21600,
			wantCPUQ: `max(rate(node_cpu_usage_seconds_total{node="node-worker-1.example.local"}[5m]))`,
			wantMemQ: `max(node_memory_working_set_bytes{node="node-worker-1.example.local"})`,
		},
		{
			name:     "pod_24h",
			ns:       "apps",
			obj:      "web-frontend-7f98d",
			uid:      "pod-uid-1",
			rng:      "24h",
			stepSec:  600,
			durSec:   86400,
			wantCPUQ: `max(rate(pod_cpu_usage_seconds_total{namespace="apps",pod="web-frontend-7f98d"}[5m]))`,
			wantMemQ: `max(pod_memory_working_set_bytes{namespace="apps",pod="web-frontend-7f98d"})`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endSec := (fixedNow.Unix() / tc.stepSec) * tc.stepSec
			startSec := endSec - tc.durSec
			t1 := startSec
			t2 := startSec + tc.stepSec
			t3 := startSec + 2*tc.stepSec
			t4 := startSec + 3*tc.stepSec

			var objReads, promReads atomic.Int32
			c := telemetryPrefixClient(t, prefix, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.ns != "" && r.URL.Path == prefix+"/api/v1/namespaces/"+tc.ns+"/pods/"+tc.obj {
					objReads.Add(1)
					_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":%q,"namespace":%q,"uid":%q,"creationTimestamp":"2023-11-10T00:00:00Z"}}`, tc.obj, tc.ns, tc.uid)
					return
				}
				if tc.ns == "" && r.URL.Path == prefix+"/api/v1/nodes/"+tc.obj {
					objReads.Add(1)
					_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":%q,"uid":%q,"creationTimestamp":"2023-11-10T00:00:00Z"}}`, tc.obj, tc.uid)
					return
				}
				if r.URL.Path == prefix+proxySuffix {
					promReads.Add(1)
					q := r.URL.Query()
					if q.Get("start") != fmt.Sprint(startSec) || q.Get("end") != fmt.Sprint(endSec) || q.Get("step") != fmt.Sprint(tc.stepSec) {
						t.Errorf("unexpected range params: %v", q)
					}
					switch q.Get("query") {
					case tc.wantCPUQ:
						// Intentionally out-of-order + NaN/Inf/negative samples (ignored as gaps).
						_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"secret_label":"hidden-label"},"values":[[%d,"0.5"],[%d,"NaN"],[%d,"-0.1"],[%d,"+Inf"],[%d,"0.25"]]}]}}`, t3, t2, t4, endSec, t1)
					case tc.wantMemQ:
						_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"secret_label":"hidden-label"},"values":[[%d,"%d"],[%d,"%d"]]}]}}`, t1, 256*1024*1024, t2, 512*1024*1024)
					default:
						t.Errorf("unexpected PromQL query: %q", q.Get("query"))
						w.WriteHeader(http.StatusBadRequest)
					}
					return
				}
				t.Errorf("unexpected path: %s", r.URL.Path)
				http.NotFound(w, r)
			})

			hist, err := c.GetResourceHistory(context.Background(), svc, tc.ns, tc.obj, tc.uid, tc.rng)
			if err != nil {
				t.Fatal(err)
			}
			if objReads.Load() != 2 || promReads.Load() != 2 {
				t.Fatalf("expected 2 object reads and 2 prom reads, got obj=%d prom=%d", objReads.Load(), promReads.Load())
			}
			if hist.Source != "prometheus" || hist.Range != tc.rng || hist.Start != startSec*1000 || hist.End != endSec*1000 || hist.Step != tc.stepSec*1000 || hist.Partial {
				t.Fatalf("unexpected history envelope: %+v", hist)
			}
			// t1 has cpu=0.25 mem=256; t2 has mem=512 (cpu was NaN); t3 has cpu=0.5 (mem missing); t4/endSec omitted entirely.
			if len(hist.Points) != 3 {
				t.Fatalf("expected 3 ordered points, got %+v", hist.Points)
			}
			if hist.Points[0].Time != t1*1000 || hist.Points[0].CPU == nil || *hist.Points[0].CPU != 0.25 || hist.Points[0].Memory == nil || *hist.Points[0].Memory != 256 {
				t.Fatalf("bad point 0: %+v", hist.Points[0])
			}
			if hist.Points[1].Time != t2*1000 || hist.Points[1].CPU != nil || hist.Points[1].Memory == nil || *hist.Points[1].Memory != 512 {
				t.Fatalf("bad point 1: %+v", hist.Points[1])
			}
			if hist.Points[2].Time != t3*1000 || hist.Points[2].CPU == nil || *hist.Points[2].CPU != 0.5 || hist.Points[2].Memory != nil {
				t.Fatalf("bad point 2: %+v", hist.Points[2])
			}
			rawJSON, _ := json.Marshal(hist)
			if strings.Contains(string(rawJSON), "hidden-label") {
				t.Fatalf("leaked metric label into history JSON: %s", rawJSON)
			}
		})
	}
}

func TestPrometheusHistoryPartialOnMissingSeriesAndWarnings(t *testing.T) {
	fixedNow := time.Unix(1700003610, 0).UTC()
	setPrometheusNow(t, fixedNow)
	svc, _ := ParsePrometheusService("monitoring/prometheus:9090")
	endSec := fixedNow.Unix()
	startSec := endSec - 3600

	for _, tc := range []struct {
		name      string
		cpuBody   string
		memBody   string
		wantCount int
	}{
		{
			name:      "missing_memory_series",
			cpuBody:   fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"0.2"]]}]}}`, startSec),
			memBody:   `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
			wantCount: 1,
		},
		{
			name:      "both_empty",
			cpuBody:   `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
			memBody:   `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
			wantCount: 0,
		},
		{
			name:      "warning_marks_partial_and_is_stripped",
			cpuBody:   fmt.Sprintf(`{"status":"success","warnings":["sensitive-warning-detail"],"data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"0.2"]]}]}}`, startSec),
			memBody:   fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"%d"]]}]}}`, startSec, 128*1024*1024),
			wantCount: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == testPodPath {
					_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid","creationTimestamp":"2023-11-10T00:00:00Z"}}`)
					return
				}
				if strings.Contains(r.URL.Query().Get("query"), "cpu") {
					_, _ = fmt.Fprint(w, tc.cpuBody)
					return
				}
				_, _ = fmt.Fprint(w, tc.memBody)
			})
			hist, err := c.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h")
			if err != nil {
				t.Fatal(err)
			}
			if !hist.Partial || hist.Points == nil || len(hist.Points) != tc.wantCount {
				t.Fatalf("expected partial=true len=%d, got %+v", tc.wantCount, hist)
			}
			encoded, _ := json.Marshal(hist)
			if strings.Contains(string(encoded), "sensitive-warning-detail") {
				t.Fatalf("warning leaked: %s", encoded)
			}
		})
	}
}

func TestPrometheusHistoryCreationWindowGuard(t *testing.T) {
	fixedNow := time.Unix(1700003610, 0).UTC()
	setPrometheusNow(t, fixedNow)
	svc, _ := ParsePrometheusService("monitoring/prometheus:9090")
	endSec := fixedNow.Unix()
	startSec := endSec - 3600

	// Created 30m00.5s ago -> created + 5m is 1700002110.5 -> ceil to 30s grid is 1700002140.
	created := time.Unix(endSec-1800, 500_000_000).UTC()
	wantEffective := ceilToStep(created.Add(5*time.Minute), 30)
	if wantEffective != 1700002140 {
		t.Fatalf("unexpected ceilToStep result: %d", wantEffective)
	}

	var gotStarts []string
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == testPodPath {
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid","creationTimestamp":%q}}`, created.Format(time.RFC3339Nano))
			return
		}
		gotStarts = append(gotStarts, r.URL.Query().Get("start"))
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"1.0"]]}]}}`, wantEffective)
	})
	hist, err := c.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if hist.Start != startSec*1000 || hist.End != endSec*1000 {
		t.Fatalf("reply start/end must stay full requested interval: got %d..%d want %d..%d", hist.Start, hist.End, startSec*1000, endSec*1000)
	}
	if len(gotStarts) != 2 || gotStarts[0] != fmt.Sprint(wantEffective) || gotStarts[1] != fmt.Sprint(wantEffective) {
		t.Fatalf("expected clipped upstream start %d, got %v", wantEffective, gotStarts)
	}

	// Brand new object (< 5m old): return empty points without querying Prometheus at all.
	var promCalls atomic.Int32
	youngCreated := fixedNow.Add(-2 * time.Minute)
	youngClient := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == testPodPath {
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid","creationTimestamp":%q}}`, youngCreated.Format(time.RFC3339Nano))
			return
		}
		promCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	youngHist, err := youngClient.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if promCalls.Load() != 0 || len(youngHist.Points) != 0 || youngHist.Points == nil || youngHist.Start != startSec*1000 || youngHist.End != endSec*1000 {
		t.Fatalf("unexpected young object history: promCalls=%d hist=%+v", promCalls.Load(), youngHist)
	}

	// Sample before effectiveStart must be rejected.
	preClient := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == testPodPath {
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid","creationTimestamp":%q}}`, created.Format(time.RFC3339Nano))
			return
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"1.0"]]}]}}`, wantEffective-30)
	})
	if _, err := preClient.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h"); err == nil || string(security.SanitizeK8sError(err).Code) != "INVALID_METRICS" {
		t.Fatalf("expected INVALID_METRICS for sample before effectiveStart, got %v", err)
	}

	// Missing/zero creationTimestamp must fail closed before querying Prometheus.
	var zeroTSPromCalls atomic.Int32
	zeroTSClient := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == testPodPath {
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid"}}`)
			return
		}
		zeroTSPromCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	if _, err := zeroTSClient.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h"); err == nil || string(security.SanitizeK8sError(err).Code) != "INVALID_METRICS" {
		t.Fatalf("expected INVALID_METRICS for missing creationTimestamp, got %v", err)
	}
	if zeroTSPromCalls.Load() != 0 {
		t.Fatalf("expected zero Prometheus calls when creationTimestamp is missing, got %d", zeroTSPromCalls.Load())
	}
}

func TestPrometheusHistoryValidationDisabledAndStaleIdentity(t *testing.T) {
	fixedNow := time.Unix(1700003600, 0).UTC()
	setPrometheusNow(t, fixedNow)
	svc, _ := ParsePrometheusService("monitoring/prometheus:9090")

	var upstreamCalls atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	if _, err := c.GetResourceHistory(context.Background(), PrometheusService{}, "apps", "demo", "uid", "1h"); err == nil || security.SanitizeK8sError(err).Status != http.StatusForbidden {
		t.Fatalf("expected 403 when disabled, got %v", err)
	}
	for _, tc := range []struct {
		ns, name, uid, rng string
	}{
		{"apps", "demo", "uid", ""},
		{"apps", "demo", "uid", "15m"},
		{"apps", "demo", "", "1h"},
		{"apps", "demo", "bad uid", "1h"},
		{"apps", "demo", "uid/slash", "1h"},
		{"Apps", "demo", "uid", "1h"},
		{"apps", "demo_bad", "uid", "1h"},
		{"*", "demo", "uid", "1h"},
		{"_cluster", "demo", "uid", "1h"},
	} {
		if _, err := c.GetResourceHistory(context.Background(), svc, tc.ns, tc.name, tc.uid, tc.rng); err == nil || security.SanitizeK8sError(err).Status != http.StatusBadRequest {
			t.Fatalf("expected 400 for %+v, got %v", tc, err)
		}
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected zero upstream calls on invalid/disabled input, got %d", upstreamCalls.Load())
	}

	// UID change and creationTimestamp change between before/after reads must fail with 409 RESOURCE_CHANGED.
	for _, mode := range []string{"uid_changed", "created_changed"} {
		t.Run(mode, func(t *testing.T) {
			var reads atomic.Int32
			sc := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == testPodPath {
					n := reads.Add(1)
					uid := "uid"
					ts := "2023-11-10T00:00:00Z"
					if n > 1 && mode == "uid_changed" {
						uid = "replacement-uid"
					}
					if n > 1 && mode == "created_changed" {
						ts = "2023-11-11T00:00:00Z"
					}
					_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":%q,"creationTimestamp":%q}}`, uid, ts)
					return
				}
				_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
			})
			if _, err := sc.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h"); err == nil || string(security.SanitizeK8sError(err).Code) != "RESOURCE_CHANGED" {
				t.Fatalf("%s: expected RESOURCE_CHANGED, got %v", mode, err)
			}
		})
	}
}

func TestPrometheusHistoryErrorsNoRedirectAndMalformedMatrices(t *testing.T) {
	fixedNow := time.Unix(1700003610, 0).UTC()
	setPrometheusNow(t, fixedNow)
	svc, _ := ParsePrometheusService("monitoring/prometheus:9090")
	startSec := fixedNow.Unix() - 3600

	var redirectFollowed atomic.Bool
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectFollowed.Store(true)
		_, _ = fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
	}))
	t.Cleanup(redirectTarget.Close)

	overflow := strings.Repeat(" ", prometheusMaxBody+10)
	tooMany := make([]string, 122)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf(`[%d,"1"]`, startSec)
	}

	for _, tc := range []struct {
		name     string
		status   int
		location string
		body     string
		wantCode string
	}{
		{"redirect_not_followed", http.StatusFound, redirectTarget.URL, "secret-redirect", "PROMETHEUS_UNAVAILABLE"},
		{"unauthorized", http.StatusUnauthorized, "", "secret-auth-detail", "UNAUTHORIZED"},
		{"forbidden", http.StatusForbidden, "", "secret-rbac-detail", "FORBIDDEN"},
		{"rate_limited", http.StatusTooManyRequests, "", "secret-limit-detail", "LIMIT_EXCEEDED"},
		{"upstream_503", http.StatusServiceUnavailable, "", "secret-503-detail", "PROMETHEUS_UNAVAILABLE"},
		{"prometheus_error_status", http.StatusOK, "", `{"status":"error","errorType":"bad_data","error":"secret-prom-error"}`, "PROMETHEUS_UNAVAILABLE"},
		{"wrong_result_type", http.StatusOK, "", `{"status":"success","data":{"resultType":"vector","result":[]}}`, "INVALID_METRICS"},
		{"null_result", http.StatusOK, "", `{"status":"success","data":{"resultType":"matrix","result":null}}`, "INVALID_METRICS"},
		{"multiple_series", http.StatusOK, "", `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[]},{"metric":{},"values":[]}]}}`, "INVALID_METRICS"},
		{"malformed_json", http.StatusOK, "", `{broken`, "INVALID_METRICS"},
		{"trailing_json", http.StatusOK, "", `{"status":"success","data":{"resultType":"matrix","result":[]}}{}`, "INVALID_METRICS"},
		{"duplicate_timestamp", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"1"],[%d,"2"]]}]}}`, startSec, startSec), "INVALID_METRICS"},
		{"off_grid_timestamp", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"1"]]}]}}`, startSec+5), "INVALID_METRICS"},
		{"fractional_timestamp", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d.5,"1"]]}]}}`, startSec), "INVALID_METRICS"},
		{"string_timestamp", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[["%d","1"]]}]}}`, startSec), "INVALID_METRICS"},
		{"numeric_value", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,1.5]]}]}}`, startSec), "INVALID_METRICS"},
		{"invalid_float_value", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[%d,"abc"]]}]}}`, startSec), "INVALID_METRICS"},
		{"oversized_body", http.StatusOK, "", overflow, "INVALID_METRICS"},
		{"too_many_points", http.StatusOK, "", fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[%s]}]}}`, strings.Join(tooMany, ",")), "INVALID_METRICS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == testPodPath {
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid","creationTimestamp":"2023-11-10T00:00:00Z"}}`)
					return
				}
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			})
			_, err := c.GetResourceHistory(context.Background(), svc, "apps", "demo", "uid", "1h")
			if err == nil {
				t.Fatalf("%s: expected error %s, got nil", tc.name, tc.wantCode)
			}
			apiErr := security.SanitizeK8sError(err)
			if string(apiErr.Code) != tc.wantCode {
				t.Fatalf("%s: expected code %s, got %+v", tc.name, tc.wantCode, apiErr)
			}
			if strings.Contains(apiErr.Message, "secret-") {
				t.Fatalf("%s: leaked upstream detail: %q", tc.name, apiErr.Message)
			}
		})
	}
	if redirectFollowed.Load() {
		t.Fatal("Prometheus HTTP client followed a redirect")
	}

	// Verify url.Values escaping doesn't double-encode or lose path prefix.
	parsed, err := url.Parse(svc.proxyPath())
	if err != nil || parsed.Path != "/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query_range" {
		t.Fatalf("unexpected proxy path: %q err=%v", svc.proxyPath(), err)
	}
}
