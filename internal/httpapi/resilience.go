package httpapi

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
)

func (s *Server) handleResilience(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ns, err := requireSingleNamespace(c)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetResilienceSnapshot(ctx, ns)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
