package kube

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"nodus/internal/security"
)

func TestCertificateCalendarPaging(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pages  int
		status int
	}{
		{"two pages", 2, 200}, {"empty", 1, 200}, {"repeat token", 2, 502}, {"limit", 4, 422}, {"foreign namespace", 1, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				n := int(calls.Add(1))
				if r.URL.Path != "/apis/cert-manager.io/v1/namespaces/apps/certificates" || r.Method != "GET" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				if n > 1 && r.URL.Query().Get("continue") != fmt.Sprint(n-1) {
					t.Error("missing opaque continue value")
				}
				ns := "apps"
				next := ""
				switch tc.name {
				case "two pages":
					if n == 1 {
						next = "1"
					}
				case "repeat token":
					next = "1"
				case "limit":
					next = fmt.Sprint(n)
				case "foreign namespace":
					ns = "another"
				}
				item := fmt.Sprintf(`{"metadata":{"namespace":%q,"name":"cert-%d"}}`, ns, n)
				if tc.name == "empty" {
					item = ""
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"apiVersion":"cert-manager.io/v1","kind":"CertificateList","metadata":{"continue":%q},"items":[%s]}`, next, item)
			})
			got, err := c.ListCertificateCalendar(context.Background(), "apps")
			if int(calls.Load()) != tc.pages {
				t.Fatalf("pages %d, err %v", calls.Load(), err)
			}
			if tc.status != 200 {
				if err == nil || security.SanitizeK8sError(err).Status != tc.status || len(got.Certificates) != 0 {
					t.Fatalf("unexpected response: %+v, %v", got, err)
				}
				return
			}
			want := 2
			if tc.name == "empty" {
				want = 0
			}
			if err != nil || got.Certificates == nil || len(got.Certificates) != want {
				t.Fatalf("unexpected calendar: %+v %v", got, err)
			}
		})
	}
}

func TestCertificateCalendarCancellation(t *testing.T) {
	started := make(chan struct{})
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-started; cancel() }()
	if _, err := c.ListCertificateCalendar(ctx, "apps"); err == nil {
		t.Fatal("cancellation accepted")
	}
}
