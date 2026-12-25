package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetMaintenanceSnapshotPDBsOwnershipLocalVolumesAndGuards(t *testing.T) {
	origNow := maintenanceNow
	fixedNow := time.Date(2026, 12, 22, 21, 30, 0, 0, time.UTC)
	maintenanceNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { maintenanceNow = origNow })

	deps := []appsv1.Deployment{{
		ObjectMeta: metav1.ObjectMeta{Name: "rel-api", Namespace: "apps", UID: "dep-1"},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(2)},
	}}
	rss := []appsv1.ReplicaSet{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-rs", Namespace: "apps", UID: "rs-1",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "rel-api", UID: "dep-1", Controller: boolTruePtr()}},
			},
			Spec: appsv1.ReplicaSetSpec{Replicas: int32Ptr(2)},
		},
		{
			// Stale namesake Deployment UID -> replicas MUST be nil!
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-rs-old", Namespace: "apps", UID: "rs-old",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "rel-api", UID: "dep-old", Controller: boolTruePtr()}},
			},
			Spec: appsv1.ReplicaSetSpec{Replicas: int32Ptr(2)},
		},
	}
	pdbs := []policyv1.PodDisruptionBudget{
		{
			// Fresh status with 0 disruptions allowed (must be non-nil 0, distinct from null!).
			ObjectMeta: metav1.ObjectMeta{Name: "pdb-fresh-zero", Namespace: "apps", Generation: 2},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-api"}}},
			Status:     policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 2, DisruptionsAllowed: 0},
		},
		{
			// Empty selector {} matches all pods in same ns; stale ObservedGeneration -> disruptionsAllowed nil!
			ObjectMeta: metav1.ObjectMeta{Name: "pdb-stale-empty", Namespace: "apps", Generation: 3},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{}},
			Status:     policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 1, DisruptionsAllowed: 5},
		},
		{
			// Nil selector matches NO pods!
			ObjectMeta: metav1.ObjectMeta{Name: "pdb-nil-sel", Namespace: "apps", Generation: 1},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: nil},
			Status:     policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 1, DisruptionsAllowed: 1},
		},
		{
			// Different namespace -> must NOT match apps pod!
			ObjectMeta: metav1.ObjectMeta{Name: "pdb-other-ns", Namespace: "other", Generation: 1},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{}},
			Status:     policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 1, DisruptionsAllowed: 1},
		},
	}
	pvcs := []corev1.PersistentVolumeClaim{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-local-ok", Namespace: "apps", UID: "pvc-1"},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-local-ok"},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pvc-mismatch", Namespace: "apps", UID: "pvc-2"},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-other"},
		},
	}
	pvs := []corev1.PersistentVolume{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-local-ok"},
			Spec: corev1.PersistentVolumeSpec{
				ClaimRef:               &corev1.ObjectReference{Kind: "PersistentVolumeClaim", Namespace: "apps", Name: "pvc-local-ok", UID: "pvc-1"},
				PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/mnt/canary"}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-other"},
			Spec: corev1.PersistentVolumeSpec{
				ClaimRef:               &corev1.ObjectReference{Kind: "PersistentVolumeClaim", Namespace: "other", Name: "secret", UID: "u-other"},
				PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/mnt/other"}},
			},
		},
	}
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-1", Namespace: "apps", Labels: map[string]string{"app": "rel-api"},
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rel-api-rs", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				NodeName: "node-worker-1",
				Volumes: []corev1.Volume{
					{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					{Name: "host", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/canary/host"}}},
					{Name: "local-data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "pvc-local-ok"}}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Different namespace on same node with unverified PVC -> storageUnknown=true!
			ObjectMeta: metav1.ObjectMeta{Name: "other-pod", Namespace: "apps"},
			Spec: corev1.PodSpec{
				NodeName: "node-worker-1",
				Volumes: []corev1.Volume{
					{Name: "bad", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "pvc-mismatch"}}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Stale Deployment UID namesake on same node -> replicas MUST be nil (no false all-clear)!
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-stale", Namespace: "apps",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rel-api-rs-old", UID: "rs-old", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-worker-1"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Pod on different node -> excluded!
			ObjectMeta: metav1.ObjectMeta{Name: "node2-pod", Namespace: "apps"},
			Spec:       corev1.PodSpec{NodeName: "node-worker-2"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Terminal pod -> excluded!
			ObjectMeta: metav1.ObjectMeta{Name: "done-pod", Namespace: "apps"},
			Spec:       corev1.PodSpec{NodeName: "node-worker-1"},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
	}

	var sawFieldSelector string
	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/pods":
			sawFieldSelector = r.URL.Query().Get("fieldSelector")
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/policy/v1/poddisruptionbudgets":
			_ = json.NewEncoder(w).Encode(policyv1.PodDisruptionBudgetList{Items: pdbs})
		case "/api/v1/persistentvolumeclaims":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: pvcs})
		case "/api/v1/persistentvolumes":
			_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeList{Items: pvs})
		case "/apis/apps/v1/replicasets":
			_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{Items: rss})
		case "/apis/apps/v1/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: deps})
		case "/apis/apps/v1/statefulsets":
			_ = json.NewEncoder(w).Encode(appsv1.StatefulSetList{Items: []appsv1.StatefulSet{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := client.GetMaintenanceSnapshot(t.Context(), "node-worker-1")
	if err != nil {
		t.Fatal(err)
	}
	if sawFieldSelector != "spec.nodeName=node-worker-1" {
		t.Fatalf("expected Pods fieldSelector spec.nodeName=node-worker-1, got %q", sawFieldSelector)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || len(snap.Pods) != 3 {
		t.Fatalf("unexpected maintenance snapshot: %+v", snap)
	}
	p0 := snap.Pods[0]
	if p0.Name != "other-pod" || !p0.StorageUnknown || len(p0.LocalVolumes) != 0 || p0.Replicas != nil {
		t.Fatalf("unexpected other-pod: %+v", p0)
	}
	p1 := snap.Pods[1]
	if p1.Name != "rel-api-1" || p1.OwnerKind != "Deployment" || p1.OwnerName != "rel-api" || p1.Replicas == nil || *p1.Replicas != 2 {
		t.Fatalf("unexpected rel-api-1 ownership: %+v", p1)
	}
	p2 := snap.Pods[2]
	if p2.Name != "rel-api-stale" || p2.OwnerKind != "Deployment" || p2.OwnerName != "rel-api" || p2.Replicas != nil {
		t.Fatalf("stale Deployment UID must not resolve replicas from live namesake: %+v", p2)
	}
	if !slices.Equal(p1.LocalVolumes, []string{"host", "local-data", "scratch"}) || p1.StorageUnknown {
		t.Fatalf("unexpected localVolumes/storageUnknown: %v %v", p1.LocalVolumes, p1.StorageUnknown)
	}
	if len(p1.PDBs) != 2 {
		t.Fatalf("expected 2 matching PDBs (excluding nil selector & other ns), got %+v", p1.PDBs)
	}
	if p1.PDBs[0].Name != "pdb-fresh-zero" || p1.PDBs[0].DisruptionsAllowed == nil || *p1.PDBs[0].DisruptionsAllowed != 0 {
		t.Fatalf("expected fresh zero disruptionsAllowed, got %+v", p1.PDBs[0])
	}
	if p1.PDBs[1].Name != "pdb-stale-empty" || p1.PDBs[1].DisruptionsAllowed != nil {
		t.Fatalf("expected nil disruptionsAllowed for stale PDB, got %+v", p1.PDBs[1])
	}

	// Guards: invalid node, budget, 401, cancel.
	if _, err := client.GetMaintenanceSnapshot(t.Context(), "Bad_Node"); err == nil {
		t.Fatal("expected error for invalid node")
	}
	total := maintenanceMaxOutputBytes - 1
	if err := addMaintenanceOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetMaintenanceSnapshot(t.Context(), "node-1"); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.GetMaintenanceSnapshot(ctx, "node-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}
