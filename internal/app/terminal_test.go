package app

import (
	"context"
	"strings"
	"testing"
)

func TestTerminalRequiresLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8080", "[::]:8080", ":8080", "192.0.2.1:8080"} {
		t.Run(addr, func(t *testing.T) {
			a, err := NewApplication(context.Background(), Config{ListenAddr: addr, EnableExec: true, DataDir: t.TempDir()})
			if a != nil || err == nil || !strings.Contains(err.Error(), "loopback") {
				t.Fatalf("expected loopback guard, got %v", err)
			}
		})
	}
}
