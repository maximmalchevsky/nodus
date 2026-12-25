package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nodus/internal/clusters"
	"nodus/internal/httpapi"
	"nodus/internal/kube"
	"nodus/internal/portforward"
	"nodus/internal/security"
	"nodus/internal/storage"
)

type Config struct {
	ListenAddr            string
	DataDir               string
	AllowedOrigins        []string
	AllowedHosts          []string
	MountsDir             string
	IsSecureCookie        bool
	EnableResourceActions bool
	HelmBinary            string
	PrometheusService     string
	LokiService           string
	EnablePortForward     bool
	EnableExec            bool
	PortForwardConfig     portforward.Config
}

type Application struct {
	cfg         Config
	store       *storage.Store
	vault       *kube.Vault
	registry    *clusters.Registry
	sessions    *security.SessionManager
	importMgr   *httpapi.ImportManager
	server      *httpapi.Server
	portForward *portforward.Manager
}

func NewApplication(ctx context.Context, cfg Config) (*Application, error) {
	if cfg.HelmBinary != "" {
		if !cfg.EnableResourceActions {
			return nil, errors.New("--helm-binary requires --enable-resource-actions")
		}
		if err := kube.ValidateHelmBinary(ctx, cfg.HelmBinary); err != nil {
			return nil, err
		}
	}
	if _, err := kube.ParsePrometheusService(cfg.PrometheusService); err != nil {
		return nil, err
	}
	if _, err := kube.ParseLokiService(cfg.LokiService); err != nil {
		return nil, err
	}
	if cfg.EnableExec {
		host, _, err := net.SplitHostPort(cfg.ListenAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return nil, errors.New("--enable-exec requires a loopback IP listen address")
		}
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	dbPath := filepath.Join(cfg.DataDir, "nodus.db")
	store, err := storage.Open(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite store: %w", err)
	}

	vaultDir := filepath.Join(cfg.DataDir, "credentials")
	vault, err := kube.NewVault(vaultDir)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("init vault: %w", err)
	}

	registry := clusters.NewRegistry(vault)
	forwarder, err := newPortForwardManager(cfg, registry)
	if err != nil {
		_ = store.Close()
		registry.Close()
		return nil, err
	}

	// Load existing clusters from DB
	dbClusters, err := store.Queries().ListClusters(ctx)
	if err != nil {
		_ = store.Close()
		registry.Close()
		return nil, fmt.Errorf("load clusters from db: %w", err)
	}

	for _, cl := range dbClusters {
		data, err := vault.ReadCredentials(cl.ID)
		if err != nil {
			log.Printf("[WARN] Failed to read credentials for cluster %s (%s): %v", cl.ID, cl.DisplayName, err)
			continue
		}
		insecure := cl.InsecureTls != 0
		_, err = registry.Register(cl.ID, cl.DisplayName, cl.ContextName, cl.ServerUrl, cl.Source, insecure, data)
		if err != nil {
			log.Printf("[WARN] Failed to register cluster %s (%s): %v", cl.ID, cl.DisplayName, err)
		}
	}

	sessions := security.NewSessionManager(security.DefaultSessionTTL)
	importMgr := httpapi.NewImportManager()

	guard := security.NewSecurityGuard(security.GuardConfig{
		AllowedHosts:   cfg.AllowedHosts,
		AllowedOrigins: cfg.AllowedOrigins,
		Sessions:       sessions,
		IsSecureCookie: cfg.IsSecureCookie,
	})

	mounts := httpapi.DiscoverMounts(cfg.MountsDir)

	srv, err := httpapi.NewServer(httpapi.ServerConfig{
		Store:                 store,
		Vault:                 vault,
		Registry:              registry,
		Sessions:              sessions,
		ImportMgr:             importMgr,
		SecurityGuard:         guard,
		Mounts:                mounts,
		IsSecureCookie:        cfg.IsSecureCookie,
		EnableResourceActions: cfg.EnableResourceActions,
		HelmBinary:            cfg.HelmBinary,
		PrometheusService:     cfg.PrometheusService,
		LokiService:           cfg.LokiService,
		PortForward:           forwarder,
		EnableExec:            cfg.EnableExec,
	})
	if err != nil {
		_ = store.Close()
		registry.Close()
		sessions.Close()
		importMgr.Close()
		return nil, fmt.Errorf("create http server: %w", err)
	}

	return &Application{
		cfg:         cfg,
		store:       store,
		vault:       vault,
		registry:    registry,
		sessions:    sessions,
		importMgr:   importMgr,
		server:      srv,
		portForward: forwarder,
	}, nil
}

func (a *Application) Start() error {
	addr := a.cfg.ListenAddr
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	log.Printf("[INFO] Starting Nodus server on %s", addr)
	return a.server.App().Listen(addr)
}

func (a *Application) Shutdown(timeout time.Duration) error {
	log.Printf("[INFO] Shutting down Nodus application...")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	a.server.CloseWSSessions()
	var forwardErr error
	if a.portForward != nil {
		forwardErr = a.portForward.Shutdown(ctx)
	}
	httpErr := a.server.App().ShutdownWithContext(ctx)
	a.registry.Close()
	a.sessions.Close()
	a.importMgr.Close()
	return errors.Join(forwardErr, httpErr, a.store.Close())
}

func ParseCommaList(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	res := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			res = append(res, p)
		}
	}
	return res
}
