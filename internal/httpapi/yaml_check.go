package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) handleYAMLCheck(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			return security.NewAPIError(http.StatusUnsupportedMediaType, security.ErrCodeInvalidRequest, "Expected application/json")
		}
		body := c.Body()
		if len(body) > 2*kube.MaxYAMLCheckSize+16*1024 {
			return security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "YAML check request is too large")
		}
		var req struct {
			YAML string `json:"yaml"`
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid YAML check request")
		}
		res, err := client.CheckYAMLManifest(ctx, req.YAML)
		if err != nil {
			return err
		}
		return c.JSON(res)
	})
}
