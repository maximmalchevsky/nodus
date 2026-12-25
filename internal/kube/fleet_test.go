package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"nodus/internal/security"
)

func setFleetNow(t *testing.T, fixed time.Time) {
	t.Helper()
	prev := fleetNow
	fleetNow = func() time.Time { return fixed }
	t.Cleanup(func() { fleetNow = prev })
}

func TestFleetSnapshotStatusesSortingPaginationAndNoSecrets(t *testing.T) {
	fixedNow := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	setFleetNow(t, fixedNow)
	prevLimit := fleetPageLimit
	fleetPageLimit = 1
	t.Cleanup(func() { fleetPageLimit = prevLimit })

	var two int32 = 2
	var secretCalls atomic.Int32
	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "secrets") {
			secretCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		cont := r.URL.Query().Get("continue")
		switch r.URL.Path {
		case "/api/v1/nodes":
			switch cont {
			case "":
				_ = json.NewEncoder(w).Encode(corev1.NodeList{
					ListMeta: metav1.ListMeta{Continue: "n2"},
					Items: []corev1.Node{{
						ObjectMeta: metav1.ObjectMeta{Name: "n-ready", Annotations: map[string]string{"leak": "canary-node-ann"}},
						Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
					}},
				})
			case "n2":
				_ = json.NewEncoder(w).Encode(corev1.NodeList{
					ListMeta: metav1.ListMeta{Continue: "n3"},
					Items: []corev1.Node{{
						ObjectMeta: metav1.ObjectMeta{Name: "n-notready"},
						Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}},
					}},
				})
			case "n3":
				_ = json.NewEncoder(w).Encode(corev1.NodeList{
					Items: []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "n-unknown"}}},
				})
			}
		case "/api/v1/pods":
			switch cont {
			case "":
				_ = json.NewEncoder(w).Encode(corev1.PodList{
					ListMeta: metav1.ListMeta{Continue: "p2"},
					Items: []corev1.Pod{{
						ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "apps", Labels: map[string]string{"leak": "canary-pod-label"}},
						Status:     corev1.PodStatus{Phase: corev1.PodRunning},
					}},
				})
			case "p2":
				_ = json.NewEncoder(w).Encode(corev1.PodList{
					Items: []corev1.Pod{{
						ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "default"},
					}},
				})
			}
		case "/apis/apps/v1/deployments":
			switch cont {
			case "":
				_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{
					ListMeta: metav1.ListMeta{Continue: "d2"},
					Items: []appsv1.Deployment{{
						ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps", Annotations: map[string]string{"leak": "canary-dep-ann"}},
						Spec:       appsv1.DeploymentSpec{Replicas: &two},
						Status:     appsv1.DeploymentStatus{AvailableReplicas: 1},
					}},
				})
			case "d2":
				// Nil spec.replicas defaults to 1.
				_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{
					Items: []appsv1.Deployment{{
						ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "apps"},
						Status:     appsv1.DeploymentStatus{AvailableReplicas: 1},
					}},
				})
			}
		case "/api/v1/services":
			switch cont {
			case "":
				_ = json.NewEncoder(w).Encode(corev1.ServiceList{
					ListMeta: metav1.ListMeta{Continue: "s2"},
					Items: []corev1.Service{{
						ObjectMeta: metav1.ObjectMeta{Name: "edge", Namespace: "apps"},
						Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer},
					}},
				})
			case "s2":
				// Empty service type defaults to ClusterIP.
				_ = json.NewEncoder(w).Encode(corev1.ServiceList{
					Items: []corev1.Service{{
						ObjectMeta: metav1.ObjectMeta{Name: "internal", Namespace: "apps"},
					}},
				})
			}
		default:
			http.NotFound(w, r)
		}
	})

	snap, err := c.GetFleetSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if secretCalls.Load() != 0 {
		t.Fatal("fleet snapshot must never query Secrets")
	}
	if snap.AsOf != fixedNow.UnixMilli() ||
		snap.Sources != (FleetSources{Nodes: FleetSourceOK, Pods: FleetSourceOK, Deployments: FleetSourceOK, Services: FleetSourceOK}) {
		t.Fatalf("unexpected fleet header: %+v", snap)
	}
	want := []FleetItem{
		{Kind: "deployments", Namespace: "apps", Name: "api", Status: "1/1"},
		{Kind: "deployments", Namespace: "apps", Name: "web", Status: "1/2"},
		{Kind: "nodes", Namespace: "", Name: "n-notready", Status: "NotReady"},
		{Kind: "nodes", Namespace: "", Name: "n-ready", Status: "Ready"},
		{Kind: "nodes", Namespace: "", Name: "n-unknown", Status: "Unknown"},
		{Kind: "pods", Namespace: "apps", Name: "p1", Status: "Running"},
		{Kind: "pods", Namespace: "default", Name: "p2", Status: "Unknown"},
		{Kind: "services", Namespace: "apps", Name: "edge", Status: "LoadBalancer"},
		{Kind: "services", Namespace: "apps", Name: "internal", Status: "ClusterIP"},
	}
	if !reflect.DeepEqual(snap.Items, want) {
		t.Fatalf("fleet items mismatch:\ngot:  %+v\nwant: %+v", snap.Items, want)
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "canary-") {
		t.Fatalf("fleet snapshot leaked metadata: %s", raw)
	}
}

func TestFleetSnapshotPartialDegradationNoPartialSourceAndAuthPropagation(t *testing.T) {
	prevLimit := fleetPageLimit
	prevMaxSvc := fleetMaxServices
	fleetPageLimit = 1
	fleetMaxServices = 1
	t.Cleanup(func() {
		fleetPageLimit = prevLimit
		fleetMaxServices = prevMaxSvc
	})

	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		cont := r.URL.Query().Get("continue")
		switch r.URL.Path {
		case "/api/v1/nodes":
			// Duplicate node across pages -> unavailable, zero nodes kept.
			if cont == "" {
				_ = json.NewEncoder(w).Encode(corev1.NodeList{ListMeta: metav1.ListMeta{Continue: "n2"}, Items: []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}}})
				return
			}
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}}})
		case "/api/v1/pods":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		case "/apis/apps/v1/deployments":
			// Page 2 fails -> unavailable, zero deployments kept.
			if cont == "" {
				_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{ListMeta: metav1.ListMeta{Continue: "d2"}, Items: []appsv1.Deployment{{ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "apps"}}}})
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/v1/services":
			// Exceeds fleetMaxServices (1) -> limit, zero services kept.
			_ = json.NewEncoder(w).Encode(corev1.ServiceList{Items: []corev1.Service{
				{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "apps"}},
				{ObjectMeta: metav1.ObjectMeta{Name: "s2", Namespace: "apps"}},
			}})
		default:
			http.NotFound(w, r)
		}
	})
	snap, err := c.GetFleetSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Sources.Nodes != FleetSourceUnavailable || snap.Sources.Pods != FleetSourceForbidden || snap.Sources.Deployments != FleetSourceUnavailable || snap.Sources.Services != FleetSourceLimit {
		t.Fatalf("unexpected degraded sources: %+v", snap.Sources)
	}
	if snap.Items == nil || len(snap.Items) != 0 {
		t.Fatalf("expected zero partial items when every source failed/limited, got %+v", snap.Items)
	}

	// 401 Unauthorized must propagate (never masked as unavailable).
	unauth := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized","message":"secret-auth-detail"}`)
	})
	if _, err := unauth.GetFleetSnapshot(context.Background()); err == nil || string(security.SanitizeK8sError(err).Code) != "UNAUTHORIZED" || strings.Contains(security.SanitizeK8sError(err).Message, "secret-") {
		t.Fatalf("expected sanitized UNAUTHORIZED propagation, got %v", err)
	}

	// Caller cancellation propagates.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.GetFleetSnapshot(ctx); err == nil {
		t.Fatal("expected canceled context error")
	}
}

func TestFleetDeploymentProjectionAndMaliciousRedaction(t *testing.T) {
	var three int32 = 3
	maxSurge := intstr.FromString("25%")
	maxUnavail := intstr.FromInt32(1)
	probeGrace := int64(5)
	validDigest := "ghcr.io/nodus/frontend@sha256:0123456789abcdef0123456789abcdef"

	dep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "web-frontend",
			Namespace:   "apps",
			Labels:      map[string]string{"leak-label": "canary-label"},
			Annotations: map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "canary-last-applied", "custom": "canary-ann"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &three,
			Strategy: appsv1.DeploymentStrategy{
				Type:          appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{MaxSurge: &maxSurge, MaxUnavailable: &maxUnavail},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"tpl": "canary-tpl-ann"}},
				Spec: corev1.PodSpec{
					ServiceAccountName: "canary-sa",
					ImagePullSecrets:   []corev1.LocalObjectReference{{Name: "canary-pull-secret"}},
					Volumes:            []corev1.Volume{{Name: "canary-vol"}},
					InitContainers: []corev1.Container{
						{
							Name:    "init-setup",
							Image:   "user:canary-img-pass@evil.registry/init:v1",
							Command: []string{"/bin/sh", "-c", "canary-init-cmd"},
							LivenessProbe: &corev1.Probe{
								ProbeHandler:   corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"cat", "canary-probe-cmd"}}},
								PeriodSeconds:  10,
								TimeoutSeconds: 2,
							},
						},
					},
					Containers: []corev1.Container{
						{
							Name:    "frontend",
							Image:   validDigest,
							Command: []string{"canary-cmd"},
							Args:    []string{"--token=canary-arg"},
							Env:     []corev1.EnvVar{{Name: "CANARY_ENV", Value: "canary-env-val"}},
							EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "canary-envfrom"}}}},
							Ports: []corev1.ContainerPort{
								{Name: "http", ContainerPort: 8080, Protocol: corev1.ProtocolTCP},
								{Name: "bad name canary", ContainerPort: 9090, Protocol: corev1.ProtocolUDP},
							},
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
								Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("512Mi")},
							},
							LivenessProbe: &corev1.Probe{
								ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
									Host:        "canary-probe-host",
									Path:        "/secret?token=canary-path",
									Port:        intstr.FromInt32(8080),
									HTTPHeaders: []corev1.HTTPHeader{{Name: "Authorization", Value: "Bearer canary-header"}},
								}},
								InitialDelaySeconds:           15,
								PeriodSeconds:                 20,
								TimeoutSeconds:                3,
								SuccessThreshold:              1,
								FailureThreshold:              4,
								TerminationGracePeriodSeconds: &probeGrace,
							},
							ReadinessProbe: &corev1.Probe{
								ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{
									Host: "canary-tcp-host",
									Port: intstr.FromString("http"),
								}},
								PeriodSeconds: 5,
							},
							StartupProbe: &corev1.Probe{
								ProbeHandler: corev1.ProbeHandler{GRPC: &corev1.GRPCAction{
									Port:    9000,
									Service: strPtr("canary.grpc.Secret"),
								}},
								FailureThreshold: 30,
							},
						},
						{
							Name:  "bad-digest",
							Image: "ghcr.io/nodus/app@sha256:canary-nonhex",
						},
						{
							Name:  "url-image",
							Image: "https://registry.local/app?token=canary-url-token",
						},
					},
				},
			},
		},
		Status: appsv1.DeploymentStatus{
			Conditions: []appsv1.DeploymentCondition{{Message: "canary-status-msg"}},
		},
	}

	c := telemetryTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web-frontend" {
			_ = json.NewEncoder(w).Encode(dep)
			return
		}
		http.NotFound(w, r)
	})

	// Invalid names rejected before upstream.
	for _, tc := range []struct{ ns, name string }{{"*", "web"}, {"Apps", "web"}, {"apps", "Bad_Name"}} {
		if _, err := c.GetFleetDeployment(context.Background(), tc.ns, tc.name); err == nil || security.SanitizeK8sError(err).Status != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s/%s, got %v", tc.ns, tc.name, err)
		}
	}

	proj, err := c.GetFleetDeployment(context.Background(), "apps", "web-frontend")
	if err != nil {
		t.Fatal(err)
	}
	f := proj.Fields
	checks := map[string]string{
		"replicas":                                                          "3",
		"strategy":                                                          "RollingUpdate",
		"strategy.maxSurge":                                                 "25%",
		"strategy.maxUnavailable":                                           "1",
		"containers.frontend.image":                                         validDigest,
		"containers.frontend.ports":                                         "9090/UDP, http:8080/TCP",
		"containers.frontend.requests.cpu":                                  "250m",
		"containers.frontend.requests.memory":                               "128Mi",
		"containers.frontend.limits.cpu":                                    "1",
		"containers.frontend.limits.memory":                                 "512Mi",
		"containers.frontend.probes.liveness.handler":                       "httpGet",
		"containers.frontend.probes.liveness.port":                          "8080",
		"containers.frontend.probes.liveness.initialDelaySeconds":           "15",
		"containers.frontend.probes.liveness.periodSeconds":                 "20",
		"containers.frontend.probes.liveness.timeoutSeconds":                "3",
		"containers.frontend.probes.liveness.successThreshold":              "1",
		"containers.frontend.probes.liveness.failureThreshold":              "4",
		"containers.frontend.probes.liveness.terminationGracePeriodSeconds": "5",
		"containers.frontend.probes.readiness.handler":                      "tcpSocket",
		"containers.frontend.probes.readiness.port":                         "http",
		"containers.frontend.probes.readiness.periodSeconds":                "5",
		"containers.frontend.probes.startup.handler":                        "grpc",
		"containers.frontend.probes.startup.port":                           "9000",
		"containers.frontend.probes.startup.failureThreshold":               "30",
		"containers.bad-digest.image":                                       "<redacted>",
		"containers.url-image.image":                                        "<redacted>",
		"initContainers.init-setup.image":                                   "<redacted>",
		"initContainers.init-setup.probes.liveness.handler":                 "exec",
		"initContainers.init-setup.probes.liveness.periodSeconds":           "10",
		"initContainers.init-setup.probes.liveness.timeoutSeconds":          "2",
	}
	for k, want := range checks {
		if f[k] != want {
			t.Errorf("field %q: got %q want %q", k, f[k], want)
		}
	}
	raw, _ := json.Marshal(proj)
	if strings.Contains(strings.ToLower(string(raw)), "canary") {
		t.Fatalf("projection leaked canary value: %s", raw)
	}

	// Invalid container name is rejected.
	badCtr := dep.DeepCopy()
	badCtr.Spec.Template.Spec.Containers = []corev1.Container{{Name: "a.b", Image: "nginx:1"}}
	if _, err := projectFleetDeployment(badCtr); err == nil {
		t.Fatal("expected invalid container name error")
	}
}
