package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"nodus/internal/security"
)

const testPodPath = "/api/v1/namespaces/apps/pods/demo"
const testMetricPath = metricsVersionPath + "/namespaces/apps/pods/demo"
const testSample = `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"PodMetrics","metadata":{"name":"demo","namespace":"apps"},"timestamp":"2026-11-20T12:00:00Z","window":"30s","containers":[{"name":"main","usage":{"cpu":"0","memory":"256Mi"}}]}`

func telemetryTestClient(t *testing.T, f http.HandlerFunc) *K8sClient {
	t.Helper()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	cfg := &rest.Config{Host: server.URL}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &K8sClient{restConfig: cfg, unaryClientset: client}
}
func testCorePod(w http.ResponseWriter, uid string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":%q,"creationTimestamp":"2026-11-19T12:00:00Z"},"spec":{"containers":[{"name":"main","resources":{"limits":{"cpu":"1","memory":"128Mi"}}},{"name":"sidecar"}],"initContainers":[{"name":"init"}]}}`, uid)
}
func TestTelemetryPodMeasurementZeroLimitAndMissingContainer(t *testing.T) {
	var gets atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case testPodPath:
			gets.Add(1)
			testCorePod(w, "uid")
		case testMetricPath:
			_, _ = fmt.Fprint(w, testSample)
		default:
			http.NotFound(w, r)
		}
	})
	s, err := c.GetResourceMetrics(context.Background(), "apps", "demo", "uid")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Partial || gets.Load() != 2 || len(s.Containers) != 1 || s.Containers[0].CPU.Value != 0 || s.Containers[0].CPU.Percent == nil || *s.Containers[0].CPU.Percent != 0 || s.Containers[0].Memory.Value != 256 || s.Containers[0].Memory.Percent == nil || *s.Containers[0].Memory.Percent != 200 {
		t.Fatalf("bad sample: %#v", s)
	}
}
func TestTelemetryMetricUnavailableAndChangedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name            string
		code, discovery int
		sample, want    string
	}{
		{"unsupported", 404, 404, "", "METRICS_API_MISSING"}, {"missing sample", 404, 200, "", "METRICS_SAMPLE_MISSING"},
		{"discovery denied", 404, 403, "", "FORBIDDEN"}, {"sampling denied", 403, 0, "", "FORBIDDEN"},
		{"throttle", 429, 0, "", "LIMIT_EXCEEDED"}, {"service down", 503, 0, "", "METRICS_UNAVAILABLE"},
		{"invalid quantity", 200, 0, strings.Replace(testSample, `"256Mi"`, `"invalid"`, 1), "INVALID_METRICS"},
		{"before creation", 200, 0, strings.Replace(testSample, "2026-11-20", "2026-11-18", 1), "RESOURCE_CHANGED"},
		{"changed UID", 200, 0, testSample, "RESOURCE_CHANGED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets atomic.Int32
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testPodPath:
					uid := "uid"
					if gets.Add(1) > 1 && tc.name == "changed UID" {
						uid = "replacement"
					}
					testCorePod(w, uid)
				case testMetricPath:
					w.WriteHeader(tc.code)
					_, _ = fmt.Fprint(w, tc.sample)
				case metricsVersionPath:
					if tc.discovery == 0 {
						t.Error("unexpected discovery")
						w.WriteHeader(500)
						return
					}
					w.WriteHeader(tc.discovery)
					_, _ = fmt.Fprint(w, `{"kind":"APIResourceList","groupVersion":"metrics.k8s.io/v1beta1"}`)
				default:
					http.NotFound(w, r)
				}
			})
			_, err := c.GetResourceMetrics(context.Background(), "apps", "demo", "uid")
			if err == nil || string(security.SanitizeK8sError(err).Code) != tc.want {
				t.Fatalf("wanted %s, got %v", tc.want, err)
			}
		})
	}
}
func TestTelemetryPreviousLogsUsesBoundsAndNoFallback(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
		truncated  bool
	}{
		{"bounded", 200, strings.Repeat("x", int(previousLogLimit)+30), "", true},
		{"empty", 200, "", "", false}, {"missing", 400, "private kubelet text", "PREVIOUS_LOGS_MISSING", false},
		{"forbidden", 403, "private kubelet text", "FORBIDDEN", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs atomic.Int32
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("unexpected write")
				}
				if r.URL.Path == testPodPath {
					testCorePod(w, "uid")
					return
				}
				if r.URL.Path != testPodPath+"/log" {
					http.NotFound(w, r)
					return
				}
				logs.Add(1)
				q := r.URL.Query()
				if q.Get("previous") != "true" || q.Get("follow") == "true" || q.Get("container") != "init" || q.Get("tailLines") != "1000" || q.Get("limitBytes") != "524288" {
					t.Errorf("bad log query: %v", q)
				}
				if tc.status != 200 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "apiVersion": "v1", "code": tc.status, "message": tc.body})
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				_, _ = fmt.Fprint(w, tc.body)
			})
			buf, err := c.ReadPreviousLogs(context.Background(), "apps", "demo", "uid", "init", 1000)
			if logs.Load() != 1 {
				t.Fatal("wrong number of previous requests")
			}
			if tc.want != "" {
				if err == nil || string(security.SanitizeK8sError(err).Code) != tc.want {
					t.Fatalf("wanted %s, got %v", tc.want, err)
				}
				return
			}
			if err != nil || buf.Truncated != tc.truncated || int64(len(buf.Text)) > previousLogLimit || tc.truncated && int64(len(buf.Text)) != previousLogLimit {
				t.Fatalf("bad snapshot size=%d truncated=%v err=%v", len(buf.Text), buf.Truncated, err)
			}
		})
	}
}

func TestTelemetryClusterMetricsList(t *testing.T) {
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case metricsVersionPath + "/nodes":
			_, _ = fmt.Fprint(w, `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"NodeMetricsList","items":[{"metadata":{"name":"n1"},"timestamp":"2026-11-20T12:00:00Z","window":"30s","usage":{"cpu":"500m","memory":"1024Mi"}}]}`)
		case metricsVersionPath + "/pods":
			_, _ = fmt.Fprint(w, `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"PodMetricsList","items":[{"metadata":{"name":"p1","namespace":"apps"},"timestamp":"2026-11-20T12:00:00Z","window":"30s","containers":[{"name":"a","usage":{"cpu":"100m","memory":"64Mi"}},{"name":"b","usage":{"cpu":"200m","memory":"128Mi"}}]},{"metadata":{"name":"p2","namespace":"apps"},"timestamp":"2026-11-20T12:00:00Z","window":"30s","containers":[{"name":"main","usage":{"cpu":"150m","memory":"64Mi"}},{"name":"sidecar","usage":{"memory":"128Mi"}}]}]}`)
		case metricsVersionPath + "/namespaces/empty/pods":
			w.WriteHeader(404)
		case metricsVersionPath:
			_, _ = fmt.Fprint(w, `{"kind":"APIResourceList","groupVersion":"metrics.k8s.io/v1beta1"}`)
		default:
			http.NotFound(w, r)
		}
	})
	nodes, err := c.GetClusterMetricsList(context.Background(), "nodes", "")
	if err != nil || !nodes.Available || len(nodes.Items) != 1 || nodes.Items[0].Usage.CPU.Value != 0.5 || nodes.Items[0].Usage.Memory.Value != 1024 || nodes.Items[0].Partial {
		t.Fatalf("bad node list: %#v err=%v", nodes, err)
	}
	pods, err := c.GetClusterMetricsList(context.Background(), "pods", "*")
	if err != nil || !pods.Available || len(pods.Items) != 2 || pods.Items[0].Usage.CPU == nil || pods.Items[0].Usage.Memory == nil || pods.Items[0].Usage.Memory.Value != 192 || pods.Items[0].Partial {
		t.Fatalf("bad complete pod list: %#v err=%v", pods.Items, err)
	}
	// Two containers where one is missing CPU must NOT emit a partial CPU sum, while keeping complete Memory and container names.
	partialPod := pods.Items[1]
	if partialPod.Name != "p2" || !partialPod.Partial || partialPod.Usage.CPU != nil || partialPod.Usage.Memory == nil || partialPod.Usage.Memory.Value != 192 || len(partialPod.MeasuredContainers) != 2 || partialPod.MeasuredContainers[0] != "main" || partialPod.MeasuredContainers[1] != "sidecar" {
		t.Fatalf("expected omitted partial CPU with valid memory=192 and partial=true, got %#v", partialPod)
	}
	empty, err := c.GetClusterMetricsList(context.Background(), "pods", "empty")
	if err != nil || !empty.Available || len(empty.Items) != 0 {
		t.Fatalf("bad empty pod list: %#v err=%v", empty, err)
	}
	missingClient := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	if _, err := missingClient.GetClusterMetricsList(context.Background(), "nodes", ""); err == nil || string(security.SanitizeK8sError(err).Code) != "METRICS_API_MISSING" {
		t.Fatalf("expected METRICS_API_MISSING, got %v", err)
	}
}
