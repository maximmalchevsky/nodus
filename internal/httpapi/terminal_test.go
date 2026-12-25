package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/apimachinery/pkg/util/remotecommand"

	"nodus/internal/clusters"
	"nodus/internal/security"
)

const terminalPodPath = "/api/v1/namespaces/apps/pods/demo"

type terminalFixture struct {
	addr     string
	registry *clusters.Registry
	session  *security.Session
	podReads atomic.Int32
}

func newTerminalFixture(t *testing.T, enabled bool, exec http.HandlerFunc) *terminalFixture {
	t.Helper()
	f := &terminalFixture{registry: clusters.NewRegistry(nil)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+terminalPodPath, func(w http.ResponseWriter, _ *http.Request) {
		f.podReads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"demo","namespace":"apps","uid":"uid-1"},
			"status":{"phase":"Running","containerStatuses":[{"name":"web","state":{"running":{}}}]}}`))
	})
	mux.HandleFunc("GET "+terminalPodPath+"/exec", exec)
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	t.Cleanup(f.registry.Close)
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster:
    server: %s
contexts:
- name: fake
  context:
    cluster: fake
current-context: fake
`, upstream.URL)
	if _, err := f.registry.Register("test", "Synthetic", "fake", upstream.URL, "test", false, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.addr = ln.Addr().String()
	t.Cleanup(func() { _ = ln.Close() })
	sessions := security.NewSessionManager(time.Hour)
	t.Cleanup(sessions.Close)
	f.session = sessions.CreateSession()
	s, err := NewServer(ServerConfig{
		Registry: f.registry, Sessions: sessions, EnableExec: enabled,
		SecurityGuard: security.NewSecurityGuard(security.GuardConfig{
			Sessions: sessions, AllowedHosts: []string{"127.0.0.1"},
			AllowedOrigins: []string{"http://" + f.addr, "http://localhost:5173"},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.App().Listener(ln) }()
	return f
}

func (f *terminalFixture) dial(t *testing.T, origin, session string, want int) *websocket.Conn {
	t.Helper()
	headers := make(http.Header)
	if origin != "" {
		headers.Set("Origin", origin)
	}
	if session != "" {
		headers.Set("Cookie", security.SessionCookieName+"="+session)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	ws, resp, err := dialer.Dial("ws://"+f.addr+"/api/v1/ws/terminal", headers)
	if resp != nil {
		defer resp.Body.Close()
	}
	if ws != nil {
		t.Cleanup(func() { _ = ws.Close() })
	}
	if resp == nil || resp.StatusCode != want || (err == nil) != (want == http.StatusSwitchingProtocols) {
		t.Fatalf("expected handshake status %d, got response %v, error %v", want, resp, err)
	}
	return ws
}

func (f *terminalFixture) start(t *testing.T, csrf, uid, container, shell string) *websocket.Conn {
	t.Helper()
	ws := f.dial(t, "http://"+f.addr, f.session.ID, http.StatusSwitchingProtocols)
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := ws.WriteJSON(map[string]string{
		"clusterId": "test", "namespace": "apps", "pod": "demo", "container": container,
		"uid": uid, "csrf": csrf, "shell": shell,
	}); err != nil {
		t.Fatal(err)
	}
	return ws
}

func expectTerminalClose(t *testing.T, conn *websocket.Conn, code int, reason string) {
	t.Helper()
	_, _, err := conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != code || closeErr.Text != reason {
		t.Fatalf("expected close %d %q, got %v", code, reason, err)
	}
}

func TestTerminalGuards(t *testing.T) {
	unexpected := func(w http.ResponseWriter, _ *http.Request) {
		t.Error("rejected session reached pods/exec")
		w.WriteHeader(http.StatusForbidden)
	}
	off := newTerminalFixture(t, false, unexpected)
	off.dial(t, "http://"+off.addr, off.session.ID, http.StatusNotFound)
	f := newTerminalFixture(t, true, unexpected)
	f.dial(t, "http://"+f.addr, "", http.StatusUnauthorized)
	f.dial(t, "http://"+f.addr, "unknown", http.StatusUnauthorized)
	f.dial(t, "", f.session.ID, http.StatusForbidden)
	f.dial(t, "http://localhost:5173", f.session.ID, http.StatusForbidden) // Allowed globally, but not same-origin.
	expectTerminalClose(t, f.start(t, "invalid", "uid-1", "web", "/bin/sh"), 1008, "session")
	expectTerminalClose(t, f.start(t, f.session.CSRFToken, "uid-1", "web", "/other"), 1008, "target")
	if f.podReads.Load() != 0 {
		t.Fatal("invalid handshake reached the cluster")
	}
	expectTerminalClose(t, f.start(t, f.session.CSRFToken, "replaced", "web", "/bin/sh"), 1008, "target")
	expectTerminalClose(t, f.start(t, f.session.CSRFToken, "uid-1", "missing", "/bin/sh"), 1008, "target")
	if f.podReads.Load() != 2 {
		t.Fatal("expected a live pod lookup for each target")
	}
}

func TestTerminalStream(t *testing.T) {
	for _, stop := range []string{"disconnect", "unregister"} {
		t.Run(stop, func(t *testing.T) {
			accepted := make(chan *websocket.Conn, 1)
			f := newTerminalFixture(t, true, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if q.Get("container") != "web" || len(q["command"]) != 1 || q.Get("command") != "/bin/sh" ||
					q.Get("stdin") != "true" || q.Get("stdout") != "true" || q.Get("tty") != "true" || q.Get("stderr") == "true" {
					t.Errorf("unexpected exec options: %v", q)
				}
				upgrader := websocket.Upgrader{Subprotocols: []string{remotecommand.StreamProtocolV5Name}}
				ws, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				accepted <- ws
			})
			client := f.start(t, f.session.CSRFToken, "uid-1", "web", "/bin/sh")
			var upstream *websocket.Conn
			select {
			case upstream = <-accepted:
				defer upstream.Close()
			case <-time.After(3 * time.Second):
				t.Fatal("no exec upgrade")
			}
			_ = upstream.SetReadDeadline(time.Now().Add(5 * time.Second))
			if err := client.WriteMessage(websocket.TextMessage, []byte(`{"width":103,"height":41}`)); err != nil {
				t.Fatal(err)
			}
			if err := client.WriteMessage(websocket.BinaryMessage, []byte("input\r")); err != nil {
				t.Fatal(err)
			}
			// client-go sends stdin and resize frames on independent goroutines.
			var stdin string
			var size struct{ Width, Height int }
			for range 2 {
				kind, data, err := upstream.ReadMessage()
				if err != nil || kind != websocket.BinaryMessage || len(data) < 2 {
					t.Fatalf("exec frame %d %q: %v", kind, data, err)
				}
				switch data[0] {
				case remotecommand.StreamStdIn:
					stdin = string(data[1:])
				case remotecommand.StreamResize:
					if err := json.Unmarshal(data[1:], &size); err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatalf("unexpected stream %d", data[0])
				}
			}
			if stdin != "input\r" || size.Width != 103 || size.Height != 41 {
				t.Fatalf("stdin %q, resize %+v", stdin, size)
			}
			if err := upstream.WriteMessage(websocket.BinaryMessage, append([]byte{remotecommand.StreamStdOut}, "output\r\n"...)); err != nil {
				t.Fatal(err)
			}
			if kind, data, err := client.ReadMessage(); err != nil || kind != websocket.BinaryMessage || string(data) != "output\r\n" {
				t.Fatalf("stdout %d %q: %v", kind, data, err)
			}
			if stop == "unregister" {
				f.registry.Unregister("test")
				expectTerminalClose(t, client, 1000, "expired")
			} else {
				_ = client.Close()
			}
			// A v5 stdin EOF may precede the transport closing.
			_, data, err := upstream.ReadMessage()
			if err == nil && len(data) > 0 && data[0] == remotecommand.StreamClose {
				_, _, err = upstream.ReadMessage()
			}
			var netErr net.Error
			if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
				t.Fatalf("expected upstream cancellation, got %v", err)
			}
		})
	}
}
