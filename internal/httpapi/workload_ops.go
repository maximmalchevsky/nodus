package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

type workloadOpCommit struct {
	Intent    kube.WorkloadOpIntent `json:"intent"`
	PreviewID string                `json:"previewId"`
	Confirmed bool                  `json:"confirmed"`
	TypedName string                `json:"typedName"`
}

func (s *Server) workloadOpAction(commit bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		return s.resourceActionRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance, session string) error {
			var req workloadOpCommit
			if commit {
				if err := decodeResourceAction(c, &req); err != nil {
					return err
				}
				if err := req.Intent.Validate(); err != nil {
					return err
				}
				if !req.Confirmed || req.PreviewID == "" || req.TypedName == "" || req.TypedName != req.Intent.Name {
					return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Confirm the workload preview and enter the exact resource name")
				}
			} else {
				if err := decodeResourceAction(c, &req.Intent); err != nil {
					return err
				}
				if err := req.Intent.Validate(); err != nil {
					return err
				}
			}
			intent := req.Intent
			data, err := json.Marshal(intent)
			if err != nil {
				return err
			}
			binding := actionPreviewBinding{
				SessionID:         session,
				ClusterID:         inst.ID,
				ClusterGeneration: inst.Generation,
				ClusterDone:       inst.Context().Done(),
				Action:            "workload/" + intent.Action,
				Resource:          intent.Resource(),
				Namespace:         intent.Namespace,
				Name:              intent.Name,
				IntentHash:        sha256.Sum256(data),
			}
			if commit {
				if _, err := s.actionPreviews.consume(req.PreviewID, binding); err != nil {
					return security.NewAPIError(http.StatusConflict, "PREVIEW_INVALID", "Request a fresh preview")
				}
				if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
					return err
				}
				if err := inst.Client.CommitWorkloadOp(ctx, intent); err != nil {
					return err
				}
				return c.JSON(fiber.Map{"accepted": true})
			}
			summary, err := inst.Client.PreviewWorkloadOp(ctx, intent)
			if err != nil {
				return err
			}
			id, expires, err := s.actionPreviews.issue(binding, actionPreviewState{})
			if errors.Is(err, errActionPreviewCapacity) {
				return security.NewAPIError(http.StatusTooManyRequests, security.ErrCodeLimitExceeded, "Too many active previews")
			}
			if err != nil {
				return security.NewAPIError(http.StatusConflict, "PREVIEW_INVALID", "Request a fresh preview")
			}
			return c.JSON(fiber.Map{
				"previewId": id,
				"expiresAt": expires.UTC(),
				"before":    summary.Before,
				"after":     summary.After,
			})
		})
	}
}
