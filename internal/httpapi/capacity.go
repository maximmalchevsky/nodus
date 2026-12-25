package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) handleCapacity(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		if c.Query("namespace") != "" {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Capacity summary is cluster-wide and does not accept namespace")
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetCapacitySnapshot(ctx)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
