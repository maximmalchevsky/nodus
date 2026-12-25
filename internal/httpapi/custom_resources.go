package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func (s *Server) handleDefinition(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		def, err := client.CustomDefinition(ctx, c.Params("name"))
		if err != nil {
			return err
		}
		return c.JSON(def)
	})
}

type customCommit struct {
	Intent    kube.CustomIntent `json:"intent"`
	PreviewID string            `json:"previewId"`
	Confirmed bool              `json:"confirmed"`
	TypedName *string           `json:"typedName,omitempty"`
}

func (s *Server) customAction(commit bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		return s.resourceActionRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance, session string) error {
			t := genericTarget(c)
			var req customCommit
			if commit {
				if err := decodeResourceAction(c, &req); err != nil {
					return err
				}
				if !req.Confirmed || req.PreviewID == "" || (req.Intent.Action == "delete" && (req.TypedName == nil || *req.TypedName != req.Intent.Name)) {
					return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Confirm the preview and enter the exact name for deletion")
				}
			} else if err := decodeResourceAction(c, &req.Intent); err != nil {
				return err
			}
			i := req.Intent
			data, err := json.Marshal(struct {
				Target kube.ResourceTarget
				Intent kube.CustomIntent
			}{t, i})
			if err != nil {
				return err
			}
			binding := actionPreviewBinding{SessionID: session, ClusterID: inst.ID, ClusterGeneration: inst.Generation, ClusterDone: inst.Context().Done(),
				Action: "custom/" + i.Action, Resource: t.Resource, Namespace: i.Namespace, Name: i.Name, IntentHash: sha256.Sum256(data)}
			if commit {
				state, err := s.actionPreviews.consume(req.PreviewID, binding)
				if err != nil {
					return security.NewAPIError(409, "PREVIEW_INVALID", "Request a fresh preview")
				}
				if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
					return err
				}
				_, err = inst.Client.ApplyCustom(ctx, t, i, &kube.CustomChange{DefinitionUID: state.UID, DefinitionVersion: state.ResourceVersion})
				if err != nil {
					return err
				}
				return c.JSON(fiber.Map{"accepted": true})
			}
			change, err := inst.Client.ApplyCustom(ctx, t, i, nil)
			if err != nil {
				return err
			}
			id, expires, err := s.actionPreviews.issue(binding, actionPreviewState{UID: change.DefinitionUID, ResourceVersion: change.DefinitionVersion})
			if errors.Is(err, errActionPreviewCapacity) {
				return security.NewAPIError(429, security.ErrCodeLimitExceeded, "Too many active previews")
			}
			if err != nil {
				return security.NewAPIError(409, "PREVIEW_INVALID", "Request a fresh preview")
			}
			return c.JSON(fiber.Map{"previewId": id, "expiresAt": expires, "before": change.Before, "after": change.After})
		})
	}
}
