package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"nodus/internal/security"
)

func serverCAPEM(t *testing.T, srv *httptest.Server) []byte {
	t.Helper()
	cert := srv.Certificate()
	if cert == nil {
		t.Fatal("expected TLS server certificate")
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

func makeKubeconfig(t *testing.T, serverURL string, caData []byte, token string, insecure bool) []byte {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["c"] = &clientcmdapi.Cluster{
		Server:                   serverURL,
		CertificateAuthorityData: caData,
		InsecureSkipTLSVerify:    insecure,
	}
	cfg.AuthInfos["u"] = &clientcmdapi.AuthInfo{
		Token: token,
	}
	cfg.Contexts["ctx"] = &clientcmdapi.Context{
		Cluster:  "c",
		AuthInfo: "u",
	}
	cfg.CurrentContext = "ctx"
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}
	return out
}

func marshalReq(t *testing.T, req map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return b
}

func runJSON(t *testing.T, ctx context.Context, input []byte, timeout time.Duration) (map[string]any, string) {
	t.Helper()
	var stdout bytes.Buffer
	code := run(ctx, bytes.NewReader(input), &stdout, timeout)
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
	raw := stdout.String()
	trimmed := strings.TrimSuffix(raw, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("expected single JSON line on stdout, got: %q", raw)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		t.Fatalf("invalid JSON response %q: %v", raw, err)
	}
	return out, raw
}

func assertErrorCode(t *testing.T, resp map[string]any, want string) {
	t.Helper()
	if len(resp) != 1 {
		t.Fatalf("expected only error field, got %v", resp)
	}
	got, _ := resp["error"].(string)
	if got != want {
		t.Fatalf("expected error %q, got %q (resp=%v)", want, got, resp)
	}
}

func TestContextsNoNetworkNoCredentials(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected network call", http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["secure"] = &clientcmdapi.Cluster{
		Server:                   srv.URL,
		CertificateAuthorityData: serverCAPEM(t, srv),
	}
	cfg.Clusters["insecure"] = &clientcmdapi.Cluster{
		Server:                "https://insecure.example:6443",
		InsecureSkipTLSVerify: true,
	}
	cfg.Clusters["userinfo"] = &clientcmdapi.Cluster{
		Server: "https://secret-user:secret-pass@bad.example:6443",
	}
	cfg.Clusters["http"] = &clientcmdapi.Cluster{
		Server: "http://plain.example:8080",
	}
	cfg.Clusters["extca"] = &clientcmdapi.Cluster{
		Server:               "https://extca.example:6443",
		CertificateAuthority: "/etc/ssl/ca.crt",
	}

	cfg.AuthInfos["tok"] = &clientcmdapi.AuthInfo{Token: "super-secret-token"}
	cfg.AuthInfos["cert"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("cert-pem"),
		ClientKeyData:         []byte("super-secret-key"),
	}
	cfg.AuthInfos["exec"] = &clientcmdapi.AuthInfo{
		Exec: &clientcmdapi.ExecConfig{
			APIVersion: "client.authentication.k8s.io/v1beta1",
			Command:    "/bin/false",
		},
	}

	cfg.Contexts["z-token"] = &clientcmdapi.Context{Cluster: "secure", AuthInfo: "tok"}
	cfg.Contexts["a-cert"] = &clientcmdapi.Context{Cluster: "secure", AuthInfo: "cert"}
	cfg.Contexts["b-insecure"] = &clientcmdapi.Context{Cluster: "insecure", AuthInfo: "tok"}
	cfg.Contexts["c-exec"] = &clientcmdapi.Context{Cluster: "secure", AuthInfo: "exec"}
	cfg.Contexts["d-userinfo"] = &clientcmdapi.Context{Cluster: "userinfo", AuthInfo: "tok"}
	cfg.Contexts["e-http"] = &clientcmdapi.Context{Cluster: "http", AuthInfo: "tok"}
	cfg.Contexts["f-extca"] = &clientcmdapi.Context{Cluster: "extca", AuthInfo: "tok"}
	cfg.CurrentContext = "z-token"

	kc, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatal(err)
	}

	req := marshalReq(t, map[string]any{
		"action":     "contexts",
		"kubeconfig": kc,
	})
	resp, raw := runJSON(t, context.Background(), req, 5*time.Second)

	if hits.Load() != 0 {
		t.Fatalf("contexts action made %d network calls", hits.Load())
	}
	for _, secret := range []string{"super-secret-token", "super-secret-key", "secret-user", "secret-pass"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("contexts response leaked secret %q: %s", secret, raw)
		}
	}

	if resp["currentContext"] != "z-token" {
		t.Fatalf("expected currentContext z-token, got %v", resp["currentContext"])
	}

	var parsed ContextsResponse
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	want := map[string]ContextInfo{
		"a-cert":     {Name: "a-cert", Server: srv.URL, Supported: true, InsecureTLS: false},
		"b-insecure": {Name: "b-insecure", Server: "https://insecure.example:6443", Supported: true, InsecureTLS: true},
		"c-exec":     {Name: "c-exec", Server: srv.URL, Supported: false, InsecureTLS: false},
		"d-userinfo": {Name: "d-userinfo", Server: "", Supported: false, InsecureTLS: false},
		"e-http":     {Name: "e-http", Server: "", Supported: false, InsecureTLS: false},
		"f-extca":    {Name: "f-extca", Server: "https://extca.example:6443", Supported: false, InsecureTLS: false},
		"z-token":    {Name: "z-token", Server: srv.URL, Supported: true, InsecureTLS: false},
	}
	if len(parsed.Contexts) != len(want) {
		t.Fatalf("expected %d contexts, got %d", len(want), len(parsed.Contexts))
	}
	for i := 1; i < len(parsed.Contexts); i++ {
		if parsed.Contexts[i-1].Name >= parsed.Contexts[i].Name {
			t.Fatalf("contexts not sorted: %v", parsed.Contexts)
		}
	}
	for _, got := range parsed.Contexts {
		if got != want[got.Name] {
			t.Errorf("context %s mismatch: got %+v want %+v", got.Name, got, want[got.Name])
		}
	}
}

func TestPodsMappingStatusAndPaginationCap(t *testing.T) {
	created := metav1.NewTime(time.Unix(1700000123, 0))
	deleted := metav1.NewTime(time.Unix(1700000500, 0))

	makePod := func(i int) corev1.Pod {
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				UID:       corev1.Pod{}.UID,
				Name:      fmt.Sprintf("pod-%04d", i),
				Namespace: "apps",
			},
			Spec: corev1.PodSpec{
				NodeName:   "node-1",
				Containers: []corev1.Container{{Name: "app"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				PodIP: "10.0.0.1",
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				},
			},
		}
	}

	t.Run("all-namespaces-and-statuses", func(t *testing.T) {
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
			}
			if r.Header.Get("Authorization") != "Bearer tok-1" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.PodList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
				Items: []corev1.Pod{
					{
						ObjectMeta: metav1.ObjectMeta{UID: "u-crash", Name: "crash-pod", Namespace: "apps", CreationTimestamp: created},
						Spec:       corev1.PodSpec{NodeName: "n1", InitContainers: []corev1.Container{{Name: "init"}}, Containers: []corev1.Container{{Name: "api"}, {Name: "sidecar"}}},
						Status: corev1.PodStatus{
							Phase: corev1.PodRunning,
							PodIP: "10.1.0.2",
							InitContainerStatuses: []corev1.ContainerStatus{
								{Name: "init", RestartCount: 1, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}},
							},
							ContainerStatuses: []corev1.ContainerStatus{
								{Name: "api", Ready: false, RestartCount: 4, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}},
								{Name: "sidecar", Ready: true, RestartCount: 2, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "u-term", Name: "term-pod", Namespace: "ops", DeletionTimestamp: &deleted},
						Spec:       corev1.PodSpec{NodeName: "n2", Containers: []corev1.Container{{Name: "web"}}},
						Status:     corev1.PodStatus{Phase: corev1.PodRunning},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "u-init", Name: "init-pod", Namespace: "ops"},
						Spec:       corev1.PodSpec{InitContainers: []corev1.Container{{Name: "setup"}}, Containers: []corev1.Container{{Name: "app"}}},
						Status: corev1.PodStatus{
							Phase: corev1.PodPending,
							InitContainerStatuses: []corev1.ContainerStatus{
								{Name: "setup", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "u-evict", Name: "evict-pod", Namespace: "ops"},
						Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "job"}}},
						Status:     corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted"},
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "pods",
			"kubeconfig": kc,
		}), 5*time.Second)

		if seenPath != "/api/v1/pods" {
			t.Fatalf("expected /api/v1/pods for empty namespace, got %q", seenPath)
		}

		var resp PodsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || len(resp.Pods) != 4 {
			t.Fatalf("unexpected pods count=%d truncated=%v", len(resp.Pods), resp.Truncated)
		}
		p0 := resp.Pods[0]
		if p0.UID != "u-crash" || p0.Name != "crash-pod" || p0.Namespace != "apps" || p0.Node != "n1" || p0.IP != "10.1.0.2" {
			t.Fatalf("unexpected p0 identity: %+v", p0)
		}
		if p0.Status != "CrashLoopBackOff" || p0.Ready != 1 || p0.Total != 2 || p0.Restarts != 7 || p0.CreatedAt != 1700000123 {
			t.Fatalf("unexpected p0 status/counts: %+v", p0)
		}
		if strings.Join(p0.Containers, ",") != "api,sidecar,init" {
			t.Fatalf("unexpected p0 containers: %v", p0.Containers)
		}
		if resp.Pods[1].Status != "Terminating" || resp.Pods[1].CreatedAt != 0 {
			t.Fatalf("unexpected terminating pod: %+v", resp.Pods[1])
		}
		if resp.Pods[2].Status != "Init:ImagePullBackOff" {
			t.Fatalf("unexpected init pod: %+v", resp.Pods[2])
		}
		if resp.Pods[3].Status != "Evicted" {
			t.Fatalf("unexpected evicted pod: %+v", resp.Pods[3])
		}
	})

	t.Run("continue-pagination-and-cap-2000", func(t *testing.T) {
		const totalItems = 2150
		var pages atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/namespaces/apps/pods" {
				http.NotFound(w, r)
				return
			}
			pages.Add(1)
			offset := 0
			if c := r.URL.Query().Get("continue"); c != "" {
				if _, err := fmt.Sscanf(c, "off-%d", &offset); err != nil {
					http.Error(w, "bad continue", http.StatusGone)
					return
				}
			}
			limit := 500
			if l := r.URL.Query().Get("limit"); l != "" {
				_, _ = fmt.Sscanf(l, "%d", &limit)
			}
			end := offset + limit
			if end > totalItems {
				end = totalItems
			}
			items := make([]corev1.Pod, 0, end-offset)
			for i := offset; i < end; i++ {
				p := makePod(i)
				p.UID = "uid-x"
				items = append(items, p)
			}
			next := ""
			if end < totalItems {
				next = fmt.Sprintf("off-%d", end)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.PodList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
				ListMeta: metav1.ListMeta{Continue: next},
				Items:    items,
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "pods",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)

		var resp PodsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Pods) != maxPods || !resp.Truncated {
			t.Fatalf("expected %d pods truncated=true, got len=%d truncated=%v", maxPods, len(resp.Pods), resp.Truncated)
		}
		if pages.Load() != 4 {
			t.Fatalf("expected 4 pages of 500, got %d", pages.Load())
		}
	})

	t.Run("duplicate-continue-token-stops", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.PodList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
				ListMeta: metav1.ListMeta{Continue: "stuck-token"},
				Items:    []corev1.Pod{makePod(1)},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "pods",
			"kubeconfig": kc,
		}), 5*time.Second)

		var resp PodsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Truncated || calls.Load() != 2 {
			t.Fatalf("expected truncated=true calls=2, got truncated=%v calls=%d", resp.Truncated, calls.Load())
		}
	})
}

func TestLogsVerificationAndBounding(t *testing.T) {
	runningPod := func(uid string) corev1.Pod {
		return corev1.Pod{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "apps", UID: corev1.Pod{}.UID + corev1.Pod{}.UID},
			Spec: corev1.PodSpec{
				Containers:     []corev1.Container{{Name: "api"}},
				InitContainers: []corev1.Container{{Name: "init"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "api", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				},
				InitContainerStatuses: []corev1.ContainerStatus{
					{Name: "init", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}},
				},
			},
		}
	}

	t.Run("success-nonfollow-tail200-timestamps", func(t *testing.T) {
		var logCalls, podCalls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
			}
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				podCalls.Add(1)
				p := runningPod("uid-1")
				p.UID = "uid-1"
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(p)
			case "/api/v1/namespaces/apps/pods/api-0/log":
				logCalls.Add(1)
				q := r.URL.Query()
				if q.Get("follow") != "" && q.Get("follow") != "false" {
					t.Errorf("expected non-follow, got %q", q.Get("follow"))
				}
				if q.Get("tailLines") != "200" {
					t.Errorf("expected tailLines=200, got %q", q.Get("tailLines"))
				}
				if q.Get("timestamps") != "true" {
					t.Errorf("expected timestamps=true, got %q", q.Get("timestamps"))
				}
				if q.Get("container") != "api" {
					t.Errorf("expected container=api, got %q", q.Get("container"))
				}
				_, _ = fmt.Fprint(w, "2026-01-01T00:00:00Z <ok>&done\n")
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "logs",
			"kubeconfig": kc,
			"namespace":  "apps",
			"name":       "api-0",
			"uid":        "uid-1",
		}), 5*time.Second)

		if logCalls.Load() != 1 || podCalls.Load() < 2 {
			t.Fatalf("unexpected calls: pod=%d log=%d", podCalls.Load(), logCalls.Load())
		}
		if strings.Contains(raw, `\u003c`) {
			t.Fatalf("expected unescaped HTML chars in log JSON: %s", raw)
		}
		var resp LogsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || resp.Logs != "2026-01-01T00:00:00Z <ok>&done\n" {
			t.Fatalf("unexpected logs response: %+v", resp)
		}
	})

	t.Run("uid-mismatch-before-log", func(t *testing.T) {
		var logCalls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				p := runningPod("uid-new")
				p.UID = "uid-new"
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(p)
			case "/api/v1/namespaces/apps/pods/api-0/log":
				logCalls.Add(1)
				_, _ = fmt.Fprintln(w, "new pod secret log")
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "logs",
			"kubeconfig": kc,
			"namespace":  "apps",
			"name":       "api-0",
			"uid":        "uid-old",
			"container":  "api",
		}), 5*time.Second)

		assertErrorCode(t, resp, errChanged)
		if logCalls.Load() != 0 {
			t.Fatalf("expected 0 log calls on UID mismatch, got %d", logCalls.Load())
		}
	})

	t.Run("uid-mismatch-after-stream-open", func(t *testing.T) {
		var podCalls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				n := podCalls.Add(1)
				p := runningPod("uid-old")
				if n >= 3 {
					p.UID = "uid-recreated"
				} else {
					p.UID = "uid-old"
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(p)
			case "/api/v1/namespaces/apps/pods/api-0/log":
				_, _ = fmt.Fprintln(w, "should never be returned")
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "logs",
			"kubeconfig": kc,
			"namespace":  "apps",
			"name":       "api-0",
			"uid":        "uid-old",
			"container":  "api",
		}), 5*time.Second)

		assertErrorCode(t, resp, errChanged)
		if strings.Contains(raw, "should never be returned") {
			t.Fatalf("leaked logs from recreated pod: %s", raw)
		}
	})

	t.Run("missing-container-and-bound-1mib", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/pods/api-0":
				p := runningPod("uid-1")
				p.UID = "uid-1"
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(p)
			case "/api/v1/namespaces/apps/pods/api-0/log":
				// Place a 4-byte emoji right across the 1 MiB boundary to verify clean UTF-8 trimming.
				payload := append(bytes.Repeat([]byte("a"), maxLogBytes-2), []byte("😀tail")...)
				_, _ = w.Write(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		missingResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "logs",
			"kubeconfig": kc,
			"namespace":  "apps",
			"name":       "api-0",
			"uid":        "uid-1",
			"container":  "nope",
		}), 5*time.Second)
		assertErrorCode(t, missingResp, errNotFound)

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "logs",
			"kubeconfig": kc,
			"namespace":  "apps",
			"name":       "api-0",
			"uid":        "uid-1",
			"container":  "api",
		}), 5*time.Second)

		var resp LogsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Truncated {
			t.Fatal("expected truncated=true")
		}
		if len(resp.Logs) > maxLogBytes || len(resp.Logs) != maxLogBytes-2 {
			t.Fatalf("expected trimmed log len %d, got %d", maxLogBytes-2, len(resp.Logs))
		}
		if !utf8.ValidString(resp.Logs) {
			t.Fatal("truncated logs are not valid UTF-8")
		}
	})
}

func TestSecurityAndErrorCodes(t *testing.T) {
	t.Run("insecure-tls-rejected-without-request", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, nil, "tok-1", true)
		resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "pods",
			"kubeconfig": kc,
		}), 5*time.Second)
		assertErrorCode(t, resp, errUnsupported)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 requests for insecure TLS context, got %d", hits.Load())
		}
	})

	t.Run("http-errors-mapped-without-raw-leak", func(t *testing.T) {
		cases := []struct {
			status int
			want   string
		}{
			{http.StatusUnauthorized, errUnauthorized},
			{http.StatusForbidden, errForbidden},
			{http.StatusNotFound, errNotFound},
			{http.StatusGone, errChanged},
		}
		for _, tc := range cases {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(metav1.Status{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
					Status:   metav1.StatusFailure,
					Code:     int32(tc.status),
					Message:  "secret-raw-server-detail",
				})
			}))
			kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
			resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
				"action":     "pods",
				"kubeconfig": kc,
			}), 5*time.Second)
			srv.Close()

			assertErrorCode(t, resp, tc.want)
			if strings.Contains(raw, "secret-raw-server-detail") {
				t.Fatalf("raw server error leaked: %s", raw)
			}
		}
	})

	t.Run("untrusted-tls-is-tlsUntrusted", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("should fail TLS verification before handler")
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, nil, "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "pods",
			"kubeconfig": kc,
		}), 5*time.Second)
		assertErrorCode(t, resp, errTLSUntrusted)
		if strings.Contains(strings.ToLower(raw), "x509") {
			t.Fatalf("raw x509 error leaked: %s", raw)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		done := make(chan struct{})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * time.Second):
			case <-done:
			}
		}))
		defer close(done)
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "pods",
			"kubeconfig": kc,
		}), 120*time.Millisecond)
		assertErrorCode(t, resp, errTimeout)
	})

	t.Run("invalid-requests-and-config", func(t *testing.T) {
		invalidInputs := [][]byte{
			[]byte(``),
			[]byte(`{bad json`),
			[]byte(`{"action":"contexts","extra":1}`),
			[]byte(`{"action":"contexts","kubeconfig":"!!!"}`),
			[]byte(`{"action":"delete","kubeconfig":""}`),
			[]byte(`{"action":"contexts","kubeconfig":"e30="} {}`),
			bytes.Repeat([]byte(" "), maxInputBytes+1),
		}
		for _, in := range invalidInputs {
			resp, _ := runJSON(t, context.Background(), in, time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}

		badKC := base64.StdEncoding.EncodeToString([]byte("not: valid: kubeconfig"))
		resp, _ := runJSON(t, context.Background(), []byte(`{"action":"contexts","kubeconfig":"`+badKC+`"}`), time.Second)
		assertErrorCode(t, resp, errInvalidConfig)

		emptyKC := base64.StdEncoding.EncodeToString([]byte(""))
		resp, _ = runJSON(t, context.Background(), []byte(`{"action":"contexts","kubeconfig":"`+emptyKC+`"}`), time.Second)
		assertErrorCode(t, resp, errInvalidConfig)
	})

	t.Run("binary-stdio-exit0-no-stderr", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "nodus-mac-helper")
		build := exec.Command("go", "build", "-o", bin, ".")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build failed: %v\n%s", err, out)
		}

		cmd := exec.Command(bin)
		cmd.Stdin = strings.NewReader(`{"action":"unknown"}`)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("expected exit 0 on handled error, got %v (stderr=%q)", err, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != `{"error":"invalidRequest"}` {
			t.Fatalf("unexpected stdout: %q", stdout.String())
		}
	})
}

func makeSelfSignedTLSCert(t *testing.T, notBefore, notAfter time.Time, dnsNames []string, ipAddrs []net.IP) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-apiserver"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddrs,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("load keypair: %v", err)
	}
	return tlsCert, certPEM
}

func TestClassifyErrorWrappedTypes(t *testing.T) {
	wrapURL := func(err error) error {
		return fmt.Errorf("request failed: %w", &url.Error{Op: "Get", URL: "https://example.invalid/api/v1/pods", Err: err})
	}
	wrapOp := func(err error) error {
		return wrapURL(&net.OpError{Op: "dial", Net: "tcp", Err: err})
	}
	wrapSyscall := func(errno syscall.Errno) error {
		return wrapOp(&os.SyscallError{Syscall: "connect", Err: errno})
	}

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil-fallback", nil, errUnreachable},
		{"unknown-fallback", fmt.Errorf("wrapped: %w", errors.New("something unexpected")), errUnreachable},
		{"url-unknown-fallback", wrapURL(errors.New("something unexpected")), errUnreachable},
		{"deadline-exceeded", fmt.Errorf("outer: %w", context.DeadlineExceeded), errTimeout},
		{"dns-timeout", wrapURL(&net.DNSError{Err: "i/o timeout", Name: "cluster.local", IsTimeout: true}), errTimeout},
		{"op-etimedout", wrapSyscall(syscall.ETIMEDOUT), errTimeout},
		{"tls-expired", wrapURL(&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired, Detail: "expired"}}), errTLSExpired},
		{"tls-not-yet-valid", wrapURL(&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired, Detail: "current time is before"}}), errTLSExpired},
		{"tls-invalid-other", wrapURL(&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.IncompatibleUsage}}), errTLSFailure},
		{"tls-hostname", wrapURL(&tls.CertificateVerificationError{Err: x509.HostnameError{Host: "127.0.0.1"}}), errTLSHostname},
		{"tls-untrusted", wrapURL(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), errTLSUntrusted},
		{"tls-verif-other", wrapURL(&tls.CertificateVerificationError{Err: errors.New("other verify failure")}), errTLSFailure},
		{"tls-record-header", wrapURL(tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), errTLSFailure},
		{"tls-scheme-mismatch", wrapURL(http.ErrSchemeMismatch), errTLSFailure},
		{"tls-alert", wrapURL(tls.AlertError(42)), errTLSFailure},
		{"tls-ech-rejection", wrapURL(&tls.ECHRejectionError{}), errTLSFailure},
		{"tls-system-roots", wrapURL(x509.SystemRootsError{Err: errors.New("no roots")}), errTLSFailure},
		{"tls-insecure-alg", wrapURL(x509.InsecureAlgorithmError(x509.SHA1WithRSA)), errTLSFailure},
		{"tls-constraint", wrapURL(x509.ConstraintViolationError{}), errTLSFailure},
		{"tls-critical-ext", wrapURL(x509.UnhandledCriticalExtension{}), errTLSFailure},
		{"api-tls-no-raw", security.NewAPIError(http.StatusBadGateway, security.ErrCodeTLSError, "tls"), errTLSFailure},
		{"api-tls-with-raw", &security.APIError{Status: http.StatusBadGateway, Code: security.ErrCodeTLSError, Message: "tls", RawErr: x509.UnknownAuthorityError{}}, errTLSUntrusted},
		{"dns", wrapOp(&net.DNSError{Err: "no such host", Name: "missing.invalid"}), errDNS},
		{"refused", wrapSyscall(syscall.ECONNREFUSED), errRefused},
		{"no-route-host", wrapSyscall(syscall.EHOSTUNREACH), errNoRoute},
		{"no-route-net", wrapSyscall(syscall.ENETUNREACH), errNoRoute},
		{"network-op", wrapOp(errors.New("socket hiccup")), errNetwork},
		{"network-addr", wrapURL(&net.AddrError{Err: "missing port in address", Addr: "bad"}), errNetwork},
		{"network-reset", wrapSyscall(syscall.ECONNRESET), errNetwork},
		{"network-aborted", wrapSyscall(syscall.ECONNABORTED), errNetwork},
		{"network-pipe", wrapSyscall(syscall.EPIPE), errNetwork},
		{"network-eof", wrapURL(io.EOF), errNetwork},
		{"network-unexpected-eof", wrapURL(io.ErrUnexpectedEOF), errNetwork},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyError(tc.err); got != tc.want {
				t.Fatalf("classifyError(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestLiveTransportAndTLSErrorClassification(t *testing.T) {
	now := time.Now()
	loopback := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}

	startTLS := func(t *testing.T, cert tls.Certificate) string {
		t.Helper()
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("should fail TLS verification before handler")
		}))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv.URL
	}

	t.Run("expired-cert", func(t *testing.T) {
		cert, caPEM := makeSelfSignedTLSCert(t, now.Add(-48*time.Hour), now.Add(-24*time.Hour), nil, loopback)
		url := startTLS(t, cert)
		kc := makeKubeconfig(t, url, caPEM, "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{"action": "pods", "kubeconfig": kc}), 5*time.Second)
		assertErrorCode(t, resp, errTLSExpired)
		if strings.Contains(strings.ToLower(raw), "x509") {
			t.Fatalf("raw TLS error leaked: %s", raw)
		}
	})

	t.Run("not-yet-valid-cert", func(t *testing.T) {
		cert, caPEM := makeSelfSignedTLSCert(t, now.Add(24*time.Hour), now.Add(48*time.Hour), nil, loopback)
		url := startTLS(t, cert)
		kc := makeKubeconfig(t, url, caPEM, "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{"action": "pods", "kubeconfig": kc}), 5*time.Second)
		assertErrorCode(t, resp, errTLSExpired)
		if strings.Contains(strings.ToLower(raw), "x509") {
			t.Fatalf("raw TLS error leaked: %s", raw)
		}
	})

	t.Run("hostname-mismatch", func(t *testing.T) {
		cert, caPEM := makeSelfSignedTLSCert(t, now.Add(-time.Hour), now.Add(time.Hour), []string{"wrong.example"}, nil)
		url := startTLS(t, cert)
		kc := makeKubeconfig(t, url, caPEM, "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{"action": "pods", "kubeconfig": kc}), 5*time.Second)
		assertErrorCode(t, resp, errTLSHostname)
		if strings.Contains(strings.ToLower(raw), "wrong.example") {
			t.Fatalf("raw hostname error leaked: %s", raw)
		}
	})

	t.Run("non-tls-server-is-tlsFailure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("should fail TLS handshake before handler")
		}))
		defer srv.Close()
		httpsURL := "https://" + strings.TrimPrefix(srv.URL, "http://")
		kc := makeKubeconfig(t, httpsURL, nil, "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{"action": "pods", "kubeconfig": kc}), 5*time.Second)
		assertErrorCode(t, resp, errTLSFailure)
		if strings.Contains(strings.ToLower(raw), "first record") {
			t.Fatalf("raw TLS error leaked: %s", raw)
		}
	})

	t.Run("connection-refused", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		kc := makeKubeconfig(t, "https://"+addr, nil, "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{"action": "pods", "kubeconfig": kc}), 5*time.Second)
		assertErrorCode(t, resp, errRefused)
		if strings.Contains(raw, addr) {
			t.Fatalf("raw address leaked: %s", raw)
		}
	})
}

func TestNamespacesAction(t *testing.T) {
	t.Run("success-sorted-unique-validated-and-empty-ns", func(t *testing.T) {
		var nsCalls, podCalls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if r.Header.Get("Authorization") != "Bearer tok-ns" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/api/v1/namespaces":
				nsCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(corev1.NamespaceList{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
					Items: []corev1.Namespace{
						{ObjectMeta: metav1.ObjectMeta{Name: "zeta", Annotations: map[string]string{"secret": "super-secret-value"}}},
						{ObjectMeta: metav1.ObjectMeta{Name: "empty-ns"}},
						{ObjectMeta: metav1.ObjectMeta{Name: "apps"}},
						{ObjectMeta: metav1.ObjectMeta{Name: "apps"}},
						{ObjectMeta: metav1.ObjectMeta{Name: "INVALID_UPPER"}},
						{ObjectMeta: metav1.ObjectMeta{Name: "../escape"}},
						{ObjectMeta: metav1.ObjectMeta{Name: ""}},
						{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
					},
				})
			case "/api/v1/pods":
				podCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-ns", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": kc,
		}), 5*time.Second)

		if nsCalls.Load() != 1 || podCalls.Load() != 0 {
			t.Fatalf("expected 1 namespace GET and 0 pod GETs, got ns=%d pod=%d", nsCalls.Load(), podCalls.Load())
		}
		if strings.Contains(raw, "super-secret-value") || strings.Contains(raw, "INVALID_UPPER") || strings.Contains(raw, "escape") {
			t.Fatalf("unexpected data leaked in namespaces response: %s", raw)
		}

		var resp NamespacesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated {
			t.Fatal("expected truncated=false")
		}
		want := "apps,default,empty-ns,zeta"
		if got := strings.Join(resp.Namespaces, ","); got != want {
			t.Fatalf("got namespaces %q, want %q", got, want)
		}
	})

	t.Run("paginated-cap-and-duplicate-continue-guard", func(t *testing.T) {
		const totalItems = 2050
		var pages atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/namespaces" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			pages.Add(1)
			offset := 0
			if c := r.URL.Query().Get("continue"); c != "" {
				if _, err := fmt.Sscanf(c, "off-%d", &offset); err != nil {
					http.Error(w, "bad continue", http.StatusGone)
					return
				}
			}
			limit := namespacePageSize
			if l := r.URL.Query().Get("limit"); l != "" {
				_, _ = fmt.Sscanf(l, "%d", &limit)
			}
			end := offset + limit
			if end > totalItems {
				end = totalItems
			}
			items := make([]corev1.Namespace, 0, end-offset)
			for i := offset; i < end; i++ {
				items = append(items, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("ns-%04d", i)}})
			}
			next := ""
			if end < totalItems {
				next = fmt.Sprintf("off-%d", end)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.NamespaceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
				ListMeta: metav1.ListMeta{Continue: next},
				Items:    items,
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": kc,
		}), 5*time.Second)

		var resp NamespacesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Namespaces) != maxNamespaces || !resp.Truncated {
			t.Fatalf("expected %d namespaces truncated=true, got len=%d truncated=%v", maxNamespaces, len(resp.Namespaces), resp.Truncated)
		}
		if pages.Load() != 4 {
			t.Fatalf("expected 4 pages of 500, got %d", pages.Load())
		}
		if resp.Namespaces[0] != "ns-0000" || resp.Namespaces[maxNamespaces-1] != "ns-1999" {
			t.Fatalf("unexpected bounds: first=%q last=%q", resp.Namespaces[0], resp.Namespaces[maxNamespaces-1])
		}

		// Duplicate continue token guard
		var dupCalls atomic.Int32
		dupSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dupCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.NamespaceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
				ListMeta: metav1.ListMeta{Continue: "stuck-ns"},
				Items:    []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "only"}}},
			})
		}))
		defer dupSrv.Close()

		dupKC := makeKubeconfig(t, dupSrv.URL, serverCAPEM(t, dupSrv), "tok-1", false)
		_, dupRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": dupKC,
		}), 5*time.Second)
		var dupResp NamespacesResponse
		if err := json.Unmarshal([]byte(dupRaw), &dupResp); err != nil {
			t.Fatal(err)
		}
		if !dupResp.Truncated || dupCalls.Load() != 2 || strings.Join(dupResp.Namespaces, ",") != "only" {
			t.Fatalf("unexpected duplicate-token result: resp=%+v calls=%d", dupResp, dupCalls.Load())
		}
	})

	t.Run("page-limit-guard", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.NamespaceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
				ListMeta: metav1.ListMeta{Continue: fmt.Sprintf("tok-%d", n)},
				Items:    []corev1.Namespace{},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": kc,
		}), 5*time.Second)

		var resp NamespacesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Truncated || calls.Load() != maxNamespacePages || len(resp.Namespaces) != 0 {
			t.Fatalf("unexpected page-limit result: resp=%+v calls=%d", resp, calls.Load())
		}
		if !strings.Contains(raw, `"namespaces":[]`) {
			t.Fatalf("expected non-null empty array, got %s", raw)
		}
	})

	t.Run("forbidden-and-auth-regressions", func(t *testing.T) {
		for _, tc := range []struct {
			status int
			want   string
		}{
			{http.StatusForbidden, errForbidden},
			{http.StatusUnauthorized, errUnauthorized},
			{http.StatusGone, errChanged},
		} {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(metav1.Status{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
					Status:   metav1.StatusFailure,
					Code:     int32(tc.status),
					Message:  "secret-rbac-detail",
				})
			}))
			kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
			resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
				"action":     "namespaces",
				"kubeconfig": kc,
			}), 5*time.Second)
			srv.Close()

			assertErrorCode(t, resp, tc.want)
			if strings.Contains(raw, "secret-rbac-detail") {
				t.Fatalf("raw server error leaked: %s", raw)
			}
		}

		// Insecure TLS must be rejected without making any request.
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
		}))
		defer srv.Close()

		insecureKC := makeKubeconfig(t, srv.URL, nil, "tok-1", true)
		resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": insecureKC,
		}), 5*time.Second)
		assertErrorCode(t, resp, errUnsupported)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 requests for insecure TLS context, got %d", hits.Load())
		}

		// Untrusted TLS cert must fail verification as tlsUntrusted.
		untrustedKC := makeKubeconfig(t, srv.URL, nil, "tok-1", false)
		resp, _ = runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": untrustedKC,
		}), 5*time.Second)
		assertErrorCode(t, resp, errTLSUntrusted)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 requests on untrusted TLS, got %d", hits.Load())
		}

		// Exec auth plugin must be rejected without making any request.
		execCfg := clientcmdapi.NewConfig()
		execCfg.Clusters["c"] = &clientcmdapi.Cluster{Server: srv.URL, CertificateAuthorityData: serverCAPEM(t, srv)}
		execCfg.AuthInfos["u"] = &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{APIVersion: "client.authentication.k8s.io/v1beta1", Command: "/bin/false"}}
		execCfg.Contexts["ctx"] = &clientcmdapi.Context{Cluster: "c", AuthInfo: "u"}
		execCfg.CurrentContext = "ctx"
		execKC, err := clientcmd.Write(*execCfg)
		if err != nil {
			t.Fatal(err)
		}
		resp, _ = runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "namespaces",
			"kubeconfig": execKC,
		}), 5*time.Second)
		assertErrorCode(t, resp, errUnsupported)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 requests for exec context, got %d", hits.Load())
		}
	})
}

func TestNodesAction(t *testing.T) {
	created := metav1.NewTime(time.Unix(1700001000, 0))

	t.Run("mapping-roles-resources-and-no-secrets", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/nodes" {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.NodeList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"},
				Items: []corev1.Node{
					{
						ObjectMeta: metav1.ObjectMeta{
							UID:               "n-uid-1",
							Name:              "cp-1",
							CreationTimestamp: created,
							Labels: map[string]string{
								"node-role.kubernetes.io/worker":        "",
								"node-role.kubernetes.io/control-plane": "",
								"kubernetes.io/role":                    "worker",
								"node-role.kubernetes.io/":              "ignored-empty",
							},
							Annotations: map[string]string{"secret": "node-secret-annotation"},
						},
						Spec: corev1.NodeSpec{Unschedulable: true},
						Status: corev1.NodeStatus{
							Addresses: []corev1.NodeAddress{
								{Type: corev1.NodeHostName, Address: "cp-1.local"},
								{Type: corev1.NodeInternalIP, Address: "10.0.1.10"},
							},
							NodeInfo: corev1.NodeSystemInfo{
								KubeletVersion: "v1.32.1",
								OSImage:        "Ubuntu 24.04",
								Architecture:   "arm64",
							},
							Allocatable: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
							Conditions: []corev1.NodeCondition{
								{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "n-uid-2", Name: "wk-2"},
						Status: corev1.NodeStatus{
							Allocatable: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2500m"),
								corev1.ResourceMemory: resource.MustParse("512Mi"),
							},
							Conditions: []corev1.NodeCondition{
								{Type: corev1.NodeReady, Status: corev1.ConditionFalse},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "n-uid-3", Name: "wk-3"},
						Status: corev1.NodeStatus{
							Allocatable: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("16000000000"),
							},
						},
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "nodes",
			"kubeconfig": kc,
		}), 5*time.Second)

		if calls.Load() != 1 {
			t.Fatalf("expected 1 nodes GET, got %d", calls.Load())
		}
		if strings.Contains(raw, "node-secret-annotation") || strings.Contains(raw, "null") {
			t.Fatalf("unexpected secret or null field in nodes response: %s", raw)
		}

		var resp NodesResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || len(resp.Nodes) != 3 {
			t.Fatalf("unexpected nodes count=%d truncated=%v", len(resp.Nodes), resp.Truncated)
		}
		n0 := resp.Nodes[0]
		if n0.UID != "n-uid-1" || n0.Name != "cp-1" || n0.Status != "Ready" || !n0.Unschedulable {
			t.Fatalf("unexpected n0 identity/status: %+v", n0)
		}
		if strings.Join(n0.Roles, ",") != "control-plane,worker" {
			t.Fatalf("expected sorted unique roles, got %v", n0.Roles)
		}
		if n0.InternalIP != "10.0.1.10" || n0.KubeletVersion != "v1.32.1" || n0.OSImage != "Ubuntu 24.04" || n0.Architecture != "arm64" {
			t.Fatalf("unexpected n0 info: %+v", n0)
		}
		if n0.CPU != "4" || n0.Memory != "16 GiB" || n0.CreatedAt != 1700001000 {
			t.Fatalf("unexpected n0 resources/time: %+v", n0)
		}
		n1 := resp.Nodes[1]
		if n1.Status != "NotReady" || n1.CPU != "2.5" || n1.Memory != "512 MiB" || n1.CreatedAt != 0 || len(n1.Roles) != 0 {
			t.Fatalf("unexpected n1: %+v", n1)
		}
		n2 := resp.Nodes[2]
		if n2.Status != "Unknown" || n2.CPU != "500m" || n2.Memory != "14.9 GiB" {
			t.Fatalf("unexpected n2: %+v", n2)
		}
	})

	t.Run("reject-namespace-and-permissions-and-pagination", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "nodes",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)
		assertErrorCode(t, resp, errInvalidRequest)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 requests when namespace supplied for nodes, got %d", hits.Load())
		}

		// Forbidden
		forbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Message:  "secret-nodes-rbac",
			})
		}))
		defer forbSrv.Close()
		forbKC := makeKubeconfig(t, forbSrv.URL, serverCAPEM(t, forbSrv), "tok-1", false)
		forbResp, forbRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "nodes",
			"kubeconfig": forbKC,
		}), 5*time.Second)
		assertErrorCode(t, forbResp, errForbidden)
		if strings.Contains(forbRaw, "secret-nodes-rbac") {
			t.Fatalf("raw forbidden error leaked: %s", forbRaw)
		}

		// Duplicate continue token guard
		var dupCalls atomic.Int32
		dupSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dupCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.NodeList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"},
				ListMeta: metav1.ListMeta{Continue: "stuck-node"},
				Items:    []corev1.Node{{ObjectMeta: metav1.ObjectMeta{UID: "u1", Name: "n1"}}},
			})
		}))
		defer dupSrv.Close()
		dupKC := makeKubeconfig(t, dupSrv.URL, serverCAPEM(t, dupSrv), "tok-1", false)
		_, dupRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "nodes",
			"kubeconfig": dupKC,
		}), 5*time.Second)
		var dupResp NodesResponse
		if err := json.Unmarshal([]byte(dupRaw), &dupResp); err != nil {
			t.Fatal(err)
		}
		if !dupResp.Truncated || dupCalls.Load() != 2 || len(dupResp.Nodes) != 2 {
			t.Fatalf("unexpected duplicate-token nodes result: resp=%+v calls=%d", dupResp, dupCalls.Load())
		}

		// Page-limit guard with empty items and changing continue tokens
		var pageCalls atomic.Int32
		pageSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := pageCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.NodeList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"},
				ListMeta: metav1.ListMeta{Continue: fmt.Sprintf("n-%d", n)},
				Items:    []corev1.Node{},
			})
		}))
		defer pageSrv.Close()
		pageKC := makeKubeconfig(t, pageSrv.URL, serverCAPEM(t, pageSrv), "tok-1", false)
		_, pageRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "nodes",
			"kubeconfig": pageKC,
		}), 5*time.Second)
		var pageResp NodesResponse
		if err := json.Unmarshal([]byte(pageRaw), &pageResp); err != nil {
			t.Fatal(err)
		}
		if !pageResp.Truncated || pageCalls.Load() != maxNodePages || !strings.Contains(pageRaw, `"nodes":[]`) {
			t.Fatalf("unexpected page-limit nodes result: raw=%s calls=%d", pageRaw, pageCalls.Load())
		}
	})
}

func TestDeploymentsAction(t *testing.T) {
	created := metav1.NewTime(time.Unix(1700002000, 0))
	i32 := func(v int32) *int32 { return &v }

	t.Run("all-namespaces-statuses-images-and-no-secrets", func(t *testing.T) {
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
				Items: []appsv1.Deployment{
					{
						ObjectMeta: metav1.ObjectMeta{UID: "d-avail", Name: "api", Namespace: "apps", Generation: 2, CreationTimestamp: created},
						Spec: appsv1.DeploymentSpec{
							Replicas: i32(3),
							Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
								{Name: "api", Image: "ghcr.io/org/api:1.0", Env: []corev1.EnvVar{{Name: "SECRET_TOKEN", Value: "must-not-leak"}}},
								{Name: "sidecar", Image: "ghcr.io/org/proxy:2.0"},
								{Name: "dup", Image: "ghcr.io/org/api:1.0"},
							}}},
						},
						Status: appsv1.DeploymentStatus{
							ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3, AvailableReplicas: 3,
							Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "d-prog", Name: "web", Namespace: "apps", Generation: 5},
						Spec:       appsv1.DeploymentSpec{Replicas: i32(3)},
						Status: appsv1.DeploymentStatus{
							ObservedGeneration: 5, Replicas: 4, UpdatedReplicas: 1, ReadyReplicas: 3, AvailableReplicas: 3,
							Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "ReplicaSetUpdated"}},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "d-dead", Name: "stuck", Namespace: "apps", Generation: 3},
						Spec:       appsv1.DeploymentSpec{Replicas: i32(2)},
						Status: appsv1.DeploymentStatus{
							ObservedGeneration: 3, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 0, AvailableReplicas: 0,
							Conditions: []appsv1.DeploymentCondition{
								{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"},
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "d-paused", Name: "paused", Namespace: "ops"},
						Spec:       appsv1.DeploymentSpec{Replicas: i32(1), Paused: true},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "d-zero", Name: "idle", Namespace: "ops"},
						Spec:       appsv1.DeploymentSpec{Replicas: i32(0)},
					},
					{
						ObjectMeta: metav1.ObjectMeta{UID: "d-default", Name: "single", Namespace: "ops", Generation: 1},
						Status: appsv1.DeploymentStatus{
							ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 0, AvailableReplicas: 0,
							Conditions: []appsv1.DeploymentCondition{
								{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse},
								{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable"},
							},
						},
					},
				},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "deployments",
			"kubeconfig": kc,
		}), 5*time.Second)

		if seenPath != "/apis/apps/v1/deployments" {
			t.Fatalf("expected /apis/apps/v1/deployments, got %q", seenPath)
		}
		if strings.Contains(raw, "must-not-leak") || strings.Contains(raw, "SECRET_TOKEN") || strings.Contains(raw, "null") {
			t.Fatalf("unexpected secret or null field in deployments response: %s", raw)
		}

		var resp DeploymentsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Truncated || len(resp.Deployments) != 6 {
			t.Fatalf("unexpected deployments count=%d truncated=%v", len(resp.Deployments), resp.Truncated)
		}
		d0 := resp.Deployments[0]
		if d0.Status != "Available" || d0.Desired != 3 || d0.Ready != 3 || d0.Updated != 3 || d0.Available != 3 || d0.CreatedAt != 1700002000 {
			t.Fatalf("unexpected d0: %+v", d0)
		}
		if strings.Join(d0.Images, ",") != "ghcr.io/org/api:1.0,ghcr.io/org/proxy:2.0" {
			t.Fatalf("expected unique ordered images, got %v", d0.Images)
		}
		if resp.Deployments[1].Status != "Progressing" {
			t.Fatalf("expected Progressing, got %+v", resp.Deployments[1])
		}
		if resp.Deployments[2].Status != "Degraded" {
			t.Fatalf("expected Degraded on ProgressDeadlineExceeded, got %+v", resp.Deployments[2])
		}
		if resp.Deployments[3].Status != "Paused" || !resp.Deployments[3].Paused {
			t.Fatalf("expected Paused, got %+v", resp.Deployments[3])
		}
		if resp.Deployments[4].Status != "ScaledToZero" || resp.Deployments[4].Desired != 0 {
			t.Fatalf("expected ScaledToZero, got %+v", resp.Deployments[4])
		}
		if resp.Deployments[5].Status != "Degraded" || resp.Deployments[5].Desired != 1 {
			t.Fatalf("expected Degraded with default desired=1, got %+v", resp.Deployments[5])
		}
	})

	t.Run("namespace-scoping-validation-permissions-and-pagination", func(t *testing.T) {
		const totalItems = 2050
		var pages atomic.Int32
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method %s", r.Method)
			}
			seenPath = r.URL.Path
			pages.Add(1)
			offset := 0
			if c := r.URL.Query().Get("continue"); c != "" {
				if _, err := fmt.Sscanf(c, "off-%d", &offset); err != nil {
					http.Error(w, "bad continue", http.StatusGone)
					return
				}
			}
			limit := deploymentPageSize
			if l := r.URL.Query().Get("limit"); l != "" {
				_, _ = fmt.Sscanf(l, "%d", &limit)
			}
			end := offset + limit
			if end > totalItems {
				end = totalItems
			}
			items := make([]appsv1.Deployment, 0, end-offset)
			for i := offset; i < end; i++ {
				items = append(items, appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{UID: "u", Name: fmt.Sprintf("d-%04d", i), Namespace: "apps"},
				})
			}
			next := ""
			if end < totalItems {
				next = fmt.Sprintf("off-%d", end)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
				ListMeta: metav1.ListMeta{Continue: next},
				Items:    items,
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)

		badResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "deployments",
			"kubeconfig": kc,
			"namespace":  "BAD/NS",
		}), 5*time.Second)
		assertErrorCode(t, badResp, errInvalidRequest)
		if pages.Load() != 0 {
			t.Fatalf("expected 0 requests on invalid namespace, got %d", pages.Load())
		}

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "deployments",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)
		if seenPath != "/apis/apps/v1/namespaces/apps/deployments" {
			t.Fatalf("expected namespaced deployments path, got %q", seenPath)
		}
		var resp DeploymentsResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Deployments) != maxDeployments || !resp.Truncated || pages.Load() != 4 {
			t.Fatalf("unexpected paginated deployments: len=%d truncated=%v pages=%d", len(resp.Deployments), resp.Truncated, pages.Load())
		}

		// Forbidden
		forbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Message:  "secret-deployments-rbac",
			})
		}))
		defer forbSrv.Close()
		forbKC := makeKubeconfig(t, forbSrv.URL, serverCAPEM(t, forbSrv), "tok-1", false)
		forbResp, forbRaw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "deployments",
			"kubeconfig": forbKC,
			"namespace":  "apps",
		}), 5*time.Second)
		assertErrorCode(t, forbResp, errForbidden)
		if strings.Contains(forbRaw, "secret-deployments-rbac") {
			t.Fatalf("raw forbidden error leaked: %s", forbRaw)
		}
	})
}
