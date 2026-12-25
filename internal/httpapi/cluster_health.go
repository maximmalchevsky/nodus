package httpapi

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
)

func (s *Server) handleHealthSummary(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		summary, err := client.GetHealthSummary(ctx)
		if err != nil {
			return err
		}
		return c.JSON(summary)
	})
}
