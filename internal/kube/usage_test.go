package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetUsageSnapshotAllLocationsNoTargetFetchAndGuards(t *testing.T) {
	var fetchedTarget bool
	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/secrets",
			"/api/v1/namespaces/apps/secrets/app-secret",
			"/api/v1/namespaces/apps/configmaps",
			"/api/v1/namespaces/apps/configmaps/app-cfg",
			"/api/v1/namespaces/apps/persistentvolumeclaims",
			"/api/v1/namespaces/apps/persistentvolumeclaims/data-pvc":
			fetchedTarget = true
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{{
				ObjectMeta: metav1.ObjectMeta{Name: "api-pod", Namespace: "apps"},
				Spec: corev1.PodSpec{
					ImagePullSecrets: []corev1.LocalObjectReference{{Name: "app-secret"}},
					InitContainers: []corev1.Container{{
						Name: "init-db",
						Env: []corev1.EnvVar{{
							Name:      "DB_PASS",
							Value:     "canary-env-value",
							ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"}, Key: "pass"}},
						}},
					}},
					EphemeralContainers: []corev1.EphemeralContainer{{
						EphemeralContainerCommon: corev1.EphemeralContainerCommon{
							Name:    "debug",
							EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"}}}},
						},
					}},
					Containers: []corev1.Container{{
						Name: "api",
						Env: []corev1.EnvVar{{
							Name:  "PLAIN",
							Value: "canary-plain-value",
						}},
					}},
					Volumes: []corev1.Volume{
						{Name: "sec-vol", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "app-secret"}}},
						{Name: "proj-vol", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
							Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"}}}},
						}}},
						{Name: "cfg-vol", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-cfg"}}}},
						{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-pvc"}}},
					},
				},
			}}})
		case "/apis/apps/v1/namespaces/apps/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: []appsv1.Deployment{{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps"},
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name: "web",
								EnvFrom: []corev1.EnvFromSource{
									{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-cfg"}}},
									{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "other-secret"}}},
								},
							}},
						},
					},
				},
			}}})
		case "/apis/batch/v1/namespaces/apps/cronjobs":
			_ = json.NewEncoder(w).Encode(batchv1.CronJobList{Items: []batchv1.CronJob{{
				ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "apps"},
				Spec: batchv1.CronJobSpec{
					JobTemplate: batchv1.JobTemplateSpec{
						Spec: batchv1.JobSpec{
							Template: corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Containers: []corev1.Container{{
										Name: "job",
										Env: []corev1.EnvVar{{
											Name:      "CFG_KEY",
											ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "app-cfg"}, Key: "k"}},
										}},
									}},
									Volumes: []corev1.Volume{{
										Name: "proj-cm",
										VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
											Sources: []corev1.VolumeProjection{{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "app-cfg"}}}},
										}},
									}},
								},
							},
						},
					},
				},
			}}})
		case "/apis/apps/v1/namespaces/apps/statefulsets":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		default:
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	})

	// Secret usage.
	secSnap, err := client.GetUsageSnapshot(t.Context(), "apps", UsageKindSecrets, "app-secret")
	if err != nil {
		t.Fatal(err)
	}
	if fetchedTarget {
		t.Fatal("usage endpoint must never fetch target ConfigMap/Secret/PVC")
	}
	rawSec, _ := json.Marshal(secSnap)
	if strings.Contains(string(rawSec), "canary-") {
		t.Fatalf("env values leaked in usage output: %s", rawSec)
	}
	if secSnap.Sources.StatefulSets != IncidentSourceForbidden || secSnap.Sources.Pods != IncidentSourceOK {
		t.Fatalf("unexpected usage sources: %+v", secSnap.Sources)
	}
	if len(secSnap.Usages) != 1 || secSnap.Usages[0].Kind != "pods" || secSnap.Usages[0].Name != "api-pod" {
		t.Fatalf("unexpected secret usages: %+v", secSnap.Usages)
	}
	wantSecLocs := []string{
		"ephemeral:debug.envFrom",
		"imagePullSecrets",
		"init:init-db.env.DB_PASS",
		"projected.proj-vol",
		"volume.sec-vol",
	}
	if !slices.Equal(secSnap.Usages[0].Locations, wantSecLocs) {
		t.Fatalf("secret locations = %v, want %v", secSnap.Usages[0].Locations, wantSecLocs)
	}

	// ConfigMap usage.
	cmSnap, err := client.GetUsageSnapshot(t.Context(), "apps", UsageKindConfigMaps, "app-cfg")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmSnap.Usages) != 3 {
		t.Fatalf("expected 3 configmap usages (cronjobs, deployments, pods), got %+v", cmSnap.Usages)
	}
	if cmSnap.Usages[0].Kind != "cronjobs" || !slices.Equal(cmSnap.Usages[0].Locations, []string{"job.env.CFG_KEY", "projected.proj-cm"}) {
		t.Fatalf("unexpected cronjob cm usage: %+v", cmSnap.Usages[0])
	}
	if cmSnap.Usages[1].Kind != "deployments" || !slices.Equal(cmSnap.Usages[1].Locations, []string{"web.envFrom"}) {
		t.Fatalf("unexpected deployment cm usage: %+v", cmSnap.Usages[1])
	}
	if cmSnap.Usages[2].Kind != "pods" || !slices.Equal(cmSnap.Usages[2].Locations, []string{"volume.cfg-vol"}) {
		t.Fatalf("unexpected pod cm usage: %+v", cmSnap.Usages[2])
	}

	// PVC usage.
	pvcSnap, err := client.GetUsageSnapshot(t.Context(), "apps", UsageKindPVCs, "data-pvc")
	if err != nil {
		t.Fatal(err)
	}
	if len(pvcSnap.Usages) != 1 || !slices.Equal(pvcSnap.Usages[0].Locations, []string{"volume.data"}) {
		t.Fatalf("unexpected pvc usages: %+v", pvcSnap.Usages)
	}
	if fetchedTarget {
		t.Fatal("usage endpoint fetched target during configmap/pvc scan")
	}

	// Validation, budget, auth, cancel.
	for _, tc := range []struct{ ns, kind, name string }{
		{"*", UsageKindSecrets, "x"},
		{"apps", "deployments", "x"},
		{"apps", UsageKindSecrets, "Bad_Name"},
	} {
		if _, err := client.GetUsageSnapshot(t.Context(), tc.ns, tc.kind, tc.name); err == nil {
			t.Fatalf("expected error for %+v", tc)
		}
	}
	total := usageMaxOutputBytes - 1
	if err := addUsageOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetUsageSnapshot(t.Context(), "apps", UsageKindSecrets, "s"); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.GetUsageSnapshot(ctx, "apps", UsageKindSecrets, "s"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}
