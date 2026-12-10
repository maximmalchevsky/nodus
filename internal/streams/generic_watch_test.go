package streams

import (
	"context"
	"encoding/json"
	"testing"

	"nodus/internal/kube"
)

func TestGenericWatchFullQueueSignalsScopedResync(t *testing.T) {
	s := &WSSession{ctx: context.Background(), outQueue: make(chan []byte, 1), controlQueue: make(chan []byte, 1)}
	target := &kube.ResourceTarget{Group: "recovery.test", Version: "v1", Resource: "expiring"}
	env := ServerEnvelope{Type: "resource-event", SubscriptionID: "generic", Generation: 7, ClusterID: "fixture", Resource: target.Resource, Target: target, Namespace: "apps", Payload: ResourceEventPayload{EventType: "MODIFIED"}}
	if !s.sendGenericWatchEvent(env) || s.sendGenericWatchEvent(env) {
		t.Fatal("expected first frame accepted and second frame rejected")
	}
	select {
	case raw := <-s.controlQueue:
		var signal struct {
			ServerEnvelope
			Payload ResyncRequiredPayload `json:"payload"`
		}
		if err := json.Unmarshal(raw, &signal); err != nil {
			t.Fatal(err)
		}
		if signal.Type != "resync-required" || signal.Payload.Reason != "overflow" || signal.Target == nil || *signal.Target != *target || signal.SubscriptionID != env.SubscriptionID || signal.Generation != env.Generation || signal.ClusterID != env.ClusterID || signal.Namespace != env.Namespace {
			t.Fatalf("unexpected control envelope: %s", raw)
		}
	default:
		t.Fatal("missing resync control envelope")
	}
	if len(s.outQueue) != 1 {
		t.Fatal("full queue should not lose the first frame")
	}
}
