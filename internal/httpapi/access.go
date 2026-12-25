package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) handleAccess(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		values := c.Request().URI().QueryArgs().PeekMulti("namespace")
		if len(values) != 1 || len(values[0]) == 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid namespace is required")
		}
		ns := string(values[0])
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetAccessSnapshot(ctx, ns)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
