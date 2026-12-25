package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) resourceMetrics(c fiber.Ctx, namespace string) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		sample, err := client.GetResourceMetrics(ctx, namespace, c.Params("name"), c.Query("uid"))
		if err != nil {
			return err
		}
		return c.JSON(sample)
	})
}
func (s *Server) handleNodeMetricsList(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		list, err := client.GetClusterMetricsList(ctx, "nodes", "")
		if err != nil {
			return err
		}
		return c.JSON(list)
	})
}
func (s *Server) handlePodMetricsList(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		list, err := client.GetClusterMetricsList(ctx, "pods", c.Query("namespace"))
		if err != nil {
			return err
		}
		return c.JSON(list)
	})
}
func (s *Server) handleNodeMetrics(c fiber.Ctx) error { return s.resourceMetrics(c, "") }
func (s *Server) handlePodMetrics(c fiber.Ctx) error {
	return s.resourceMetrics(c, c.Params("namespace"))
}
func (s *Server) resourceHistory(c fiber.Ctx, namespace string) error {
	c.Set("Cache-Control", "no-store")
	if s.prometheus == nil {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Prometheus history is disabled", security.ErrorSourceNodus))
	}
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		history, err := client.GetResourceHistory(ctx, *s.prometheus, namespace, c.Params("name"), c.Query("uid"), c.Query("range"))
		if err != nil {
			return err
		}
		return c.JSON(history)
	})
}
func (s *Server) handleNodeHistory(c fiber.Ctx) error { return s.resourceHistory(c, "") }
func (s *Server) handlePodHistory(c fiber.Ctx) error {
	return s.resourceHistory(c, c.Params("namespace"))
}
func (s *Server) handlePreviousLogs(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		raw := c.Query("tailLines", "500")
		if raw != "200" && raw != "500" && raw != "1000" {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Expected 200, 500 or 1000 lines")
		}
		lines, _ := strconv.ParseInt(raw, 10, 64)
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		buf, err := client.ReadPreviousLogs(ctx, c.Params("namespace"), c.Params("name"), c.Query("uid"), c.Query("container"), lines)
		if err != nil {
			return err
		}
		return c.JSON(buf)
	})
}
