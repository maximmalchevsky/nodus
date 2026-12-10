package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCertificateCalendarHTTP(t *testing.T) {
	for _, tc := range []struct {
		name, ns, want                        string
		certStatus, ingressStatus, wantStatus int
	}{
		{"projection", "apps", `"ingresses":["front"]`, 200, 200, 200},
		{"ingress denied", "apps", `"ingressStatus":"forbidden"`, 200, 403, 200},
		{"ingress unauthorized", "apps", `UNAUTHORIZED`, 200, 401, 401},
		{"api unavailable", "apps", `CERTIFICATE_API_UNAVAILABLE`, 404, 200, 404},
		{"cert denied", "apps", `FORBIDDEN`, 403, 200, 403},
		{"invalid namespace", "*", `INVALID_REQUEST`, 200, 200, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			s, _, _ := actionHTTPTestServer(t, false, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.Query().Get("limit") != "100" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				var version, kind, items string
				var status int
				switch r.URL.Path {
				case "/apis/cert-manager.io/v1/namespaces/apps/certificates":
					version, kind, status = "cert-manager.io/v1", "CertificateList", tc.certStatus
					items = `[{"metadata":{"name":"tls","namespace":"apps","generation":2},"spec":{"secretName":"never-project","extra":"upstream-private"},"status":{"notAfter":"2027-01-01T00:00:00Z","conditions":[{"type":"Ready","status":"True","observedGeneration":1,"message":"upstream-private"}]}}]`
				case "/apis/networking.k8s.io/v1/namespaces/apps/ingresses":
					version, kind, status = "networking.k8s.io/v1", "IngressList", tc.ingressStatus
					items = `[{"metadata":{"name":"front","namespace":"apps"},"spec":{"tls":[{"secretName":"never-project"},{"secretName":"never-project"}]}},{"metadata":{"name":"other","namespace":"apps"},"spec":{"tls":[{"secretName":"similar"}]}}]`
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(status)
				if status != 200 {
					_, _ = io.WriteString(w, `{"message":"upstream-private"}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"apiVersion":%q,"kind":%q,"items":%s}`, version, kind, items)
			})
			req := httptest.NewRequest("GET", "http://localhost/api/v1/clusters/fixture/certificates?namespace="+tc.ns, nil)
			resp, err := s.App().Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			text := string(b)
			if resp.StatusCode != tc.wantStatus || resp.Header.Get("Cache-Control") != "no-store" || !json.Valid(b) || !strings.Contains(text, tc.want) || strings.Contains(text, "upstream-private") || strings.Contains(text, "never-project") || strings.Contains(text, `"other"`) {
				t.Fatalf("status %d, headers %v, body %s", resp.StatusCode, resp.Header, text)
			}
			if tc.name == "projection" && (!strings.Contains(text, `"observation":"stale"`) || strings.Contains(text, "renewalTime")) {
				t.Fatalf("unexpected condition or date projection: %s", b)
			}
			if tc.ns == "*" && calls.Load() != 0 {
				t.Fatal("invalid namespace reached upstream")
			}
		})
	}
}
