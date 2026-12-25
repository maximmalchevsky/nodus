package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func requireSingleQueryParam(c fiber.Ctx, name string) (string, error) {
	values := c.Request().URI().QueryArgs().PeekMulti(name)
	if len(values) != 1 || len(values[0]) == 0 {
		return "", security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Missing or duplicate query parameter")
	}
	return string(values[0]), nil
}

func isASCIIAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (s *Server) handlePolicyTrace(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		fromNS, err := requireSingleQueryParam(c, "fromNamespace")
		if err != nil || len(validation.IsDNS1123Label(fromNS)) != 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid fromNamespace is required")
		}
		fromPod, err := requireSingleQueryParam(c, "fromPod")
		if err != nil || len(validation.IsDNS1123Subdomain(fromPod)) != 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid fromPod is required")
		}
		toNS, err := requireSingleQueryParam(c, "toNamespace")
		if err != nil || len(validation.IsDNS1123Label(toNS)) != 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid toNamespace is required")
		}
		toPod, err := requireSingleQueryParam(c, "toPod")
		if err != nil || len(validation.IsDNS1123Subdomain(toPod)) != 0 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid toPod is required")
		}
		portStr, err := requireSingleQueryParam(c, "port")
		if err != nil || !isASCIIAllDigits(portStr) {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid TCP port (1-65535) is required")
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "A single valid TCP port (1-65535) is required")
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		snap, err := client.TraceNetworkPolicy(ctx, kube.PolicyTraceRequest{
			FromNamespace: fromNS,
			FromPod:       fromPod,
			ToNamespace:   toNS,
			ToPod:         toPod,
			Port:          port,
		})
		if err != nil {
			return err
		}
		return c.JSON(snap)
	})
}
