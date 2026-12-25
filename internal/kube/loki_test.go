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
	"time"

	"nodus/internal/security"
)

func setLokiNow(t *testing.T, fixed time.Time) {
	t.Helper()
	prev := lokiNow
	lokiNow = func() time.Time { return fixed }
	t.Cleanup(func() { lokiNow = prev })
}

func writeSSARAllow(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
}

func TestParseLokiServiceAndPrometheusErrorsPreserved(t *testing.T) {
	svc, err := ParseLokiService("")
	if err != nil || svc.Valid() {
		t.Fatalf("expected empty locator to disable Loki, got %+v err=%v", svc, err)
	}
	for _, valid := range []string{"monitoring/loki:3100", "logging/loki-gateway:1", "a/b:65535"} {
		parsed, err := ParseLokiService(valid)
		if err != nil || !parsed.Valid() {
			t.Fatalf("expected %q valid, got %+v err=%v", valid, parsed, err)
		}
	}
	for _, invalid := range []string{
		"http://monitoring/loki:3100",
		"monitoring/loki",
		"monitoring/loki:0",
		"monitoring/loki:65536",
		"monitoring/loki:03100",
		"monitoring/loki:3100/extra",
		"monitoring/loki:3100?a=1",
		"monitoring/1loki:3100",
		"Monitoring/loki:3100",
		" monitoring/loki:3100",
	} {
		_, err := ParseLokiService(invalid)
		if err == nil || !strings.HasPrefix(err.Error(), "--loki-service ") {
			t.Fatalf("expected --loki-service error for %q, got %v", invalid, err)
		}
	}
	if _, err := ParsePrometheusService("bad"); err == nil || !strings.HasPrefix(err.Error(), "--prometheus-service ") {
		t.Fatalf("expected preserved --prometheus-service error prefix, got %v", err)
	}
}

func TestLokiSearchRequestValidationAndLogQL(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  LogSearchRequest
		want string
	}{
		{
			name: "namespace_only",
			req:  LogSearchRequest{Namespace: "apps", Range: "15m", Limit: 100},
			want: `{namespace="apps"}`,
		},
		{
			name: "all_filters_and_quotes",
			req:  LogSearchRequest{Namespace: "apps", Pod: "web-frontend-7f98d", Container: "frontend", Text: `timeout "x" \ |= {}`, Range: "1h", Limit: 200},
			want: `{namespace="apps",pod="web-frontend-7f98d",container="frontend"} |= "timeout \"x\" \\ |= {}"`,
		},
		{
			name: "utf8_256_bytes",
			req:  LogSearchRequest{Namespace: "apps", Text: strings.Repeat("я", 128), Range: "24h", Limit: 500},
			want: `{namespace="apps"} |= "` + strings.Repeat("я", 128) + `"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.req.Validate(); err != nil {
				t.Fatalf("expected valid request: %v", err)
			}
			if got := buildLogQL(tc.req); got != tc.want {
				t.Fatalf("LogQL mismatch:\ngot:  %s\nwant: %s", got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name string
		req  LogSearchRequest
	}{
		{"missing_namespace", LogSearchRequest{Range: "1h", Limit: 100}},
		{"wildcard_namespace", LogSearchRequest{Namespace: "*", Range: "1h", Limit: 100}},
		{"multi_namespace", LogSearchRequest{Namespace: "apps,default", Range: "1h", Limit: 100}},
		{"quoted_namespace", LogSearchRequest{Namespace: `apps"}`, Range: "1h", Limit: 100}},
		{"bad_pod", LogSearchRequest{Namespace: "apps", Pod: `web"}`, Range: "1h", Limit: 100}},
		{"bad_container", LogSearchRequest{Namespace: "apps", Container: "front_end", Range: "1h", Limit: 100}},
		{"text_257_bytes", LogSearchRequest{Namespace: "apps", Text: strings.Repeat("a", 257), Range: "1h", Limit: 100}},
		{"text_utf8_258_bytes", LogSearchRequest{Namespace: "apps", Text: strings.Repeat("я", 129), Range: "1h", Limit: 100}},
		{"text_invalid_utf8", LogSearchRequest{Namespace: "apps", Text: string([]byte{0xff, 0xfe}), Range: "1h", Limit: 100}},
		{"text_newline", LogSearchRequest{Namespace: "apps", Text: "a\nb", Range: "1h", Limit: 100}},
		{"text_nul", LogSearchRequest{Namespace: "apps", Text: "a\x00b", Range: "1h", Limit: 100}},
		{"text_tab", LogSearchRequest{Namespace: "apps", Text: "a\tb", Range: "1h", Limit: 100}},
		{"text_del", LogSearchRequest{Namespace: "apps", Text: "a\x7fb", Range: "1h", Limit: 100}},
		{"bad_range", LogSearchRequest{Namespace: "apps", Range: "30m", Limit: 100}},
		{"missing_range", LogSearchRequest{Namespace: "apps", Limit: 100}},
		{"bad_limit_0", LogSearchRequest{Namespace: "apps", Range: "1h", Limit: 0}},
		{"bad_limit_50", LogSearchRequest{Namespace: "apps", Range: "1h", Limit: 50}},
		{"bad_limit_501", LogSearchRequest{Namespace: "apps", Range: "1h", Limit: 501}},
	} {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := tc.req.Validate(); err == nil || security.SanitizeK8sError(err).Status != http.StatusBadRequest {
				t.Fatalf("expected 400 INVALID_REQUEST for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestLokiSearchEndToEndSortingMetadataAndTruncation(t *testing.T) {
	fixedNow := time.UnixMilli(1766236423456).UTC()
	setLokiNow(t, fixedNow)
	svc, err := ParseLokiService("monitoring/loki:3100")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "/k8s/clusters/c-1"
	const lokiPath = "/api/v1/namespaces/monitoring/services/loki:3100/proxy/loki/api/v1/query_range"
	endMS := fixedNow.UnixMilli()
	startMS := endMS - 3600*1000
	endNS := endMS * 1_000_000
	startNS := startMS * 1_000_000
	sameMS := endNS - 10_000_000

	req := LogSearchRequest{Namespace: "apps", Pod: "web-frontend-7f98d", Container: "frontend", Text: "timeout", Range: "1h", Limit: 100}

	var ssarCalls, lokiCalls atomic.Int32
	c := telemetryPrefixClient(t, prefix, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == prefix+lokiSSARPath:
			ssarCalls.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("bad SSAR body: %v", err)
			}
			spec := body["spec"].(map[string]any)
			ra := spec["resourceAttributes"].(map[string]any)
			if body["apiVersion"] != "authorization.k8s.io/v1" || body["kind"] != "SelfSubjectAccessReview" ||
				ra["namespace"] != "apps" || ra["verb"] != "get" || ra["resource"] != "pods" || ra["subresource"] != "log" ||
				ra["group"] != nil || ra["name"] != nil {
				t.Errorf("unexpected SSAR payload: %#v", body)
			}
			writeSSARAllow(w, http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == prefix+lokiPath:
			lokiCalls.Add(1)
			q := r.URL.Query()
			if q.Get("query") != `{namespace="apps",pod="web-frontend-7f98d",container="frontend"} |= "timeout"` ||
				q.Get("direction") != "backward" ||
				q.Get("limit") != "101" ||
				q.Get("start") != fmt.Sprint(startNS) ||
				q.Get("end") != fmt.Sprint(endNS) {
				t.Errorf("unexpected Loki query params: %v", q)
			}
			w.Header().Set("Content-Type", "application/json")
			// Build 102 entries across two streams with exact ns ordering and optional 3rd metadata map.
			var valuesA, valuesB []string
			valuesA = append(valuesA, fmt.Sprintf(`["%d","same-ms-older",{"trace":"hidden-meta"}]`, sameMS+1))
			valuesB = append(valuesB, fmt.Sprintf(`["%d","same-ms-newer",{"trace":"hidden-meta-2"}]`, sameMS+9))
			for i := 0; i < 100; i++ {
				ts := startNS + int64(i)*1_000_000
				valuesA = append(valuesA, fmt.Sprintf(`["%d","line-%d"]`, ts, i))
			}
			_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"namespace":"apps","pod":"web-frontend-7f98d","container":"frontend","node":"hidden-label"},"values":[%s]},{"stream":{"namespace":"apps","pod":"web-frontend-7f98d","container":"frontend","secret":"hidden-label-2"},"values":[%s]}]}}`, strings.Join(valuesA, ","), strings.Join(valuesB, ","))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	res, err := c.SearchLokiLogs(context.Background(), svc, req)
	if err != nil {
		t.Fatal(err)
	}
	if ssarCalls.Load() != 1 || lokiCalls.Load() != 1 {
		t.Fatalf("expected 1 SSAR and 1 Loki call, got ssar=%d loki=%d", ssarCalls.Load(), lokiCalls.Load())
	}
	if res.Source != "loki" || res.Start != startMS || res.End != endMS || !res.Truncated || len(res.Entries) != 100 {
		t.Fatalf("unexpected result header: source=%s start=%d end=%d truncated=%v len=%d", res.Source, res.Start, res.End, res.Truncated, len(res.Entries))
	}
	// Exact nanosecond ordering puts same-ms-newer before same-ms-older even though both share the same ms epoch.
	if res.Entries[0].Line != "same-ms-newer" || res.Entries[1].Line != "same-ms-older" || res.Entries[0].Time != sameMS/1_000_000 {
		t.Fatalf("exact nanosecond ordering failed: %+v %+v", res.Entries[0], res.Entries[1])
	}
	rawJSON, _ := json.Marshal(res)
	for _, secret := range []string{"hidden-meta", "hidden-label", "trace"} {
		if strings.Contains(string(rawJSON), secret) {
			t.Fatalf("leaked %q in response: %s", secret, rawJSON)
		}
	}

	// Empty streams returns [] (not null) with truncated=false and accepts SSAR 200.
	emptyClient := telemetryPrefixClient(t, prefix, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == prefix+lokiSSARPath {
			writeSSARAllow(w, http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"status":"success","data":{"resultType":"streams","result":[]}}`)
	})
	emptyRes, err := emptyClient.SearchLokiLogs(context.Background(), svc, req)
	if err != nil {
		t.Fatal(err)
	}
	if emptyRes.Truncated || emptyRes.Entries == nil || len(emptyRes.Entries) != 0 {
		t.Fatalf("expected empty non-truncated result, got %+v", emptyRes)
	}
}

func TestLokiSearchSSARDenialAndFailClosedNoLokiCall(t *testing.T) {
	fixedNow := time.UnixMilli(1766236423000).UTC()
	setLokiNow(t, fixedNow)
	svc, _ := ParseLokiService("monitoring/loki:3100")
	req := LogSearchRequest{Namespace: "apps", Range: "1h", Limit: 100}

	var redirectHit atomic.Bool
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHit.Store(true)
		writeSSARAllow(w, http.StatusOK)
	}))
	t.Cleanup(redirectTarget.Close)

	for _, tc := range []struct {
		name     string
		status   int
		location string
		body     string
		wantCode string
	}{
		{"allowed_false", http.StatusCreated, "", `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":false}}`, "FORBIDDEN"},
		{"denied_true", http.StatusCreated, "", `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true,"denied":true}}`, "FORBIDDEN"},
		{"evaluation_error", http.StatusCreated, "", `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true,"evaluationError":"secret-eval-err"}}`, "FORBIDDEN"},
		{"missing_allowed", http.StatusCreated, "", `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{}}`, "LOKI_UNAVAILABLE"},
		{"wrong_kind", http.StatusCreated, "", `{"apiVersion":"authorization.k8s.io/v1","kind":"Status","status":{"allowed":true}}`, "LOKI_UNAVAILABLE"},
		{"malformed_json", http.StatusCreated, "", `{broken`, "LOKI_UNAVAILABLE"},
		{"oversized_ssar", http.StatusCreated, "", strings.Repeat(" ", int(lokiMaxSSARBody)+10), "LOKI_UNAVAILABLE"},
		{"ssar_redirect", http.StatusFound, redirectTarget.URL, "secret-redirect", "LOKI_UNAVAILABLE"},
		{"ssar_401", http.StatusUnauthorized, "", "secret-401", "UNAUTHORIZED"},
		{"ssar_403", http.StatusForbidden, "", "secret-403", "FORBIDDEN"},
		{"ssar_429", http.StatusTooManyRequests, "", "secret-429", "LIMIT_EXCEEDED"},
		{"ssar_503", http.StatusServiceUnavailable, "", "secret-503", "LOKI_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lokiCalls atomic.Int32
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == lokiSSARPath {
					if tc.location != "" {
						w.Header().Set("Location", tc.location)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = fmt.Fprint(w, tc.body)
					return
				}
				lokiCalls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			})
			_, err := c.SearchLokiLogs(context.Background(), svc, req)
			if lokiCalls.Load() != 0 {
				t.Fatalf("%s: Loki was called %d times despite SSAR failure", tc.name, lokiCalls.Load())
			}
			apiErr := security.SanitizeK8sError(err)
			if err == nil || string(apiErr.Code) != tc.wantCode {
				t.Fatalf("%s: expected %s, got %+v", tc.name, tc.wantCode, apiErr)
			}
			if strings.Contains(apiErr.Message, "secret-") {
				t.Fatalf("%s: leaked upstream detail: %q", tc.name, apiErr.Message)
			}
		})
	}
	if redirectHit.Load() {
		t.Fatal("SSAR client followed a redirect")
	}
}

func TestLokiSearchLokiErrorsAndMalformedStreams(t *testing.T) {
	fixedNow := time.UnixMilli(1766236423000).UTC()
	setLokiNow(t, fixedNow)
	svc, _ := ParseLokiService("monitoring/loki:3100")
	req := LogSearchRequest{Namespace: "apps", Pod: "web-1", Container: "app", Range: "1h", Limit: 100}
	endNS := fixedNow.UnixMilli() * 1_000_000
	startNS := (fixedNow.UnixMilli() - 3600*1000) * 1_000_000

	var redirectHit atomic.Bool
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHit.Store(true)
		_, _ = fmt.Fprint(w, `{"status":"success","data":{"resultType":"streams","result":[]}}`)
	}))
	t.Cleanup(redirectTarget.Close)

	tooMany := make([]string, lokiMaxParsedEntries+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf(`["%d","x"]`, startNS)
	}

	streamOK := func(ns, pod, ctr, val string) string {
		return fmt.Sprintf(`{"status":"success","data":{"resultType":"streams","result":[{"stream":{"namespace":%q,"pod":%q,"container":%q},"values":[%s]}]}}`, ns, pod, ctr, val)
	}

	for _, tc := range []struct {
		name     string
		status   int
		location string
		body     string
		wantCode string
	}{
		{"redirect_not_followed", http.StatusFound, redirectTarget.URL, "secret-redirect", "LOKI_UNAVAILABLE"},
		{"unauthorized", http.StatusUnauthorized, "", "secret-401", "UNAUTHORIZED"},
		{"forbidden", http.StatusForbidden, "", "secret-403", "FORBIDDEN"},
		{"rate_limited", http.StatusTooManyRequests, "", "secret-429", "LIMIT_EXCEEDED"},
		{"upstream_503", http.StatusServiceUnavailable, "", "secret-503", "LOKI_UNAVAILABLE"},
		{"loki_error_status", http.StatusOK, "", `{"status":"error","error":"secret-loki-error"}`, "LOKI_UNAVAILABLE"},
		{"wrong_result_type", http.StatusOK, "", `{"status":"success","data":{"resultType":"matrix","result":[]}}`, "INVALID_LOGS"},
		{"null_result", http.StatusOK, "", `{"status":"success","data":{"resultType":"streams","result":null}}`, "INVALID_LOGS"},
		{"malformed_json", http.StatusOK, "", `{broken`, "INVALID_LOGS"},
		{"trailing_json", http.StatusOK, "", `{"status":"success","data":{"resultType":"streams","result":[]}}{}`, "INVALID_LOGS"},
		{"oversized_body", http.StatusOK, "", strings.Repeat(" ", int(lokiMaxBody)+10), "INVALID_LOGS"},
		{"wrong_namespace", http.StatusOK, "", streamOK("kube-system", "web-1", "app", fmt.Sprintf(`["%d","line"]`, startNS)), "INVALID_LOGS"},
		{"missing_pod", http.StatusOK, "", `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"namespace":"apps","container":"app"},"values":[]}]}}`, "INVALID_LOGS"},
		{"wrong_pod", http.StatusOK, "", streamOK("apps", "other-pod", "app", fmt.Sprintf(`["%d","line"]`, startNS)), "INVALID_LOGS"},
		{"missing_container", http.StatusOK, "", `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"namespace":"apps","pod":"web-1"},"values":[]}]}}`, "INVALID_LOGS"},
		{"wrong_container", http.StatusOK, "", streamOK("apps", "web-1", "sidecar", fmt.Sprintf(`["%d","line"]`, startNS)), "INVALID_LOGS"},
		{"ts_before_start", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["%d","line"]`, startNS-1)), "INVALID_LOGS"},
		{"ts_at_exclusive_end", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["%d","line"]`, endNS)), "INVALID_LOGS"},
		{"ts_not_string", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`[%d,"line"]`, startNS)), "INVALID_LOGS"},
		{"ts_leading_zero", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["0%d","line"]`, startNS)), "INVALID_LOGS"},
		{"line_not_string", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["%d",123]`, startNS)), "INVALID_LOGS"},
		{"tuple_len_1", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["%d"]`, startNS)), "INVALID_LOGS"},
		{"tuple_len_4", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["%d","a",{},"extra"]`, startNS)), "INVALID_LOGS"},
		{"metadata_not_object", http.StatusOK, "", streamOK("apps", "web-1", "app", fmt.Sprintf(`["%d","a",[]]`, startNS)), "INVALID_LOGS"},
		{"too_many_entries", http.StatusOK, "", streamOK("apps", "web-1", "app", strings.Join(tooMany, ",")), "INVALID_LOGS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == lokiSSARPath {
					writeSSARAllow(w, http.StatusCreated)
					return
				}
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			})
			_, err := c.SearchLokiLogs(context.Background(), svc, req)
			apiErr := security.SanitizeK8sError(err)
			if err == nil || string(apiErr.Code) != tc.wantCode {
				t.Fatalf("%s: expected %s, got %+v", tc.name, tc.wantCode, apiErr)
			}
			if strings.Contains(apiErr.Message, "secret-") {
				t.Fatalf("%s: leaked upstream detail: %q", tc.name, apiErr.Message)
			}
		})
	}
	if redirectHit.Load() {
		t.Fatal("Loki client followed a redirect")
	}
}
