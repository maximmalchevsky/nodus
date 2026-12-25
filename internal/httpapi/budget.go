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

func requireSingleNamespace(c fiber.Ctx) (string, error) {
	values := c.Request().URI().QueryArgs().PeekMulti("namespace")
	if len(values) != 1 || len(values[0]) == 0 {
		return "", security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid namespace is required")
	}
	ns := string(values[0])
	if len(validation.IsDNS1123Label(ns)) != 0 {
		return "", security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid namespace is required")
	}
	return ns, nil
}

func (s *Server) handleBudget(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ns, err := requireSingleNamespace(c)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetBudgetSnapshot(ctx, ns)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
