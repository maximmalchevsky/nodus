package app

import (
	"context"
	"strings"
	"testing"
)

func TestInvalidPrometheusServiceFailsStartup(t *testing.T) {
	for _, raw := range []string{
		"http://monitoring/prometheus:9090",
		"monitoring/prometheus",
		"monitoring/prometheus:0",
		"monitoring/prometheus:70000",
	} {
		t.Run(raw, func(t *testing.T) {
			a, err := NewApplication(context.Background(), Config{ListenAddr: "127.0.0.1:8080", PrometheusService: raw, DataDir: t.TempDir()})
			if a != nil || err == nil || !strings.Contains(err.Error(), "prometheus-service") {
				t.Fatalf("expected prometheus-service validation error for %q, got %v", raw, err)
			}
		})
	}
}
