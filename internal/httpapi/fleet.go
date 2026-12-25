package httpapi

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
)

func (s *Server) handleFleet(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetFleetSnapshot(ctx)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}

func (s *Server) handleFleetDeployment(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		dep, err := client.GetFleetDeployment(ctx, c.Params("namespace"), c.Params("name"))
		if err != nil {
			return err
		}
		return c.JSON(dep)
	})
}
