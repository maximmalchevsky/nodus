package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nodus/internal/app"
	"nodus/internal/portforward"
)

func main() {
	listenAddr := flag.String("listen", "127.0.0.1:8080", "Server listen address (e.g. 127.0.0.1:8080)")
	dataDir := flag.String("data-dir", "./data", "Directory for SQLite database and credentials vault")
	allowedOrigins := flag.String("allowed-origins", "http://localhost:5173,http://127.0.0.1:5173,http://localhost:8080,http://127.0.0.1:8080", "Comma-separated allowed Origins for CORS/WS")
	allowedHosts := flag.String("allowed-hosts", "localhost:8080,127.0.0.1:8080,localhost:5173,127.0.0.1:5173", "Comma-separated allowed Host headers")
	mountsDir := flag.String("mounts-dir", "./mounts", "Directory containing allowed read-only kubeconfig mounts")
	secureCookie := flag.Bool("secure-cookie", false, "Require HTTPS Secure attribute for session cookie")
	resourceActions := flag.Bool("enable-resource-actions", false, "Enable opt-in Kubernetes resource actions")

	helmBinary := flag.String("helm-binary", "", "Absolute path to Helm 4 for opt-in rollback and uninstall (requires --enable-resource-actions)")
	prometheusService := flag.String("prometheus-service", "", "Optional cluster-local Prometheus service locator (namespace/service:port) queried via each cluster's Kubernetes API proxy")
	lokiService := flag.String("loki-service", "", "Optional cluster-local Loki service locator (namespace/service:port) queried via each cluster's Kubernetes API proxy")
	enableExec := flag.Bool("enable-exec", false, "Allow interactive Pod terminals (loopback only)")
	enableForward := flag.Bool("enable-port-forward", false, "Enable native localhost Kubernetes port-forward")
	firstPort := flag.Uint("port-forward-first-port", portforward.DefaultFirstPort, "First local port in the port-forward pool")
	lastPort := flag.Uint("port-forward-last-port", portforward.DefaultLastPort, "Last local port in the port-forward pool")
	flag.Parse()
	if *enableForward && (*firstPort < 1024 || *lastPort > 65535 || *lastPort < *firstPort) {
		log.Fatal("[FATAL] Invalid port-forward range")
	}

	cfg := app.Config{
		ListenAddr:            *listenAddr,
		DataDir:               *dataDir,
		AllowedOrigins:        app.ParseCommaList(*allowedOrigins),
		AllowedHosts:          app.ParseCommaList(*allowedHosts),
		MountsDir:             *mountsDir,
		IsSecureCookie:        *secureCookie,
		EnableResourceActions: *resourceActions,
		HelmBinary:            *helmBinary,
		PrometheusService:     *prometheusService,
		LokiService:           *lokiService,
		EnableExec:            *enableExec,
		EnablePortForward:     *enableForward,
		PortForwardConfig:     portforward.Config{FirstPort: uint16(*firstPort), LastPort: uint16(*lastPort)},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		log.Fatalf("[FATAL] Failed to initialize application: %v", err)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-sigChan
		cancel()
		log.Printf("[INFO] Received termination signal, initiating graceful shutdown...")
		if err := application.Shutdown(10 * time.Second); err != nil {
			log.Printf("[ERROR] Shutdown error: %v", err)
		}
	}()

	if err := application.Start(); err != nil {
		log.Fatalf("[FATAL] Server run error: %v", err)
	}
	if ctx.Err() != nil {
		<-shutdownDone
	}
}
