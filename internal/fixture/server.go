package fixture

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type FakeK8sServer struct {
	Server        *httptest.Server
	CACertPEM     []byte
	URL           string
	Token         string
	apiDiscovery  *apiFixtureData
	helmScenarios atomic.Bool
	mu            sync.RWMutex
	mutationCount int64 // Atomic counter to prove Kube receives ONLY read-only GET requests

	// Core v1
	nodes                    []corev1.Node
	nsList                   []corev1.Namespace
	persistentVolumes        []corev1.PersistentVolume
	pods                     []corev1.Pod
	events                   []corev1.Event
	services                 []corev1.Service
	configMaps               []corev1.ConfigMap
	resourceActionScenarios  bool
	telemetryScenarios       bool
	prometheusScenarios      atomic.Bool
	lokiScenarios            atomic.Bool
	accessScenarios          atomic.Bool
	incidentScenarios        atomic.Bool
	storageScenarios         atomic.Bool
	operationsScenarios      atomic.Bool
	reliabilityScenarios     atomic.Bool
	lokiProxyRequests        atomic.Int64
	certificateScenarios     atomic.Bool
	portForwardScenarios     atomic.Bool
	networkRelationScenarios atomic.Bool
	secrets                  []corev1.Secret
	pvcs                     []corev1.PersistentVolumeClaim

	// Apps v1
	deployments  []appsv1.Deployment
	replicaSets  []appsv1.ReplicaSet
	statefulSets []appsv1.StatefulSet
	daemonSets   []appsv1.DaemonSet

	// Batch v1
	jobs     []batchv1.Job
	cronJobs []batchv1.CronJob

	// Networking v1
	ingresses       []networkingv1.Ingress
	networkPolicies []networkingv1.NetworkPolicy
}

func NewFakeK8sServer(listenAddr ...string) (*FakeK8sServer, error) {
	caCert, caKey, caPEM, err := generateCA()
	if err != nil {
		return nil, fmt.Errorf("generate CA: %w", err)
	}

	serverCertPEM, serverKeyPEM, err := generateServerCert(caCert, caKey)
	if err != nil {
		return nil, fmt.Errorf("generate server cert: %w", err)
	}

	tlsCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("load keypair: %w", err)
	}

	fks := &FakeK8sServer{
		CACertPEM: caPEM,
		Token:     "nodus-test-token-opaque",
	}
	fks.seedData()

	mux := http.NewServeMux()
	mux.HandleFunc("/version", fks.handleVersion)

	// Generic middleware-like dispatcher for standard k8s paths
	mux.HandleFunc("/", fks.handleK8sRoot)

	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}

	if len(listenAddr) > 0 && listenAddr[0] != "" {
		ln, err := net.Listen("tcp", listenAddr[0])
		if err != nil {
			return nil, fmt.Errorf("listen on %s: %w", listenAddr[0], err)
		}
		srv.Listener = ln
	}

	srv.StartTLS()

	fks.Server = srv
	fks.URL = srv.URL
	return fks, nil
}

func (f *FakeK8sServer) Close() {
	if f.Server != nil {
		f.Server.Close()
	}
}

// MutationCount returns the number of non-GET / non-HEAD requests sent to the fake cluster.
func (f *FakeK8sServer) MutationCount() int64 {
	return atomic.LoadInt64(&f.mutationCount)
}

func (f *FakeK8sServer) seedData() {
	now := metav1.Now()

	// 1. Namespaces (Preserve original 4 namespaces: default, apps, kube-system, forbidden)
	f.nsList = []corev1.Namespace{
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
			ObjectMeta: metav1.ObjectMeta{Name: "default", CreationTimestamp: now, ResourceVersion: "100"},
			Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
			ObjectMeta: metav1.ObjectMeta{Name: "apps", CreationTimestamp: now, ResourceVersion: "101"},
			Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
			ObjectMeta: metav1.ObjectMeta{Name: "kube-system", CreationTimestamp: now, ResourceVersion: "102"},
			Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
		},
		{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
			ObjectMeta: metav1.ObjectMeta{Name: "forbidden", CreationTimestamp: now, ResourceVersion: "103"},
			Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
		},
	}

	// 2. Nodes (Preserve original 2 nodes: node-worker-1, node-worker-2)
	f.nodes = []corev1.Node{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "node-worker-1",
				CreationTimestamp: now,
				ResourceVersion:   "201",
				Labels: map[string]string{
					"kubernetes.io/hostname":         "node-worker-1",
					"node-role.kubernetes.io/worker": "",
				},
			},
			Status: corev1.NodeStatus{
				Phase: corev1.NodeRunning,
				Conditions: []corev1.NodeCondition{
					{
						Type:   corev1.NodeReady,
						Status: corev1.ConditionTrue,
						Reason: "KubeletReady",
					},
				},
			},
		},
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "node-worker-2",
				CreationTimestamp: now,
				ResourceVersion:   "202",
				Labels: map[string]string{
					"kubernetes.io/hostname":         "node-worker-2",
					"node-role.kubernetes.io/worker": "",
				},
			},
			Status: corev1.NodeStatus{
				Phase: corev1.NodeRunning,
				Conditions: []corev1.NodeCondition{
					{
						Type:   corev1.NodeReady,
						Status: corev1.ConditionTrue,
						Reason: "KubeletReady",
					},
				},
			},
		},
	}

	// 3. PersistentVolumes
	f.persistentVolumes = []corev1.PersistentVolume{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolume"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "pv-data-01",
				CreationTimestamp: now,
				ResourceVersion:   "251",
			},
			Spec: corev1.PersistentVolumeSpec{
				Capacity: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("10Gi"),
				},
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				PersistentVolumeSource: corev1.PersistentVolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: "/data/pv01"},
				},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		},
	}

	// 4. Pods (Preserve original 2 pods: web-frontend-7f98d, backend-api-54a8b)
	f.pods = []corev1.Pod{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "web-frontend-7f98d",
				Namespace:         "apps",
				UID:               "pod-uid-frontend-01",
				CreationTimestamp: now,
				ResourceVersion:   "301",
				Labels: map[string]string{
					"app": "frontend",
				},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "frontend", Image: "ghcr.io/nodus/frontend:v1.0"},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "frontend",
						Ready: true,
						State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}},
					},
				},
			},
		},
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "backend-api-54a8b",
				Namespace:         "apps",
				UID:               "pod-uid-backend-02",
				CreationTimestamp: now,
				ResourceVersion:   "302",
				Labels: map[string]string{
					"app": "backend",
				},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "api", Image: "ghcr.io/nodus/api:v1.0"},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "api",
						Ready: true,
						State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}},
					},
				},
			},
		},
	}

	// 5. Events
	f.events = []corev1.Event{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "web-frontend-started",
				Namespace:         "apps",
				UID:               "event-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "401",
			},
			InvolvedObject: corev1.ObjectReference{
				Kind:      "Pod",
				Namespace: "apps",
				Name:      "web-frontend-7f98d",
				UID:       "pod-uid-frontend-01",
			},
			Reason:  "Started",
			Message: "Started container frontend",
			Type:    "Normal",
		},
	}

	// 6. Services
	f.services = []corev1.Service{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "web-service",
				Namespace:         "apps",
				UID:               "svc-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "501",
			},
			Spec: corev1.ServiceSpec{
				Type: corev1.ServiceTypeClusterIP,
				Ports: []corev1.ServicePort{
					{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080)},
				},
				Selector: map[string]string{"app": "frontend"},
			},
		},
	}

	// 7. ConfigMaps
	f.configMaps = []corev1.ConfigMap{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "app-config",
				Namespace:         "apps",
				UID:               "cm-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "601",
			},
			Data: map[string]string{
				"config.json": `{"env":"production"}`,
			},
		},
	}

	// 8. Secrets (CANARY test secret with plaintext, base64, and last-applied-configuration annotation)
	// Must NEVER leak into REST list, get, YAML, WS, or logs!
	f.secrets = []corev1.Secret{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "app-secrets",
				Namespace:         "apps",
				UID:               "sec-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "701",
				Annotations: map[string]string{
					"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"supersecret":"canary-last-applied-annotation-value"}}`,
					"custom.company.io/leak":                           "canary-annotation-leak",
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"api-key":    []byte("canary-plaintext-secret-token"),
				"binary.dat": {0x00, 0xFF, 0xFE, 0x42},
			},
			StringData: map[string]string{
				"db-password": "canary-db-password-string-data",
			},
		},
	}

	// 9. PersistentVolumeClaims
	f.pvcs = []corev1.PersistentVolumeClaim{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "data-pvc",
				Namespace:         "apps",
				UID:               "pvc-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "801",
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
	}

	// 10. Deployments
	f.deployments = []appsv1.Deployment{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "web-frontend",
				Namespace:         "apps",
				UID:               "deploy-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "901",
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: func() *int32 { r := int32(2); return &r }(),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v1.0"}},
					},
				},
			},
		},
	}

	// 11. ReplicaSets
	f.replicaSets = []appsv1.ReplicaSet{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "web-frontend-7f98d",
				Namespace:         "apps",
				UID:               "rs-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1001",
			},
			Spec: appsv1.ReplicaSetSpec{
				Replicas: func() *int32 { r := int32(2); return &r }(),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v1.0"}},
					},
				},
			},
		},
	}

	// 12. StatefulSets
	f.statefulSets = []appsv1.StatefulSet{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "db-cluster",
				Namespace:         "apps",
				UID:               "sts-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1101",
			},
			Spec: appsv1.StatefulSetSpec{
				Replicas: func() *int32 { r := int32(1); return &r }(),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "db"}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "postgres", Image: "postgres:16"}},
					},
				},
			},
		},
	}

	// 13. DaemonSets
	f.daemonSets = []appsv1.DaemonSet{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "node-exporter",
				Namespace:         "kube-system",
				UID:               "ds-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1201",
			},
			Spec: appsv1.DaemonSetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "node-exporter"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "node-exporter"}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "exporter", Image: "prom/node-exporter:v1.7.0"}},
					},
				},
			},
		},
	}

	// 14. Jobs
	f.jobs = []batchv1.Job{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "db-migrate",
				Namespace:         "apps",
				UID:               "job-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1301",
			},
			Spec: batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						RestartPolicy: corev1.RestartPolicyOnFailure,
						Containers:    []corev1.Container{{Name: "migrate", Image: "migrate/migrate"}},
					},
				},
			},
		},
	}

	// 15. CronJobs
	f.cronJobs = []batchv1.CronJob{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "backup-nightly",
				Namespace:         "apps",
				UID:               "cron-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1401",
			},
			Spec: batchv1.CronJobSpec{
				Schedule: "0 2 * * *",
				JobTemplate: batchv1.JobTemplateSpec{
					Spec: batchv1.JobSpec{
						Template: corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								RestartPolicy: corev1.RestartPolicyOnFailure,
								Containers:    []corev1.Container{{Name: "backup", Image: "backup:v1"}},
							},
						},
					},
				},
			},
		},
	}

	// 16. Ingresses
	pathTypePrefix := networkingv1.PathTypePrefix
	f.ingresses = []networkingv1.Ingress{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "web-ingress",
				Namespace:         "apps",
				UID:               "ing-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1501",
			},
			Spec: networkingv1.IngressSpec{
				Rules: []networkingv1.IngressRule{
					{
						Host: "example.local",
						IngressRuleValue: networkingv1.IngressRuleValue{
							HTTP: &networkingv1.HTTPIngressRuleValue{
								Paths: []networkingv1.HTTPIngressPath{
									{
										Path:     "/",
										PathType: &pathTypePrefix,
										Backend: networkingv1.IngressBackend{
											Service: &networkingv1.IngressServiceBackend{
												Name: "web-service",
												Port: networkingv1.ServiceBackendPort{Number: 80},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	// 17. NetworkPolicies
	f.networkPolicies = []networkingv1.NetworkPolicy{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              "default-deny-ingress",
				Namespace:         "apps",
				UID:               "netpol-uid-01",
				CreationTimestamp: now,
				ResourceVersion:   "1601",
			},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			},
		},
	}
}

func (f *FakeK8sServer) checkAuth(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ") == f.Token
	}
	return false
}

func (f *FakeK8sServer) handleVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !f.isNonPersistentLokiSSAR(r) {
		atomic.AddInt64(&f.mutationCount, 1)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"major":      "1",
		"minor":      "36",
		"gitVersion": "v1.36.0",
		"platform":   "linux/amd64",
	})
}

// handleK8sRoot routes requests for all 17 canonical Kubernetes resources.
func (f *FakeK8sServer) handleK8sRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !f.isNonPersistentLokiSSAR(r) {
		atomic.AddInt64(&f.mutationCount, 1)
	}

	if !f.checkAuth(r) {
		http.Error(w, `{"kind":"Status","status":"Failure","message":"Unauthorized","code":401}`, http.StatusUnauthorized)
		return
	}

	path := r.URL.Path
	if f.helmScenarios.Load() && f.handleHelmWrite(w, r) {
		return
	}
	if f.handleNetworkRelationFixture(w, r) {
		return
	}
	if f.handlePortForwardFixture(w, r) {
		return
	}
	if f.handleCertificateFixture(w, r) {
		return
	}
	if f.handleTelemetryFixture(w, r) {
		return
	}
	if f.handlePrometheusFixture(w, r) {
		return
	}
	if f.handleLokiFixture(w, r) {
		return
	}
	if f.handleAccessFixture(w, r) {
		return
	}
	if f.handleStorageClassFixture(w, r) {
		return
	}
	if f.handleOperationsFixture(w, r) {
		return
	}
	if f.handleReliabilityFixture(w, r) {
		return
	}
	if f.handleActionFixture(w, r) {
		return
	}
	if f.handleAPIDiscovery(w, r) {
		return
	}

	// Check if this is a pod logs request: /api/v1/namespaces/{ns}/pods/{name}/log
	if strings.HasPrefix(path, "/api/v1/namespaces/") && strings.HasSuffix(path, "/log") {
		trimmed := strings.TrimPrefix(path, "/api/v1/namespaces/")
		trimmed = strings.TrimSuffix(trimmed, "/log")
		parts := strings.Split(trimmed, "/")
		if len(parts) == 3 && parts[1] == "pods" {
			f.handlePodLogs(w, r, parts[0], parts[2])
			return
		}
	}

	// 1. Cluster scoped resources:
	// /api/v1/nodes, /api/v1/namespaces, /api/v1/persistentvolumes
	// /api/v1/watch/nodes, /api/v1/watch/namespaces, /api/v1/watch/persistentvolumes
	if f.handleClusterScopedRoutes(w, r, path) {
		return
	}

	// 2. Namespaced resources across core/v1, apps/v1, batch/v1, networking.k8s.io/v1
	if f.handleNamespacedRoutes(w, r, path) {
		return
	}

	http.NotFound(w, r)
}

func (f *FakeK8sServer) handleClusterScopedRoutes(w http.ResponseWriter, r *http.Request, path string) bool {
	routes := []struct {
		prefix string
		kind   string
	}{
		{"/api/v1/nodes", "Node"},
		{"/api/v1/namespaces", "Namespace"},
		{"/api/v1/persistentvolumes", "PersistentVolume"},
	}

	for _, route := range routes {
		watchPrefix := "/api/v1/watch/" + strings.TrimPrefix(route.prefix, "/api/v1/")
		if path == watchPrefix || (path == route.prefix && r.URL.Query().Get("watch") == "true") {
			f.handleWatchNamespace(w, r, route.kind, "")
			return true
		}

		if path == route.prefix {
			// List
			f.serveClusterList(w, r, route.kind)
			return true
		}

		if strings.HasPrefix(path, route.prefix+"/") {
			// Get single namespace, but check if it's actually a namespaced resource path like /api/v1/namespaces/apps/pods
			trimmed := strings.TrimPrefix(path, route.prefix+"/")
			if route.kind == "Namespace" && strings.Contains(trimmed, "/") {
				// Let handleNamespacedRoutes handle it!
				continue
			}
			f.serveClusterGet(w, route.kind, trimmed)
			return true
		}
	}

	return false
}

type continuationToken struct {
	Resource string `json:"r"`
	NS       string `json:"ns,omitempty"`
	RV       string `json:"rv"`
	Offset   int    `json:"o"`
}

func encodeContinue(resource, ns, rv string, offset int) string {
	tok := continuationToken{
		Resource: resource,
		NS:       ns,
		RV:       rv,
		Offset:   offset,
	}
	b, _ := json.Marshal(tok)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeContinue(raw, expectedResource, expectedNS, expectedRV string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		b, err = base64.URLEncoding.DecodeString(raw)
		if err != nil {
			b, err = base64.StdEncoding.DecodeString(raw)
			if err != nil {
				return 0, errors.New("invalid continue token encoding")
			}
		}
	}
	var tok continuationToken
	if err := json.Unmarshal(b, &tok); err != nil {
		return 0, errors.New("invalid continue token format")
	}
	if tok.Resource != expectedResource || tok.NS != expectedNS {
		return 0, errors.New("continue token does not match resource or namespace")
	}
	if tok.RV != expectedRV {
		return 0, errors.New("continue token resourceVersion mismatch")
	}
	if tok.Offset < 0 {
		return 0, errors.New("invalid negative continue token offset")
	}
	return tok.Offset, nil
}

func paginateList[T any](w http.ResponseWriter, r *http.Request, resourceKey, ns, rv string, allItems []T) (paged []T, nextContinue string, ok bool) {
	limitStr := r.URL.Query().Get("limit")
	var limit int64
	if limitStr != "" {
		parsedLimit, err := strconv.ParseInt(limitStr, 10, 64)
		if err != nil || parsedLimit < 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusBadRequest,
				Reason:   metav1.StatusReasonBadRequest,
				Message:  fmt.Sprintf("invalid limit parameter: %s", limitStr),
			})
			return nil, "", false
		}
		limit = parsedLimit
	}

	rawContinue := r.URL.Query().Get("continue")
	offset, err := decodeContinue(rawContinue, resourceKey, ns, rv)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
			Status:   metav1.StatusFailure,
			Code:     http.StatusBadRequest,
			Reason:   metav1.StatusReasonBadRequest,
			Message:  fmt.Sprintf("continue key is invalid: %v", err),
		})
		return nil, "", false
	}

	total := len(allItems)
	if offset > total {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
			Status:   metav1.StatusFailure,
			Code:     http.StatusBadRequest,
			Reason:   metav1.StatusReasonBadRequest,
			Message:  fmt.Sprintf("continue key is invalid: offset %d exceeds total %d", offset, total),
		})
		return nil, "", false
	}

	if limit <= 0 || int64(total-offset) <= limit {
		paged = allItems[offset:total]
		nextContinue = ""
	} else {
		end := offset + int(limit)
		paged = allItems[offset:end]
		nextContinue = encodeContinue(resourceKey, ns, rv, end)
	}

	if paged == nil {
		paged = []T{}
	}
	return paged, nextContinue, true
}

func (f *FakeK8sServer) serveClusterList(w http.ResponseWriter, r *http.Request, kind string) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.RLock()
	defer f.mu.RUnlock()

	switch kind {
	case "Node":
		rv := "202"
		items, cont, ok := paginateList(w, r, "nodes", "", rv, f.nodes)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.NodeList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NodeList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})
	case "Namespace":
		rv := "103"
		items, cont, ok := paginateList(w, r, "namespaces", "", rv, f.nsList)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.NamespaceList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})
	case "PersistentVolume":
		rv := "251"
		items, cont, ok := paginateList(w, r, "persistentvolumes", "", rv, f.persistentVolumes)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})
	}
}

// ResetData restores the default seed data.
func (f *FakeK8sServer) ResetData() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedData()
}

// SeedAdditionalItems generates and appends count synthetic valid items for the specified resource key.
func (f *FakeK8sServer) SeedAdditionalItems(resourceKey string, count int) error {
	if count <= 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	now := metav1.Now()
	key := strings.ToLower(resourceKey)
	switch key {
	case "nodes", "node":
		base := f.nodes[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.nodes) + 1
			item.Name = fmt.Sprintf("node-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("node-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("20%02d", idx)
			item.CreationTimestamp = now
			item.Labels = map[string]string{
				"kubernetes.io/hostname":         item.Name,
				"node-role.kubernetes.io/worker": "",
			}
			f.nodes = append(f.nodes, item)
		}
	case "namespaces", "namespace":
		base := f.nsList[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.nsList) + 1
			item.Name = fmt.Sprintf("ns-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("ns-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("10%02d", idx)
			item.CreationTimestamp = now
			f.nsList = append(f.nsList, item)
		}
	case "persistentvolumes", "persistentvolume":
		base := f.persistentVolumes[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.persistentVolumes) + 1
			item.Name = fmt.Sprintf("pv-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("pv-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("25%02d", idx)
			item.CreationTimestamp = now
			f.persistentVolumes = append(f.persistentVolumes, item)
		}
	case "pods", "pod":
		base := f.pods[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.pods) + 1
			item.Name = fmt.Sprintf("pod-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("pod-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("30%02d", idx)
			item.CreationTimestamp = now
			f.pods = append(f.pods, item)
		}
	case "events", "event":
		base := f.events[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.events) + 1
			item.Name = fmt.Sprintf("event-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("event-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("40%02d", idx)
			item.CreationTimestamp = now
			f.events = append(f.events, item)
		}
	case "services", "service":
		base := f.services[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.services) + 1
			item.Name = fmt.Sprintf("service-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("svc-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("50%02d", idx)
			item.CreationTimestamp = now
			f.services = append(f.services, item)
		}
	case "configmaps", "configmap":
		base := f.configMaps[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.configMaps) + 1
			item.Name = fmt.Sprintf("configmap-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("cm-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("60%02d", idx)
			item.CreationTimestamp = now
			f.configMaps = append(f.configMaps, item)
		}
	case "secrets", "secret":
		base := f.secrets[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.secrets) + 1
			item.Name = fmt.Sprintf("secret-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("sec-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("70%02d", idx)
			item.CreationTimestamp = now
			item.Data = map[string][]byte{"extra-key": []byte(fmt.Sprintf("secret-val-%d", idx))}
			item.StringData = nil
			f.secrets = append(f.secrets, item)
		}
	case "persistentvolumeclaims", "persistentvolumeclaim":
		base := f.pvcs[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.pvcs) + 1
			item.Name = fmt.Sprintf("pvc-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("pvc-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("80%02d", idx)
			item.CreationTimestamp = now
			f.pvcs = append(f.pvcs, item)
		}
	case "deployments", "deployment":
		base := f.deployments[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.deployments) + 1
			item.Name = fmt.Sprintf("deployment-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("deploy-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("90%02d", idx)
			item.CreationTimestamp = now
			f.deployments = append(f.deployments, item)
		}
	case "replicasets", "replicaset":
		base := f.replicaSets[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.replicaSets) + 1
			item.Name = fmt.Sprintf("replicaset-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("rs-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("10%02d", idx)
			item.CreationTimestamp = now
			f.replicaSets = append(f.replicaSets, item)
		}
	case "statefulsets", "statefulset":
		base := f.statefulSets[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.statefulSets) + 1
			item.Name = fmt.Sprintf("statefulset-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("ss-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("11%02d", idx)
			item.CreationTimestamp = now
			f.statefulSets = append(f.statefulSets, item)
		}
	case "daemonsets", "daemonset":
		base := f.daemonSets[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.daemonSets) + 1
			item.Name = fmt.Sprintf("daemonset-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("ds-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("12%02d", idx)
			item.CreationTimestamp = now
			f.daemonSets = append(f.daemonSets, item)
		}
	case "jobs", "job":
		base := f.jobs[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.jobs) + 1
			item.Name = fmt.Sprintf("job-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("job-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("13%02d", idx)
			item.CreationTimestamp = now
			f.jobs = append(f.jobs, item)
		}
	case "cronjobs", "cronjob":
		base := f.cronJobs[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.cronJobs) + 1
			item.Name = fmt.Sprintf("cronjob-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("cron-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("14%02d", idx)
			item.CreationTimestamp = now
			f.cronJobs = append(f.cronJobs, item)
		}
	case "ingresses", "ingress":
		base := f.ingresses[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.ingresses) + 1
			item.Name = fmt.Sprintf("ingress-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("ing-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("15%02d", idx)
			item.CreationTimestamp = now
			f.ingresses = append(f.ingresses, item)
		}
	case "networkpolicies", "networkpolicy":
		base := f.networkPolicies[0]
		for i := 1; i <= count; i++ {
			item := base
			idx := len(f.networkPolicies) + 1
			item.Name = fmt.Sprintf("networkpolicy-extra-%d", idx)
			item.UID = types.UID(fmt.Sprintf("netpol-uid-extra-%d", idx))
			item.ResourceVersion = fmt.Sprintf("16%02d", idx)
			item.CreationTimestamp = now
			f.networkPolicies = append(f.networkPolicies, item)
		}
	default:
		return fmt.Errorf("unknown resource %s", resourceKey)
	}
	return nil
}

func (f *FakeK8sServer) serveClusterGet(w http.ResponseWriter, kind, name string) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	switch kind {
	case "Node":
		for _, n := range f.nodes {
			if n.Name == name {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(n)
				return
			}
		}
	case "Namespace":
		for _, ns := range f.nsList {
			if ns.Name == name {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(ns)
				return
			}
		}
	case "PersistentVolume":
		for _, pv := range f.persistentVolumes {
			if pv.Name == name {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(pv)
				return
			}
		}
	}

	http.Error(w, fmt.Sprintf(`{"kind":"Status","status":"Failure","message":"%s not found","code":404}`, kind), http.StatusNotFound)
}

func (f *FakeK8sServer) handleNamespacedRoutes(w http.ResponseWriter, r *http.Request, path string) bool {
	// Possible API group prefixes:
	// /api/v1/... (pods, events, services, configmaps, secrets, persistentvolumeclaims)
	// /apis/apps/v1/... (deployments, replicasets, statefulsets, daemonsets)
	// /apis/batch/v1/... (jobs, cronjobs)
	// /apis/networking.k8s.io/v1/... (ingresses, networkpolicies)

	apiPrefixes := []struct {
		prefix string
		group  string
	}{
		{"/api/v1", ""},
		{"/apis/apps/v1", "apps"},
		{"/apis/batch/v1", "batch"},
		{"/apis/networking.k8s.io/v1", "networking.k8s.io"},
	}

	for _, ap := range apiPrefixes {
		if !strings.HasPrefix(path, ap.prefix) {
			continue
		}

		rel := strings.TrimPrefix(path, ap.prefix)

		// Check all-namespaces list or watch:
		// e.g. /api/v1/pods OR /api/v1/watch/pods
		isWatch := false
		if strings.HasPrefix(rel, "/watch/") {
			isWatch = true
			rel = strings.TrimPrefix(rel, "/watch")
		} else if r.URL.Query().Get("watch") == "true" {
			isWatch = true
		}

		// Rel is now like /pods or /namespaces/apps/pods or /namespaces/apps/pods/web-frontend
		parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")

		// Case A: All-namespaces list: /api/v1/pods
		if len(parts) == 1 && parts[0] != "" {
			res := parts[0]
			if isWatch {
				f.handleWatchNamespace(w, r, res, "")
				return true
			}
			f.serveNamespacedList(w, r, res, "")
			return true
		}

		// Case B: Namespaced list or single get: /api/v1/namespaces/{ns}/{res}[/{name}]
		if len(parts) >= 3 && parts[0] == "namespaces" {
			ns := parts[1]
			res := parts[2]

			// RBAC 403 test guard for 'forbidden' namespace
			if ns == "forbidden" {
				http.Error(w, fmt.Sprintf(`{"kind":"Status","status":"Failure","message":"%s is forbidden: User cannot list resource in namespace \"forbidden\"","code":403,"reason":"Forbidden"}`, res), http.StatusForbidden)
				return true
			}

			if len(parts) == 3 {
				// List or watch within namespace
				if isWatch {
					f.handleWatchNamespace(w, r, res, ns)
					return true
				}
				f.serveNamespacedList(w, r, res, ns)
				return true
			}

			if len(parts) == 4 {
				// Get single resource
				name := parts[3]
				f.serveNamespacedGet(w, res, ns, name)
				return true
			}
		}
	}

	return false
}

func (f *FakeK8sServer) serveNamespacedList(w http.ResponseWriter, r *http.Request, resource, ns string) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.RLock()
	defer f.mu.RUnlock()

	resKey := strings.ToLower(resource)
	switch resKey {
	case "pods":
		var all []corev1.Pod
		for _, p := range f.pods {
			if ns == "" || p.Namespace == ns {
				all = append(all, p)
			}
		}
		rv := "302"
		items, cont, ok := paginateList(w, r, "pods", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.PodList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "events":
		var all []corev1.Event
		for _, e := range f.events {
			if ns == "" || e.Namespace == ns {
				all = append(all, e)
			}
		}
		rv := "401"
		items, cont, ok := paginateList(w, r, "events", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.EventList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "services":
		var all []corev1.Service
		for _, s := range f.services {
			if ns == "" || s.Namespace == ns {
				all = append(all, s)
			}
		}
		rv := "501"
		items, cont, ok := paginateList(w, r, "services", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.ServiceList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "configmaps":
		var all []corev1.ConfigMap
		for _, cm := range f.configMaps {
			if ns == "" || cm.Namespace == ns {
				all = append(all, cm)
			}
		}
		rv := "601"
		items, cont, ok := paginateList(w, r, "configmaps", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.ConfigMapList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMapList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "secrets":
		var all []corev1.Secret
		selector, err := labels.Parse(r.URL.Query().Get("labelSelector"))
		if err != nil {
			apiFixtureStatus(w, 400)
			return
		}
		for _, s := range f.secrets {
			if (ns == "" || s.Namespace == ns) && selector.Matches(labels.Set(s.Labels)) {
				all = append(all, s)
			}
		}
		rv := "701"
		items, cont, ok := paginateList(w, r, "secrets", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.SecretList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "persistentvolumeclaims":
		var all []corev1.PersistentVolumeClaim
		for _, pvc := range f.pvcs {
			if ns == "" || pvc.Namespace == ns {
				all = append(all, pvc)
			}
		}
		rv := "801"
		items, cont, ok := paginateList(w, r, "persistentvolumeclaims", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaimList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "deployments":
		var all []appsv1.Deployment
		for _, d := range f.deployments {
			if ns == "" || d.Namespace == ns {
				all = append(all, d)
			}
		}
		rv := "901"
		items, cont, ok := paginateList(w, r, "deployments", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "replicasets":
		var all []appsv1.ReplicaSet
		for _, rs := range f.replicaSets {
			if ns == "" || rs.Namespace == ns {
				all = append(all, rs)
			}
		}
		rv := "1001"
		items, cont, ok := paginateList(w, r, "replicasets", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "statefulsets":
		var all []appsv1.StatefulSet
		for _, ss := range f.statefulSets {
			if ns == "" || ss.Namespace == ns {
				all = append(all, ss)
			}
		}
		rv := "1101"
		items, cont, ok := paginateList(w, r, "statefulsets", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(appsv1.StatefulSetList{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSetList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "daemonsets":
		var all []appsv1.DaemonSet
		for _, ds := range f.daemonSets {
			if ns == "" || ds.Namespace == ns {
				all = append(all, ds)
			}
		}
		rv := "1201"
		items, cont, ok := paginateList(w, r, "daemonsets", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(appsv1.DaemonSetList{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSetList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "jobs":
		var all []batchv1.Job
		for _, j := range f.jobs {
			if ns == "" || j.Namespace == ns {
				all = append(all, j)
			}
		}
		rv := "1301"
		items, cont, ok := paginateList(w, r, "jobs", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(batchv1.JobList{
			TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "JobList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "cronjobs":
		var all []batchv1.CronJob
		for _, cj := range f.cronJobs {
			if ns == "" || cj.Namespace == ns {
				all = append(all, cj)
			}
		}
		rv := "1401"
		items, cont, ok := paginateList(w, r, "cronjobs", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(batchv1.CronJobList{
			TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJobList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "ingresses":
		var all []networkingv1.Ingress
		for _, ing := range f.ingresses {
			if ns == "" || ing.Namespace == ns {
				all = append(all, ing)
			}
		}
		rv := "1501"
		items, cont, ok := paginateList(w, r, "ingresses", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(networkingv1.IngressList{
			TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	case "networkpolicies":
		var all []networkingv1.NetworkPolicy
		for _, np := range f.networkPolicies {
			if ns == "" || np.Namespace == ns {
				all = append(all, np)
			}
		}
		rv := "1601"
		items, cont, ok := paginateList(w, r, "networkpolicies", ns, rv, all)
		if !ok {
			return
		}
		_ = json.NewEncoder(w).Encode(networkingv1.NetworkPolicyList{
			TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicyList"},
			ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: cont},
			Items:    items,
		})

	default:
		http.Error(w, fmt.Sprintf(`{"kind":"Status","status":"Failure","message":"resource %q not found","code":404}`, resource), http.StatusNotFound)
	}
}

func (f *FakeK8sServer) serveNamespacedGet(w http.ResponseWriter, resource, ns, name string) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.RLock()
	defer f.mu.RUnlock()

	switch strings.ToLower(resource) {
	case "pods":
		for _, p := range f.pods {
			if p.Namespace == ns && p.Name == name {
				_ = json.NewEncoder(w).Encode(p)
				return
			}
		}
	case "events":
		for _, e := range f.events {
			if e.Namespace == ns && e.Name == name {
				_ = json.NewEncoder(w).Encode(e)
				return
			}
		}
	case "services":
		for _, s := range f.services {
			if s.Namespace == ns && s.Name == name {
				_ = json.NewEncoder(w).Encode(s)
				return
			}
		}
	case "configmaps":
		for _, cm := range f.configMaps {
			if cm.Namespace == ns && cm.Name == name {
				_ = json.NewEncoder(w).Encode(cm)
				return
			}
		}
	case "secrets":
		for _, s := range f.secrets {
			if s.Namespace == ns && s.Name == name {
				_ = json.NewEncoder(w).Encode(s)
				return
			}
		}
	case "persistentvolumeclaims":
		for _, pvc := range f.pvcs {
			if pvc.Namespace == ns && pvc.Name == name {
				_ = json.NewEncoder(w).Encode(pvc)
				return
			}
		}
	case "deployments":
		for _, d := range f.deployments {
			if d.Namespace == ns && d.Name == name {
				_ = json.NewEncoder(w).Encode(d)
				return
			}
		}
	case "replicasets":
		for _, rs := range f.replicaSets {
			if rs.Namespace == ns && rs.Name == name {
				_ = json.NewEncoder(w).Encode(rs)
				return
			}
		}
	case "statefulsets":
		for _, ss := range f.statefulSets {
			if ss.Namespace == ns && ss.Name == name {
				_ = json.NewEncoder(w).Encode(ss)
				return
			}
		}
	case "daemonsets":
		for _, ds := range f.daemonSets {
			if ds.Namespace == ns && ds.Name == name {
				_ = json.NewEncoder(w).Encode(ds)
				return
			}
		}
	case "jobs":
		for _, j := range f.jobs {
			if j.Namespace == ns && j.Name == name {
				_ = json.NewEncoder(w).Encode(j)
				return
			}
		}
	case "cronjobs":
		for _, cj := range f.cronJobs {
			if cj.Namespace == ns && cj.Name == name {
				_ = json.NewEncoder(w).Encode(cj)
				return
			}
		}
	case "ingresses":
		for _, ing := range f.ingresses {
			if ing.Namespace == ns && ing.Name == name {
				_ = json.NewEncoder(w).Encode(ing)
				return
			}
		}
	case "networkpolicies":
		for _, np := range f.networkPolicies {
			if np.Namespace == ns && np.Name == name {
				_ = json.NewEncoder(w).Encode(np)
				return
			}
		}
	}

	http.Error(w, fmt.Sprintf(`{"kind":"Status","status":"Failure","message":"%s %q not found in namespace %q","code":404}`, resource, name, ns), http.StatusNotFound)
}

func (f *FakeK8sServer) handlePodLogs(w http.ResponseWriter, r *http.Request, ns, name string) {
	follow := r.URL.Query().Get("follow") == "true"
	timestamps := r.URL.Query().Get("timestamps") == "true"
	container := r.URL.Query().Get("container")
	f.mu.RLock()
	for _, pod := range f.pods {
		if pod.Namespace != ns || pod.Name != name {
			continue
		}
		statuses := append(append([]corev1.ContainerStatus(nil), pod.Status.ContainerStatuses...), pod.Status.InitContainerStatuses...)
		for _, status := range statuses {
			if status.Name == container && status.State.Terminated != nil {
				follow = false
			}
		}
	}
	f.mu.RUnlock()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	flusher, hasFlusher := w.(http.Flusher)

	sampleLogs := []string{
		fmt.Sprintf("Starting server on container %s in %s/%s", container, ns, name),
		"Loaded application routes and security policies",
		"Ready to accept connections on port 8080",
		"Server initialization completed successfully",
	}

	if r.URL.Query().Get("tailLines") == "0" {
		sampleLogs = nil
	}
	for _, line := range sampleLogs {
		tsPrefix := ""
		if timestamps {
			tsPrefix = time.Now().UTC().Format(time.RFC3339) + " "
		}
		_, _ = fmt.Fprintf(w, "%s%s\n", tsPrefix, line)
		if hasFlusher {
			flusher.Flush()
		}
	}

	if follow {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		counter := 1
		for {
			select {
			case <-r.Context().Done():
				return
			case t := <-ticker.C:
				tsPrefix := ""
				if timestamps {
					tsPrefix = t.UTC().Format(time.RFC3339) + " "
				}
				_, err := fmt.Fprintf(w, "%sPeriodic heartbeat log line #%d\n", tsPrefix, counter)
				if err != nil {
					return
				}
				counter++
				if hasFlusher {
					flusher.Flush()
				}
			}
		}
	}
}

func (f *FakeK8sServer) handleWatchNamespace(w http.ResponseWriter, r *http.Request, resourceOrKind, namespace string) {
	w.Header().Set("Content-Type", "application/json")
	flusher, hasFlusher := w.(http.Flusher)

	// Normalize key
	key := strings.ToLower(resourceOrKind)
	// Map singular kinds or plural resources
	switch key {
	case "node", "nodes":
		key = "nodes"
	case "namespace", "namespaces":
		key = "namespaces"
	case "persistentvolume", "persistentvolumes":
		key = "persistentvolumes"
	case "pod", "pods":
		key = "pods"
	case "event", "events":
		key = "events"
	case "service", "services":
		key = "services"
	case "configmap", "configmaps":
		key = "configmaps"
	case "secret", "secrets":
		key = "secrets"
	case "persistentvolumeclaim", "persistentvolumeclaims":
		key = "persistentvolumeclaims"
	case "deployment", "deployments":
		key = "deployments"
	case "replicaset", "replicasets":
		key = "replicasets"
	case "statefulset", "statefulsets":
		key = "statefulsets"
	case "daemonset", "daemonsets":
		key = "daemonsets"
	case "job", "jobs":
		key = "jobs"
	case "cronjob", "cronjobs":
		key = "cronjobs"
	case "ingress", "ingresses":
		key = "ingresses"
	case "networkpolicy", "networkpolicies":
		key = "networkpolicies"
	}

	f.mu.RLock()
	var matching []any
	switch key {
	case "nodes":
		for i := range f.nodes {
			matching = append(matching, f.nodes[i])
		}
	case "namespaces":
		for i := range f.nsList {
			matching = append(matching, f.nsList[i])
		}
	case "persistentvolumes":
		for i := range f.persistentVolumes {
			matching = append(matching, f.persistentVolumes[i])
		}
	case "pods":
		for i := range f.pods {
			p := f.pods[i]
			if namespace == "" || namespace == "*" || p.Namespace == namespace {
				matching = append(matching, p)
			}
		}
	case "events":
		for i := range f.events {
			e := f.events[i]
			if namespace == "" || namespace == "*" || e.Namespace == namespace {
				matching = append(matching, e)
			}
		}
	case "services":
		for i := range f.services {
			s := f.services[i]
			if namespace == "" || namespace == "*" || s.Namespace == namespace {
				matching = append(matching, s)
			}
		}
	case "configmaps":
		for i := range f.configMaps {
			cm := f.configMaps[i]
			if namespace == "" || namespace == "*" || cm.Namespace == namespace {
				matching = append(matching, cm)
			}
		}
	case "secrets":
		for i := range f.secrets {
			sec := f.secrets[i]
			if namespace == "" || namespace == "*" || sec.Namespace == namespace {
				matching = append(matching, sec)
			}
		}
	case "persistentvolumeclaims":
		for i := range f.pvcs {
			pvc := f.pvcs[i]
			if namespace == "" || namespace == "*" || pvc.Namespace == namespace {
				matching = append(matching, pvc)
			}
		}
	case "deployments":
		for i := range f.deployments {
			d := f.deployments[i]
			if namespace == "" || namespace == "*" || d.Namespace == namespace {
				matching = append(matching, d)
			}
		}
	case "replicasets":
		for i := range f.replicaSets {
			rs := f.replicaSets[i]
			if namespace == "" || namespace == "*" || rs.Namespace == namespace {
				matching = append(matching, rs)
			}
		}
	case "statefulsets":
		for i := range f.statefulSets {
			ss := f.statefulSets[i]
			if namespace == "" || namespace == "*" || ss.Namespace == namespace {
				matching = append(matching, ss)
			}
		}
	case "daemonsets":
		for i := range f.daemonSets {
			ds := f.daemonSets[i]
			if namespace == "" || namespace == "*" || ds.Namespace == namespace {
				matching = append(matching, ds)
			}
		}
	case "jobs":
		for i := range f.jobs {
			j := f.jobs[i]
			if namespace == "" || namespace == "*" || j.Namespace == namespace {
				matching = append(matching, j)
			}
		}
	case "cronjobs":
		for i := range f.cronJobs {
			cj := f.cronJobs[i]
			if namespace == "" || namespace == "*" || cj.Namespace == namespace {
				matching = append(matching, cj)
			}
		}
	case "ingresses":
		for i := range f.ingresses {
			ing := f.ingresses[i]
			if namespace == "" || namespace == "*" || ing.Namespace == namespace {
				matching = append(matching, ing)
			}
		}
	case "networkpolicies":
		for i := range f.networkPolicies {
			np := f.networkPolicies[i]
			if namespace == "" || namespace == "*" || np.Namespace == namespace {
				matching = append(matching, np)
			}
		}
	}
	f.mu.RUnlock()

	for _, obj := range matching {
		event := map[string]any{
			"type":   "ADDED",
			"object": obj,
		}
		data, _ := json.Marshal(event)
		_, _ = w.Write(append(data, '\n'))
		if hasFlusher {
			flusher.Flush()
		}
	}

	// Determine apiVersion and kind for the resource
	gvkMap := map[string]struct {
		apiVersion string
		kind       string
	}{
		"nodes":                  {"v1", "Node"},
		"namespaces":             {"v1", "Namespace"},
		"persistentvolumes":      {"v1", "PersistentVolume"},
		"pods":                   {"v1", "Pod"},
		"events":                 {"v1", "Event"},
		"services":               {"v1", "Service"},
		"configmaps":             {"v1", "ConfigMap"},
		"secrets":                {"v1", "Secret"},
		"persistentvolumeclaims": {"v1", "PersistentVolumeClaim"},
		"deployments":            {"apps/v1", "Deployment"},
		"replicasets":            {"apps/v1", "ReplicaSet"},
		"statefulsets":           {"apps/v1", "StatefulSet"},
		"daemonsets":             {"apps/v1", "DaemonSet"},
		"jobs":                   {"batch/v1", "Job"},
		"cronjobs":               {"batch/v1", "CronJob"},
		"ingresses":              {"networking.k8s.io/v1", "Ingress"},
		"networkpolicies":        {"networking.k8s.io/v1", "NetworkPolicy"},
	}
	gvk := gvkMap[key]

	sendBookmark := func() error {
		bm := map[string]any{
			"type": "BOOKMARK",
			"object": map[string]any{
				"apiVersion": gvk.apiVersion,
				"kind":       gvk.kind,
				"metadata": map[string]any{
					"resourceVersion": fmt.Sprintf("%d", time.Now().UnixNano()),
				},
			},
		}
		data, err := json.Marshal(bm)
		if err != nil {
			return err
		}
		_, err = w.Write(append(data, 10))
		if err != nil {
			return err
		}
		if hasFlusher {
			flusher.Flush()
		}
		return nil
	}

	if err := sendBookmark(); err != nil {
		return
	}

	// Keep stream alive with periodic bookmarks
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if err := sendBookmark(); err != nil {
				return
			}
		}
	}
}

// GenerateKubeconfig creates a self-contained test kubeconfig pointing to this fake server.
func (f *FakeK8sServer) GenerateKubeconfig(contextName string, customServerURL ...string) ([]byte, error) {
	cfg := clientcmdapi.NewConfig()
	clusterName := "nodus-fixture-cluster"
	userName := "nodus-fixture-user"

	serverURL := f.URL
	if len(customServerURL) > 0 && customServerURL[0] != "" {
		serverURL = customServerURL[0]
	}

	cfg.Clusters[clusterName] = &clientcmdapi.Cluster{
		Server:                   serverURL,
		CertificateAuthorityData: f.CACertPEM,
	}

	cfg.AuthInfos[userName] = &clientcmdapi.AuthInfo{
		Token: f.Token,
	}

	cfg.Contexts[contextName] = &clientcmdapi.Context{
		Cluster:   clusterName,
		AuthInfo:  userName,
		Namespace: "default",
	}

	cfg.CurrentContext = contextName
	return clientcmd.Write(*cfg)
}

func generateCA() (*x509.Certificate, *rsa.PrivateKey, []byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, nil, err
	}

	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Nodus Fixture Test CA",
			Organization: []string{"Nodus"},
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, err
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, err
	}

	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, key, pemBytes, nil
}

func generateServerCert(caCert *x509.Certificate, caKey *rsa.PrivateKey) ([]byte, []byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}

	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "127.0.0.1",
			Organization: []string{"Nodus"},
		},
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().Add(24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
		DNSNames:    []string{"localhost", "host.docker.internal"},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, nil
}
