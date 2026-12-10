package app

import (
	"context"
	"fmt"
	"os"

	"nodus/internal/clusters"
	"nodus/internal/portforward"
)

func newPortForwardManager(cfg Config, registry *clusters.Registry) (*portforward.Manager, error) {
	if !cfg.EnablePortForward {
		return nil, nil
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			return nil, fmt.Errorf("port-forward is supported only in native mode")
		}
	}
	return portforward.New(cfg.PortForwardConfig, func(ctx context.Context, address string, attempt portforward.Attempt, ready func() bool) error {
		pin := attempt.Connection
		inst, ok := registry.Get(pin.ID)
		if !ok || inst.Generation != pin.Generation || inst.Context().Done() != pin.Context.Done() || inst.Context().Err() != nil {
			return portforward.ErrConnectionClosed
		}
		return inst.Client.RunPortForward(ctx, address, attempt, ready)
	})
}
