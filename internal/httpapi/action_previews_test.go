package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nodus/internal/security"
)

func testActionBinding() actionPreviewBinding {
	return actionPreviewBinding{
		SessionID: "local-session", ClusterID: "fake-cluster", ClusterGeneration: 1,
		ClusterDone: make(chan struct{}), Action: "restart", Resource: "deployments",
		Namespace: "apps", Name: "example", IntentHash: sha256.Sum256([]byte("synthetic intent")),
	}
}

func TestActionPreviewExactBinding(t *testing.T) {
	store := newActionPreviewStore()
	binding := testActionBinding()
	state := actionPreviewState{UID: "synthetic-uid", ResourceVersion: "opaque-rv", RestartAnnotation: "test-marker"}
	id, expires, err := store.issue(binding, state)
	if err != nil || id == "" || expires.IsZero() {
		t.Fatalf("issue: %v", err)
	}
	for _, change := range []struct {
		name   string
		update func(*actionPreviewBinding)
	}{
		{"session", func(b *actionPreviewBinding) { b.SessionID = "other-session" }},
		{"cluster", func(b *actionPreviewBinding) { b.ClusterID = "other-cluster" }},
		{"generation", func(b *actionPreviewBinding) { b.ClusterGeneration++ }},
		{"cluster instance", func(b *actionPreviewBinding) { b.ClusterDone = make(chan struct{}) }},
		{"action", func(b *actionPreviewBinding) { b.Action = "scale" }},
		{"resource", func(b *actionPreviewBinding) { b.Resource = "statefulsets" }},
		{"namespace", func(b *actionPreviewBinding) { b.Namespace = "other" }},
		{"name", func(b *actionPreviewBinding) { b.Name = "other" }},
		{"intent", func(b *actionPreviewBinding) { b.IntentHash = sha256.Sum256([]byte("other")) }},
	} {
		t.Run(change.name, func(t *testing.T) {
			other := binding
			change.update(&other)
			if _, err := store.consume(id, other); !errors.Is(err, errActionPreviewInvalid) {
				t.Fatalf("changed binding accepted: %v", err)
			}
		})
	}
	if got, err := store.consume(id, binding); err != nil || got != state {
		t.Fatalf("original binding did not retrieve original state: %v", err)
	}
	if _, err := store.consume(id, binding); !errors.Is(err, errActionPreviewInvalid) {
		t.Fatal("consumed preview was reused")
	}
}

func TestActionPreviewExpiryAndConnectionCancellation(t *testing.T) {
	t.Run("expiry includes the deadline", func(t *testing.T) {
		store := newActionPreviewStore()
		now := time.Unix(0, 0)
		store.now = func() time.Time { return now }
		binding := testActionBinding()
		id, expires, err := store.issue(binding, actionPreviewState{})
		if err != nil {
			t.Fatal(err)
		}
		if expires != now.Add(actionPreviewTTL) {
			t.Fatal("wrong TTL")
		}
		now = expires
		if _, err := store.consume(id, binding); !errors.Is(err, errActionPreviewInvalid) {
			t.Fatal("expired preview accepted")
		}
		if len(store.entries) != 0 {
			t.Fatal("expired entry was not pruned")
		}
	})
	t.Run("canceled connection", func(t *testing.T) {
		store := newActionPreviewStore()
		binding := testActionBinding()
		done := make(chan struct{})
		binding.ClusterDone = done
		id, _, err := store.issue(binding, actionPreviewState{})
		if err != nil {
			t.Fatal(err)
		}
		close(done)
		if _, err := store.consume(id, binding); !errors.Is(err, errActionPreviewInvalid) {
			t.Fatal("canceled connection accepted")
		}
		if _, _, err := store.issue(binding, actionPreviewState{}); !errors.Is(err, errActionPreviewInvalid) {
			t.Fatal("issued preview on canceled connection")
		}
	})
}

func TestActionPreviewCapacityAndConcurrency(t *testing.T) {
	store := newActionPreviewStore()
	binding := testActionBinding()
	var last string
	for range actionPreviewLimit {
		var err error
		last, _, err = store.issue(binding, actionPreviewState{})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.issue(binding, actionPreviewState{}); !errors.Is(err, errActionPreviewCapacity) {
		t.Fatalf("unexpected capacity result: %v", err)
	}
	var won atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			if _, err := store.consume(last, binding); err == nil {
				won.Add(1)
			} else if !errors.Is(err, errActionPreviewInvalid) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if won.Load() != 1 {
		t.Fatalf("got %d consumers, want one", won.Load())
	}
	if _, _, err := store.issue(binding, actionPreviewState{}); err != nil {
		t.Fatalf("consumed slot not reused: %v", err)
	}
}

func TestResourceActionsCapabilityIsOptInAndNotCacheable(t *testing.T) {
	for _, mode := range []struct {
		name    string
		enabled bool
	}{{"default", false}, {"opt-in", true}} {
		t.Run(mode.name, func(t *testing.T) {
			guard := security.NewSecurityGuard(security.GuardConfig{AllowedHosts: []string{"localhost"}})
			s, err := NewServer(ServerConfig{SecurityGuard: guard, EnableResourceActions: mode.enabled})
			if err != nil {
				t.Fatal(err)
			}
			if (s.actionPreviews != nil) != mode.enabled {
				t.Fatal("preview store should exist only with opt-in")
			}
			resp, err := s.App().Test(httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/capabilities", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var got map[string]bool
			if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(resp.Body).Decode(&got) != nil || len(got) != 2 || got["resourceActions"] != mode.enabled || got["portForward"] {
				t.Fatalf("unexpected response: status=%d cache=%q body=%v", resp.StatusCode, resp.Header.Get("Cache-Control"), got)
			}
		})
	}
}
