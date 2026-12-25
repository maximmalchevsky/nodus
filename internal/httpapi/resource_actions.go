package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

type actionTarget struct {
	ClusterID string `json:"clusterId"`
	Resource  string `json:"resource"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type resourceActionIntent struct {
	kube.WorkloadIntent
	YAML                    *string `json:"yaml,omitempty"`
	ExpectedUID             string  `json:"expectedUid,omitempty"`
	ExpectedResourceVersion string  `json:"expectedResourceVersion,omitempty"`
}

type resourceCommitRequest struct {
	PreviewID string               `json:"previewId"`
	Intent    resourceActionIntent `json:"intent"`
	Confirmed bool                 `json:"confirmed"`
	TypedName *string              `json:"typedName,omitempty"`
}

func decodeResourceAction(c fiber.Ctx, out any) error {
	mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return security.NewAPIError(http.StatusUnsupportedMediaType, security.ErrCodeInvalidRequest, "Expected application/json")
	}
	body := c.Body()
	if len(body) > 6*kube.MaxActionManifestSize+8*1024 {
		return security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Workload action request is too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil || decoder.Decode(new(any)) != io.EOF {
		return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid resource action request")
	}
	return nil
}

func (s *Server) resourceActionRequest(c fiber.Ctx, fn func(context.Context, *clusters.ClusterInstance, string) error) error {
	c.Set("Cache-Control", "no-store")
	if !s.cfg.EnableResourceActions || s.actionPreviews == nil {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Resource actions are disabled", security.ErrorSourceNodus))
	}
	if !s.cfg.SecurityGuard.IsOriginAllowed(c.Get("Origin")) {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Allowed Origin required", security.ErrorSourceNodus))
	}
	inst, ok := s.cfg.Registry.Get(c.Params("id"))
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}
	ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
	defer cancel()
	stop := context.AfterFunc(inst.Context(), cancel)
	defer stop()
	if inst.Context().Err() != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusConflict, "PREVIEW_INVALID", "Connection has changed"))
	}
	if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
		return security.SendAPIError(c, err)
	}
	if err := fn(ctx, inst, strings.Clone(c.Cookies(security.SessionCookieName))); err != nil {
		if apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) {
			err = security.NewAPIError(http.StatusUnprocessableEntity, security.ErrCodeInvalidRequest, "Kubernetes rejected the proposed resource change")
		}
		return security.SendAPIError(c, security.SanitizeK8sError(err))
	}
	return nil
}

type preparedAction struct {
	binding  actionPreviewBinding
	target   actionTarget
	manifest *kube.ActionManifest
}

func prepareResourceAction(inst *clusters.ClusterInstance, session string, i resourceActionIntent) (preparedAction, error) {
	var out preparedAction
	kind := i.Kind()
	if len(i.ExpectedUID) > 128 || (i.Action == "create" && i.ExpectedUID != "") {
		return out, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid expected resource UID")
	}
	if len(i.ExpectedResourceVersion) > 128 || (i.ExpectedResourceVersion != "" && i.Action != "edit") {
		return out, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid expected resource version")
	}
	var body json.RawMessage
	if i.Action == "create" || i.Action == "edit" {
		if i.YAML == nil {
			return out, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "This action requires a YAML manifest")
		}
		manifest, err := kube.PrepareActionManifest(i.WorkloadIntent, *i.YAML)
		if err != nil {
			return out, err
		}
		out.manifest = manifest
		kind, body = manifest.Kind(), manifest.IntentJSON()
	} else {
		if i.YAML != nil {
			return out, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "This action does not accept YAML")
		}
		if i.Action == "delete" {
			target, err := kube.PrepareDeleteTarget(i.WorkloadIntent)
			if err != nil {
				return out, err
			}
			out.manifest, kind = target, target.Kind()
		} else if err := i.Validate(); err != nil {
			return out, err
		}
	}
	encoded, err := json.Marshal(struct {
		Target                  kube.WorkloadIntent
		Object                  json.RawMessage
		ExpectedUID             string
		ExpectedResourceVersion string
	}{i.WorkloadIntent, body, i.ExpectedUID, i.ExpectedResourceVersion})
	if err != nil {
		return out, err
	}
	out.binding = actionPreviewBinding{SessionID: session, ClusterID: inst.ID, ClusterGeneration: inst.Generation, ClusterDone: inst.Context().Done(), Action: i.Action, Resource: i.Resource, Namespace: i.Namespace, Name: i.Name, IntentHash: sha256.Sum256(encoded)}
	out.target = actionTarget{ClusterID: inst.ID, Resource: i.Resource, Kind: kind, Namespace: i.Namespace, Name: i.Name}
	return out, nil
}

func (s *Server) handleResourceActionPreview(c fiber.Ctx) error {
	return s.resourceActionRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance, session string) error {
		var i resourceActionIntent
		if err := decodeResourceAction(c, &i); err != nil {
			return err
		}
		prepared, err := prepareResourceAction(inst, session, i)
		if err != nil {
			return err
		}
		var preview kube.WorkloadPreview
		switch i.Action {
		case "create":
			preview.Effect = "Create one resource; validation does not guarantee successful creation"
			preview.After, err = inst.Client.CreateResource(ctx, prepared.manifest, true)
		case "edit":
			preview, err = inst.Client.PreviewResourceEditWithVersion(ctx, prepared.manifest, i.ExpectedUID, i.ExpectedResourceVersion)
		case "delete":
			preview, err = inst.Client.PreviewResourceDelete(ctx, prepared.manifest)
		default:
			preview, err = inst.Client.PreviewWorkloadAction(ctx, i.WorkloadIntent)
		}
		if err != nil {
			return err
		}
		version := preview.Version
		if i.ExpectedUID != "" && i.ExpectedUID != version.UID {
			return security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Resource was replaced; reload the target")
		}
		id, expiresAt, err := s.actionPreviews.issue(prepared.binding, actionPreviewState{UID: version.UID, ResourceVersion: version.ResourceVersion, RestartAnnotation: version.RestartAnnotation})
		if errors.Is(err, errActionPreviewCapacity) {
			return security.NewAPIError(http.StatusTooManyRequests, security.ErrCodeLimitExceeded, "Too many active previews")
		}
		if errors.Is(err, errActionPreviewInvalid) {
			return security.NewAPIError(http.StatusConflict, "PREVIEW_INVALID", "Connection has changed")
		}
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"previewId": id, "expiresAt": expiresAt, "target": prepared.target, "effect": preview.Effect, "before": preview.Before, "after": preview.After})
	})
}

func (s *Server) handleResourceActionCommit(c fiber.Ctx) error {
	return s.resourceActionRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance, session string) error {
		var req resourceCommitRequest
		if err := decodeResourceAction(c, &req); err != nil {
			return err
		}
		if req.PreviewID == "" || !req.Confirmed {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "An explicit preview confirmation is required")
		}
		prepared, err := prepareResourceAction(inst, session, req.Intent)
		if err != nil {
			return err
		}
		if req.Intent.Action == "delete" {
			if req.TypedName == nil || *req.TypedName != prepared.target.Name {
				return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Enter the exact resource name to confirm deletion")
			}
		} else if req.TypedName != nil {
			return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Typed name is only accepted for deletion")
		}
		state, err := s.actionPreviews.consume(req.PreviewID, prepared.binding)
		if err != nil {
			return security.NewAPIError(http.StatusConflict, "PREVIEW_INVALID", "Request a fresh preview")
		}
		if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
			return err
		}
		version := kube.WorkloadVersion{UID: state.UID, ResourceVersion: state.ResourceVersion, RestartAnnotation: state.RestartAnnotation}
		switch req.Intent.Action {
		case "create":
			_, err = inst.Client.CreateResource(ctx, prepared.manifest, false)
		case "edit":
			err = inst.Client.CommitResourceEdit(ctx, prepared.manifest, version)
		case "delete":
			err = inst.Client.CommitResourceDelete(ctx, prepared.manifest, version)
		default:
			err = inst.Client.CommitWorkloadAction(ctx, req.Intent.WorkloadIntent, version)
		}
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"accepted": true, "target": prepared.target})
	})
}
