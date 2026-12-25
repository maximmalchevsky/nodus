package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestReliabilityRoutesContractAndValidation(t *testing.T) {
	var upstreamCalls atomic.Int32
	s := opsRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{
				{ObjectMeta: metav1.ObjectMeta{Name: "rel-client", Namespace: "apps"}},
				{ObjectMeta: metav1.ObjectMeta{Name: "rel-server", Namespace: "apps"}},
			}})
		default:
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	})

	for _, tc := range []struct {
		url    string
		arrays []string
	}{
		{"/api/v1/clusters/fixture/resilience?namespace=apps", []string{"items"}},
		{"/api/v1/clusters/fixture/maintenance?node=node-worker-1", []string{"pods"}},
		{"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=rel-client&toNamespace=apps&toPod=rel-server&port=443", nil},
	} {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+tc.url, nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 200/no-store, got %d cache=%q body=%s", tc.url, resp.StatusCode, resp.Header.Get("Cache-Control"), body)
		}
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		for _, field := range tc.arrays {
			if _, ok := doc[field].([]any); !ok {
				t.Fatalf("%s: %s must be JSON array, got %s", tc.url, field, body)
			}
		}
	}

	before := upstreamCalls.Load()
	for _, bad := range []string{
		"/api/v1/clusters/fixture/resilience",
		"/api/v1/clusters/fixture/resilience?namespace=*",
		"/api/v1/clusters/fixture/resilience?namespace=apps&namespace=default",
		"/api/v1/clusters/fixture/maintenance",
		"/api/v1/clusters/fixture/maintenance?node=node-1&node=node-2",
		"/api/v1/clusters/fixture/maintenance?node=Bad_Node",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=a&toNamespace=apps&toPod=b",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromNamespace=x&fromPod=a&toNamespace=apps&toPod=b&port=443",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=a&toNamespace=apps&toPod=b&port=0",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=a&toNamespace=apps&toPod=b&port=+443",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=a&toNamespace=apps&toPod=b&port=443&port=80",
	} {
		resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+bad, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, resp.StatusCode)
		}
	}
	if upstreamCalls.Load() != before {
		t.Fatal("invalid or duplicate params reached upstream")
	}

	unauth := opsRouteServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	for _, url := range []string{
		"/api/v1/clusters/fixture/resilience?namespace=apps",
		"/api/v1/clusters/fixture/maintenance?node=node-worker-1",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=a&toNamespace=apps&toPod=b&port=443",
	} {
		resp, err := unauth.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost"+url, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d", url, resp.StatusCode)
		}
	}
}
