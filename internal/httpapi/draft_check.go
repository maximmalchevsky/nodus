package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) handleDraftCheck(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if !s.cfg.SecurityGuard.IsOriginAllowed(c.Get("Origin")) {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Allowed Origin required", security.ErrorSourceNodus))
	}
	if _, ok := s.cfg.Registry.Get(c.Params("id")); !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}
	mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return security.SendAPIError(c, security.NewAPIError(http.StatusUnsupportedMediaType, security.ErrCodeInvalidRequest, "Expected application/json"))
	}
	body := c.Body()
	if len(body) > 2*kube.MaxActionManifestSize+16*1024 {
		return security.SendAPIError(c, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Draft check request is too large"))
	}
	var req struct {
		Resource  string `json:"resource"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		YAML      string `json:"yaml"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid draft check request"))
	}
	if _, err := kube.PrepareActionManifest(kube.WorkloadIntent{
		Action:    "edit",
		Resource:  req.Resource,
		Namespace: req.Namespace,
		Name:      req.Name,
	}, req.YAML); err != nil {
		return security.SendAPIError(c, err)
	}
	return c.JSON(fiber.Map{"valid": true})
}
