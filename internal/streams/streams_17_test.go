package streams_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"nodus/internal/streams"
)

func TestWSWatchAll17CanonicalResources(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	kinds := []struct {
		resource  string
		namespace string
	}{
		{"nodes", ""},
		{"namespaces", ""},
		{"persistentvolumes", ""},
		{"pods", "apps"},
		{"events", "apps"},
		{"services", "apps"},
		{"configmaps", "apps"},
		{"secrets", "apps"},
		{"persistentvolumeclaims", "apps"},
		{"deployments", "apps"},
		{"replicasets", "apps"},
		{"statefulsets", "apps"},
		{"daemonsets", "kube-system"},
		{"jobs", "apps"},
		{"cronjobs", "apps"},
		{"ingresses", "apps"},
		{"networkpolicies", "apps"},
	}

	for i, k := range kinds {
		subID := fmt.Sprintf("sub-kind-%d", i)
		subMsg := streams.ClientMessage{
			Type:           "subscribe",
			SubscriptionID: subID,
			Generation:     1,
			Topic:          "resources",
			ClusterID:      "cluster-1",
			Resource:       k.resource,
			Namespace:      k.namespace,
		}
		if err := wsConn.WriteJSON(subMsg); err != nil {
			t.Fatalf("write subscribe %s: %v", k.resource, err)
		}

		// Read envelopes until we see subscribed and at least one resource-event for this subID
		seenSubscribed := false
		seenEvent := false

		for !seenSubscribed || !seenEvent {
			var env streams.ServerEnvelope
			_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if err := wsConn.ReadJSON(&env); err != nil {
				t.Fatalf("read envelope for %s: %v", k.resource, err)
			}
			if env.SubscriptionID == subID {
				if env.Type == "subscribed" {
					seenSubscribed = true
				} else if env.Type == "resource-event" {
					seenEvent = true
				}
			}
		}

		// Unsubscribe to stay well within MaxSubscriptions limit (8)
		unsubMsg := streams.ClientMessage{
			Type:           "unsubscribe",
			SubscriptionID: subID,
		}
		if err := wsConn.WriteJSON(unsubMsg); err != nil {
			t.Fatalf("write unsubscribe %s: %v", k.resource, err)
		}
	}
}

func TestWSSecretWatchRedaction(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	subMsg := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "sub-sec-watch",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "secrets",
		Namespace:      "apps",
	}
	if err := wsConn.WriteJSON(subMsg); err != nil {
		t.Fatal(err)
	}

	// 1. Read subscribed
	var envSub streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envSub); err != nil || envSub.Type != "subscribed" {
		t.Fatalf("expected subscribed, got %+v (err: %v)", envSub, err)
	}

	// 2. Read resource-event
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	messageType, data, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	_ = messageType
	rawStr := string(data)

	// Strict check: raw event JSON string must NOT contain any canary secret strings
	canaries := []string{
		"canary-plaintext-secret-token",
		"canary-last-applied-annotation-value",
		"canary-annotation-leak",
		"canary-db-password-string-data",
	}
	for _, c := range canaries {
		if strings.Contains(rawStr, c) {
			t.Fatalf("LEAK in WebSocket Secret watch event: found canary %q in payload: %s", c, rawStr)
		}
	}

	var envEvent struct {
		Type    string `json:"type"`
		Payload struct {
			EventType string `json:"eventType"`
			Object    struct {
				Kind     string   `json:"kind"`
				DataKeys []string `json:"dataKeys"`
				Redacted bool     `json:"redacted"`
				Metadata struct {
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
			} `json:"object"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(data, &envEvent); err != nil {
		t.Fatalf("unmarshal websocket envelope: %v", err)
	}
	if envEvent.Type != "resource-event" {
		t.Fatalf("expected resource-event, got %s", envEvent.Type)
	}
	secObj := envEvent.Payload.Object
	if secObj.Kind != "Secret" || !secObj.Redacted {
		t.Errorf("expected redacted Secret in WS event, got %+v", secObj)
	}
	if len(secObj.Metadata.Annotations) != 0 {
		t.Errorf("annotations must be stripped from WS Secret event, got %+v", secObj.Metadata.Annotations)
	}
	if len(secObj.DataKeys) != 3 {
		t.Errorf("expected 3 dataKeys in WS Secret event, got %v", secObj.DataKeys)
	}
}

func TestWSUnknownKindAndInvalidScopeRejected(t *testing.T) {
	_, sessions, wsURL, cleanup := setupTestWSServer(t)
	defer cleanup()

	sess := sessions.CreateSession()
	wsConn := connectWS(t, wsURL, sess.ID)
	defer wsConn.Close()

	// 1. Unknown kind: reject immediately with INVALID_REQUEST
	subUnknown := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "sub-bad-kind",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "foobars",
		Namespace:      "default",
	}
	if err := wsConn.WriteJSON(subUnknown); err != nil {
		t.Fatal(err)
	}
	var envUnknown streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envUnknown); err != nil {
		t.Fatal(err)
	}
	if envUnknown.Type != "error" || envUnknown.Error == nil || envUnknown.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST error for unknown kind, got: %+v", envUnknown)
	}

	// 2. Cluster-scoped resource with namespaced scope: reject immediately
	subInvalidScope := streams.ClientMessage{
		Type:           "subscribe",
		SubscriptionID: "sub-bad-scope",
		Generation:     1,
		Topic:          "resources",
		ClusterID:      "cluster-1",
		Resource:       "nodes",
		Namespace:      "apps",
	}
	if err := wsConn.WriteJSON(subInvalidScope); err != nil {
		t.Fatal(err)
	}
	var envScope streams.ServerEnvelope
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsConn.ReadJSON(&envScope); err != nil {
		t.Fatal(err)
	}
	if envScope.Type != "error" || envScope.Error == nil || envScope.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST error for invalid scope, got: %+v", envScope)
	}
}
