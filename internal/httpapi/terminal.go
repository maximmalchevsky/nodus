package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/fasthttp/websocket"
	fiberWebsocket "github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/remotecommand"

	"nodus/internal/kube"
	"nodus/internal/security"
)

// In addition to the shared /ws session and allowlist guards, require the
// browser to be on the exact origin serving the terminal.
func (s *Server) terminalOrigin(c fiber.Ctx) error {
	if c.Get("Origin") != c.Scheme()+"://"+string(c.Request().Header.Host()) {
		return security.NewAPIErrorWithSource(403, security.ErrCodeForbidden, "Same origin required", security.ErrorSourceNodus)
	}
	return c.Next()
}

type terminalStream struct {
	conn    *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	sizes   chan remotecommand.TerminalSize
	input   chan []byte
	pending []byte
	writeMu sync.Mutex
}

// Never block the browser reader behind a slow Kubernetes upgrade. It must
// keep reading close frames so disconnecting cancels the upstream request.
func (t *terminalStream) Read(p []byte) (int, error) {
	if len(t.pending) == 0 {
		select {
		case <-t.ctx.Done():
			return 0, io.EOF
		case t.pending = <-t.input:
		}
	}
	if t.ctx.Err() != nil {
		return 0, io.EOF
	}
	n := copy(p, t.pending)
	t.pending = t.pending[n:]
	return n, nil
}

func (t *terminalStream) Next() *remotecommand.TerminalSize {
	select {
	case <-t.ctx.Done():
		return nil
	case size := <-t.sizes:
		return &size
	}
}

func (t *terminalStream) Write(p []byte) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if err := t.ctx.Err(); err != nil {
		return 0, err
	}
	_ = t.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := t.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		t.cancel()
		return 0, err
	}
	return len(p), nil
}

func (t *terminalStream) readInput() {
	defer t.cancel()
	for {
		kind, data, err := t.conn.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if len(data) == 0 {
				continue
			}
			select {
			case t.input <- data:
			default:
				return
			}
			continue
		}
		var size remotecommand.TerminalSize
		if json.Unmarshal(data, &size) != nil || size.Width == 0 || size.Height == 0 || size.Width > 1024 || size.Height > 512 {
			return
		}
		// During a resize burst, only the last dimensions matter.
		select {
		case <-t.sizes:
		default:
		}
		t.sizes <- size
	}
}

func terminalClose(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
}

func (s *Server) handleTerminal(socket *fiberWebsocket.Conn) {
	conn := socket.Conn
	select {
	case s.terminalSlots <- struct{}{}:
		defer func() { <-s.terminalSlots }()
	default:
		terminalClose(conn, 1013, "busy")
		return
	}
	conn.SetReadLimit(32 * 1024)
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	var start struct {
		kube.TerminalTarget
		ClusterID string `json:"clusterId"`
		CSRF      string `json:"csrf"`
	}
	sessionID := socket.Cookies(security.SessionCookieName)
	kind, data, err := conn.ReadMessage()
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &start) != nil || !s.cfg.Sessions.ValidateCSRF(sessionID, start.CSRF) {
		terminalClose(conn, 1008, "session")
		return
	}
	session, ok := s.cfg.Sessions.GetSession(sessionID)
	if !ok {
		terminalClose(conn, 1008, "session")
		return
	}
	inst, ok := s.cfg.Registry.Get(start.ClusterID)
	if !ok {
		terminalClose(conn, 1008, "target")
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	expires := time.Now().Add(15 * time.Minute)
	if session.ExpiresAt.Before(expires) {
		expires = session.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(inst.Context(), expires)
	defer cancel()
	termHandle := s.registerTerminal(inst.ID, cancel)
	defer s.unregisterTerminal(inst.ID, termHandle)
	if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
		if isClusterProtectedErr(err) {
			terminalClose(conn, 1008, "protected")
		} else {
			terminalClose(conn, 1008, "forbidden")
		}
		return
	}
	if termHandle.revoked.Load() || ctx.Err() != nil {
		terminalClose(conn, 1008, "protected")
		return
	}
	stream := &terminalStream{
		conn: conn, ctx: ctx, cancel: cancel,
		sizes: make(chan remotecommand.TerminalSize, 1), input: make(chan []byte, 16),
	}
	go stream.readInput()
	err = inst.Client.OpenTerminal(ctx, start.TerminalTarget, remotecommand.StreamOptions{
		Stdin: stream, Stdout: stream, TerminalSizeQueue: stream,
	})
	switch {
	case termHandle.revoked.Load():
		terminalClose(conn, 1008, "protected")
	case ctx.Err() != nil:
		terminalClose(conn, 1000, "expired")
	case errors.Is(err, kube.ErrTerminalTarget) || apierrors.IsNotFound(err):
		terminalClose(conn, 1008, "target")
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		terminalClose(conn, 1008, "forbidden")
	case err != nil:
		terminalClose(conn, 1011, "exec")
	default:
		terminalClose(conn, 1000, "ended")
	}
}
