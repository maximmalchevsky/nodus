package kube

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/apimachinery/pkg/util/portforward"
	"k8s.io/client-go/rest"
	clientforward "k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"
	leases "nodus/internal/portforward"
)

const portForwardHandshakeTimeout = 8 * time.Second

type forwardResponse struct {
	status int
	header http.Header
}

func forwardHasToken(values []string, token string) bool {
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func (r forwardResponse) allowsSPDY() bool {
	switch r.status {
	case http.StatusMethodNotAllowed:
		allow := r.header.Values("Allow")
		return forwardHasToken(allow, "POST") && !forwardHasToken(allow, "GET")
	case http.StatusUpgradeRequired:
		return forwardHasToken(r.header.Values("Upgrade"), "SPDY/3.1")
	default:
		return false
	}
}

func (r forwardResponse) failure() error {
	switch r.status {
	case http.StatusUnauthorized:
		return leases.ErrUnauthorized
	case http.StatusForbidden:
		return leases.ErrForbidden
	default:
		return leases.ErrUpgrade
	}
}

func forwardUpgradeURL(host string, pod leases.Pod) (*url.URL, error) {
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !validPortForwardTarget(leases.Target{Resource: "pods", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID, Port: pod.Port}) {
		return nil, leases.ErrInvalidTarget
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/namespaces/" + pod.Namespace + "/pods/" + pod.Name + "/portforward"
	u.RawPath = ""
	return u, nil
}

type forwardRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn forwardRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

// forwardWire can abort a blocked upstream read or write without waiting for a
// graceful SPDY or WebSocket close.
type forwardWire struct {
	streams httpstream.Connection
	raw     net.Conn
}

func (w *forwardWire) close() { _ = w.raw.Close(); _ = w.streams.Close() }

func forwardWebSocket(ctx context.Context, cfg *rest.Config, target *url.URL) (*forwardWire, forwardResponse) {
	tlsConfig, err := rest.TLSConfigFor(cfg)
	if err != nil {
		return nil, forwardResponse{}
	}
	var conn *websocket.Conn
	var raw net.Conn
	stop := func() bool { return true }
	defer func() {
		if !stop() && raw != nil {
			_ = raw.Close()
		}
	}()
	dialer := websocket.Dialer{TLSClientConfig: tlsConfig, Proxy: cfg.Proxy, HandshakeTimeout: portForwardHandshakeTimeout, Subprotocols: []string{portforward.WebsocketsSPDYTunnelingPortForwardV1}, NetDialContext: func(_ context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		socket, err := d.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		raw = socket
		stop = context.AfterFunc(ctx, func() { _ = socket.Close() })
		return socket, nil
	}}
	auth, err := rest.HTTPWrappersForConfig(cfg, forwardRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := *req.URL
		if u.Scheme == "https" {
			u.Scheme = "wss"
		} else {
			u.Scheme = "ws"
		}
		var response *http.Response
		var err error
		conn, response, err = dialer.DialContext(req.Context(), u.String(), req.Header)
		// Rest wrappers are invoked directly, not via an HTTP client. No redirects.
		return response, err
	}))
	if err != nil {
		return nil, forwardResponse{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, forwardResponse{}
	}
	resp, err := auth.RoundTrip(req)
	result := forwardResponse{}
	if resp != nil {
		result = forwardResponse{status: resp.StatusCode, header: resp.Header}
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	if err != nil || conn == nil {
		return nil, result
	}
	if ctx.Err() != nil || conn.Subprotocol() != portforward.WebsocketsSPDYTunnelingPortForwardV1 {
		_ = conn.Close()
		return nil, result
	}
	streams, err := spdy.NewClientConnectionWithPings(clientforward.NewTunnelingConnection("nodus", conn), 5*time.Second)
	if err != nil {
		_ = conn.Close()
		return nil, result
	}
	return &forwardWire{streams: streams, raw: conn.UnderlyingConn()}, result
}

// HTTP Transport owns the handshake's cancellation and keeps buffered bytes in
// the upgrade body. The traced socket supplies addresses and deadline methods.
type forwardUpgradeConn struct {
	net.Conn
	body io.ReadWriteCloser
}

func (c forwardUpgradeConn) Read(p []byte) (int, error)  { return c.body.Read(p) }
func (c forwardUpgradeConn) Write(p []byte) (int, error) { return c.body.Write(p) }
func (c forwardUpgradeConn) Close() error                { return c.body.Close() }

func forwardSPDY(ctx context.Context, cfg *rest.Config, target *url.URL) (*forwardWire, forwardResponse) {
	tlsConfig, err := rest.TLSConfigFor(cfg)
	if err != nil {
		return nil, forwardResponse{}
	}
	if tlsConfig != nil {
		tlsConfig = tlsConfig.Clone()
		tlsConfig.NextProtos = []string{"http/1.1"}
	}
	transport := &http.Transport{Proxy: cfg.Proxy, TLSClientConfig: tlsConfig, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}, TLSHandshakeTimeout: portForwardHandshakeTimeout, ResponseHeaderTimeout: portForwardHandshakeTimeout}
	defer transport.CloseIdleConnections()
	auth, err := rest.HTTPWrappersForConfig(cfg, transport)
	if err != nil {
		return nil, forwardResponse{}
	}
	acquired := make(chan net.Conn, 1)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		select {
		case acquired <- info.Conn:
		default:
		}
	}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), nil)
	if err != nil {
		return nil, forwardResponse{}
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "SPDY/3.1")
	req.Header.Set(httpstream.HeaderProtocolVersion, portforward.PortForwardV1Name)
	resp, err := auth.RoundTrip(req)
	if err != nil {
		return nil, forwardResponse{}
	}
	result := forwardResponse{status: resp.StatusCode, header: resp.Header}
	body, ok := resp.Body.(io.ReadWriteCloser)
	if resp.StatusCode != http.StatusSwitchingProtocols || !ok || !forwardHasToken(resp.Header.Values("Connection"), "upgrade") || !forwardHasToken(resp.Header.Values("Upgrade"), "SPDY/3.1") || resp.Header.Get(httpstream.HeaderProtocolVersion) != portforward.PortForwardV1Name {
		_ = resp.Body.Close()
		return nil, result
	}
	var raw net.Conn
	select {
	case raw = <-acquired:
	default:
		_ = body.Close()
		return nil, result
	}
	stream, err := spdy.NewClientConnectionWithPings(forwardUpgradeConn{Conn: raw, body: body}, 5*time.Second)
	if err != nil {
		_ = body.Close()
		return nil, result
	}
	return &forwardWire{streams: stream, raw: raw}, result
}

func (c *K8sClient) openPortForward(ctx context.Context, pod leases.Pod, verify func(context.Context) error) (*forwardWire, error) {
	target, err := forwardUpgradeURL(c.restConfig.Host, pod)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, portForwardHandshakeTimeout)
	defer cancel()
	wire, response := forwardWebSocket(ctx, c.restConfig, target)
	if ctx.Err() != nil {
		if wire != nil {
			wire.close()
		}
		return nil, ctx.Err()
	}
	if wire != nil {
		return wire, nil
	}
	if !response.allowsSPDY() {
		return nil, response.failure()
	}
	if err := verify(ctx); err != nil {
		return nil, err
	}
	wire, response = forwardSPDY(ctx, c.restConfig, target)
	if ctx.Err() != nil {
		if wire != nil {
			wire.close()
		}
		return nil, ctx.Err()
	}
	if wire == nil {
		return nil, response.failure()
	}
	return wire, nil
}
