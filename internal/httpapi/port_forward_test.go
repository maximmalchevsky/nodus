package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/portforward"
	"nodus/internal/security"
)

const forwardAPI = "/api/v1/clusters/fixture/port-forward"
const forwardPodJSON = `{"resource":"pods","namespace":"apps","name":"forward-echo","uid":"fixture-forward-echo","port":8080}`
const forwardServiceJSON = `{"resource":"services","namespace":"apps","name":"forward-echo","uid":"fixture-forward-service","port":80,"podName":"forward-echo","podUid":"fixture-forward-echo"}`

func TestPortForwardHTTPAndTCPEcho(t *testing.T) {
	upstream, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	upstream.EnablePortForwardScenarios()
	config, err := upstream.GenerateKubeconfig("fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	registry := clusters.NewRegistry(nil)
	defer registry.Close()
	instance, err := registry.Register("fixture", "Synthetic", "fixture", upstream.URL, "test", false, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = registry.Register("other", "Synthetic 2", "fixture", upstream.URL, "test", false, config); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, rawPort, _ := net.SplitHostPort(listener.Addr().String())
	_ = listener.Close()
	poolPort, _ := strconv.ParseUint(rawPort, 10, 16)
	manager, err := portforward.New(portforward.Config{FirstPort: uint16(poolPort), LastPort: uint16(poolPort)}, instance.Client.RunPortForward)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := manager.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	sessions := security.NewSessionManager(time.Hour)
	defer sessions.Close()
	guard := security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{"http://localhost"}})
	cfg := ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: guard}
	off, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PortForward = manager
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	auth := sessions.CreateSession()
	call := func(s *Server, method, path, body, origin string, cookie, csrf bool, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie {
			r.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: auth.ID})
		}
		if csrf {
			r.Header.Set("X-CSRF-Token", auth.CSRFToken)
		}
		resp, err := s.App().Test(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: status=%d cache=%q body=%s", method, path, resp.StatusCode, resp.Header.Get("Cache-Control"), data)
		}
		return data
	}
	post := func(json string, want int) []byte {
		return call(srv, "POST", forwardAPI+"/sessions", json, "http://localhost", true, true, want)
	}
	decode := func(data []byte) portforward.Session {
		t.Helper()
		var session portforward.Session
		if err := json.Unmarshal(data, &session); err != nil {
			t.Fatal(err)
		}
		return session
	}
	wait := func(id string, want portforward.State) portforward.Session {
		t.Helper()
		deadline := time.Now().Add(7 * time.Second)
		for time.Now().Before(deadline) {
			var rows struct {
				Sessions []portforward.Session `json:"sessions"`
			}
			if err := json.Unmarshal(call(srv, "GET", forwardAPI+"/sessions", "", "", true, false, 200), &rows); err != nil {
				t.Fatal(err)
			}
			for _, s := range rows.Sessions {
				if s.ID == id && s.State == want {
					return s
				}
				if s.ID == id && s.State == portforward.Failed {
					t.Fatalf("unexpected failure %s", s.Reason)
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("session %s did not reach %s", id, want)
		return portforward.Session{}
	}
	if !strings.Contains(string(call(off, "GET", "/api/v1/capabilities", "", "", false, false, 200)), `"portForward":false`) {
		t.Fatal("default-off capability missing")
	}
	call(off, "GET", forwardAPI+"/sessions", "", "", true, false, 403)
	call(srv, "GET", forwardAPI+"/sessions", "", "", false, false, 401)
	call(srv, "POST", forwardAPI+"/sessions", forwardPodJSON, "", true, true, 403)
	call(srv, "POST", forwardAPI+"/sessions", forwardPodJSON, "http://unknown.invalid", true, true, 403)
	call(srv, "POST", forwardAPI+"/sessions", forwardPodJSON, "http://localhost", true, false, 403)
	post(strings.TrimSuffix(forwardPodJSON, "}")+`,"host":"192.0.2.20"}`, 400)
	post(strings.TrimSuffix(forwardPodJSON, "}")+`,"podName":null}`, 400)
	post(strings.ReplaceAll(forwardPodJSON, "fixture-forward-echo", "stale-uid"), 409)
	post(strings.Split(forwardServiceJSON, `,"podName"`)[0]+"}", 400)
	data := call(srv, "GET", forwardAPI+"/candidates?namespace=apps&name=forward-echo&uid=fixture-forward-service&port=80", "", "", true, false, 200)
	if !strings.Contains(string(data), `"uid":"fixture-forward-echo","port":8080`) {
		t.Fatal(string(data))
	}
	for _, payload := range []string{forwardPodJSON, forwardServiceJSON} {
		start := decode(post(payload, 202))
		if start.LocalPort != 0 || start.State != portforward.Starting {
			t.Fatalf("initial session %+v", start)
		}
		active := wait(start.ID, portforward.Ready)
		if active.LocalPort != uint16(poolPort) || active.Pod.Port != 8080 {
			t.Fatal(active)
		}
		post(forwardPodJSON, 409)
		other := strings.Replace(forwardAPI, "/fixture/", "/other/", 1) + "/sessions/" + start.ID
		call(srv, "DELETE", other, "", "http://localhost", true, true, 404)
		socket, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", active.LocalPort), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		_ = socket.SetDeadline(time.Now().Add(time.Second))
		if _, err = socket.Write([]byte("fixture port-forward")); err != nil {
			t.Fatal(err)
		}
		echo := make([]byte, len("fixture port-forward"))
		if _, err = io.ReadFull(socket, echo); err != nil || string(echo) != "fixture port-forward" {
			t.Fatalf("echo %q: %v", echo, err)
		}
		call(srv, "DELETE", forwardAPI+"/sessions/"+start.ID, "", "http://localhost", true, true, 204)
		wait(start.ID, portforward.Stopped)
		if _, err = socket.Read(make([]byte, 1)); err == nil {
			t.Fatal("local socket survived stop")
		}
		if l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", active.LocalPort)); err != nil {
			t.Fatal("lease released before listener closed", err)
		} else {
			_ = l.Close()
		}
		call(srv, "DELETE", forwardAPI+"/sessions/"+start.ID, "", "http://localhost", true, true, 204)
	}
	denied := decode(post(strings.ReplaceAll(forwardPodJSON, "forward-echo", "forward-denied"), 202))
	failed := wait(denied.ID, portforward.Failed)
	if failed.Reason != "KUBERNETES_FORBIDDEN" || failed.LocalPort != 0 {
		t.Fatal(failed)
	}
	// Losing the pinned Service backend closes an already-open TCP socket without admitting its replacement.
	lost := decode(post(forwardServiceJSON, 202))
	active := wait(lost.ID, portforward.Ready)
	address := fmt.Sprintf("127.0.0.1:%d", active.LocalPort)
	client, err := net.DialTimeout("tcp4", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(time.Second))
	if _, err = client.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(client, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	upstream.ReplacePortForwardFixturePod()
	failed = wait(lost.ID, portforward.Failed)
	if failed.Reason != "TARGET_CHANGED" || failed.LocalPort != 0 || failed.Pod.UID != "fixture-forward-echo" {
		t.Fatal(failed)
	}
	_ = client.SetDeadline(time.Now().Add(time.Second))
	if _, err = client.Read(make([]byte, 1)); err == nil {
		t.Fatal("socket survived target loss")
	} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatal("socket was still open", err)
	}
	if rebound, err := net.Listen("tcp4", address); err != nil {
		t.Fatal(err)
	} else {
		_ = rebound.Close()
	}
	if upstream.MutationCount() != 0 {
		t.Fatalf("fixture saw %d non-GET requests", upstream.MutationCount())
	}
}
