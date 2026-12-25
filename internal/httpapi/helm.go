package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	kjson "sigs.k8s.io/json"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

const helmMaxRequestBytes = 2 << 20 // matches global 2 MiB BodyLimit

func (s *Server) helmEnabled() bool {
	return s.cfg.EnableResourceActions && s.cfg.HelmBinary != ""
}

func (s *Server) handleHelmList(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ns, name := c.Params("namespace"), c.Params("name")
		if name == "" {
			ns = c.Query("namespace", "*")
		}
		items, skipped, err := client.HelmReleases(ctx, ns, name)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": items, "skipped": skipped, "actions": s.helmEnabled()})
	})
}

type helmRevealRequest struct {
	Release kube.HelmIdentity `json:"release"`
	Section string            `json:"section"`
	Confirm bool              `json:"confirm"`
}

func (s *Server) handleHelmReveal(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		if !s.cfg.SecurityGuard.IsOriginAllowed(c.Get("Origin")) {
			return security.NewAPIErrorWithSource(403, security.ErrCodeForbidden, "Allowed Origin required", security.ErrorSourceNodus)
		}
		var req helmRevealRequest
		if err := decodeResourceAction(c, &req); err != nil {
			return err
		}
		if !req.Confirm {
			return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Confirm access to this Helm section")
		}
		text, err := client.RevealHelm(ctx, req.Release, req.Section)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"yaml": text})
	})
}

type helmCommit struct {
	Intent    kube.HelmIntent `json:"intent"`
	PreviewID string          `json:"previewId"`
	TypedName string          `json:"typedName"`
	Confirmed bool            `json:"confirmed"`
}

func invalidHelmRequest() error {
	return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid Helm action request")
}

// strictString rejects JSON null while distinguishing omitted optional fields.
type strictString struct {
	val string
}

func (s *strictString) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("null not allowed")
	}
	return json.Unmarshal(data, &s.val)
}

type helmIdentityWire struct {
	Namespace       *string `json:"namespace"`
	Name            *string `json:"name"`
	Revision        *int    `json:"revision"`
	UID             *string `json:"uid"`
	ResourceVersion *string `json:"resourceVersion"`
}

func (w *helmIdentityWire) toIdentity() (kube.HelmIdentity, error) {
	if w == nil || w.Namespace == nil || w.Name == nil || w.Revision == nil || w.UID == nil || w.ResourceVersion == nil || *w.Revision < 0 {
		return kube.HelmIdentity{}, invalidHelmRequest()
	}
	return kube.HelmIdentity{
		Namespace:       *w.Namespace,
		Name:            *w.Name,
		Revision:        *w.Revision,
		UID:             *w.UID,
		ResourceVersion: *w.ResourceVersion,
	}, nil
}

type helmIntentWire struct {
	Action      *string           `json:"action"`
	Current     *helmIdentityWire `json:"current"`
	Target      *helmIdentityWire `json:"target"`
	ChartBase64 strictString      `json:"chartBase64"`
	ValuesYAML  strictString      `json:"valuesYaml"`
}

func (w *helmIntentWire) toIntent() (kube.HelmIntent, error) {
	if w == nil || w.Action == nil || w.Current == nil {
		return kube.HelmIntent{}, invalidHelmRequest()
	}
	cur, err := w.Current.toIdentity()
	if err != nil {
		return kube.HelmIntent{}, err
	}
	var target *kube.HelmIdentity
	if w.Target != nil {
		t, err := w.Target.toIdentity()
		if err != nil {
			return kube.HelmIntent{}, err
		}
		target = &t
	}
	return kube.HelmIntent{
		Action:      *w.Action,
		Current:     cur,
		Target:      target,
		ChartBase64: w.ChartBase64.val,
		ValuesYAML:  w.ValuesYAML.val,
	}, nil
}

type helmCommitWire struct {
	Intent    *helmIntentWire `json:"intent"`
	PreviewID *string         `json:"previewId"`
	TypedName *string         `json:"typedName"`
	Confirmed *bool           `json:"confirmed"`
}

func decodeHelmJSONStrict(c fiber.Ctx, out any) error {
	mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return security.NewAPIError(http.StatusUnsupportedMediaType, security.ErrCodeInvalidRequest, "Expected application/json")
	}
	body := c.Body()
	if len(body) > helmMaxRequestBytes {
		return security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Helm action request is too large")
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' || !utf8.Valid(body) {
		return invalidHelmRequest()
	}
	strictErrs, err := kjson.UnmarshalStrict(trimmed, out, kjson.DisallowDuplicateFields, kjson.DisallowUnknownFields)
	if err != nil || len(strictErrs) > 0 {
		return invalidHelmRequest()
	}
	return nil
}

func decodeHelmPreview(c fiber.Ctx) (kube.HelmIntent, error) {
	var wire helmIntentWire
	if err := decodeHelmJSONStrict(c, &wire); err != nil {
		return kube.HelmIntent{}, err
	}
	return wire.toIntent()
}

func decodeHelmCommit(c fiber.Ctx) (helmCommit, error) {
	var wire helmCommitWire
	if err := decodeHelmJSONStrict(c, &wire); err != nil {
		return helmCommit{}, err
	}
	if wire.Intent == nil || wire.PreviewID == nil || wire.TypedName == nil || wire.Confirmed == nil {
		return helmCommit{}, invalidHelmRequest()
	}
	intent, err := wire.Intent.toIntent()
	if err != nil {
		return helmCommit{}, err
	}
	return helmCommit{
		Intent:    intent,
		PreviewID: *wire.PreviewID,
		TypedName: *wire.TypedName,
		Confirmed: *wire.Confirmed,
	}, nil
}

func (s *Server) helmAction(commit bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		return s.resourceActionRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance, session string) error {
			if !s.helmEnabled() {
				return security.NewAPIErrorWithSource(403, security.ErrCodeForbidden, "Helm actions are disabled", security.ErrorSourceNodus)
			}
			var req helmCommit
			if commit {
				var err error
				req, err = decodeHelmCommit(c)
				if err != nil {
					return err
				}
				if !req.Confirmed || req.TypedName == "" || req.TypedName != req.Intent.Current.Name || req.PreviewID == "" {
					return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Confirm the preview and enter the release name")
				}
			} else {
				intent, err := decodeHelmPreview(c)
				if err != nil {
					return err
				}
				req.Intent = intent
			}
			cur := req.Intent.Current
			binding := actionPreviewBinding{
				SessionID:         session,
				ClusterID:         inst.ID,
				ClusterGeneration: inst.Generation,
				ClusterDone:       inst.Context().Done(),
				Action:            "helm/" + req.Intent.Action,
				Resource:          "helm",
				Namespace:         cur.Namespace,
				Name:              cur.Name,
				IntentHash:        req.Intent.BindingHash(),
			}
			// Serialize Helm invocations in this process, including their live history checks.
			if !s.helmMu.TryLock() {
				return security.NewAPIError(409, "HELM_BUSY", "A Helm operation is in progress")
			}
			defer s.helmMu.Unlock()
			if commit {
				if _, err := s.actionPreviews.consume(req.PreviewID, binding); err != nil {
					return security.NewAPIError(409, "PREVIEW_INVALID", "Request a fresh preview")
				}
			}
			prepared, err := kube.PrepareHelmIntent(req.Intent)
			if err != nil {
				return err
			}
			if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
				return err
			}
			if err := inst.Client.RunPreparedHelm(ctx, s.cfg.HelmBinary, prepared, !commit); err != nil {
				return err
			}
			if commit {
				return c.JSON(fiber.Map{"accepted": true})
			}
			id, expires, err := s.actionPreviews.issue(binding, actionPreviewState{})
			if errors.Is(err, errActionPreviewCapacity) {
				return security.NewAPIError(429, security.ErrCodeLimitExceeded, "Too many active previews")
			}
			if err != nil {
				return security.NewAPIError(409, "PREVIEW_INVALID", "Request a fresh preview")
			}
			return c.JSON(fiber.Map{"previewId": id, "expiresAt": expires})
		})
	}
}
