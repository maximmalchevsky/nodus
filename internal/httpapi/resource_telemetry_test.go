package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClusterMetricsListHTTP(t *testing.T) {
	for _, tc := range []struct {
		name       string
		route      string
		wantPath   string
		upstream   int
		wantStatus int
		wantBody   string
	}{
		{
			name:       "nodes list success",
			route:      "/api/v1/clusters/fixture/telemetry/nodes",
			wantPath:   "/apis/metrics.k8s.io/v1beta1/nodes",
			upstream:   http.StatusOK,
			wantStatus: http.StatusOK,
			wantBody:   `"name":"node-worker-1"`,
		},
		{
			name:       "pods list namespaced success",
			route:      "/api/v1/clusters/fixture/telemetry/pods?namespace=apps",
			wantPath:   "/apis/metrics.k8s.io/v1beta1/namespaces/apps/pods",
			upstream:   http.StatusOK,
			wantStatus: http.StatusOK,
			wantBody:   `"name":"api-1"`,
		},
		{
			name:       "metrics api missing",
			route:      "/api/v1/clusters/fixture/telemetry/pods",
			wantPath:   "/apis/metrics.k8s.io/v1beta1/pods",
			upstream:   http.StatusNotFound,
			wantStatus: http.StatusNotFound,
			wantBody:   `"METRICS_API_MISSING"`,
		},
		{
			name:       "metrics api forbidden",
			route:      "/api/v1/clusters/fixture/telemetry/nodes",
			wantPath:   "/apis/metrics.k8s.io/v1beta1/nodes",
			upstream:   http.StatusForbidden,
			wantStatus: http.StatusForbidden,
			wantBody:   `"FORBIDDEN"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := actionHTTPTestServer(t, false, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.wantPath && r.URL.Path != "/apis/metrics.k8s.io/v1beta1" {
					t.Errorf("expected upstream path %s, got %s", tc.wantPath, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.upstream)
				if tc.upstream != http.StatusOK {
					_, _ = io.WriteString(w, `{"message":"raw-upstream-secret"}`)
					return
				}
				if strings.HasSuffix(tc.wantPath, "/nodes") {
					_, _ = io.WriteString(w, `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"NodeMetricsList","items":[{"metadata":{"name":"node-worker-1"},"timestamp":"2026-12-13T10:00:00Z","window":"30s","usage":{"cpu":"250m","memory":"128Mi"}}]}`)
					return
				}
				_, _ = io.WriteString(w, `{"apiVersion":"metrics.k8s.io/v1beta1","kind":"PodMetricsList","items":[{"metadata":{"name":"api-1","namespace":"apps"},"timestamp":"2026-12-13T10:00:00Z","window":"30s","containers":[{"name":"app","usage":{"cpu":"50m","memory":"64Mi"}}]}]}`)
			})
			req := httptest.NewRequest(http.MethodGet, "http://localhost"+tc.route, nil)
			resp, err := s.App().Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			text := string(body)
			if resp.StatusCode != tc.wantStatus || !json.Valid(body) || !strings.Contains(text, tc.wantBody) || strings.Contains(text, "raw-upstream-secret") {
				t.Fatalf("unexpected response status=%d body=%s", resp.StatusCode, text)
			}
		})
	}
}
