package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func newIncidentTestClient(t *testing.T, handler http.HandlerFunc) *K8sClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: t\n  cluster:\n    server: %s\ncontexts:\n- name: t\n  context:\n    cluster: t\ncurrent-context: t\n", srv.URL)
	client, err := NewK8sClient([]byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func boolTruePtr() *bool {
	b := true
	return &b
}

func int32Ptr(v int32) *int32 {
	return &v
}

func bindingModePtr(m storagev1.VolumeBindingMode) *storagev1.VolumeBindingMode {
	return &m
}

func TestGetIncidentSnapshotGroupingFalsePositivesSchedulingAndSanitization(t *testing.T) {
	origNow := incidentNow
	fixedNow := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	incidentNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { incidentNow = origNow })

	delTime := metav1.NewTime(fixedNow.Add(-time.Minute))
	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	imm := storagev1.VolumeBindingImmediate
	scFast := "fast-imm"
	scLazy := "lazy-wffc"
	scMissing := "does-not-exist"
	tolSec := int64(300)

	// 1. Deployment diag-shop (UID dep-1) -> RS rs-1 -> 2 failed pods.
	dep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: "diag-shop", Namespace: "apps", UID: "dep-1",
			Annotations: map[string]string{"secret-ann": "canary-dep-ann"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(2),
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:    "api",
						Image:   "https://user:canary-pass@registry.local/shop:v1",
						Command: []string{"canary-cmd"},
						Env:     []corev1.EnvVar{{Name: "TOKEN", Value: "canary-env"}},
					}},
				},
			},
		},
		Status: appsv1.DeploymentStatus{
			AvailableReplicas: 0,
			Conditions: []appsv1.DeploymentCondition{{
				Type:    appsv1.DeploymentAvailable,
				Status:  corev1.ConditionFalse,
				Reason:  "MinimumReplicasUnavailable",
				Message: "canary-dep-msg",
			}},
		},
	}
	depScaledZero := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "scaled-zero", Namespace: "apps", UID: "dep-zero"},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(0)},
		Status:     appsv1.DeploymentStatus{AvailableReplicas: 0},
	}

	rsCurrent := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "diag-shop-rs1", Namespace: "apps", UID: "rs-1",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "diag-shop", UID: "dep-1", Controller: boolTruePtr()}},
		},
	}
	// Namesake old Deployment UID: must NEVER merge into dep-1!
	rsStale := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "diag-shop-rs-old", Namespace: "apps", UID: "rs-old",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "diag-shop", UID: "dep-old-uid", Controller: boolTruePtr()}},
		},
	}

	// Jobs: 1 terminal failed, 1 retried success (excluded), 1 active retrying (excluded).
	jobFailed := batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "diag-backup", Namespace: "apps", UID: "job-fail"},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "backup", Image: "ghcr.io/nodus/backup:v1"}}},
			},
		},
		Status: batchv1.JobStatus{
			Failed: 3,
			Conditions: []batchv1.JobCondition{{
				Type:    batchv1.JobFailed,
				Status:  corev1.ConditionTrue,
				Reason:  "BackoffLimitExceeded",
				Message: "canary-job-msg",
			}},
		},
	}
	jobRetriedOK := batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "retried-ok", Namespace: "apps", UID: "job-ok"},
		Status: batchv1.JobStatus{
			Failed:    2,
			Succeeded: 1,
			Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, Reason: "Completed"},
			},
		},
	}
	jobRetrying := batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "still-retrying", Namespace: "apps", UID: "job-retry"},
		Status:     batchv1.JobStatus{Failed: 1, Active: 1},
	}

	// Pods.
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "diag-shop-a", Namespace: "apps", UID: "pod-shop-a",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "diag-shop-rs1", UID: "rs-1", Controller: boolTruePtr()}},
				Annotations:     map[string]string{"x": "canary-pod-ann"},
			},
			Spec: corev1.PodSpec{
				NodeName:   "node-a",
				Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/shop:v1"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "api",
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "canary-wait-msg"},
					},
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "diag-shop-b", Namespace: "apps", UID: "pod-shop-b",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "diag-shop-rs1", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				NodeName:   "node-a",
				Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/shop:v2"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "api",
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"},
					},
				}},
			},
		},
		{
			// Belongs to stale RS referencing dep-old-uid, same name "diag-shop".
			ObjectMeta: metav1.ObjectMeta{
				Name: "diag-shop-stale", Namespace: "apps", UID: "pod-shop-stale",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "diag-shop-rs-old", UID: "rs-old", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				NodeName:   "node-a",
				Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/shop:v0"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "api",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}},
				}},
			},
		},
		{
			// Failed Job pod.
			ObjectMeta: metav1.ObjectMeta{
				Name: "diag-backup-1", Namespace: "apps", UID: "pod-job-1",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "diag-backup", UID: "job-fail", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				NodeName:   "node-a",
				Containers: []corev1.Container{{Name: "backup", Image: "ghcr.io/nodus/backup:v1"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Error"},
		},
		{
			// Standalone unscheduled Pod with rich scheduling facts.
			ObjectMeta: metav1.ObjectMeta{Name: "diag-queue", Namespace: "apps", UID: "pod-queue"},
			Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{{
					Name:      "init-db",
					Image:     "ghcr.io/nodus/init:v1",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}},
				}},
				Containers: []corev1.Container{{
					Name:  "api",
					Image: "ghcr.io/nodus/queue:v1",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("250m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					}},
				}},
				NodeSelector: map[string]string{"tier": "compute"},
				Tolerations: []corev1.Toleration{
					{Key: "env", Operator: corev1.TolerationOpEqual, Value: "staging", Effect: corev1.TaintEffectNoSchedule, TolerationSeconds: &tolSec},
				},
				Affinity: &corev1.Affinity{
					NodeAffinity: &corev1.NodeAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
							NodeSelectorTerms: []corev1.NodeSelectorTerm{{
								MatchExpressions: []corev1.NodeSelectorRequirement{{
									Key: "topology.kubernetes.io/zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"eu-1a", "eu-1b"},
								}},
							}},
						},
					},
				},
				Volumes: []corev1.Volume{{
					Name:         "data-vol",
					VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "diag-lazy"}},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  "Unschedulable",
					Message: "0/1 nodes are available:\n1 Insufficient cpu, 1 node(s) had untolerated taint {env: prod}.",
				}},
			},
		},
		{
			// Unscheduled Pod whose condition message contains credential marker -> redacted!
			ObjectMeta: metav1.ObjectMeta{Name: "diag-sched-redact", Namespace: "apps", UID: "pod-redact"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/api:v1"}}},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  "Unschedulable",
					Message: "failed with Bearer canary-secret-token",
				}},
			},
		},
		{
			// False positives that MUST be excluded:
			ObjectMeta: metav1.ObjectMeta{Name: "completed-pod", Namespace: "apps", UID: "pod-done"},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "terminating-pod", Namespace: "apps", UID: "pod-term", DeletionTimestamp: &delTime},
			Status: corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "api", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "creating-pod", Namespace: "apps", UID: "pod-create"},
			Status: corev1.PodStatus{
				Phase:             corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "api", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "init-pod", Namespace: "apps", UID: "pod-init"},
			Status: corev1.PodStatus{
				Phase:                 corev1.PodPending,
				InitContainerStatuses: []corev1.ContainerStatus{{Name: "init", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}},
			},
		},
		{
			// Healthy now with historical OOMKilled in LastTerminationState -> excluded!
			ObjectMeta: metav1.ObjectMeta{Name: "history-pod", Namespace: "apps", UID: "pod-history"},
			Spec:       corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:         "api",
					Ready:        true,
					RestartCount: 3,
					State:        corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
					LastTerminationState: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"},
					},
				}},
			},
		},
		{
			// Pod with free-form secret text in waiting reason -> never leaked.
			ObjectMeta: metav1.ObjectMeta{Name: "weird-reason-pod", Namespace: "apps", UID: "pod-weird"},
			Spec:       corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/api:v1"}}},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "api",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "bad canary-waiting-secret space"}},
				}},
			},
		},
	}

	pvcs := []corev1.PersistentVolumeClaim{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "diag-lazy", Namespace: "apps", UID: "pvc-lazy"},
			Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &scLazy},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "diag-lazy-fail", Namespace: "apps", UID: "pvc-lazy-fail"},
			Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &scLazy},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "diag-imm", Namespace: "apps", UID: "pvc-imm"},
			Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &scFast},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "diag-unknown-sc", Namespace: "apps", UID: "pvc-unk"},
			Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &scMissing},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "diag-lost", Namespace: "apps", UID: "pvc-lost"},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "diag-bound", Namespace: "apps", UID: "pvc-bound"},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
	}

	// 7 events for pod-shop-a (only latest 5 should be returned), plus stale UID event, wrong NS, wrong Kind.
	events := []corev1.Event{
		{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-stale-uid", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "diag-shop-a", UID: "stale-uid"},
			Reason:         "StaleEvent", Type: corev1.EventTypeWarning, Count: 9, Message: "canary-stale-msg",
			LastTimestamp: metav1.NewTime(fixedNow),
		},
		{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-wrong-ns", Namespace: "other"},
			InvolvedObject: corev1.ObjectReference{Namespace: "other", Kind: "Pod", Name: "diag-shop-a", UID: "pod-shop-a"},
			Reason:         "WrongNS", Type: corev1.EventTypeWarning, Count: 1,
			LastTimestamp: metav1.NewTime(fixedNow),
		},
		{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-wrong-kind", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Deployment", Name: "diag-shop-a", UID: "pod-shop-a"},
			Reason:         "WrongKind", Type: corev1.EventTypeWarning, Count: 1,
			LastTimestamp: metav1.NewTime(fixedNow),
		},
		{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-pvc-fail", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "PersistentVolumeClaim", Name: "diag-lazy-fail", UID: "pvc-lazy-fail"},
			Reason:         "ProvisioningFailed", Type: corev1.EventTypeWarning, Count: 2, Message: "canary-pvc-msg",
			LastTimestamp: metav1.NewTime(fixedNow.Add(-10 * time.Second)),
		},
		{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-pvc-wffc", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "PersistentVolumeClaim", Name: "diag-lazy", UID: "pvc-lazy"},
			Reason:         "WaitForFirstConsumer", Type: corev1.EventTypeNormal, Count: 1, Message: "waiting for first consumer",
			LastTimestamp: metav1.NewTime(fixedNow.Add(-5 * time.Second)),
		},
	}
	for i := 1; i <= 7; i++ {
		events = append(events, corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("ev-shop-%d", i), Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "diag-shop-a", UID: types.UID("pod-shop-a")},
			Reason:         fmt.Sprintf("BackOff-%d", i),
			Type:           corev1.EventTypeWarning,
			Count:          int32(i),
			Message:        "canary-raw-event-text",
			LastTimestamp:  metav1.NewTime(fixedNow.Add(-time.Duration(10-i) * time.Minute)),
		})
	}
	// Bad free-form event reason should sanitize to "Unknown".
	events = append(events, corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-shop-bad-reason", Namespace: "apps"},
		InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "diag-shop-b", UID: types.UID("pod-shop-b")},
		Reason:         "raw canary-event-reason secret",
		Type:           corev1.EventTypeWarning,
		Count:          1,
		LastTimestamp:  metav1.NewTime(fixedNow),
	})

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{Items: []appsv1.ReplicaSet{rsCurrent, rsStale}})
		case "/apis/apps/v1/namespaces/apps/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: []appsv1.Deployment{dep, depScaledZero}})
		case "/apis/batch/v1/namespaces/apps/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: []batchv1.Job{jobFailed, jobRetriedOK, jobRetrying}})
		case "/api/v1/namespaces/apps/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: pvcs})
		case "/api/v1/namespaces/apps/events":
			// Only return apps events.
			filtered := make([]corev1.Event, 0, len(events))
			for _, ev := range events {
				if ev.Namespace == "apps" {
					filtered = append(filtered, ev)
				}
			}
			_ = json.NewEncoder(w).Encode(corev1.EventList{Items: filtered})
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{
				{
					ObjectMeta: metav1.ObjectMeta{Name: "node-b"},
					Spec:       corev1.NodeSpec{Taints: []corev1.Taint{{Key: "dedicated", Effect: corev1.TaintEffectNoExecute}}},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Name: "node-a"},
					Spec:       corev1.NodeSpec{Taints: []corev1.Taint{{Key: "env", Value: "prod", Effect: corev1.TaintEffectNoSchedule}}},
				},
			}})
		case "/apis/storage.k8s.io/v1/storageclasses":
			_ = json.NewEncoder(w).Encode(storagev1.StorageClassList{Items: []storagev1.StorageClass{
				{ObjectMeta: metav1.ObjectMeta{Name: scLazy}, VolumeBindingMode: bindingModePtr(wffc)},
				{ObjectMeta: metav1.ObjectMeta{Name: scFast}, VolumeBindingMode: bindingModePtr(imm)},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := client.GetIncidentSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || snap.Namespace != "apps" {
		t.Fatalf("unexpected header: asOf=%d ns=%q", snap.AsOf, snap.Namespace)
	}
	if snap.Sources != (IncidentSources{
		Pods: IncidentSourceOK, ReplicaSets: IncidentSourceOK, Deployments: IncidentSourceOK,
		Jobs: IncidentSourceOK, PVCs: IncidentSourceOK, Events: IncidentSourceOK,
		Nodes: IncidentSourceOK, StorageClasses: IncidentSourceOK,
	}) {
		t.Fatalf("unexpected sources: %+v", snap.Sources)
	}
	wantTaints := []string{"node-a: env=prod:NoSchedule", "node-b: dedicated:NoExecute"}
	if !slices.Equal(snap.NodeTaints, wantTaints) {
		t.Fatalf("nodeTaints = %v, want %v", snap.NodeTaints, wantTaints)
	}

	rawJSON, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "canary-") {
		t.Fatalf("sensitive canary leaked into incident snapshot: %s", rawJSON)
	}

	// Count groups and verify exact separation of dep-1 vs dep-old-uid.
	var shopGroups []IncidentGroup
	var queueGroup, jobGroup, lazyGroup, lazyFailGroup, immGroup, unkGroup, lostGroup, redactGroup, weirdGroup *IncidentGroup
	for i := range snap.Groups {
		g := &snap.Groups[i]
		switch {
		case g.OwnerKind == "Deployment" && g.OwnerName == "diag-shop":
			shopGroups = append(shopGroups, *g)
		case g.OwnerKind == "Pod" && g.OwnerName == "diag-queue":
			queueGroup = g
		case g.OwnerKind == "Pod" && g.OwnerName == "diag-sched-redact":
			redactGroup = g
		case g.OwnerKind == "Pod" && g.OwnerName == "weird-reason-pod":
			weirdGroup = g
		case g.OwnerKind == "Job" && g.OwnerName == "diag-backup":
			jobGroup = g
		case g.OwnerKind == "PersistentVolumeClaim" && g.OwnerName == "diag-lazy":
			lazyGroup = g
		case g.OwnerKind == "PersistentVolumeClaim" && g.OwnerName == "diag-lazy-fail":
			lazyFailGroup = g
		case g.OwnerKind == "PersistentVolumeClaim" && g.OwnerName == "diag-imm":
			immGroup = g
		case g.OwnerKind == "PersistentVolumeClaim" && g.OwnerName == "diag-unknown-sc":
			unkGroup = g
		case g.OwnerKind == "PersistentVolumeClaim" && g.OwnerName == "diag-lost":
			lostGroup = g
		}
	}

	if len(shopGroups) != 2 {
		t.Fatalf("expected 2 separate Deployment/diag-shop groups (live vs stale UID), got %d: %+v", len(shopGroups), shopGroups)
	}
	seenIDs := make(map[string]struct{}, len(snap.Groups))
	for _, g := range snap.Groups {
		if len(g.ID) != 32 || !isLowerHex(g.ID) {
			t.Fatalf("expected 32 lowercase hex group id, got %q (%+v)", g.ID, g)
		}
		if _, dup := seenIDs[g.ID]; dup {
			t.Fatalf("duplicate group id %q in snapshot", g.ID)
		}
		seenIDs[g.ID] = struct{}{}
		if strings.Contains(g.ID, "dep-1") || strings.Contains(g.ID, "dep-old-uid") {
			t.Fatalf("group id must not expose raw UID: %q", g.ID)
		}
	}
	// Deterministic group IDs across repeat snapshots.
	snap2, err := client.GetIncidentSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap2.Groups) != len(snap.Groups) {
		t.Fatalf("expected stable group count, got %d vs %d", len(snap2.Groups), len(snap.Groups))
	}
	for i := range snap.Groups {
		if snap2.Groups[i].ID != snap.Groups[i].ID || snap2.Groups[i].OwnerResolved != snap.Groups[i].OwnerResolved {
			t.Fatalf("group[%d] id/ownerResolved not stable: %+v vs %+v", i, snap.Groups[i], snap2.Groups[i])
		}
	}

	foundLiveShop := false
	foundStaleShop := false
	for _, g := range shopGroups {
		if len(g.Members) == 3 && g.Members[0].Kind == "Deployment" {
			foundLiveShop = true
			if !g.OwnerResolved {
				t.Fatalf("expected live Deployment/diag-shop ownerResolved=true, got %+v", g)
			}
			if !slices.Equal(g.Members[0].Images, []string{"<redacted>"}) {
				t.Fatalf("expected redacted image URL with creds, got %v", g.Members[0].Images)
			}
			podA := g.Members[1]
			if podA.Name != "diag-shop-a" || len(podA.Events) != 5 {
				t.Fatalf("expected diag-shop-a with 5 latest events, got %+v", podA)
			}
			if podA.Events[0].Reason != "BackOff-7" || podA.Events[4].Reason != "BackOff-3" {
				t.Fatalf("expected newest-first BackOff-7..BackOff-3, got %+v", podA.Events)
			}
			podB := g.Members[2]
			if podB.Name != "diag-shop-b" || len(podB.Events) != 1 || podB.Events[0].Reason != "Unknown" {
				t.Fatalf("expected sanitized Unknown event reason on diag-shop-b, got %+v", podB)
			}
		} else if len(g.Members) == 1 && g.Members[0].Name == "diag-shop-stale" {
			foundStaleShop = true
			if g.OwnerResolved {
				t.Fatalf("expected stale Deployment/diag-shop ownerResolved=false, got %+v", g)
			}
		}
	}
	if !foundLiveShop || !foundStaleShop {
		t.Fatalf("unexpected shop groups: %+v", shopGroups)
	}

	// Ensure excluded false positives are absent.
	for _, g := range snap.Groups {
		for _, m := range g.Members {
			switch m.Name {
			case "completed-pod", "terminating-pod", "creating-pod", "init-pod", "history-pod",
				"scaled-zero", "retried-ok", "still-retrying", "diag-bound", "diag-lazy":
				t.Fatalf("false positive included in incidents: %s/%s", m.Kind, m.Name)
			}
		}
	}
	if lazyGroup != nil {
		t.Fatalf("WFFC pending PVC without failure must be excluded, got %+v", lazyGroup)
	}
	if lazyFailGroup == nil || lazyFailGroup.Severity != "error" || lazyFailGroup.Members[0].Reason != "ProvisioningFailed" {
		t.Fatalf("WFFC pending PVC with ProvisioningFailed must be error, got %+v", lazyFailGroup)
	}
	if immGroup == nil || immGroup.Severity != "info" {
		t.Fatalf("Immediate pending PVC without failure must be info, got %+v", immGroup)
	}
	if unkGroup == nil || unkGroup.Severity != "info" {
		t.Fatalf("unknown binding mode pending PVC must be info, got %+v", unkGroup)
	}
	if lostGroup == nil || lostGroup.Severity != "error" {
		t.Fatalf("Lost PVC must be error, got %+v", lostGroup)
	}
	if jobGroup == nil || jobGroup.Severity != "error" || !jobGroup.OwnerResolved || len(jobGroup.Members) != 2 {
		t.Fatalf("expected resolved Job/diag-backup group with Job + Pod, got %+v", jobGroup)
	}
	if queueGroup == nil || queueGroup.Severity != "warning" || !queueGroup.OwnerResolved || queueGroup.Members[0].Scheduling == nil {
		t.Fatalf("expected resolved unscheduled Pod/diag-queue with scheduling details, got %+v", queueGroup)
	}
	sc := queueGroup.Members[0].Scheduling
	if strings.Contains(sc.Message, "\n") || !strings.Contains(sc.Message, "Insufficient cpu") {
		t.Fatalf("unexpected scheduling message: %q", sc.Message)
	}
	wantReq := []string{"init:init-db: cpu=100m", "api: cpu=250m, memory=512Mi"}
	if !slices.Equal(sc.Requests, wantReq) {
		t.Fatalf("scheduling requests = %v, want %v", sc.Requests, wantReq)
	}
	if !slices.Equal(sc.NodeSelector, []string{"tier=compute"}) {
		t.Fatalf("scheduling nodeSelector = %v", sc.NodeSelector)
	}
	if !slices.Equal(sc.Tolerations, []string{"env=staging:NoSchedule (300s)"}) {
		t.Fatalf("scheduling tolerations = %v", sc.Tolerations)
	}
	if len(sc.Affinity) != 1 || !strings.Contains(sc.Affinity[0], "nodeAffinity required:") {
		t.Fatalf("scheduling affinity = %v", sc.Affinity)
	}
	if !slices.Equal(sc.Claims, []string{"diag-lazy: Pending"}) {
		t.Fatalf("scheduling claims = %v", sc.Claims)
	}
	if redactGroup == nil || redactGroup.Members[0].Scheduling == nil || !strings.Contains(redactGroup.Members[0].Scheduling.Message, "redacted") {
		t.Fatalf("expected redacted scheduling message, got %+v", redactGroup)
	}
	if weirdGroup == nil || weirdGroup.Members[0].Reason != "Unknown" || weirdGroup.Members[0].Status != "Waiting" {
		t.Fatalf("expected sanitized Waiting/Unknown for invalid waiting reason, got %+v", weirdGroup)
	}

	// Verify severity sorting: all error groups precede warning, which precede info.
	lastRank := -1
	for _, g := range snap.Groups {
		r := severityRank(g.Severity)
		if r < lastRank {
			t.Fatalf("groups not sorted by severity: %+v", snap.Groups)
		}
		lastRank = r
	}
}

func TestGetIncidentSnapshotDegradationPaginationLimitsAndAuth(t *testing.T) {
	origMaxPods := incidentMaxPods
	incidentMaxPods = 2
	t.Cleanup(func() { incidentMaxPods = origMaxPods })

	t.Run("independent degradation and limit and duplicate", func(t *testing.T) {
		client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/pods":
				// 3 pods > incidentMaxPods (2) -> limit.
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{
					{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "a"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "a"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "p3", Namespace: "a"}},
				}})
			case "/apis/apps/v1/replicasets":
				// Duplicate item -> unavailable (no partial).
				_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{Items: []appsv1.ReplicaSet{
					{ObjectMeta: metav1.ObjectMeta{Name: "rs1", Namespace: "a"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "rs1", Namespace: "a"}},
				}})
			case "/apis/apps/v1/deployments":
				_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: []appsv1.Deployment{}})
			case "/apis/batch/v1/jobs":
				_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: []batchv1.Job{}})
			case "/api/v1/persistentvolumeclaims":
				scName := "wffc"
				_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{{
					ObjectMeta: metav1.ObjectMeta{Name: "pvc-1", Namespace: "a", UID: "u1"},
					Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &scName},
					Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
				}}})
			case "/api/v1/events":
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
			case "/api/v1/nodes":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":500,"reason":"InternalError"}`)
			case "/apis/storage.k8s.io/v1/storageclasses":
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		snap, err := client.GetIncidentSnapshot(t.Context(), "*")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Sources.Pods != IncidentSourceLimit || snap.Sources.ReplicaSets != IncidentSourceUnavailable ||
			snap.Sources.Events != IncidentSourceForbidden || snap.Sources.Nodes != IncidentSourceUnavailable ||
			snap.Sources.StorageClasses != IncidentSourceForbidden || snap.Sources.PVCs != IncidentSourceOK {
			t.Fatalf("unexpected degraded sources: %+v", snap.Sources)
		}
		if len(snap.NodeTaints) != 0 {
			t.Fatalf("expected empty nodeTaints when nodes unavailable, got %v", snap.NodeTaints)
		}
		// Because storageClasses is forbidden, binding mode is unknown -> Pending PVC becomes info.
		if len(snap.Groups) != 1 || snap.Groups[0].Severity != "info" || snap.Groups[0].Members[0].Name != "pvc-1" {
			t.Fatalf("expected single info PVC group when SC forbidden, got %+v", snap.Groups)
		}
	})

	t.Run("pagination repeated continue token fails source unavailable", func(t *testing.T) {
		client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/pods":
				_ = json.NewEncoder(w).Encode(corev1.PodList{
					ListMeta: metav1.ListMeta{Continue: "loop"},
					Items:    []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "p-" + strconv.Itoa(len(r.URL.Query().Get("continue"))), Namespace: "a"}}},
				})
			default:
				_, _ = fmt.Fprint(w, `{"items":[]}`)
			}
		})
		snap, err := client.GetIncidentSnapshot(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Namespace != "*" || snap.Sources.Pods != IncidentSourceUnavailable {
			t.Fatalf("expected unavailable on repeated continue token, got ns=%q sources=%+v", snap.Namespace, snap.Sources)
		}
	})

	t.Run("unauthorized and canceled propagate", func(t *testing.T) {
		unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
		})
		if _, err := unauth.GetIncidentSnapshot(t.Context(), "apps"); !apierrors.IsUnauthorized(err) {
			t.Fatalf("expected unauthorized error, got %v", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		canceled := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			t.Error("unexpected upstream request on canceled context")
		})
		if _, err := canceled.GetIncidentSnapshot(ctx, "apps"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("invalid namespace rejected before upstream", func(t *testing.T) {
		called := false
		client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			called = true
		})
		if _, err := client.GetIncidentSnapshot(t.Context(), "Bad_NS"); err == nil {
			t.Fatal("expected error for invalid namespace")
		}
		if called {
			t.Fatal("invalid namespace reached upstream")
		}
	})
}

func TestGetIncidentSnapshotContractEdgeCases(t *testing.T) {
	origNow := incidentNow
	fixedNow := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	incidentNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { incidentNow = origNow })

	dep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "real-dep", Namespace: "apps", UID: "dep-uid"},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
		Status:     appsv1.DeploymentStatus{AvailableReplicas: 0},
	}
	rsNameMismatch := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "rs-mismatch", Namespace: "apps", UID: "rs-uid-1",
			// Same UID as real-dep, wrong name!
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "wrong-dep", UID: "dep-uid", Controller: boolTruePtr()}},
		},
	}
	rsReal := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{Name: "real-rs", Namespace: "apps", UID: "rs-uid-2"},
	}
	jobComplete := batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "done-job", Namespace: "apps", UID: "job-done-uid"},
		Status: batchv1.JobStatus{
			Failed:     1,
			Succeeded:  1,
			Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, Reason: "Completed"}},
		},
	}
	jobFail := batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "real-job", Namespace: "apps", UID: "job-real-uid"},
		Status: batchv1.JobStatus{
			Failed:     1,
			Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}},
		},
	}
	pods := []corev1.Pod{
		{
			// Failed terminal pod owned by now Complete=True Job -> excluded!
			ObjectMeta: metav1.ObjectMeta{
				Name: "done-job-failed-attempt", Namespace: "apps", UID: "p-job-done",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "done-job", UID: "job-done-uid", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Error"},
		},
		{
			// Pod -> RS name mismatch (same UID, wrong name) -> unresolved!
			ObjectMeta: metav1.ObjectMeta{
				Name: "pod-rs-mismatch", Namespace: "apps", UID: "p-rs-mm",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "wrong-rs", UID: "rs-uid-2", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Error"},
		},
		{
			// Pod -> RS -> Deployment name mismatch (same UID, wrong name) -> unresolved!
			ObjectMeta: metav1.ObjectMeta{
				Name: "pod-dep-mismatch", Namespace: "apps", UID: "p-dep-mm",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rs-mismatch", UID: "rs-uid-1", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Error"},
		},
		{
			// Pod -> Job name mismatch (same UID, wrong name) -> unresolved!
			ObjectMeta: metav1.ObjectMeta{
				Name: "pod-job-mismatch", Namespace: "apps", UID: "p-job-mm",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "wrong-job", UID: "job-real-uid", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Error"},
		},
		{
			// Fresh Running Ready=False without warning event -> excluded (ordinary startup).
			ObjectMeta: metav1.ObjectMeta{Name: "pod-starting", Namespace: "apps", UID: "p-start"},
			Spec:       corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:               corev1.PodReady,
					Status:             corev1.ConditionFalse,
					Reason:             "ContainersNotReady",
					LastTransitionTime: metav1.NewTime(fixedNow.Add(-30 * time.Second)),
				}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
			},
		},
		{
			// Running Ready=False with Warning Unhealthy event -> warning NotReady!
			ObjectMeta: metav1.ObjectMeta{Name: "pod-notready-event", Namespace: "apps", UID: "p-nr-ev"},
			Spec:       corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:               corev1.PodReady,
					Status:             corev1.ConditionFalse,
					Reason:             "ContainersNotReady",
					LastTransitionTime: metav1.NewTime(fixedNow.Add(-15 * time.Second)),
				}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
			},
		},
		{
			// Running Ready=False sustained >= 2m without events -> warning NotReady!
			ObjectMeta: metav1.ObjectMeta{Name: "pod-notready-sustained", Namespace: "apps", UID: "p-nr-sus"},
			Spec:       corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:               corev1.PodReady,
					Status:             corev1.ConditionFalse,
					Reason:             "ContainersNotReady",
					LastTransitionTime: metav1.NewTime(fixedNow.Add(-5 * time.Minute)),
				}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
			},
		},
		{
			// Running Ready=Unknown -> warning NotReady!
			ObjectMeta: metav1.ObjectMeta{Name: "pod-ready-unknown", Namespace: "apps", UID: "p-nr-unk"},
			Spec:       corev1.PodSpec{NodeName: "node-a"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:   corev1.PodReady,
					Status: corev1.ConditionUnknown,
				}},
			},
		},
		{
			// Unscheduled Pod with JSON-escapable chars in message to verify conservative budget.
			ObjectMeta: metav1.ObjectMeta{Name: "pod-escape-budget", Namespace: "apps", UID: "p-esc"},
			Spec:       corev1.PodSpec{NodeSelector: map[string]string{"k": `a<b>&"c"\d`}},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  "Unschedulable",
					Message: strings.Repeat(`<>&"\`, 40),
				}},
			},
		},
	}
	events := []corev1.Event{{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-unhealthy", Namespace: "apps"},
		InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "pod-notready-event", UID: "p-nr-ev"},
		Reason:         "Unhealthy", Type: corev1.EventTypeWarning, Count: 3,
		LastTimestamp: metav1.NewTime(fixedNow),
	}}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{Items: []appsv1.ReplicaSet{rsNameMismatch, rsReal}})
		case "/apis/apps/v1/namespaces/apps/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: []appsv1.Deployment{dep}})
		case "/apis/batch/v1/namespaces/apps/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: []batchv1.Job{jobComplete, jobFail}})
		case "/api/v1/namespaces/apps/events":
			_ = json.NewEncoder(w).Encode(corev1.EventList{Items: events})
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: []corev1.Node{{
				ObjectMeta: metav1.ObjectMeta{Name: "node-esc"},
				Spec:       corev1.NodeSpec{Taints: []corev1.Taint{{Key: `k<a>&"b"\c`, Value: `<v>&"`, Effect: corev1.TaintEffectNoSchedule}}},
			}}})
		default:
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	})

	snap, err := client.GetIncidentSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}

	byKey := make(map[string]IncidentGroup, len(snap.Groups))
	for _, g := range snap.Groups {
		for _, m := range g.Members {
			if m.Name == "done-job-failed-attempt" || m.Name == "pod-starting" {
				t.Fatalf("expected %s to be excluded, got %+v", m.Name, g)
			}
		}
		byKey[g.OwnerKind+"/"+g.OwnerName] = g
	}

	for _, unresolved := range []string{"ReplicaSet/wrong-rs", "Deployment/wrong-dep", "Job/wrong-job"} {
		g, ok := byKey[unresolved]
		if !ok || g.OwnerResolved {
			t.Fatalf("expected unresolved group %s (ownerResolved=false), got %+v (all=%+v)", unresolved, g, snap.Groups)
		}
	}
	for _, resolved := range []string{"Deployment/real-dep", "Job/real-job"} {
		g, ok := byKey[resolved]
		if !ok || !g.OwnerResolved {
			t.Fatalf("expected resolved group %s (ownerResolved=true), got %+v", resolved, g)
		}
	}
	for _, name := range []string{"pod-notready-event", "pod-notready-sustained", "pod-ready-unknown"} {
		g, ok := byKey["Pod/"+name]
		if !ok || g.Severity != "warning" || !g.OwnerResolved || g.Members[0].Status != "NotReady" || g.Members[0].Reason != "NotReady" {
			t.Fatalf("expected warning NotReady group for %s, got %+v", name, g)
		}
	}

	// Verify conservative JSON-escaped budget >= actual marshaled JSON length.
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	est := 320 + estimateJSONStringBytes(snap.Namespace) + estimateStringSliceBytes(snap.NodeTaints)
	for _, g := range snap.Groups {
		est += estimateIncidentGroupBaseBytes(incidentGroupKey{
			namespace: g.Namespace, ownerKind: g.OwnerKind, ownerName: g.OwnerName,
		})
		for i := range g.Members {
			est += estimateIncidentMemberBytes(&g.Members[i])
		}
	}
	if est < len(raw) {
		t.Fatalf("conservative byte estimate %d < actual JSON size %d", est, len(raw))
	}
	total := incidentMaxOutputBytes - 10
	if err := addIncidentOutputBytes(&total, 11); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED when exceeding incidentMaxOutputBytes")
	}
}
