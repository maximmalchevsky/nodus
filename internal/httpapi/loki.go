package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
)

const maxLogSearchBodyBytes = 4096

func decodeLogSearchRequest(c fiber.Ctx) (kube.LogSearchRequest, error) {
	var req kube.LogSearchRequest
	mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return req, security.NewAPIError(http.StatusUnsupportedMediaType, security.ErrCodeInvalidRequest, "Expected application/json")
	}
	body := c.Body()
	if len(body) > maxLogSearchBodyBytes {
		return req, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Log search request is too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
		return req, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid log search request")
	}
	return req, nil
}

func (s *Server) handleLogSearch(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if s.loki == nil {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Loki log search is disabled", security.ErrorSourceNodus))
	}
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		req, err := decodeLogSearchRequest(c)
		if err != nil {
			return err
		}
		if _, err := req.Validate(); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		result, err := client.SearchLokiLogs(ctx, *s.loki, req)
		if err != nil {
			return err
		}
		return c.JSON(result)
	})
}
