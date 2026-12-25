package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func singleRequiredQueryParam(c fiber.Ctx, key string) (string, bool) {
	values := c.Request().URI().QueryArgs().PeekMulti(key)
	if len(values) != 1 || len(values[0]) == 0 {
		return "", false
	}
	return string(values[0]), true
}

func singleOptionalQueryParam(c fiber.Ctx, key string) (string, bool) {
	values := c.Request().URI().QueryArgs().PeekMulti(key)
	if len(values) == 0 {
		return "", true
	}
	if len(values) != 1 || len(values[0]) == 0 {
		return "", false
	}
	return string(values[0]), true
}

func (s *Server) handleRBACExplorer(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ns, ok := singleRequiredQueryParam(c, "namespace")
		if !ok {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid namespace is required")
		}
		kind, ok := singleRequiredQueryParam(c, "kind")
		if !ok {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid subject kind is required")
		}
		name, ok := singleRequiredQueryParam(c, "name")
		if !ok {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid subject name is required")
		}
		subjectNS, ok := singleOptionalQueryParam(c, "subjectNamespace")
		if !ok {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "subjectNamespace must be a single non-empty DNS-1123 label")
		}

		query := kube.RBACExplorerQuery{
			Namespace:        ns,
			Kind:             kind,
			Name:             name,
			SubjectNamespace: subjectNS,
		}
		if _, err := kube.ValidateRBACExplorerQuery(query); err != nil {
			return err
		}

		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.GetRBACExplorerSnapshot(ctx, query)
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
