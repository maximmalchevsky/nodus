package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	constants "k8s.io/apimachinery/pkg/util/portforward"
	"k8s.io/client-go/rest"
	clientforward "k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"
	leases "nodus/internal/portforward"
)

var handshakePod = leases.Pod{Namespace: "apps", Name: "one", UID: "pod-one", Port: 8080}

const testUpgradePath = "/api/v1/namespaces/apps/pods/one/portforward"

func TestPortForwardUpgradeEcho(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "WebSocket"
		if legacy {
			name = "SPDY fallback"
		}
		t.Run(name, func(t *testing.T) {
			var reads atomic.Int32
			verify := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.URL.Path != testUpgradePath || r.Header.Get("Authorization") != "Bearer synthetic-token" {
					t.Errorf("bad request %s %s", r.Method, r.URL)
					http.Error(w, "invalid", 400)
					return
				}
				streamHandler := func(stream httpstream.Stream, replied <-chan struct{}) error {
					go func() { <-replied; _, _ = io.Copy(stream, stream); _ = stream.Close() }()
					return nil
				}
				if legacy {
					if r.Method == http.MethodGet {
						w.Header().Set("Allow", "POST")
						w.WriteHeader(405)
						return
					}
					if r.Method != http.MethodPost || r.Header.Get(httpstream.HeaderProtocolVersion) != constants.PortForwardV1Name {
						t.Error("invalid SPDY POST")
						http.Error(w, "invalid", 400)
						return
					}
					w.Header().Set(httpstream.HeaderProtocolVersion, constants.PortForwardV1Name)
					if conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, streamHandler); conn != nil {
						<-conn.CloseChan()
						_ = conn.Close()
					}
					return
				}
				if r.Method != http.MethodGet {
					t.Error("expected WebSocket GET")
					http.Error(w, "invalid", 400)
					return
				}
				ws := websocket.Upgrader{Subprotocols: []string{constants.WebsocketsSPDYTunnelingPortForwardV1}}
				conn, err := ws.Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				tunnel := clientforward.NewTunnelingConnection("fixture", conn)
				defer tunnel.Close()
				serverConn, err := spdy.NewServerConnection(tunnel, streamHandler)
				if err != nil {
					t.Error(err)
					return
				}
				<-serverConn.CloseChan()
				_ = serverConn.Close()
			}))
			defer server.Close()
			client := &K8sClient{restConfig: &rest.Config{Host: server.URL, BearerToken: "synthetic-token"}}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			wire, err := client.openPortForward(ctx, handshakePod, func(context.Context) error { verify++; return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer wire.close()
			_ = wire.raw.SetDeadline(time.Now().Add(2 * time.Second))
			data, err := wire.streams.CreateStream(http.Header{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = data.Write([]byte("fixture echo")); err != nil {
				t.Fatal(err)
			}
			payload := make([]byte, len("fixture echo"))
			if _, err = io.ReadFull(data, payload); err != nil || string(payload) != "fixture echo" {
				t.Fatalf("echo %q: %v", payload, err)
			}
			want := 0
			if legacy {
				want = 1
			}
			if verify != want || reads.Load() != int32(want+1) {
				t.Fatalf("verify=%d requests=%d", verify, reads.Load())
			}
		})
	}
}

func TestPortForwardUpgradeRejectsUnapprovedFallback(t *testing.T) {
	for _, tc := range []struct {
		status        int
		header, value string
		want          error
		verify        int
	}{
		{401, "Allow", "POST", leases.ErrUnauthorized, 0}, {403, "Allow", "POST", leases.ErrForbidden, 0},
		{302, "Location", "/elsewhere", leases.ErrUpgrade, 0}, {400, "Upgrade", "SPDY/3.1", leases.ErrUpgrade, 0},
		{405, "Allow", "GET, POST", leases.ErrUpgrade, 0}, {426, "Upgrade", "websocket", leases.ErrUpgrade, 0},
		{405, "Allow", "POST", leases.ErrTargetChanged, 1}, {426, "Upgrade", "SPDY/3.1", leases.ErrTargetChanged, 1},
	} {
		t.Run(http.StatusText(tc.status)+" "+tc.value, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != testUpgradePath {
					t.Errorf("unexpected fetch %s %s", r.Method, r.URL)
				}
				w.Header().Set(tc.header, tc.value)
				http.Error(w, "upstream private response", tc.status)
			}))
			defer server.Close()
			c := &K8sClient{restConfig: &rest.Config{Host: server.URL}}
			verify := 0
			wire, err := c.openPortForward(context.Background(), handshakePod, func(context.Context) error { verify++; return leases.ErrTargetChanged })
			if wire != nil || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") || verify != tc.verify || calls.Load() != 1 {
				t.Fatalf("wire %v err %v revalidations %d requests %d", wire, err, verify, calls.Load())
			}
		})
	}
}

func TestPortForwardUpgradeRejectsUntrustedTLS(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer server.Close()
	c := &K8sClient{restConfig: &rest.Config{Host: server.URL}}
	wire, err := c.openPortForward(context.Background(), handshakePod, func(context.Context) error {
		t.Error("TLS failure must not trigger fallback")
		return nil
	})
	if wire != nil || !errors.Is(err, leases.ErrUpgrade) || requests.Load() != 0 {
		t.Fatalf("wire=%v err=%v HTTP requests=%d", wire, err, requests.Load())
	}
}

func TestPortForwardUpgradeCancelsStalledHandshake(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "WebSocket", true: "SPDY"}[legacy], func(t *testing.T) {
			started := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if legacy && r.Method == http.MethodGet {
					w.Header().Set("Allow", "POST")
					w.WriteHeader(405)
					return
				}
				close(started)
				<-r.Context().Done()
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &K8sClient{restConfig: &rest.Config{Host: server.URL}}
			done := make(chan error, 1)
			go func() {
				w, err := c.openPortForward(ctx, handshakePod, func(context.Context) error { return nil })
				if w != nil {
					w.close()
				}
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("handshake not attempted")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("handshake did not cancel")
			}
		})
	}
}
