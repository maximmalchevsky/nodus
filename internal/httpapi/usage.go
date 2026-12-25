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

func (s *Server) handleUsage(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ns, err := requireSingleNamespace(c)
		if err != nil {
			return err
		}
		args := c.Request().URI().QueryArgs()
		kindVals := args.PeekMulti("kind")
		if len(kindVals) != 1 || len(kindVals[0]) == 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid kind is required")
		}
		kind := string(kindVals[0])
		if kind != kube.UsageKindConfigMaps && kind != kube.UsageKindSecrets && kind != kube.UsageKindPVCs {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Unsupported usage kind")
		}
		nameVals := args.PeekMulti("name")
		if len(nameVals) != 1 || len(nameVals[0]) == 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid target name is required")
		}
		name := string(nameVals[0])
		if len(validation.IsDNS1123Subdomain(name)) != 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid target name is required")
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetUsageSnapshot(ctx, ns, kind, name)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
