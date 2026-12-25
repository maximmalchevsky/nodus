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

func (s *Server) handleGitOps(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		result, err := client.GitOps(ctx, c.Query("namespace", "*"), c.Query("refresh") == "1", s.cfg.EnableResourceActions)
		if err != nil {
			return err
		}
		return c.JSON(result)
	})
}

type gitOpsCommit struct {
	Intent    kube.GitOpsIntent `json:"intent"`
	PreviewID string            `json:"previewId"`
	TypedName string            `json:"typedName"`
	Confirmed bool              `json:"confirmed"`
}

func (s *Server) gitOpsAction(commit bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		return s.resourceActionRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance, session string) error {
			var req gitOpsCommit
			if commit {
				if err := decodeResourceAction(c, &req); err != nil {
					return err
				}
				if !req.Confirmed || req.TypedName == "" || req.TypedName != req.Intent.Name || req.PreviewID == "" {
					return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Confirm the GitOps preview and enter the exact resource name")
				}
			} else if err := decodeResourceAction(c, &req.Intent); err != nil {
				return err
			}
			i := req.Intent
			data, err := json.Marshal(i)
			if err != nil {
				return err
			}
			binding := actionPreviewBinding{SessionID: session, ClusterID: inst.ID, ClusterGeneration: inst.Generation, ClusterDone: inst.Context().Done(),
				Action: "gitops/" + i.Action, Resource: i.Resource, Namespace: i.Namespace, Name: i.Name, IntentHash: sha256.Sum256(data)}
			var stamp string
			if commit {
				state, err := s.actionPreviews.consume(req.PreviewID, binding)
				if err != nil {
					return security.NewAPIError(409, "PREVIEW_INVALID", "Request a fresh preview")
				}
				stamp = state.GitOpsRequestTime
			}
			if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
				return err
			}
			change, err := inst.Client.ApplyGitOps(ctx, i, !commit, stamp)
			if err != nil {
				return err
			}
			if commit {
				return c.JSON(fiber.Map{"accepted": true})
			}
			id, expires, err := s.actionPreviews.issue(binding, actionPreviewState{GitOpsRequestTime: change.RequestTime})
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
