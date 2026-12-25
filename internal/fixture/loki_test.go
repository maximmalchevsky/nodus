package fixture

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

type lokiQueryResp struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func postSSAR(t *testing.T, f *FakeK8sServer, body any) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.URL+lokiSSARPath, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes()
}

func lokiURL(query, direction string, limit int, startNs, endNs int64) string {
	v := url.Values{}
	v.Set("query", query)
	v.Set("direction", direction)
	v.Set("limit", strconv.Itoa(limit))
	v.Set("start", strconv.FormatInt(startNs, 10))
	v.Set("end", strconv.FormatInt(endNs, 10))
	return lokiProxyPath + "?" + v.Encode()
}

func TestLokiScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	end := time.Now().UTC().Truncate(time.Millisecond)
	start := end.Add(-15 * time.Minute)

	resp, _ := fixtureGet(t, f, lokiURL(`{namespace="apps"}`, "backward", 10, start.UnixNano(), end.UnixNano()))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when disabled, got %d", resp.StatusCode)
	}

	resp, _ = postSSAR(t, f, map[string]any{
		"apiVersion": "authorization.k8s.io/v1",
		"kind":       "SelfSubjectAccessReview",
		"spec": map[string]any{
			"resourceAttributes": map[string]string{
				"namespace":   "apps",
				"verb":        "get",
				"resource":    "pods",
				"subresource": "log",
			},
		},
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 SSAR when disabled, got %d", resp.StatusCode)
	}
	if f.MutationCount() != 1 {
		t.Fatalf("expected disabled SSAR POST to keep default mutation counting, got %d", f.MutationCount())
	}
}

func TestLokiScenariosSSARAndMatrix(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.EnablePrometheusScenarios()
	f.EnableTelemetryScenarios()
	f.EnableLokiScenarios()

	for _, tc := range []struct {
		name  string
		attrs map[string]string
		allow bool
	}{
		{"apps allowed", map[string]string{"namespace": "apps", "verb": "get", "resource": "pods", "subresource": "log"}, true},
		{"default allowed", map[string]string{"namespace": "default", "verb": "get", "resource": "pods", "subresource": "log"}, true},
		{"forbidden denied", map[string]string{"namespace": "forbidden", "verb": "get", "resource": "pods", "subresource": "log"}, false},
		{"other ns denied", map[string]string{"namespace": "kube-system", "verb": "get", "resource": "pods", "subresource": "log"}, false},
		{"wrong verb denied", map[string]string{"namespace": "apps", "verb": "list", "resource": "pods", "subresource": "log"}, false},
		{"wrong group denied", map[string]string{"namespace": "apps", "group": "apps", "verb": "get", "resource": "pods", "subresource": "log"}, false},
		{"named pod denied", map[string]string{"namespace": "apps", "verb": "get", "resource": "pods", "subresource": "log", "name": "web-frontend-7f98d"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := postSSAR(t, f, map[string]any{
				"apiVersion": "authorization.k8s.io/v1",
				"kind":       "SelfSubjectAccessReview",
				"spec":       map[string]any{"resourceAttributes": tc.attrs},
			})
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
			}
			var got struct {
				Status struct {
					Allowed bool `json:"allowed"`
				} `json:"status"`
			}
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Allowed != tc.allow {
				t.Fatalf("expected allowed=%v, got %v", tc.allow, got.Status.Allowed)
			}
		})
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations for nonpersistent SSAR checks, got %d", f.MutationCount())
	}

	end := time.Now().UTC().Truncate(time.Millisecond)
	start24h := end.Add(-24 * time.Hour)

	// >100 entries for apps/24h, interleaved pods/containers, newest-first backward.
	resp, body := fixtureGet(t, f, lokiURL(`{namespace="apps"}`, "backward", 101, start24h.UnixNano(), end.UnixNano()))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	var all lokiQueryResp
	if err := json.Unmarshal(body, &all); err != nil {
		t.Fatal(err)
	}
	if all.Status != "success" || all.Data.ResultType != "streams" {
		t.Fatalf("unexpected envelope: %s", body)
	}
	total := 0
	seenFrontend := false
	seenBackend := false
	for _, stream := range all.Data.Result {
		if stream.Stream["pod"] == "web-frontend-7f98d" && stream.Stream["container"] == "frontend" {
			seenFrontend = true
		}
		if stream.Stream["pod"] == "backend-api-54a8b" && stream.Stream["container"] == "api" {
			seenBackend = true
		}
		prev := int64(0)
		for _, pair := range stream.Values {
			ts, err := strconv.ParseInt(pair[0], 10, 64)
			if err != nil || ts < start24h.UnixNano() || ts >= end.UnixNano() {
				t.Fatalf("timestamp out of [start,end): %q", pair[0])
			}
			if prev > 0 && ts > prev {
				t.Fatalf("expected backward order within stream, prev=%d got=%d", prev, ts)
			}
			prev = ts
			total++
		}
	}
	if total != 101 || !seenFrontend || !seenBackend {
		t.Fatalf("expected 101 interleaved entries across both pods, got total=%d frontend=%v backend=%v", total, seenFrontend, seenBackend)
	}

	// Forward direction returns oldest first.
	resp, body = fixtureGet(t, f, lokiURL(`{namespace="apps",pod="web-frontend-7f98d",container="frontend"}`, "forward", 5, start24h.UnixNano(), end.UnixNano()))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forward query: %d: %s", resp.StatusCode, body)
	}
	var fwd lokiQueryResp
	if err := json.Unmarshal(body, &fwd); err != nil {
		t.Fatal(err)
	}
	if len(fwd.Data.Result) != 1 || len(fwd.Data.Result[0].Values) != 5 {
		t.Fatalf("expected 1 stream with 5 entries, got %s", body)
	}
	prev := int64(0)
	for _, pair := range fwd.Data.Result[0].Values {
		ts, _ := strconv.ParseInt(pair[0], 10, 64)
		if ts <= prev {
			t.Fatalf("expected forward order, prev=%d got=%d", prev, ts)
		}
		prev = ts
	}

	// Literal case-sensitive text filter ("timeout" matches lowercase only, not "Timeout").
	resp, body = fixtureGet(t, f, lokiURL(`{namespace="apps"} |= "timeout"`, "backward", 200, start24h.UnixNano(), end.UnixNano()))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("text filter: %d", resp.StatusCode)
	}
	var filtered lokiQueryResp
	if err := json.Unmarshal(body, &filtered); err != nil {
		t.Fatal(err)
	}
	foundLower := 0
	for _, stream := range filtered.Data.Result {
		for _, pair := range stream.Values {
			if !strings.Contains(pair[1], "timeout") {
				t.Fatalf("line missing lowercase timeout: %q", pair[1])
			}
			foundLower++
		}
	}
	if foundLower == 0 {
		t.Fatal("expected matching timeout lines")
	}

	// Literal regex metacharacters do not behave as regex.
	resp, body = fixtureGet(t, f, lokiURL(`{namespace="apps"} |= "[v1]+.(json)"`, "backward", 50, start24h.UnixNano(), end.UnixNano()))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("literal regex filter: %d", resp.StatusCode)
	}
	var lit lokiQueryResp
	if err := json.Unmarshal(body, &lit); err != nil {
		t.Fatal(err)
	}
	litCount := 0
	for _, s := range lit.Data.Result {
		litCount += len(s.Values)
	}
	if litCount == 0 {
		t.Fatal("expected literal metacharacter matches")
	}

	// Empty result for default namespace.
	resp, body = fixtureGet(t, f, lokiURL(`{namespace="default"}`, "backward", 100, start24h.UnixNano(), end.UnixNano()))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default ns: %d", resp.StatusCode)
	}
	var empty lokiQueryResp
	if err := json.Unmarshal(body, &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Status != "success" || len(empty.Data.Result) != 0 {
		t.Fatalf("expected empty result for default, got %s", body)
	}

	// Invalid LogQL/params rejected with 400.
	for _, bad := range []string{
		lokiURL(`{namespace="apps", pod="x"}`, "backward", 10, start24h.UnixNano(), end.UnixNano()),
		lokiURL(`{namespace=~"apps"}`, "backward", 10, start24h.UnixNano(), end.UnixNano()),
		lokiURL(`{namespace="apps"} |~ "timeout"`, "backward", 10, start24h.UnixNano(), end.UnixNano()),
		lokiURL(`{namespace="apps"}`, "sideways", 10, start24h.UnixNano(), end.UnixNano()),
		lokiURL(`{namespace="apps"}`, "backward", 0, start24h.UnixNano(), end.UnixNano()),
		lokiURL(`{namespace="apps"}`, "backward", 10, end.UnixNano(), start24h.UnixNano()),
	} {
		resp, _ = fixtureGet(t, f, bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, resp.StatusCode)
		}
	}

	// Non-GET to Loki proxy -> 405 and increments mutationCount.
	postReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.URL+lokiURL(`{namespace="apps"}`, "backward", 10, start24h.UnixNano(), end.UnixNano()), nil)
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
		t.Fatalf("expected 405 for POST to Loki proxy, got %d", postResp.StatusCode)
	}
	if f.MutationCount() != 1 {
		t.Fatalf("expected mutationCount=1 after POST to Loki proxy, got %d", f.MutationCount())
	}
}
