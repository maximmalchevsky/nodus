package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"nodus/internal/fixture"
)

func main() {
	listenAddr := flag.String("listen", "127.0.0.1:8444", "Address for fake K8s API server to listen on")
	serverURL := flag.String("server-url", "", "Custom server URL to put into generated kubeconfig (default is actual listen address URL, e.g. https://host.docker.internal:8444 for Docker)")
	outDir := flag.String("out-dir", "./data/fixture", "Directory where fixture-kubeconfig.yaml will be written")
	acceptance := flag.Bool("acceptance-scenarios", false, "Enable test-only owner/node links, sidecar and completed init-container")
	diagnostics := flag.Bool("diagnostic-scenarios", false, "Enable fictional Pod diagnostic states and related Events for testing")
	discoveryScenarios := flag.Bool("discovery-scenarios", false, "Enable fictional API discovery, CRDs and Table scenarios")
	resourceActions := flag.Bool("resource-action-scenarios", false, "Enable synthetic ConfigMap creation for Browser tests")
	telemetry := flag.Bool("telemetry-scenarios", false, "Enable synthetic resource metrics and previous logs")
	certificates := flag.Bool("certificate-scenarios", false, "Enable synthetic cert-manager certificates")
	portForward := flag.Bool("port-forward-scenarios", false, "Enable local synthetic port-forward TCP echo")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0700); err != nil {
		log.Fatalf("[FATAL] Create fixture dir: %v", err)
	}

	fakeSrv, err := fixture.NewFakeK8sServer(*listenAddr)
	if err != nil {
		log.Fatalf("[FATAL] Start fake k8s server on %s: %v", *listenAddr, err)
	}
	defer fakeSrv.Close()
	if *acceptance {
		fakeSrv.EnableAcceptanceScenarios()
	}
	if *diagnostics {
		fakeSrv.EnableDiagnosticScenarios()
	}
	if *discoveryScenarios {
		fakeSrv.EnableAPIDiscoveryScenarios()
	}

	if *resourceActions {
		fakeSrv.EnableResourceActionScenarios()
	}

	if *telemetry {
		fakeSrv.EnableTelemetryScenarios()
	}

	if *certificates {
		fakeSrv.EnableCertificateScenarios()
	}

	if *portForward {
		fakeSrv.EnablePortForwardScenarios()
	}
	kubeconfigBytes, err := fakeSrv.GenerateKubeconfig("nodus-fixture", *serverURL)
	if err != nil {
		log.Fatalf("[FATAL] Generate fixture kubeconfig: %v", err)
	}

	configPath := filepath.Join(*outDir, "fixture-kubeconfig.yaml")
	if err := os.WriteFile(configPath, kubeconfigBytes, 0600); err != nil {
		log.Fatalf("[FATAL] Write fixture kubeconfig: %v", err)
	}

	fmt.Println("==================================================================")
	fmt.Printf("Nodus Fake Kubernetes API Server running at: %s\n", fakeSrv.URL)
	fmt.Printf("Generated test kubeconfig: %s\n", configPath)
	fmt.Println("Context: nodus-fixture")
	fmt.Println("Contains: 4 namespaces (default, apps, kube-system, forbidden)")
	fmt.Println("          2 nodes (node-worker-1, node-worker-2)")
	fmt.Println("          2 pods in namespace 'apps' with live logs")
	fmt.Println("Press Ctrl+C to stop.")
	fmt.Println("==================================================================")

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	<-sigChan

	fmt.Println("\nStopping fake server...")
}
