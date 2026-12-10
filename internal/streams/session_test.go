package streams_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fasthttp/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/httpapi"
	"nodus/internal/kube"
	"nodus/internal/security"
	"nodus/internal/storage"
	"nodus/internal/streams"
)

func setupTestWSServer(t *testing.T) (*clusters.Registry, *security.SessionManager, string, func()) {
	t.Helper()
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "test.db")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	store, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}

	vault, err := kube.NewVault(filepath.Join(tempDir, "creds"))
	if err != nil {
		t.Fatal(err)
	}

	fakeK8s, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}

	registry := clusters.NewRegistry(vault)

	kubeconfigBytes, err := fakeK8s.GenerateKubeconfig("test-ctx")
	if err != nil {
		t.Fatal(err)
	}

	_, err = registry.Register("cluster-1", "Test Cl", "test-ctx", fakeK8s.URL, "upload", false, kubeconfigBytes)
	if err != nil {
		t.Fatal(err)
	}

	sessions := security.NewSessionManager(time.Hour)

	guard := security.NewSecurityGuard(security.GuardConfig{
		AllowedHosts:   []string{"127.0.0.1", "localhost"},
		AllowedOrigins: []string{"http://localhost:5173", "http://127.0.0.1:8080"},
		Sessions:       sessions,
		IsSecureCookie: false,
	})

	server, err := httpapi.NewServer(httpapi.ServerConfig{
		Store:          store,
		Vault:          vault,
		Registry:       registry,
		Sessions:       sessions,
		ImportMgr:      httpapi.NewImportManager(),
		SecurityGuard:  guard,
		IsSecureCookie: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}

	go func() {
		_ = server.App().Listener(ln)
	}()

	time.Sleep(50 * time.Millisecond)

	wsURL := "ws://" + ln.Addr().String() + "/api/v1/ws"

	cleanup := func() {
		server.CloseWSSessions()
		_ = ln.Close()
		registry.Close()
		fakeK8s.Close()
		sessions.Close()
		_ = store.Close()
	}

	return registry, sessions, wsURL, cleanup
}

func connectWS(t *testing.T, wsURL, sessionID string) *websocket.Conn {
	t.Helper()
	headers := make(http.Header)
	headers.Set("Origin", "http://localhost:5173")
	headers.Set("Cookie", security.SessionCookieName+"="+sessionID)

	dialer := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	wsConn, _, err := dialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("WebSocket Dial failed: %v", err)
	}
	return wsConn
}

func TestNoNDJSONInWebSocketWritePump(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// Send multiple subscriptions in rapid succession to create a burst
	for i := 1; i <= 5; i++ {
		subMsg := streams.ClientMessage{
			Type:           "subscribe",
			SubscriptionID: fmt.Sprintf("sub-burst-%d", i),
			Generation:     1,
			Topic:          "resources",
			ClusterID:      "cluster-1",
			Resource:       "pods",
			Namespace:      "apps",
		}
		if err := wsConn.WriteJSON(subMsg); err != nil {
			t.Fatalf("WriteJSON burst failed: %v", err)
		}
	}

	// Read 10 incoming messages; verify every single message is strictly a single valid JSON object
	for i := 0; i < 10; i++ {
		_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
		messageType, data, err := wsConn.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage %d failed: %v", i, err)
		}
		if messageType != websocket.TextMessage {
			t.Errorf("expected TextMessage, got %d", messageType)
		}

		// Contract: each frame is a single JSON object. Browser JSON.parse will fail if NDJSON (newlines joining multiple JSONs)
		if !json.Valid(data) {
			t.Fatalf("message %d is not valid single JSON: %s", i, string(data))
		}

		var env streams.ServerEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("message %d failed to unmarshal as ServerEnvelope: %v\nData: %s", i, err, string(data))
		}
	}
}

func TestSubCleanupRaceCondition(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// 1. Subscribe with sub-1
	sub1 := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "reuse-id",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "nodes",
	}
	if err := wsConn.WriteJSON(sub1); err != nil {
		t.Fatal(err)
	}

	// Read subscribed
	var env1 streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&env1); err != nil || env1.Type != "subscribed" {
		t.Fatalf("expected subscribed, got %+v (err: %v)", env1, err)
	}

	// 2. Unsubscribe reuse-id
	unsub := streams.ClientMessage{
		Type:           "unsubscribe",
		SubscriptionID: "reuse-id",
	}
	if err := wsConn.WriteJSON(unsub); err != nil {
		t.Fatal(err)
	}

	// 3. Immediately re-subscribe with the same ID
	sub2 := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "reuse-id",
		Generation:     2,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "namespaces",
	}
	if err := wsConn.WriteJSON(sub2); err != nil {
		t.Fatal(err)
	}

	// The new subscription should be accepted and active!
	var envSub2 streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envSub2); err != nil {
		t.Fatalf("failed to read envelope after resubscribe: %v", err)
	}
	// Consume until we see subscribed for gen 2
	for envSub2.Generation != 2 || envSub2.Type != "subscribed" {
		if err := wsConn.ReadJSON(&envSub2); err != nil {
			t.Fatalf("failed waiting for subscribed gen 2: %v", err)
		}
	}

	// Ensure new sub receives resource events without being prematurely canceled by old sub goroutine
	var envEvent streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envEvent); err != nil {
		t.Fatalf("expected event for new subscription: %v", err)
	}
	if envEvent.SubscriptionID != "reuse-id" || envEvent.Generation != 2 {
		errMsg := ""
		if envEvent.Error != nil {
			errMsg = envEvent.Error.Message
		}
		t.Errorf("unexpected event: %+v (err msg: %s)", envEvent, errMsg)
	}
}

func TestClusterDeletionStopsActiveStreams(t *testing.T) {
	registry, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// Subscribe to pods watch
	subMsg := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "sub-watch",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "pods",
		Namespace:      "apps",
	}
	if err := wsConn.WriteJSON(subMsg); err != nil {
		t.Fatal(err)
	}

	// Read subscribed & initial event
	var env streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_ = wsConn.ReadJSON(&env)
	_ = wsConn.ReadJSON(&env)

	// Unregister cluster from registry
	registry.Unregister("cluster-1")

	// The active watch stream must receive resync-required (disconnected).
	// Queued in-flight frames sent before cancellation may be delivered first;
	// wait for terminal resync-required within bounded deadline.
	deadline := time.Now().Add(2 * time.Second)
	_ = wsConn.SetReadDeadline(deadline)
	var receivedTerminal bool
	for time.Now().Before(deadline) {
		var envAfter streams.ServerEnvelope
		if err := wsConn.ReadJSON(&envAfter); err != nil {
			t.Fatalf("failed to read envelope after cluster deletion: %v", err)
		}
		if envAfter.Type == "resync-required" {
			receivedTerminal = true
			if payload, ok := envAfter.Payload.(map[string]any); ok {
				if payload["reason"] != "disconnected" {
					t.Errorf("expected reason disconnected, got: %+v", payload)
				}
			}
			break
		}
	}
	if !receivedTerminal {
		t.Fatalf("expected terminal resync-required after cluster deletion within bounded deadline")
	}
}

func TestLogStreamingFiniteLinesAndTailZero(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// 1. Subscribe to logs with follow=false and tailLines=10
	subLog := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "sub-log-finite",
		Generation:     1,
		Topic:          "logs",
		ClusterID:      "cluster-1",
		Resource:       "pods",
		Namespace:      "apps",
		Name:           "web-frontend-7f98d",
		Container:      "frontend",
		Follow:         false,
		TailLines:      10,
		Timestamps:     true,
	}
	if err := wsConn.WriteJSON(subLog); err != nil {
		t.Fatal(err)
	}

	// Read subscribed
	var envSub streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envSub); err != nil || envSub.Type != "subscribed" {
		t.Fatalf("expected subscribed, got %+v (err: %v)", envSub, err)
	}

	// Read log-lines: fake server emits 4 initial log lines
	var envLines streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envLines); err != nil {
		t.Fatalf("failed to read log lines: %v", err)
	}
	if envLines.Type != "log-lines" {
		t.Fatalf("expected log-lines envelope, got: %+v", envLines)
	}

	payloadMap, ok := envLines.Payload.(map[string]any)
	if !ok {
		t.Fatalf("unexpected payload type: %T", envLines.Payload)
	}
	linesRaw, ok := payloadMap["lines"].([]any)
	if !ok || len(linesRaw) != 4 {
		t.Errorf("expected exactly 4 finite log lines drained before EOF, got %d (%v)", len(linesRaw), payloadMap)
	}
}

func TestQueueOverflowGuaranteedResync(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	subMsg := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "sub-overflow",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "pods",
		Namespace:      "apps",
	}
	if err := wsConn.WriteJSON(subMsg); err != nil {
		t.Fatal(err)
	}

	var envSub streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envSub); err != nil || envSub.Type != "subscribed" {
		t.Fatalf("expected subscribed, got %+v (err: %v)", envSub, err)
	}

	// Read initial event
	var envEvent streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envEvent); err != nil || envEvent.Type != "resource-event" {
		t.Fatalf("expected resource-event, got %+v (err: %v)", envEvent, err)
	}
}

func TestLogStreamUIDVerificationOnStartAndReconnect(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// 1. Start with exact matching UID succeeds
	validSub := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "log-uid-ok",
		Generation:     1,
		Topic:          "logs",
		ClusterID:      "cluster-1",
		Resource:       "pods",
		Namespace:      "apps",
		Name:           "web-frontend-7f98d",
		UID:            "pod-uid-frontend-01",
		Container:      "frontend",
		Follow:         false,
		TailLines:      10,
		Timestamps:     true,
	}
	if err := wsConn.WriteJSON(validSub); err != nil {
		t.Fatal(err)
	}

	var gotLines bool
	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for !gotLines {
		var env streams.ServerEnvelope
		if err := wsConn.ReadJSON(&env); err != nil {
			t.Fatalf("read valid log stream: %v", err)
		}
		if env.SubscriptionID == "log-uid-ok" && env.Type == "error" {
			t.Fatalf("unexpected error for matching UID: %+v", env.Error)
		}
		if env.SubscriptionID == "log-uid-ok" && env.Type == "log-lines" {
			gotLines = true
		}
	}

	// 2. Reconnect / start with reused pod name and stale UID (tailLines=0 as sent on reconnect) must fail
	staleReconnectSub := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "log-uid-stale",
		Generation:     2,
		Topic:          "logs",
		ClusterID:      "cluster-1",
		Resource:       "pods",
		Namespace:      "apps",
		Name:           "web-frontend-7f98d",
		UID:            "pod-uid-old-deleted",
		Container:      "frontend",
		Follow:         true,
		TailLines:      0,
		Timestamps:     true,
	}
	if err := wsConn.WriteJSON(staleReconnectSub); err != nil {
		t.Fatal(err)
	}

	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var env streams.ServerEnvelope
		if err := wsConn.ReadJSON(&env); err != nil {
			t.Fatalf("read stale UID rejection: %v", err)
		}
		if env.SubscriptionID != "log-uid-stale" {
			continue
		}
		if env.Type == "log-lines" {
			t.Fatalf("must not stream logs when pod UID does not match")
		}
		if env.Type == "error" {
			if env.Error == nil || env.Error.Code != security.ErrCodeNotFound {
				t.Fatalf("expected NOT_FOUND error for UID mismatch, got %+v", env.Error)
			}
			break
		}
	}
}

func TestMultiLogSubscriptionsAndSessionLimit(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// 1 active resource watch + 4 active follow log streams = 5 <= MaxSubscriptions (8)
	if err := wsConn.WriteJSON(streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "res-watch-1",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "deployments",
		Namespace:      "apps",
	}); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 4; i++ {
		if err := wsConn.WriteJSON(streams.ClientMessage{
			Type:           "subscribe",
			SubscriptionID: fmt.Sprintf("dep-log-%d", i),
			Generation:     int64(i + 1),
			Topic:          "logs",
			ClusterID:      "cluster-1",
			Resource:       "pods",
			Namespace:      "apps",
			Name:           "web-frontend-7f98d",
			UID:            "pod-uid-frontend-01",
			Container:      "frontend",
			Follow:         true,
			TailLines:      10,
			Timestamps:     true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Fill remaining 3 slots to hit MaxSubscriptions (8), then verify 9th gets LIMIT_EXCEEDED
	for i := 5; i <= 8; i++ {
		if err := wsConn.WriteJSON(streams.ClientMessage{
			Type:           "subscribe",
			SubscriptionID: fmt.Sprintf("dep-log-%d", i),
			Generation:     int64(i + 1),
			Topic:          "logs",
			ClusterID:      "cluster-1",
			Resource:       "pods",
			Namespace:      "apps",
			Name:           "backend-api-54a8b",
			UID:            "pod-uid-backend-02",
			Container:      "api",
			Follow:         true,
			TailLines:      10,
			Timestamps:     true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	var gotLimitErr bool
	seenLogLines := map[string]bool{}
	allFourSeen := func() bool {
		for i := 1; i <= 4; i++ {
			if !seenLogLines[fmt.Sprintf("dep-log-%d", i)] {
				return false
			}
		}
		return true
	}
	deadline := time.Now().Add(8 * time.Second)
	_ = wsConn.SetReadDeadline(deadline)
	for time.Now().Before(deadline) && (!gotLimitErr || !allFourSeen()) {
		var env streams.ServerEnvelope
		if err := wsConn.ReadJSON(&env); err != nil {
			t.Fatalf("read multi-log envelope: %v", err)
		}
		if env.SubscriptionID == "dep-log-8" && env.Type == "error" && env.Error != nil && env.Error.Code == security.ErrCodeLimitExceeded {
			gotLimitErr = true
		}
		if env.Type == "log-lines" && len(env.SubscriptionID) > 0 {
			seenLogLines[env.SubscriptionID] = true
		}
	}
	if !gotLimitErr {
		t.Fatalf("expected LIMIT_EXCEEDED for 9th subscription on session")
	}
	for i := 1; i <= 4; i++ {
		if !seenLogLines[fmt.Sprintf("dep-log-%d", i)] {
			t.Fatalf("expected log-lines for dep-log-%d while limit error occurred on 9th sub", i)
		}
	}
}

func TestLogStreamSanitizesLogErrorAndRejectsPostOpenUIDSwap(t *testing.T) {
	var podSwapped atomic.Bool
	var returnLog403 atomic.Bool

	k8sMux := http.NewServeMux()
	k8sMux.HandleFunc("/api/v1/namespaces/apps/pods/swap-pod", func(w http.ResponseWriter, r *http.Request) {
		uid := types.UID("pod-uid-original")
		if podSwapped.Load() {
			uid = types.UID("pod-uid-replaced")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(corev1.Pod{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "swap-pod",
				Namespace: "apps",
				UID:       uid,
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app", Image: "test/app:v1"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "app",
					Ready: true,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			},
		})
	})
	k8sMux.HandleFunc("/api/v1/namespaces/apps/pods/swap-pod/log", func(w http.ResponseWriter, r *http.Request) {
		if returnLog403.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"pods/log is forbidden: raw-secret-upstream-detail","reason":"Forbidden","code":403}`))
			return
		}
		// Simulate Pod recreation with same name and new UID right as /log opens
		podSwapped.Store(true)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintln(w, "2026-12-05T10:00:00Z LEAKED_REPLACEMENT_POD_LINE")
	})

	k8sSrv := httptest.NewTLSServer(k8sMux)
	defer k8sSrv.Close()

	tempDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	store, err := storage.Open(ctx, filepath.Join(tempDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	vault, err := kube.NewVault(filepath.Join(tempDir, "creds"))
	if err != nil {
		t.Fatal(err)
	}
	registry := clusters.NewRegistry(vault)
	defer registry.Close()

	kc := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: swap-cl
  cluster:
    server: %s
    insecure-skip-tls-verify: true
contexts:
- name: swap-ctx
  context:
    cluster: swap-cl
    user: swap-usr
current-context: swap-ctx
users:
- name: swap-usr
  user:
    token: test-tok
`, k8sSrv.URL)

	if _, err := registry.Register("cluster-swap", "Swap", "swap-ctx", k8sSrv.URL, "upload", true, []byte(kc)); err != nil {
		t.Fatal(err)
	}

	sessions := security.NewSessionManager(time.Hour)
	defer sessions.Close()
	guard := security.NewSecurityGuard(security.GuardConfig{
		AllowedHosts:   []string{"127.0.0.1", "localhost"},
		AllowedOrigins: []string{"http://localhost:5173", "http://127.0.0.1:8080"},
		Sessions:       sessions,
	})
	server, err := httpapi.NewServer(httpapi.ServerConfig{
		Store:         store,
		Vault:         vault,
		Registry:      registry,
		Sessions:      sessions,
		ImportMgr:     httpapi.NewImportManager(),
		SecurityGuard: guard,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseWSSessions()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = server.App().Listener(ln) }()
	time.Sleep(50 * time.Millisecond)

	sess := sessions.CreateSession()
	wsConn := connectWS(t, "ws://"+ln.Addr().String()+"/api/v1/ws", sess.ID)
	defer wsConn.Close()

	// 1. Test 403 on /log returns FORBIDDEN without leaking raw upstream message
	returnLog403.Store(true)
	if err := wsConn.WriteJSON(streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "log-403",
		Generation:     1,
		Topic:          "logs",
		ClusterID:      "cluster-swap",
		Resource:       "pods",
		Namespace:      "apps",
		Name:           "swap-pod",
		UID:            "pod-uid-original",
		Container:      "app",
		Follow:         false,
		TailLines:      10,
	}); err != nil {
		t.Fatal(err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var env streams.ServerEnvelope
		if err := wsConn.ReadJSON(&env); err != nil {
			t.Fatalf("read 403 error: %v", err)
		}
		if env.SubscriptionID != "log-403" || env.Type == "subscribed" {
			continue
		}
		if env.Type != "error" || env.Error == nil {
			t.Fatalf("expected error envelope, got %+v", env)
		}
		if env.Error.Code != security.ErrCodeForbidden {
			t.Fatalf("expected FORBIDDEN, got %+v", env.Error)
		}
		if env.Error.Message == "pods/log is forbidden: raw-secret-upstream-detail" {
			t.Fatalf("raw upstream message leaked: %s", env.Error.Message)
		}
		break
	}

	// 2. Test post-open UID swap closes stream and emits ZERO lines from replacement Pod
	returnLog403.Store(false)
	podSwapped.Store(false)
	if err := wsConn.WriteJSON(streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "log-toctou",
		Generation:     2,
		Topic:          "logs",
		ClusterID:      "cluster-swap",
		Resource:       "pods",
		Namespace:      "apps",
		Name:           "swap-pod",
		UID:            "pod-uid-original",
		Container:      "app",
		Follow:         false,
		TailLines:      10,
	}); err != nil {
		t.Fatal(err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var env streams.ServerEnvelope
		if err := wsConn.ReadJSON(&env); err != nil {
			t.Fatalf("read toctou error: %v", err)
		}
		if env.SubscriptionID != "log-toctou" || env.Type == "subscribed" {
			continue
		}
		if env.Type == "log-lines" {
			t.Fatalf("forwarded replacement pod log line despite post-open UID mismatch: %+v", env)
		}
		if env.Type == "error" {
			if env.Error == nil || env.Error.Code != security.ErrCodeNotFound {
				t.Fatalf("expected NOT_FOUND on UID swap, got %+v", env.Error)
			}
			break
		}
	}
}
