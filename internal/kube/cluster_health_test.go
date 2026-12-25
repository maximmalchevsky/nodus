package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetHealthSummaryFindingsFalsePositivesRestartsAndSanitization(t *testing.T) {
	origNow := healthNow
	fixedNow := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	healthNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { healthNow = origNow })

	oldTime := metav1.NewTime(fixedNow.Add(-10 * time.Minute))
	recentTime := metav1.NewTime(fixedNow.Add(-30 * time.Second))
	delTime := metav1.NewTime(fixedNow.Add(-time.Minute))
	partitionOne := int32(1)

	nodes := []corev1.Node{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "node-bad", UID: "node-1", Annotations: map[string]string{"secret": "canary-node-ann"}},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Message: "canary-node-msg"},
					{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue, Message: "canary-disk-msg"},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "node-ok", UID: "node-2"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
					{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "node-no-ready-cond", UID: "node-4"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeDiskPressure, Status: corev1.ConditionFalse},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "node-del", UID: "node-3", DeletionTimestamp: &delTime},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}},
			},
		},
	}

	jobs := []batchv1.Job{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "job-failed", Namespace: "apps", UID: "job-1"},
			Status: batchv1.JobStatus{
				Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: "canary-job-msg"}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "job-secret-reason", Namespace: "apps", UID: "job-2"},
			Status: batchv1.JobStatus{
				Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "token=canary-secret"}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "job-done", Namespace: "apps", UID: "job-done"},
			Status: batchv1.JobStatus{
				Succeeded:  1,
				Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "job-retrying", Namespace: "apps", UID: "job-retry"},
			Status:     batchv1.JobStatus{Active: 1, Failed: 1},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "job-suspended", Namespace: "apps", UID: "job-susp"},
			Status: batchv1.JobStatus{
				Conditions: []batchv1.JobCondition{
					{Type: batchv1.JobSuspended, Status: corev1.ConditionTrue},
					{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"},
				},
			},
		},
	}

	deployments := []appsv1.Deployment{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "dep-stalled", Namespace: "apps", UID: "dep-1", CreationTimestamp: oldTime},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(3)},
			Status: appsv1.DeploymentStatus{
				AvailableReplicas: 1,
				Conditions: []appsv1.DeploymentCondition{
					{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded", Message: "canary-dep-msg"},
					{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, Reason: "MinimumReplicasUnavailable", LastTransitionTime: oldTime},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "dep-unknown-prog", Namespace: "apps", UID: "dep-4", CreationTimestamp: oldTime, Generation: 2},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration: 2,
				AvailableReplicas:  1,
				Conditions: []appsv1.DeploymentCondition{
					{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "token=canary-dep-reason"},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "dep-stale-gen", Namespace: "apps", UID: "dep-5", CreationTimestamp: oldTime, Generation: 3},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration: 2,
				AvailableReplicas:  1,
				Conditions: []appsv1.DeploymentCondition{
					{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "dep-zero", Namespace: "apps", UID: "dep-2"},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(0)},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "dep-new", Namespace: "apps", UID: "dep-3", CreationTimestamp: recentTime},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(2)},
			Status: appsv1.DeploymentStatus{
				AvailableReplicas: 0,
				Conditions: []appsv1.DeploymentCondition{
					{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, Reason: "MinimumReplicasUnavailable", LastTransitionTime: recentTime},
				},
			},
		},
	}

	stss := []appsv1.StatefulSet{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "sts-unmet", Namespace: "db", UID: "sts-1", CreationTimestamp: oldTime, Generation: 2},
			Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(3)},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 2,
				ReadyReplicas:      1,
				CurrentRevision:    "rev-1",
				UpdateRevision:     "rev-2",
				UpdatedReplicas:    1,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "sts-partition", Namespace: "db", UID: "sts-2", CreationTimestamp: oldTime, Generation: 2},
			Spec: appsv1.StatefulSetSpec{
				Replicas: int32Ptr(3),
				UpdateStrategy: appsv1.StatefulSetUpdateStrategy{
					Type:          appsv1.RollingUpdateStatefulSetStrategyType,
					RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{Partition: &partitionOne},
				},
			},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 2,
				ReadyReplicas:      3,
				CurrentRevision:    "rev-1",
				UpdateRevision:     "rev-2",
				UpdatedReplicas:    2,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "sts-zero", Namespace: "db", UID: "sts-3", CreationTimestamp: oldTime},
			Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(0)},
		},
	}

	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-crash", Namespace: "apps", UID: "pod-1", CreationTimestamp: oldTime, Annotations: map[string]string{"k": "canary-pod-ann"}},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				InitContainerStatuses: []corev1.ContainerStatus{
					{Name: "init", RestartCount: 2},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:         "app",
						RestartCount: 5,
						State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "canary-wait-msg"},
						},
					},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-healthy-restarted", Namespace: "apps", UID: "pod-2", CreationTimestamp: oldTime},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue, LastTransitionTime: oldTime},
				},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 3}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-new-pending", Namespace: "apps", UID: "pod-3", CreationTimestamp: recentTime},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", LastTransitionTime: recentTime},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-stuck-pending", Namespace: "apps", UID: "pod-4", CreationTimestamp: oldTime},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{
					Name:         "data",
					VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "pvc-stuck"}},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", LastTransitionTime: oldTime},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-ref-other-ns", Namespace: "other", UID: "pod-ref-other", CreationTimestamp: oldTime},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{
					Name:         "lazy",
					VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "pvc-unreferenced"}},
				}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-notready-old", Namespace: "apps", UID: "pod-5", CreationTimestamp: oldTime},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: oldTime},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-notready-new", Namespace: "apps", UID: "pod-6", CreationTimestamp: recentTime},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: recentTime},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-img", Namespace: "apps", UID: "pod-7", CreationTimestamp: oldTime},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "https://user:canary-pw@reg.local/img"}}},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-succeeded", Namespace: "apps", UID: "pod-8", CreationTimestamp: oldTime},
			Status: corev1.PodStatus{
				Phase:             corev1.PodSucceeded,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 4}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-deleting", Namespace: "apps", UID: "pod-9", DeletionTimestamp: &delTime},
			Status: corev1.PodStatus{
				Phase:             corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 9}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "pod-done-job", Namespace: "apps", UID: "pod-10",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "job-done", UID: "job-done", Controller: boolTruePtr()}},
			},
			Status: corev1.PodStatus{
				Phase:             corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 2}},
			},
		},
	}

	pvcs := []corev1.PersistentVolumeClaim{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-lost", Namespace: "db", UID: "pvc-1"},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-stuck", Namespace: "apps", UID: "pvc-2", CreationTimestamp: oldTime},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-unreferenced", Namespace: "apps", UID: "pvc-unreferenced", CreationTimestamp: oldTime},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-new", Namespace: "db", UID: "pvc-3", CreationTimestamp: recentTime},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-bound", Namespace: "db", UID: "pvc-4", CreationTimestamp: oldTime},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
	}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(corev1.NodeList{Items: nodes})
		case "/api/v1/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/apps/v1/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: deployments})
		case "/apis/apps/v1/statefulsets":
			_ = json.NewEncoder(w).Encode(appsv1.StatefulSetList{Items: stss})
		case "/apis/batch/v1/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: jobs})
		case "/api/v1/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: pvcs})
		default:
			t.Errorf("unexpected request path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	sum, err := client.GetHealthSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.AsOf != fixedNow.UnixMilli() {
		t.Fatalf("unexpected asOf: got %d want %d", sum.AsOf, fixedNow.UnixMilli())
	}
	if sum.Sources != (HealthSources{
		Nodes:                  IncidentSourceOK,
		Pods:                   IncidentSourceOK,
		Deployments:            IncidentSourceOK,
		StatefulSets:           IncidentSourceOK,
		Jobs:                   IncidentSourceOK,
		PersistentVolumeClaims: IncidentSourceOK,
	}) {
		t.Fatalf("unexpected sources: %+v", sum.Sources)
	}

	// Ensure no canary raw messages/annotations/secrets leak anywhere in JSON.
	rawJSON, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "canary") || strings.Contains(string(rawJSON), "token=") {
		t.Fatalf("sensitive canary leaked in health summary: %s", rawJSON)
	}

	// Check restarts include only active pods with restarts > 0.
	wantRestarts := []HealthRestart{
		{Namespace: "apps", Name: "pod-crash", UID: "pod-1", Count: 7},
		{Namespace: "apps", Name: "pod-healthy-restarted", UID: "pod-2", Count: 3},
	}
	if len(sum.Restarts) != len(wantRestarts) {
		t.Fatalf("restarts mismatch: got %+v want %+v", sum.Restarts, wantRestarts)
	}
	for i := range wantRestarts {
		if sum.Restarts[i] != wantRestarts[i] {
			t.Fatalf("restart[%d] mismatch: got %+v want %+v", i, sum.Restarts[i], wantRestarts[i])
		}
	}

	// Check expected issues and absence of false positives.
	have := make(map[string]HealthIssue)
	for _, iss := range sum.Issues {
		key := fmt.Sprintf("%s/%s/%s/%s", iss.Resource, iss.Namespace, iss.Name, iss.Reason)
		have[key] = iss
	}
	expected := map[string]string{
		"nodes//node-bad/NotReady":                                "critical",
		"nodes//node-bad/DiskPressure":                            "warning",
		"nodes//node-no-ready-cond/NodeStatusUnknown":             "critical",
		"deployments/apps/dep-stalled/ProgressDeadlineExceeded":   "critical",
		"deployments/apps/dep-stalled/MinimumReplicasUnavailable": "warning",
		"deployments/apps/dep-unknown-prog/RolloutNotProgressing": "critical",
		"statefulsets/db/sts-unmet/ReplicasUnavailable":           "warning",
		"statefulsets/db/sts-unmet/RolloutIncomplete":             "warning",
		"jobs/apps/job-failed/BackoffLimitExceeded":               "critical",
		"jobs/apps/job-secret-reason/JobFailed":                   "critical",
		"pods/apps/pod-crash/CrashLoopBackOff":                    "critical",
		"pods/apps/pod-img/ImagePullBackOff":                      "critical",
		"pods/apps/pod-stuck-pending/Unschedulable":               "warning",
		"pods/apps/pod-notready-old/NotReady":                     "warning",
		"persistentvolumeclaims/db/pvc-lost/VolumeLost":           "critical",
		"persistentvolumeclaims/apps/pvc-stuck/PendingStuck":      "warning",
	}
	if len(sum.Issues) != len(expected) {
		t.Fatalf("issue count mismatch: got %d (%+v), want %d", len(sum.Issues), sum.Issues, len(expected))
	}
	for key, wantSev := range expected {
		iss, ok := have[key]
		if !ok {
			t.Fatalf("missing expected issue %s in %+v", key, sum.Issues)
		}
		if iss.Severity != wantSev {
			t.Fatalf("issue %s severity mismatch: got %q want %q", key, iss.Severity, wantSev)
		}
	}

	// Ensure critical issues always precede warnings.
	seenWarning := false
	for _, iss := range sum.Issues {
		if iss.Severity == "warning" {
			seenWarning = true
		} else if seenWarning {
			t.Fatalf("critical issue appeared after warning: %+v", sum.Issues)
		}
	}
}

func TestGetHealthSummaryPartialSourcesLimitsAndAuth(t *testing.T) {
	origMaxPods := healthMaxPods
	origMaxIssues := healthMaxIssues
	healthMaxPods = 2
	healthMaxIssues = 1
	t.Cleanup(func() {
		healthMaxPods = origMaxPods
		healthMaxIssues = origMaxIssues
	})

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(apierrors.NewForbidden(corev1.Resource("nodes"), "", errors.New("denied")).ErrStatus)
		case "/api/v1/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{
				Items: []corev1.Pod{
					{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "a", UID: "u1"}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "c", RestartCount: 2}}}},
					{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "a", UID: "u2"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "p3", Namespace: "a", UID: "u3"}},
				},
			})
		case "/apis/apps/v1/deployments":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"message":"boom"}`)
		case "/apis/apps/v1/statefulsets":
			_ = json.NewEncoder(w).Encode(appsv1.StatefulSetList{})
		case "/apis/batch/v1/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{
				Items: []batchv1.Job{
					{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "a", UID: "ju1"}, Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}}},
					{ObjectMeta: metav1.ObjectMeta{Name: "j2", Namespace: "a", UID: "ju2"}, Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}}},
				},
			})
		case "/api/v1/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{})
		}
	})

	sum, err := client.GetHealthSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Sources.Nodes != IncidentSourceForbidden {
		t.Fatalf("expected nodes forbidden, got %s", sum.Sources.Nodes)
	}
	if sum.Sources.Pods != IncidentSourceLimit || len(sum.Restarts) != 0 {
		t.Fatalf("expected pods limit with empty restarts, got src=%s restarts=%+v", sum.Sources.Pods, sum.Restarts)
	}
	if sum.Sources.Deployments != IncidentSourceUnavailable {
		t.Fatalf("expected deployments unavailable, got %s", sum.Sources.Deployments)
	}
	if sum.Sources.Jobs != IncidentSourceLimit || len(sum.Issues) != 1 {
		t.Fatalf("expected jobs limit and 1 capped issue, got src=%s issues=%+v", sum.Sources.Jobs, sum.Issues)
	}
	if sum.Sources.StatefulSets != IncidentSourceOK || sum.Sources.PersistentVolumeClaims != IncidentSourceOK {
		t.Fatalf("expected statefulsets and pvcs ok when no aged pending PVC needs pod inventory, got %+v", sum.Sources)
	}

	// When pod inventory is unavailable and an aged Pending PVC exists, PVC coverage
	// MUST downgrade to match pod source (no guessing, no false recovery).
	origNow := healthNow
	fixedNow := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	healthNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { healthNow = origNow })
	oldPVC := metav1.NewTime(fixedNow.Add(-15 * time.Minute))

	noPodsClient := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/pods":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(apierrors.NewForbidden(corev1.Resource("pods"), "", errors.New("denied")).ErrStatus)
		case "/api/v1/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{
				Items: []corev1.PersistentVolumeClaim{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "aged-pending", Namespace: "apps", UID: "pvc-aged", CreationTimestamp: oldPVC},
						Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Name: "lost-pvc", Namespace: "apps", UID: "pvc-lost", CreationTimestamp: oldPVC},
						Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
					},
				},
			})
		default:
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	})
	pvcPartial, err := noPodsClient.GetHealthSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pvcPartial.Sources.Pods != IncidentSourceForbidden || pvcPartial.Sources.PersistentVolumeClaims != IncidentSourceForbidden {
		t.Fatalf("expected pods and pvcs forbidden for incomplete aged pending assessment, got %+v", pvcPartial.Sources)
	}
	if len(pvcPartial.Issues) != 1 || pvcPartial.Issues[0].Name != "lost-pvc" || pvcPartial.Issues[0].Reason != "VolumeLost" {
		t.Fatalf("expected only VolumeLost without guessing aged Pending PVC, got %+v", pvcPartial.Issues)
	}

	// 401 must propagate.
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetHealthSummary(context.Background()); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected unauthorized propagation, got %v", err)
	}
}
