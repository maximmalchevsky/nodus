package app

import (
	"context"
	"strings"
	"testing"
)

func TestInvalidLokiServiceFailsStartup(t *testing.T) {
	for _, raw := range []string{
		"http://monitoring/loki:3100",
		"monitoring/loki",
		"monitoring/loki:0",
		"monitoring/loki:70000",
	} {
		t.Run(raw, func(t *testing.T) {
			a, err := NewApplication(context.Background(), Config{ListenAddr: "127.0.0.1:8080", LokiService: raw, DataDir: t.TempDir()})
			if a != nil || err == nil || !strings.Contains(err.Error(), "loki-service") {
				t.Fatalf("expected loki-service validation error for %q, got %v", raw, err)
			}
		})
	}
}
