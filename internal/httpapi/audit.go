package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/kube"
	"nodus/internal/security"
	"nodus/internal/storage"
)

const (
	auditMaxBodyScanBytes = 2 << 20 // matches global 2 MiB Fiber BodyLimit
	auditWriteTimeout     = 2 * time.Second
)

type auditFamily string

const (
	auditFamilyCore     auditFamily = "core"
	auditFamilyWorkload auditFamily = "workload"
	auditFamilyGitOps   auditFamily = "gitops"
	auditFamilyHelm     auditFamily = "helm"
	auditFamilyCustom   auditFamily = "custom"
)

var (
	allowedCoreAuditActions = map[string]string{
		"create":  "create",
		"edit":    "edit",
		"delete":  "delete",
		"scale":   "scale",
		"restart": "restart",
	}
	allowedWorkloadAuditActions = map[string]struct {
		action   string
		resource string
	}{
		"runJob":   {action: "workload/runJob", resource: "cronjobs"},
		"rollback": {action: "workload/rollback", resource: "deployments"},
	}
	allowedGitOpsAuditActions = map[string]string{
		"refresh":   "gitops/refresh",
		"reconcile": "gitops/reconcile",
		"suspend":   "gitops/suspend",
		"resume":    "gitops/resume",
		"sync":      "gitops/sync",
	}
	allowedGitOpsAuditResources = map[string]struct{}{
		"applications":    {},
		"kustomizations":  {},
		"helmreleases":    {},
		"gitrepositories": {},
	}
	allowedCustomAuditActions = map[string]string{
		"create": "custom/create",
		"edit":   "custom/edit",
		"delete": "custom/delete",
	}
	allowedHelmAuditActions = map[string]string{
		"install":   "helm/install",
		"upgrade":   "helm/upgrade",
		"rollback":  "helm/rollback",
		"uninstall": "helm/uninstall",
	}
)

type auditBodyEnvelope struct {
	Intent *struct {
		Action    string `json:"action"`
		Resource  string `json:"resource"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Current   *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"current"`
	} `json:"intent"`
}

func cleanAuditResource(raw string) string {
	if storage.IsValidAuditResource(raw) {
		return strings.Clone(raw)
	}
	return ""
}

func cleanAuditNamespace(raw string) string {
	if storage.IsValidAuditNamespace(raw) {
		return strings.Clone(raw)
	}
	return ""
}

func cleanAuditName(raw string) string {
	if storage.IsValidAuditName(raw) {
		return strings.Clone(raw)
	}
	return ""
}

// extractAuditMetadata decodes only minimal allowlisted metadata from the commit request body.
// Never copies YAML, chart archives, values, tokens, UIDs, preview IDs, typed names, or arbitrary action strings.
func extractAuditMetadata(family auditFamily, pathResource string, body []byte) storage.ActionAuditEntry {
	entry := storage.ActionAuditEntry{Action: "unknown"}
	switch family {
	case auditFamilyHelm:
		entry.Resource = "helm"
	case auditFamilyCustom:
		entry.Resource = cleanAuditResource(pathResource)
	}

	var rawAction, rawResource, rawNamespace, rawName string
	if len(body) > 0 && len(body) <= auditMaxBodyScanBytes {
		var env auditBodyEnvelope
		if err := json.Unmarshal(body, &env); err == nil && env.Intent != nil {
			rawAction = env.Intent.Action
			rawResource = env.Intent.Resource
			rawNamespace = env.Intent.Namespace
			rawName = env.Intent.Name
			if family == auditFamilyHelm && env.Intent.Current != nil {
				if env.Intent.Current.Namespace != "" {
					rawNamespace = env.Intent.Current.Namespace
				}
				if env.Intent.Current.Name != "" {
					rawName = env.Intent.Current.Name
				}
			}
		}
	}

	switch family {
	case auditFamilyCore:
		if mapped, ok := allowedCoreAuditActions[rawAction]; ok {
			entry.Action = mapped
			if _, known := kube.LookupDescriptor(rawResource); known {
				entry.Resource = cleanAuditResource(rawResource)
			}
			entry.Namespace = cleanAuditNamespace(rawNamespace)
			entry.Name = cleanAuditName(rawName)
		}
	case auditFamilyWorkload:
		if mapped, ok := allowedWorkloadAuditActions[rawAction]; ok {
			entry.Action = mapped.action
			entry.Resource = mapped.resource
			entry.Namespace = cleanAuditNamespace(rawNamespace)
			entry.Name = cleanAuditName(rawName)
		}
	case auditFamilyGitOps:
		if mapped, ok := allowedGitOpsAuditActions[rawAction]; ok {
			entry.Action = mapped
			if _, known := allowedGitOpsAuditResources[rawResource]; known {
				entry.Resource = cleanAuditResource(rawResource)
			}
			entry.Namespace = cleanAuditNamespace(rawNamespace)
			entry.Name = cleanAuditName(rawName)
		}
	case auditFamilyHelm:
		if mapped, ok := allowedHelmAuditActions[rawAction]; ok {
			entry.Action = mapped
			entry.Resource = "helm"
			entry.Namespace = cleanAuditNamespace(rawNamespace)
			entry.Name = cleanAuditName(rawName)
		}
	case auditFamilyCustom:
		if mapped, ok := allowedCustomAuditActions[rawAction]; ok {
			entry.Action = mapped
			entry.Resource = cleanAuditResource(pathResource)
			entry.Namespace = cleanAuditNamespace(rawNamespace)
			entry.Name = cleanAuditName(rawName)
		}
	}

	return entry
}

func isExplicitlyAcceptedJSON(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var res struct {
		Accepted *bool `json:"accepted"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return false
	}
	return res.Accepted != nil && *res.Accepted
}

func statusFromAuditError(err error) int {
	var apiErr *security.APIError
	if errors.As(err, &apiErr) {
		if apiErr.Status >= 100 && apiErr.Status <= 599 {
			return apiErr.Status
		}
		return http.StatusInternalServerError
	}
	var fErr *fiber.Error
	if errors.As(err, &fErr) && fErr.Code >= 100 && fErr.Code <= 599 {
		return fErr.Code
	}
	return http.StatusInternalServerError
}

func clampAuditStatus(status int) int {
	if status < 0 || status > 599 {
		return 0
	}
	return status
}

func classifyAuditOutcome(status int, body []byte, handlerErr error) (string, int) {
	if handlerErr != nil {
		st := clampAuditStatus(statusFromAuditError(handlerErr))
		if st >= 400 && st < 500 {
			return storage.AuditOutcomeFailed, st
		}
		return storage.AuditOutcomeUnknown, st
	}
	st := clampAuditStatus(status)
	if st >= 200 && st < 300 {
		if isExplicitlyAcceptedJSON(body) {
			return storage.AuditOutcomeAccepted, st
		}
		return storage.AuditOutcomeUnknown, st
	}
	if st >= 400 && st < 500 {
		return storage.AuditOutcomeFailed, st
	}
	return storage.AuditOutcomeUnknown, st
}

func (s *Server) recordAuditEntry(clusterID string, entry storage.ActionAuditEntry) {
	if s.cfg.Store == nil {
		return
	}
	entry.Timestamp = time.Now().UTC().UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), auditWriteTimeout)
	defer cancel()
	if err := s.cfg.Store.RecordActionAudit(ctx, clusterID, entry); err != nil {
		// Generic warning only: never log raw errors, cluster IDs, targets, or payloads.
		log.Printf("action audit: failed to persist entry")
	}
}

func (s *Server) auditActionCommitMiddleware(family auditFamily) fiber.Handler {
	return func(c fiber.Ctx) error {
		if s.cfg.Store == nil {
			return c.Next()
		}
		clusterID := strings.Clone(c.Params("id"))
		var pathResource string
		if family == auditFamilyCustom {
			pathResource = strings.Clone(c.Params("resource"))
		}
		entry := extractAuditMetadata(family, pathResource, c.Body())
		recorded := false
		defer func() {
			if r := recover(); r != nil {
				if !recorded {
					entry.Outcome = storage.AuditOutcomeUnknown
					entry.Status = http.StatusInternalServerError
					s.recordAuditEntry(clusterID, entry)
				}
				panic(r)
			}
		}()

		err := c.Next()
		outcome, status := classifyAuditOutcome(c.Response().StatusCode(), c.Response().Body(), err)
		entry.Outcome = outcome
		entry.Status = status
		recorded = true
		s.recordAuditEntry(clusterID, entry)
		return err
	}
}

func (s *Server) handleGetClusterAudit(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	c.Set("Pragma", "no-cache")

	sessionCookie := c.Cookies(security.SessionCookieName)
	if s.cfg.Sessions == nil {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusUnauthorized, security.ErrCodeUnauthorized, "Valid session cookie is required", security.ErrorSourceSession))
	}
	if _, ok := s.cfg.Sessions.GetSession(sessionCookie); !ok {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusUnauthorized, security.ErrCodeUnauthorized, "Valid session cookie is required", security.ErrorSourceSession))
	}
	if s.cfg.Store == nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Audit storage is unavailable"))
	}

	clusterID := c.Params("id")
	ctx := c.Context()
	if _, err := s.cfg.Store.Queries().GetCluster(ctx, clusterID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
		}
		return security.SendAPIError(c, security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Failed to verify cluster"))
	}

	items, err := s.cfg.Store.ListActionAudit(ctx, clusterID, storage.ActionAuditLimitPerCluster)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to read audit history"))
	}

	return c.JSON(fiber.Map{"items": items})
}
