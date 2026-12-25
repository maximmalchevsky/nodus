package fixture

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

type promMatrixResp struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func fixtureGet(t *testing.T, f *FakeK8sServer, rawURL string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.URL+rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.Token)
	resp, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf []byte
	tmp := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if rerr != nil {
			break
		}
	}
	return resp, buf
}

func promQueryURL(query string, start, end, step int64) string {
	v := url.Values{}
	v.Set("query", query)
	v.Set("start", strconv.FormatInt(start, 10))
	v.Set("end", strconv.FormatInt(end, 10))
	v.Set("step", strconv.FormatInt(step, 10))
	return prometheusProxyPath + "?" + v.Encode()
}

func TestPrometheusScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	end := time.Now().UTC().Truncate(30 * time.Second).Unix()
	start := end - 3600
	resp, _ := fixtureGet(t, f, promQueryURL(promFrontendCPUQuery, start, end, 30))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when disabled, got %d", resp.StatusCode)
	}

	resp, body := fixtureGet(t, f, "/api/v1/nodes/node-worker-1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET node-worker-1: %d", resp.StatusCode)
	}
	var node corev1.Node
	if err := json.Unmarshal(body, &node); err != nil {
		t.Fatal(err)
	}
	if node.UID != "" {
		t.Fatalf("expected default node-worker-1 UID to stay empty, got %q", node.UID)
	}
	if time.Since(node.CreationTimestamp.Time) > time.Hour {
		t.Fatalf("expected default node-worker-1 creationTimestamp to stay recent, got %v", node.CreationTimestamp.Time)
	}
}

func TestPrometheusScenariosMatrixAndCompatibility(t *testing.T) {
	for _, order := range []string{"prom-only", "prom-then-telemetry", "telemetry-then-prom"} {
		t.Run(order, func(t *testing.T) {
			f, err := NewFakeK8sServer()
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()

			switch order {
			case "prom-only":
				f.EnablePrometheusScenarios()
				f.EnablePrometheusScenarios() // idempotent
			case "prom-then-telemetry":
				f.EnablePrometheusScenarios()
				f.EnableTelemetryScenarios()
			case "telemetry-then-prom":
				f.EnableTelemetryScenarios()
				f.EnablePrometheusScenarios()
			}
			f.EnableAcceptanceScenarios()

			// Verify UID and age > 24h on Pod web-frontend-7f98d and Node node-worker-1.
			resp, body := fixtureGet(t, f, "/api/v1/namespaces/apps/pods/web-frontend-7f98d")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET pod: %d", resp.StatusCode)
			}
			var pod corev1.Pod
			if err := json.Unmarshal(body, &pod); err != nil {
				t.Fatal(err)
			}
			if pod.UID != "pod-uid-frontend-01" {
				t.Fatalf("unexpected pod UID: %q", pod.UID)
			}
			if time.Since(pod.CreationTimestamp.Time) < 25*time.Hour {
				t.Fatalf("expected pod creationTimestamp > 24h old, got %v", pod.CreationTimestamp.Time)
			}

			resp, body = fixtureGet(t, f, "/api/v1/nodes/node-worker-1")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET node: %d", resp.StatusCode)
			}
			var node corev1.Node
			if err := json.Unmarshal(body, &node); err != nil {
				t.Fatal(err)
			}
			if node.UID != "telemetry-node-worker-1" {
				t.Fatalf("unexpected node UID: %q", node.UID)
			}
			if time.Since(node.CreationTimestamp.Time) < 25*time.Hour {
				t.Fatalf("expected node creationTimestamp > 24h old, got %v", node.CreationTimestamp.Time)
			}

			end := time.Now().UTC().Truncate(30 * time.Second).Unix()
			start := end - 3600

			// Verify full variable series with fractional CPU, memory bytes, seconds grid, and gaps.
			for _, tc := range []struct {
				name  string
				query string
				isCPU bool
			}{
				{"frontend cpu", promFrontendCPUQuery, true},
				{"frontend mem", promFrontendMemQuery, false},
				{"worker1 cpu", promWorker1CPUQuery, true},
				{"worker1 mem", promWorker1MemQuery, false},
				{"backend cpu partial", promBackendCPUQuery, true},
			} {
				resp, body = fixtureGet(t, f, promQueryURL(tc.query, start, end, 30))
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("%s: expected 200, got %d: %s", tc.name, resp.StatusCode, body)
				}
				var m promMatrixResp
				if err := json.Unmarshal(body, &m); err != nil {
					t.Fatalf("%s: invalid json: %v", tc.name, err)
				}
				if m.Status != "success" || m.Data.ResultType != "matrix" || len(m.Data.Result) != 1 {
					t.Fatalf("%s: unexpected envelope: %s", tc.name, body)
				}
				vals := m.Data.Result[0].Values
				if len(vals) < 80 || len(vals) >= 121 {
					t.Fatalf("%s: expected variable series with gaps (80..120), got %d", tc.name, len(vals))
				}
				prevTs := float64(0)
				sawGap := false
				distinct := map[string]bool{}
				for _, pair := range vals {
					ts, ok := pair[0].(float64)
					if !ok || ts < float64(start) || ts > float64(end) || ts <= prevTs {
						t.Fatalf("%s: invalid timestamp %v (prev=%v range=%d..%d)", tc.name, pair[0], prevTs, start, end)
					}
					if prevTs > 0 && ts-prevTs > 30 {
						sawGap = true
					}
					prevTs = ts
					sval, ok := pair[1].(string)
					if !ok {
						t.Fatalf("%s: value must be string, got %T", tc.name, pair[1])
					}
					distinct[sval] = true
					num, err := strconv.ParseFloat(sval, 64)
					if err != nil || num <= 0 {
						t.Fatalf("%s: invalid numeric sample %q", tc.name, sval)
					}
					if tc.isCPU && num >= 10 {
						t.Fatalf("%s: expected fractional CPU cores, got %v", tc.name, num)
					}
					if !tc.isCPU && num < 1024*1024 {
						t.Fatalf("%s: expected bytes >= 1MiB, got %v", tc.name, num)
					}
				}
				if !sawGap {
					t.Fatalf("%s: expected at least one missing interval gap", tc.name)
				}
				if len(distinct) < 5 {
					t.Fatalf("%s: expected variable values, got %d distinct", tc.name, len(distinct))
				}
			}

			// Verify partial missing memory series and empty node-worker-2 series.
			for _, emptyQuery := range []string{promBackendMemQuery, promWorker2CPUQuery, promWorker2MemQuery} {
				resp, body = fixtureGet(t, f, promQueryURL(emptyQuery, start, end, 30))
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("empty query %s: expected 200, got %d", emptyQuery, resp.StatusCode)
				}
				var m promMatrixResp
				if err := json.Unmarshal(body, &m); err != nil {
					t.Fatal(err)
				}
				if m.Status != "success" || m.Data.ResultType != "matrix" || len(m.Data.Result) != 0 {
					t.Fatalf("expected empty result for %s, got %s", emptyQuery, body)
				}
			}

			// Invalid params -> 400.
			for _, badURL := range []string{
				promQueryURL("", start, end, 30),
				promQueryURL(promFrontendCPUQuery, end, start, 30),
				promQueryURL(promFrontendCPUQuery, start, end, 0),
				fmt.Sprintf("%s?query=%s&start=%d&end=%d&step=1", prometheusProxyPath, url.QueryEscape(promFrontendCPUQuery), start, start+6000),
			} {
				resp, _ = fixtureGet(t, f, badURL)
				if resp.StatusCode != http.StatusBadRequest {
					t.Fatalf("expected 400 for %s, got %d", badURL, resp.StatusCode)
				}
			}

			if f.MutationCount() != 0 {
				t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
			}

			// Non-GET to proxy path is rejected with 405.
			postReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.URL+promQueryURL(promFrontendCPUQuery, start, end, 30), nil)
			if err != nil {
				t.Fatal(err)
			}
			postReq.Header.Set("Authorization", "Bearer "+f.Token)
			postResp, err := f.Server.Client().Do(postReq)
			if err != nil {
				t.Fatal(err)
			}
			postResp.Body.Close()
			if postResp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("expected 405 for POST, got %d", postResp.StatusCode)
			}
			if f.MutationCount() != 1 {
				t.Fatalf("expected mutation count 1 after POST, got %d", f.MutationCount())
			}
		})
	}
}
