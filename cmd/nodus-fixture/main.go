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
	resourceActions := flag.Bool("resource-action-scenarios", false, "Enable synthetic resource action writes in apps (action-demo-* ConfigMaps, manual-* Jobs, web-frontend scale/patch/rollback; no controller simulation)")
	bulkWorkloads := flag.Bool("bulk-workload-scenarios", false, "Enable 2 additional synthetic Deployments and 2 StatefulSets in apps for bulk scale/restart tests (use with --resource-action-scenarios; no controller simulation)")
	telemetry := flag.Bool("telemetry-scenarios", false, "Enable synthetic resource metrics and previous logs")
	capacity := flag.Bool("capacity-scenarios", false, "Enable synthetic capacity planning nodes, requests/limits, cordoned deficit, unassigned and completed Pods")
	prometheus := flag.Bool("prometheus-scenarios", false, "Enable synthetic GET-only Prometheus query_range proxy responses and age fixture Pod/Node >24h")
	loki := flag.Bool("loki-scenarios", false, "Enable synthetic nonpersistent SSAR and GET-only Loki query_range proxy responses")
	access := flag.Bool("access-scenarios", false, "Enable synthetic NetworkPolicies, Pod ServiceAccounts, and RBAC lists for access visibility")
	incidents := flag.Bool("incident-scenarios", false, "Enable synthetic incident diagnostics (diag-shop, diag-queue, diag-backup, PVCs, StorageClasses, node taints, scheduler Events)")
	storage := flag.Bool("storage-scenarios", false, "Enable synthetic StorageClass-PV-PVC-Pod relationships (store-cache, pv-store-cache, store-api, store-lazy, store-broken)")
	operations := flag.Bool("operations-scenarios", false, "Enable synthetic Stage 15-17 fixtures (quotas, limitranges, mixed workload requests, app-config/app-secret/data-pvc usages, CronJob/Job/Pod with stale UIDs)")
	reliability := flag.Bool("reliability-scenarios", false, "Enable synthetic Stage 22-24 fixtures (rel-api colocated Deployment, rel-solo StatefulSet, PDBs, local/unverified PVCs, rel-client->rel-server TCP 443 NetworkPolicies)")
	certificates := flag.Bool("certificate-scenarios", false, "Enable synthetic cert-manager certificates")
	portForward := flag.Bool("port-forward-scenarios", false, "Enable local synthetic port-forward TCP echo")
	helm := flag.Bool("helm-scenarios", false, "Enable synthetic Helm release history and preview data")
	gitops := flag.Bool("gitops-scenarios", false, "Enable synthetic Argo CD and Flux objects")
	fleetVariant := flag.Bool("fleet-variant", false, "Modify synthetic apps/web-frontend Deployment (image v2.0, replicas, CPU request, readinessProbe) for multi-cluster comparison")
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

	if *gitops {
		fakeSrv.EnableGitOpsScenarios()
	}
	if *helm {
		fakeSrv.EnableHelmScenarios()
	}
	if *resourceActions {
		fakeSrv.EnableResourceActionScenarios()
	}
	if *bulkWorkloads {
		fakeSrv.EnableBulkWorkloadScenarios()
	}

	if *telemetry {
		fakeSrv.EnableTelemetryScenarios()
	}

	if *capacity {
		fakeSrv.EnableCapacityScenarios()
	}

	if *prometheus {
		fakeSrv.EnablePrometheusScenarios()
	}

	if *loki {
		fakeSrv.EnableLokiScenarios()
	}

	if *access {
		fakeSrv.EnableAccessScenarios()
	}

	if *incidents {
		fakeSrv.EnableIncidentScenarios()
	}

	if *storage {
		fakeSrv.EnableStorageScenarios()
	}

	if *operations {
		fakeSrv.EnableOperationsScenarios()
	}

	if *reliability {
		fakeSrv.EnableReliabilityScenarios()
	}

	if *certificates {
		fakeSrv.EnableCertificateScenarios()
	}

	if *portForward {
		fakeSrv.EnablePortForwardScenarios()
	}
	if *fleetVariant {
		fakeSrv.EnableFleetVariant()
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
