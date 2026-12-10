package httpapi

import (
	"context"
	"github.com/gofiber/fiber/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func genericTarget(c fiber.Ctx) kube.ResourceTarget {
	group := c.Params("group")
	if group == "_core" {
		group = ""
	}
	return kube.ResourceTarget{Group: group, Version: c.Params("version"), Resource: c.Params("resource")}
}
func (s *Server) genericRequest(c fiber.Ctx, action func(context.Context, *kube.K8sClient) error) error {
	c.Set("Cache-Control", "no-store")
	inst, ok := s.cfg.Registry.Get(c.Params("id"))
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(404, security.ErrCodeNotFound, "Cluster not found"))
	}
	ctx, cancel := context.WithCancel(c.Context())
	stop := context.AfterFunc(inst.Context(), cancel)
	defer stop()
	defer cancel()
	if err := action(ctx, inst.Client); err != nil {
		if apierrors.IsResourceExpired(err) {
			return security.SendAPIError(c, security.NewAPIError(410, security.ErrCodeResourceChanged, "Collection snapshot expired"))
		}
		return security.SendAPIError(c, security.SanitizeK8sError(err))
	}
	return nil
}
func (s *Server) handleDiscovery(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		out, err := client.Discover(ctx, c.Query("refresh") == "1")
		if err != nil {
			return err
		}
		return c.JSON(out)
	})
}
func (s *Server) handleGenericList(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		out, err := client.ListGeneric(ctx, genericTarget(c), c.Query("namespace"), c.Query("view"), c.Query("continue"))
		if err != nil {
			return err
		}
		return c.JSON(out)
	})
}
func (s *Server) handleGenericGet(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		out, err := client.GetGeneric(ctx, genericTarget(c), c.Params("namespace"), c.Params("name"))
		if err != nil {
			return err
		}
		return c.JSON(out)
	})
}
func (s *Server) handleGenericYAML(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		out, err := client.GetGenericYAML(ctx, genericTarget(c), c.Params("namespace"), c.Params("name"))
		if err != nil {
			return err
		}
		c.Set("Content-Type", "application/yaml")
		return c.Send(out)
	})
}
