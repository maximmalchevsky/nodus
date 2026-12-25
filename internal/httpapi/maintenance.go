package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) handleMaintenance(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		values := c.Request().URI().QueryArgs().PeekMulti("node")
		if len(values) != 1 || len(values[0]) == 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid node name is required")
		}
		node := string(values[0])
		if len(validation.IsDNS1123Subdomain(node)) != 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid node name is required")
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetMaintenanceSnapshot(ctx, node)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
