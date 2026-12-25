package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	fiberWebsocket "github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/portforward"
	"nodus/internal/security"
	"nodus/internal/storage"
	"nodus/internal/streams"
	"nodus/internal/web"
)

type ServerConfig struct {
	Store                 *storage.Store
	Vault                 *kube.Vault
	Registry              *clusters.Registry
	Sessions              *security.SessionManager
	ImportMgr             *ImportManager
	SecurityGuard         *security.SecurityGuard
	Mounts                []ConfiguredMount
	IsSecureCookie        bool
	EnableResourceActions bool
	HelmBinary            string
	PrometheusService     string
	LokiService           string
	EnableExec            bool
	PortForward           *portforward.Manager
}

type terminalHandle struct {
	cancel  context.CancelFunc
	revoked atomic.Bool
}

type Server struct {
	app             *fiber.App
	cfg             ServerConfig
	fsRoot          fs.FS
	wsSessionsMu    sync.Mutex
	wsSessions      map[*streams.WSSession]struct{}
	terminalsMu     sync.Mutex
	activeTerminals map[string]map[*terminalHandle]struct{}
	actionPreviews  *actionPreviewStore
	terminalSlots   chan struct{}
	helmMu          sync.Mutex
	prometheus      *kube.PrometheusService
	loki            *kube.LokiService
}

func NewServer(cfg ServerConfig) (*Server, error) {
	app := fiber.New(fiber.Config{
		BodyLimit: 2 * 1024 * 1024, // 2MiB limit
		ErrorHandler: func(c fiber.Ctx, err error) error {
			return security.SendAPIError(c, err)
		},
	})

	subFS, err := web.SubFS()
	if err != nil {
		return nil, fmt.Errorf("load web subfs: %w", err)
	}

	s := &Server{
		app:        app,
		cfg:        cfg,
		fsRoot:     subFS,
		wsSessions: make(map[*streams.WSSession]struct{}),
	}

	if cfg.EnableExec {
		s.terminalSlots = make(chan struct{}, 4)
	}
	if cfg.EnableResourceActions {
		s.actionPreviews = newActionPreviewStore()
	}
	if cfg.PrometheusService != "" {
		prom, err := kube.ParsePrometheusService(cfg.PrometheusService)
		if err != nil {
			return nil, fmt.Errorf("invalid prometheus service: %w", err)
		}
		s.prometheus = &prom
	}
	if cfg.LokiService != "" {
		loki, err := kube.ParseLokiService(cfg.LokiService)
		if err != nil {
			return nil, fmt.Errorf("invalid loki service: %w", err)
		}
		s.loki = &loki
	}
	s.setupRoutes()
	return s, nil
}

func (s *Server) registerWSSession(sess *streams.WSSession) {
	s.wsSessionsMu.Lock()
	defer s.wsSessionsMu.Unlock()
	s.wsSessions[sess] = struct{}{}
}

func (s *Server) unregisterWSSession(sess *streams.WSSession) {
	s.wsSessionsMu.Lock()
	defer s.wsSessionsMu.Unlock()
	delete(s.wsSessions, sess)
}

// CloseWSSessions closes all active WebSocket sessions on application shutdown.
func (s *Server) CloseWSSessions() {
	s.wsSessionsMu.Lock()
	defer s.wsSessionsMu.Unlock()
	for sess := range s.wsSessions {
		sess.Close()
	}
	s.wsSessions = make(map[*streams.WSSession]struct{})
}

func (s *Server) App() *fiber.App {
	return s.app
}

func (s *Server) setupRoutes() {
	// Global security middleware
	s.app.Use(portForwardNoStore)
	s.app.Use(s.cfg.SecurityGuard.HostGuard())
	s.app.Use(s.cfg.SecurityGuard.SecurityHeaders())
	s.app.Use(s.cfg.SecurityGuard.CSRFAndOriginGuard())

	api := s.app.Group("/api/v1")

	// Bootstrap & Health
	api.Get("/health", s.handleHealth)
	api.Get("/ready", s.handleReady)
	api.Get("/session", s.handleSession)
	api.Get("/capabilities", s.handleCapabilities)
	api.Get("/clusters/:id/port-forward/sessions", s.handleListPortForwards)
	api.Get("/clusters/:id/port-forward/candidates", s.handlePortForwardCandidates)
	api.Post("/clusters/:id/port-forward/sessions", s.handleStartPortForward)
	api.Delete("/clusters/:id/port-forward/sessions/:sessionId", s.handleStopPortForward)
	api.Post("/clusters/:id/resource-actions/preview", s.handleResourceActionPreview)
	api.Post("/clusters/:id/resource-actions/commit", s.auditActionCommitMiddleware(auditFamilyCore), s.handleResourceActionCommit)
	api.Post("/clusters/:id/resource-actions/workload/preview", s.workloadOpAction(false))
	api.Post("/clusters/:id/resource-actions/workload/commit", s.auditActionCommitMiddleware(auditFamilyWorkload), s.workloadOpAction(true))

	api.Get("/clusters/:id/gitops", s.handleGitOps)
	api.Post("/clusters/:id/resource-actions/gitops/preview", s.gitOpsAction(false))
	api.Post("/clusters/:id/resource-actions/gitops/commit", s.auditActionCommitMiddleware(auditFamilyGitOps), s.gitOpsAction(true))

	api.Get("/clusters/:id/helm", s.handleHelmList)
	api.Get("/clusters/:id/helm/:namespace/:name", s.handleHelmList)
	api.Post("/clusters/:id/helm/reveal", s.handleHelmReveal)
	api.Post("/clusters/:id/resource-actions/helm/preview", s.helmAction(false))
	api.Post("/clusters/:id/resource-actions/helm/commit", s.auditActionCommitMiddleware(auditFamilyHelm), s.helmAction(true))

	api.Get("/clusters/:id/custom-definitions/:name", s.handleDefinition)
	api.Post("/clusters/:id/resource-actions/custom/:group/:version/:resource/preview", s.customAction(false))
	api.Post("/clusters/:id/resource-actions/custom/:group/:version/:resource/commit", s.auditActionCommitMiddleware(auditFamilyCustom), s.customAction(true))

	// Settings
	api.Get("/settings", s.handleGetSettings)
	api.Put("/settings", s.handlePutSettings)

	// Clusters
	api.Get("/clusters", s.handleListClusters)
	api.Get("/clusters/:id", s.handleGetCluster)
	api.Delete("/clusters/:id", s.handleDeleteCluster)

	// Mounts & Imports
	api.Get("/mounts", s.handleListMounts)
	api.Post("/imports/upload", s.handleImportUpload)
	api.Post("/imports/mount", s.handleImportMount)
	api.Post("/imports/:id/commit", s.handleImportCommit)

	// Discovery and generic resources have an independent, discovery-validated boundary.
	api.Get("/clusters/:id/discovery", s.handleDiscovery)
	api.Get("/clusters/:id/api-resources/:group/:version/:resource", s.handleGenericList)
	api.Get("/clusters/:id/api-resources/:group/:version/:resource/:namespace/:name", s.handleGenericGet)
	api.Get("/clusters/:id/api-resources/:group/:version/:resource/:namespace/:name/yaml", s.handleGenericYAML)

	// Telemetry has its own fixed, read-only endpoints.
	api.Get("/clusters/:id/telemetry/nodes", s.handleNodeMetricsList)
	api.Get("/clusters/:id/telemetry/nodes/:name/history", s.handleNodeHistory)
	api.Get("/clusters/:id/telemetry/nodes/:name", s.handleNodeMetrics)
	api.Get("/clusters/:id/telemetry/pods", s.handlePodMetricsList)
	api.Get("/clusters/:id/telemetry/pods/:namespace/:name/history", s.handlePodHistory)
	api.Get("/clusters/:id/telemetry/pods/:namespace/:name", s.handlePodMetrics)
	api.Get("/clusters/:id/telemetry/pods/:namespace/:name/previous-logs", s.handlePreviousLogs)
	api.Get("/clusters/:id/capacity", s.handleCapacity)
	api.Get("/clusters/:id/access", s.handleAccess)
	api.Get("/clusters/:id/rbac-explorer", s.handleRBACExplorer)
	api.Get("/clusters/:id/health-summary", s.handleHealthSummary)
	api.Get("/clusters/:id/fleet", s.handleFleet)
	api.Get("/clusters/:id/fleet/deployments/:namespace/:name", s.handleFleetDeployment)
	api.Get("/clusters/:id/incidents", s.handleIncidents)
	api.Get("/clusters/:id/storage", s.handleStorage)
	api.Get("/clusters/:id/budget", s.handleBudget)
	api.Get("/clusters/:id/usage", s.handleUsage)
	api.Get("/clusters/:id/schedules", s.handleSchedules)
	api.Get("/clusters/:id/hpa", s.handleHPA)
	api.Get("/clusters/:id/resilience", s.handleResilience)
	api.Get("/clusters/:id/maintenance", s.handleMaintenance)
	api.Get("/clusters/:id/policy-trace", s.handlePolicyTrace)
	api.Get("/clusters/:id/protection", s.handleGetClusterProtection)
	api.Put("/clusters/:id/protection", s.handlePutClusterProtection)
	api.Get("/clusters/:id/audit", s.handleGetClusterAudit)
	api.Post("/clusters/:id/yaml-check", s.handleYAMLCheck)
	api.Post("/clusters/:id/draft-check", s.handleDraftCheck)
	api.Post("/clusters/:id/logs/search", s.handleLogSearch)

	api.Get("/clusters/:id/certificates", s.handleCertificateCalendar)
	api.Get("/clusters/:id/service-endpoints/:namespace/:name", s.handleServiceEndpoints)

	// Resources
	api.Get("/clusters/:id/resources/:resource", s.handleListResources)
	api.Get("/clusters/:id/resources/:resource/:namespace/:name", s.handleGetResource)
	api.Get("/clusters/:id/resources/:resource/:namespace/:name/yaml", s.handleGetResourceYAML)
	api.Post("/clusters/:id/resources/secrets/:namespace/:name/reveal", s.handleRevealSecretKey)

	// WebSocket
	api.Use("/ws", func(c fiber.Ctx) error {
		if !fiberWebsocket.IsWebSocketUpgrade(c) {
			return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Upgrade to WebSocket required"))
		}
		// Validate session cookie
		sessionCookie := c.Cookies(security.SessionCookieName)
		if _, ok := s.cfg.Sessions.GetSession(sessionCookie); !ok {
			return security.SendAPIError(c, security.NewAPIError(http.StatusUnauthorized, security.ErrCodeUnauthorized, "Valid session cookie is required for WebSocket"))
		}
		// Validate Origin: browser WebSocket connections MUST provide an allowed Origin
		origin := c.Get("Origin")
		if origin == "" || !s.cfg.SecurityGuard.IsOriginAllowed(origin) {
			return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Origin is required and must be allowed", security.ErrorSourceNodus))
		}
		return c.Next()
	})
	api.Get("/ws", fiberWebsocket.New(func(c *fiberWebsocket.Conn) {
		wsSession := streams.NewWSSession(c.Conn, s.cfg.Registry)
		s.registerWSSession(wsSession)
		defer s.unregisterWSSession(wsSession)
		wsSession.Run()
	}, fiberWebsocket.Config{
		ReadBufferSize:   streams.MaxIncomingFrameSize,
		WriteBufferSize:  streams.MaxIncomingFrameSize,
		Origins:          s.cfg.SecurityGuard.AllowedOrigins(),
		AllowEmptyOrigin: false,
	}))

	if s.cfg.EnableExec {
		api.Get("/ws/terminal", s.terminalOrigin, fiberWebsocket.New(s.handleTerminal, fiberWebsocket.Config{
			Origins:          s.cfg.SecurityGuard.AllowedOrigins(),
			AllowEmptyOrigin: false,
		}))
	}

	// Catch-all API 404 - strictly JSON
	api.All("/*", func(c fiber.Ctx) error {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "API endpoint not found"))
	})

	// Static SPA and assets
	s.app.Get("/*", s.handleStaticOrSPA)
}

func (s *Server) handleHealth(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"status": "ok"})
}

func (s *Server) handleReady(c fiber.Ctx) error {
	ctx := c.Context()
	if err := s.cfg.Store.DB().PingContext(ctx); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Database not ready"))
	}
	return c.JSON(fiber.Map{"status": "ready"})
}

func (s *Server) handleSession(c fiber.Ctx) error {
	origin := c.Get("Origin")
	if origin != "" && !s.cfg.SecurityGuard.IsOriginAllowed(origin) {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Origin is not allowed", security.ErrorSourceNodus))
	}

	sessionCookie := c.Cookies(security.SessionCookieName)
	sess, exists := s.cfg.Sessions.GetSession(sessionCookie)
	if !exists {
		sess = s.cfg.Sessions.CreateSession()
		c.Cookie(&fiber.Cookie{
			Name:     security.SessionCookieName,
			Value:    sess.ID,
			Path:     "/",
			HTTPOnly: true,
			SameSite: "Strict",
			Secure:   s.cfg.IsSecureCookie,
			Expires:  sess.ExpiresAt,
		})
	}

	return c.JSON(fiber.Map{
		"csrfToken": sess.CSRFToken,
	})
}

func (s *Server) handleGetSettings(c fiber.Ctx) error {
	ctx := c.Context()
	settings, err := s.cfg.Store.Queries().GetSettings(ctx)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to load settings"))
	}
	return c.JSON(fiber.Map{
		"theme":   settings.Theme,
		"density": settings.Density,
	})
}

type PutSettingsRequest struct {
	Theme   string `json:"theme"`
	Density string `json:"density"`
}

func (s *Server) handlePutSettings(c fiber.Ctx) error {
	var req PutSettingsRequest
	if err := c.Bind().Body(&req); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid JSON payload"))
	}

	if req.Theme != "system" && req.Theme != "light" && req.Theme != "dark" {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid theme value"))
	}
	if req.Density != "comfortable" && req.Density != "compact" {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid density value"))
	}

	ctx := c.Context()
	now := time.Now().UTC().Format(time.RFC3339)
	updated, err := s.cfg.Store.Queries().UpdateSettings(ctx, storage.UpdateSettingsParams{
		Theme:     req.Theme,
		Density:   req.Density,
		UpdatedAt: now,
	})
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to save settings"))
	}

	return c.JSON(fiber.Map{
		"theme":   updated.Theme,
		"density": updated.Density,
	})
}

const maxClusterStatusChecks = 4

func (s *Server) handleListClusters(c fiber.Ctx) error {
	ctx := c.Context()
	// Get DB clusters
	dbClusters, err := s.cfg.Store.Queries().ListClusters(ctx)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to query clusters"))
	}

	type statusJob struct {
		index int
		inst  *clusters.ClusterInstance
	}

	items := make([]clusters.ClusterSummary, len(dbClusters))
	jobs := make([]statusJob, 0, len(dbClusters))
	for i, cl := range dbClusters {
		items[i] = clusters.ClusterSummary{
			ID:          cl.ID,
			DisplayName: cl.DisplayName,
			Context:     cl.ContextName,
			Server:      cl.ServerUrl,
			Source:      cl.Source,
			InsecureTLS: cl.InsecureTls != 0,
			Status:      "unknown",
		}
		if inst, ok := s.cfg.Registry.Get(cl.ID); ok {
			jobs = append(jobs, statusJob{index: i, inst: inst})
		}
	}

	if len(jobs) == 1 {
		items[jobs[0].index].Status, items[jobs[0].index].Version = jobs[0].inst.GetStatus(ctx)
	} else if len(jobs) > 1 {
		checkCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		workerCount := min(maxClusterStatusChecks, len(jobs))
		jobCh := make(chan statusJob, len(jobs))
		for _, job := range jobs {
			jobCh <- job
		}
		close(jobCh)

		var wg sync.WaitGroup
		wg.Add(workerCount)
		for range workerCount {
			go func() {
				defer wg.Done()
				for job := range jobCh {
					items[job.index].Status, items[job.index].Version = job.inst.GetStatus(checkCtx)
				}
			}()
		}
		wg.Wait()
	}

	return c.JSON(fiber.Map{
		"items": items,
	})
}

func (s *Server) handleGetCluster(c fiber.Ctx) error {
	id := c.Params("id")
	ctx := c.Context()

	cl, err := s.cfg.Store.Queries().GetCluster(ctx, id)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}

	status, version := "unknown", ""
	if inst, ok := s.cfg.Registry.Get(cl.ID); ok {
		status, version = inst.GetStatus(ctx)
	}

	return c.JSON(fiber.Map{
		"cluster": clusters.ClusterSummary{
			ID:          cl.ID,
			DisplayName: cl.DisplayName,
			Context:     cl.ContextName,
			Server:      cl.ServerUrl,
			Source:      cl.Source,
			InsecureTLS: cl.InsecureTls != 0,
			Status:      status,
			Version:     version,
		},
	})
}

func (s *Server) handleDeleteCluster(c fiber.Ctx) error {
	id := c.Params("id")
	ctx := c.Context()

	// 1. Delete from DB
	if err := s.cfg.Store.Queries().DeleteCluster(ctx, id); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to delete cluster"))
	}

	// 2. Unregister from registry (cancels active streams)
	s.cfg.Registry.Unregister(id)

	// 3. Delete credentials from vault
	_ = s.cfg.Vault.DeleteCredentials(id)

	return c.SendStatus(http.StatusNoContent)
}

func (s *Server) handleListMounts(c fiber.Ctx) error {
	type MountItem struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	items := make([]MountItem, 0, len(s.cfg.Mounts))
	for _, m := range s.cfg.Mounts {
		items = append(items, MountItem{
			ID:    m.ID,
			Label: m.Label,
		})
	}
	return c.JSON(fiber.Map{
		"items": items,
	})
}

func (s *Server) handleImportUpload(c fiber.Ctx) error {
	body := c.Body()
	if len(body) == 0 {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Request body is empty"))
	}
	if len(body) > kube.MaxKubeconfigSize {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeLimitExceeded, "Kubeconfig exceeds 2MiB limit"))
	}

	preview, err := s.cfg.ImportMgr.CreateUploadImport(body)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidKubeconfig, err.Error()))
	}

	return c.Status(http.StatusCreated).JSON(preview)
}

type MountImportRequest struct {
	MountID string `json:"mountId"`
}

func (s *Server) handleImportMount(c fiber.Ctx) error {
	var req MountImportRequest
	if err := c.Bind().Body(&req); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid JSON payload"))
	}

	var foundMount *ConfiguredMount
	for _, m := range s.cfg.Mounts {
		if m.ID == req.MountID {
			foundMount = &m
			break
		}
	}
	if foundMount == nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Configured mount not found"))
	}

	preview, err := s.cfg.ImportMgr.CreateMountImport(*foundMount)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodePathNotAllowed, err.Error()))
	}

	return c.Status(http.StatusCreated).JSON(preview)
}

type CommitRequest struct {
	Context            string `json:"context"`
	DisplayName        string `json:"displayName"`
	ConfirmInsecureTLS bool   `json:"confirmInsecureTLS"`
}

func (s *Server) handleImportCommit(c fiber.Ctx) error {
	importID := c.Params("id")
	var req CommitRequest
	if err := c.Bind().Body(&req); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid JSON payload"))
	}

	if req.Context == "" {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Context name is required"))
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Context
	}

	commitRes, err := s.cfg.ImportMgr.Commit(importID, req.Context, req.ConfirmInsecureTLS)
	if err != nil {
		if errors.Is(err, errors.New("IMPORT_EXPIRED")) || err.Error() == "IMPORT_EXPIRED" {
			return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeImportExpired, "Import session has expired or does not exist"))
		}
		if err.Error() == "INSECURE_TLS_CONFIRMATION_REQUIRED" {
			return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInsecureTLSConfirmationReq, "Insecure TLS connection requires explicit confirmation"))
		}
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidKubeconfig, err.Error()))
	}

	// Validate client configuration can actually build transport before persisting
	if _, err := kube.NewK8sClient(commitRes.KubeconfigData); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidKubeconfig, fmt.Sprintf("Invalid client configuration: %v", err)))
	}

	// Generate cluster ID
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	clusterID := hex.EncodeToString(b)

	// Save credentials to vault
	credPath, err := s.cfg.Vault.SaveCredentials(clusterID, commitRes.KubeconfigData)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to save cluster credentials"))
	}

	// Save to SQLite
	now := time.Now().UTC().Format(time.RFC3339)
	insecureTLSInt := int64(0)
	if commitRes.InsecureTLS {
		insecureTLSInt = 1
	}

	ctx := c.Context()
	cl, err := s.cfg.Store.Queries().InsertCluster(ctx, storage.InsertClusterParams{
		ID:              clusterID,
		DisplayName:     req.DisplayName,
		ContextName:     commitRes.ContextName,
		ServerUrl:       commitRes.Server,
		Source:          commitRes.Source,
		InsecureTls:     insecureTLSInt,
		CredentialsPath: credPath,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		_ = s.cfg.Vault.DeleteCredentials(clusterID)
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to insert cluster record"))
	}

	// Register in cluster registry
	inst, err := s.cfg.Registry.Register(clusterID, cl.DisplayName, cl.ContextName, cl.ServerUrl, cl.Source, commitRes.InsecureTLS, commitRes.KubeconfigData)
	status, version := "unknown", ""
	if err == nil && inst != nil {
		status, version = inst.GetStatus(ctx)
	}

	summary := clusters.ClusterSummary{
		ID:          clusterID,
		DisplayName: cl.DisplayName,
		Context:     cl.ContextName,
		Server:      cl.ServerUrl,
		Source:      cl.Source,
		InsecureTLS: commitRes.InsecureTLS,
		Status:      status,
		Version:     version,
	}

	return c.Status(http.StatusCreated).JSON(fiber.Map{
		"cluster": summary,
	})
}

func (s *Server) handleListResources(c fiber.Ctx) error {
	clusterID := c.Params("id")
	resource := c.Params("resource")
	namespace := c.Query("namespace")
	continueToken := c.Query("continue")

	desc, ok := kube.LookupDescriptor(resource)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, fmt.Sprintf("Unsupported resource type %q", resource)))
	}
	if err := kube.ValidateScope(desc, namespace, false); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, err.Error()))
	}

	inst, ok := s.cfg.Registry.Get(clusterID)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}

	ctx := c.Context()
	items, rv, nextContinue, err := inst.Client.ListResources(ctx, resource, namespace, continueToken, 500)
	if err != nil {
		return security.SendAPIError(c, security.SanitizeK8sError(err))
	}

	return c.JSON(fiber.Map{
		"items":           items,
		"resourceVersion": rv,
		"continue":        nextContinue,
	})
}

func (s *Server) handleGetResource(c fiber.Ctx) error {
	clusterID := c.Params("id")
	resource := c.Params("resource")
	namespace := c.Params("namespace")
	name := c.Params("name")

	desc, ok := kube.LookupDescriptor(resource)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, fmt.Sprintf("Unsupported resource type %q", resource)))
	}
	if err := kube.ValidateScope(desc, namespace, true); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, err.Error()))
	}

	if namespace == "_cluster" {
		namespace = ""
	}

	inst, ok := s.cfg.Registry.Get(clusterID)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}

	ctx := c.Context()
	item, err := inst.Client.GetResource(ctx, resource, namespace, name)
	if err != nil {
		return security.SendAPIError(c, security.SanitizeK8sError(err))
	}

	return c.JSON(fiber.Map{
		"item": item,
	})
}

func (s *Server) handleGetResourceYAML(c fiber.Ctx) error {
	clusterID := c.Params("id")
	resource := c.Params("resource")
	namespace := c.Params("namespace")
	name := c.Params("name")

	desc, ok := kube.LookupDescriptor(resource)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, fmt.Sprintf("Unsupported resource type %q", resource)))
	}
	if err := kube.ValidateScope(desc, namespace, true); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, err.Error()))
	}

	if namespace == "_cluster" {
		namespace = ""
	}

	inst, ok := s.cfg.Registry.Get(clusterID)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}

	ctx := c.Context()
	yamlBytes, err := inst.Client.GetResourceYAML(ctx, resource, namespace, name)
	if err != nil {
		return security.SendAPIError(c, security.SanitizeK8sError(err))
	}

	c.Set("Content-Type", "application/yaml")
	return c.Send(yamlBytes)
}

type RevealSecretRequest struct {
	Key             string `json:"key"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	Confirm         bool   `json:"confirm"`
}

func (s *Server) handleRevealSecretKey(c fiber.Ctx) error {
	clusterID := c.Params("id")
	namespace := c.Params("namespace")
	name := c.Params("name")

	// Strict security contract for Reveal: Origin header is required and must be in allowlist
	origin := c.Get("Origin")
	if origin == "" || !s.cfg.SecurityGuard.IsOriginAllowed(origin) {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Origin header is required and must be allowed", security.ErrorSourceNodus))
	}

	// Validate path parameters
	desc, _ := kube.LookupDescriptor("secrets")
	if err := kube.ValidateScope(desc, namespace, true); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, err.Error()))
	}
	if name == "" {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Secret name is required"))
	}

	var req RevealSecretRequest
	if err := c.Bind().Body(&req); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid request payload"))
	}

	if req.Key == "" || req.UID == "" || req.ResourceVersion == "" || !req.Confirm {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "key, uid, resourceVersion, and confirm:true are required"))
	}

	inst, ok := s.cfg.Registry.Get(clusterID)
	if !ok {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}

	ctx := c.Context()
	// Fetch upstream unredacted secret strictly via GET
	sec, err := inst.Client.GetRawSecret(ctx, namespace, name)
	if err != nil {
		return security.SendAPIError(c, security.SanitizeK8sError(err))
	}

	// Stale UID / ResourceVersion check: return 409 RESOURCE_CHANGED
	if string(sec.UID) != req.UID || sec.ResourceVersion != req.ResourceVersion {
		return security.SendAPIError(c, security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Secret was modified or re-created"))
	}

	// Lookup key in secret Data or StringData
	var valBytes []byte
	found := false
	if b, ok := sec.Data[req.Key]; ok {
		valBytes = b
		found = true
	} else if sVal, ok := sec.StringData[req.Key]; ok {
		valBytes = []byte(sVal)
		found = true
	}

	if !found {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, fmt.Sprintf("Key %q not found in secret", req.Key)))
	}

	encodedVal := base64.StdEncoding.EncodeToString(valBytes)

	// Strict security response headers: never cache secret values
	c.Set("Cache-Control", "no-store")
	c.Set("Pragma", "no-cache")

	return c.JSON(fiber.Map{
		"key":             req.Key,
		"uid":             string(sec.UID),
		"resourceVersion": sec.ResourceVersion,
		"encoding":        "base64",
		"value":           encodedVal,
	})
}

func (s *Server) handleStaticOrSPA(c fiber.Ctx) error {
	reqPath := strings.TrimPrefix(c.Path(), "/")
	if reqPath == "" {
		reqPath = "200.html"
	}

	// Clean path
	cleanPath := path.Clean(reqPath)

	// Check if this looks like a static asset: starts with _app/, favicon, or has extension (.js, .css, .png, .svg, etc.)
	isAsset := strings.HasPrefix(cleanPath, "_app/") ||
		strings.Contains(cleanPath, ".") && !strings.HasSuffix(cleanPath, ".html")

	// Try reading file from assets
	file, err := s.fsRoot.Open(cleanPath)
	if err == nil {
		defer file.Close()
		stat, err := file.Stat()
		if err == nil && !stat.IsDir() {
			content, err := io.ReadAll(file)
			if err == nil {
				contentType := getContentType(cleanPath)
				c.Set("Content-Type", contentType)
				return c.Send(content)
			}
		}
	}

	// If it was an asset request and was not found, return 404 (NEVER return SPA HTML for missing assets!)
	parts := strings.Split(cleanPath, "/")
	// A discovery page can contain dots in its API group and object name.
	// Only the list and detail route shapes are exempt from asset fallback rules.
	isDiscoveryPage := (len(parts) == 6 || len(parts) == 8) && parts[0] == "c" && parts[2] == "api"
	if isAsset && !isDiscoveryPage {
		return c.Status(http.StatusNotFound).SendString("Asset not found")
	}

	// For HTML routes, serve 200.html SPA fallback
	spaFile, err := s.fsRoot.Open("200.html")
	if err != nil {
		return c.Status(http.StatusNotFound).SendString("SPA fallback 200.html not found")
	}
	defer spaFile.Close()

	content, err := io.ReadAll(spaFile)
	if err != nil {
		return c.Status(http.StatusInternalServerError).SendString("Error reading SPA fallback")
	}

	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Send(content)
}

func getContentType(filePath string) string {
	ext := strings.ToLower(path.Ext(filePath))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json"
	case ".webmanifest":
		return "application/manifest+json"
	case ".png":
		return "image/png"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".wasm":
		return "application/wasm"
	default:
		return "application/octet-stream"
	}
}
