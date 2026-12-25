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
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func reclaimPolicyPtr(p corev1.PersistentVolumeReclaimPolicy) *corev1.PersistentVolumeReclaimPolicy {
	return &p
}

func TestGetStorageSnapshotRelationshipsBindingEventsAndRedaction(t *testing.T) {
	origNow := storageNow
	fixedNow := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	storageNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { storageNow = origNow })

	scFast := "fast-ssd"
	scLazy := "lazy-wffc"

	storageClasses := []storagev1.StorageClass{
		{
			ObjectMeta:        metav1.ObjectMeta{Name: scFast, Annotations: map[string]string{"ann": "canary-sc-ann"}},
			Provisioner:       "ebs.csi.aws.com",
			VolumeBindingMode: bindingModePtr(storagev1.VolumeBindingImmediate),
			ReclaimPolicy:     reclaimPolicyPtr(corev1.PersistentVolumeReclaimRetain),
			Parameters:        map[string]string{"secret": "canary-sc-param"},
		},
		{
			ObjectMeta:        metav1.ObjectMeta{Name: scLazy},
			Provisioner:       "ebs.csi.aws.com",
			VolumeBindingMode: bindingModePtr(storagev1.VolumeBindingWaitForFirstConsumer),
			ReclaimPolicy:     reclaimPolicyPtr(corev1.PersistentVolumeReclaimDelete),
		},
	}

	pvcs := []corev1.PersistentVolumeClaim{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "store-cache", Namespace: "apps", UID: "pvc-cache", Annotations: map[string]string{"x": "canary-pvc-ann"}},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scFast,
				VolumeName:       "pv-store-cache",
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase:       corev1.ClaimBound,
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Capacity:    corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
		{
			// Mismatch: points at pv-other belonging to namespace "other"! PV details MUST be withheld.
			ObjectMeta: metav1.ObjectMeta{Name: "store-mismatch", Namespace: "apps", UID: "pvc-mm"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scFast,
				VolumeName:       "pv-other",
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
		{
			// Missing PV.
			ObjectMeta: metav1.ObjectMeta{Name: "store-missing", Namespace: "apps", UID: "pvc-miss"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scFast,
				VolumeName:       "pv-gone",
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
		},
		{
			// Unverified: claimRef matches ns/name but missing UID.
			ObjectMeta: metav1.ObjectMeta{Name: "store-unverified", Namespace: "apps", UID: "pvc-unv"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scFast,
				VolumeName:       "pv-unv",
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
		{
			// Unverified: PV has nil ClaimRef -> PV fields withheld.
			ObjectMeta: metav1.ObjectMeta{Name: "store-noref", Namespace: "apps", UID: "pvc-noref"},
			Spec: corev1.PersistentVolumeClaimSpec{
				VolumeName: "pv-noref",
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			// Normal Pending WFFC.
			ObjectMeta: metav1.ObjectMeta{Name: "store-lazy", Namespace: "apps", UID: "pvc-lazy"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scLazy,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			// WFFC Pending with older ProvisioningFailed behind 5 newer Normal events -> waitingForConsumer MUST be false!
			ObjectMeta: metav1.ObjectMeta{Name: "store-broken", Namespace: "apps", UID: "pvc-broken"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scLazy,
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			// Bound without spec.volumeName -> unverified, no PV projection (never unbound).
			ObjectMeta: metav1.ObjectMeta{Name: "data-pvc", Namespace: "apps", UID: "pvc-bound-novol"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scFast,
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
		{
			// Pending without spec.volumeName (Immediate) -> unbound.
			ObjectMeta: metav1.ObjectMeta{Name: "store-pending-novol", Namespace: "apps", UID: "pvc-pend-novol"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scFast,
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			// Pending WFFC with selected-node annotation -> past delay, waitingForConsumer=false, no annotation leak.
			ObjectMeta: metav1.ObjectMeta{
				Name:        "store-lazy-selected",
				Namespace:   "apps",
				UID:         "pvc-lazy-selected",
				Annotations: map[string]string{"volume.kubernetes.io/selected-node": "canary-node-name"},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scLazy,
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		{
			// Pending WFFC with non-empty spec.volumeName -> past delay, waitingForConsumer=false.
			ObjectMeta: metav1.ObjectMeta{Name: "store-lazy-volset", Namespace: "apps", UID: "pvc-lazy-volset"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &scLazy,
				VolumeName:       "pv-gone",
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
	}

	pvs := []corev1.PersistentVolume{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-store-cache", UID: "pv-uid-cache", Annotations: map[string]string{"a": "canary-pv-ann"}},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
				AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				StorageClassName:              scFast,
				ClaimRef:                      &corev1.ObjectReference{Kind: "PersistentVolumeClaim", Namespace: "apps", Name: "store-cache", UID: "pvc-cache"},
				PersistentVolumeSource: corev1.PersistentVolumeSource{
					CSI: &corev1.CSIPersistentVolumeSource{Driver: "ebs", VolumeHandle: "canary-vol-handle"},
				},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-other", UID: "pv-uid-other"},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("999Gi")},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimDelete,
				StorageClassName:              "canary-other-sc",
				ClaimRef:                      &corev1.ObjectReference{Kind: "PersistentVolumeClaim", Namespace: "other", Name: "secret-db", UID: "pvc-other"},
				PersistentVolumeSource: corev1.PersistentVolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: "/canary/host/path"},
				},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-unv", UID: "pv-uid-unv"},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("4Gi")},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				ClaimRef:                      &corev1.ObjectReference{Kind: "PersistentVolumeClaim", Namespace: "apps", Name: "store-unverified"},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-noref", UID: "pv-uid-noref"},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:         corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("77Gi")},
				StorageClassName: "canary-noref-sc",
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeAvailable},
		},
		{
			// Unreferenced PV from another namespace: must NEVER appear in claims!
			ObjectMeta: metav1.ObjectMeta{Name: "pv-cross-ns-only", UID: "pv-uid-cross"},
			Spec: corev1.PersistentVolumeSpec{
				ClaimRef: &corev1.ObjectReference{Kind: "PersistentVolumeClaim", Namespace: "other", Name: "x", UID: "u"},
			},
		},
	}

	pods := []corev1.Pod{
		{
			// Active consumer with RO volume source -> readOnly true even if mount ReadOnly=false.
			ObjectMeta: metav1.ObjectMeta{Name: "store-reader", Namespace: "apps", UID: "pod-ro"},
			Spec: corev1.PodSpec{
				NodeName:   "node-1",
				Volumes:    []corev1.Volume{{Name: "cache", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "store-cache", ReadOnly: true}}}},
				Containers: []corev1.Container{{Name: "c", VolumeMounts: []corev1.VolumeMount{{Name: "cache", ReadOnly: false}}}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Active consumer mounting via two containers: one RO, one RW -> readOnly false!
			ObjectMeta: metav1.ObjectMeta{Name: "store-api", Namespace: "apps", UID: "pod-api"},
			Spec: corev1.PodSpec{
				NodeName: "node-2",
				Volumes:  []corev1.Volume{{Name: "cache", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "store-cache", ReadOnly: false}}}},
				InitContainers: []corev1.Container{
					{Name: "init", VolumeMounts: []corev1.VolumeMount{{Name: "cache", ReadOnly: true}}},
				},
				Containers: []corev1.Container{
					{Name: "api", VolumeMounts: []corev1.VolumeMount{{Name: "cache", ReadOnly: false}}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Active consumer with all mounts RO -> readOnly true!
			ObjectMeta: metav1.ObjectMeta{Name: "store-all-ro-mounts", Namespace: "apps", UID: "pod-all-ro"},
			Spec: corev1.PodSpec{
				NodeName: "node-3",
				Volumes:  []corev1.Volume{{Name: "cache", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "store-cache", ReadOnly: false}}}},
				Containers: []corev1.Container{
					{Name: "c1", VolumeMounts: []corev1.VolumeMount{{Name: "cache", ReadOnly: true}}},
					{Name: "c2", VolumeMounts: []corev1.VolumeMount{{Name: "cache", ReadOnly: true}}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Completed Pod -> excluded!
			ObjectMeta: metav1.ObjectMeta{Name: "store-done", Namespace: "apps", UID: "pod-done"},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "cache", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "store-cache"}}}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
		{
			// Pod in different namespace referencing same PVC name -> excluded!
			ObjectMeta: metav1.ObjectMeta{Name: "other-pod", Namespace: "other", UID: "pod-other"},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "cache", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "store-cache"}}}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
	}

	events := []corev1.Event{
		{
			// Current FailedMount on store-api.
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-mount", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "store-api", UID: "pod-api"},
			Reason:         "FailedMount", Type: corev1.EventTypeWarning, Count: 4, Message: "canary-mount-msg",
			LastTimestamp: metav1.NewTime(fixedNow.Add(-10 * time.Second)),
		},
		{
			// Stale UID on store-api -> MUST be ignored!
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-stale", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "Pod", Name: "store-api", UID: "stale-pod-uid"},
			Reason:         "StaleMount", Type: corev1.EventTypeWarning, Count: 9,
			LastTimestamp: metav1.NewTime(fixedNow),
		},
		{
			// Spoofed event in "other" claiming InvolvedObject.Namespace "apps" -> MUST be ignored!
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-spoof", Namespace: "other"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "PersistentVolumeClaim", Name: "store-cache", UID: "pvc-cache"},
			Reason:         "Spoofed", Type: corev1.EventTypeWarning, Count: 1,
			LastTimestamp: metav1.NewTime(fixedNow),
		},
		{
			// Cluster-scoped PV event (empty InvolvedObject.Namespace) -> attached only in "*" mode!
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-pv", Namespace: ""},
			InvolvedObject: corev1.ObjectReference{Namespace: "", Kind: "PersistentVolume", Name: "pv-store-cache", UID: "pv-uid-cache"},
			Reason:         "ExternalExpanding", Type: corev1.EventTypeNormal, Count: 1, Message: "canary-pv-msg",
			LastTimestamp: metav1.NewTime(fixedNow.Add(-5 * time.Second)),
		},
		{
			// Older ProvisioningFailed on store-broken (6th event behind 5 newer Normal events).
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-broken-fail", Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "PersistentVolumeClaim", Name: "store-broken", UID: "pvc-broken"},
			Reason:         "ProvisioningFailed", Type: corev1.EventTypeWarning, Count: 2, Message: "canary-broken-msg",
			LastTimestamp: metav1.NewTime(fixedNow.Add(-20 * time.Minute)),
		},
	}
	for i := 1; i <= 5; i++ {
		events = append(events, corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("ev-broken-n-%d", i), Namespace: "apps"},
			InvolvedObject: corev1.ObjectReference{Namespace: "apps", Kind: "PersistentVolumeClaim", Name: "store-broken", UID: types.UID("pvc-broken")},
			Reason:         "ExternalProvisioning", Type: corev1.EventTypeNormal, Count: 1,
			LastTimestamp: metav1.NewTime(fixedNow.Add(-time.Duration(10-i) * time.Minute)),
		})
	}

	makeHandler := func(allNS bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/persistentvolumeclaims", "/api/v1/persistentvolumeclaims":
				_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: pvcs})
			case "/api/v1/persistentvolumes":
				_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeList{Items: pvs})
			case "/apis/storage.k8s.io/v1/storageclasses":
				_ = json.NewEncoder(w).Encode(storagev1.StorageClassList{Items: storageClasses})
			case "/api/v1/namespaces/apps/pods", "/api/v1/pods":
				filtered := make([]corev1.Pod, 0, len(pods))
				for _, p := range pods {
					if allNS || p.Namespace == "apps" {
						filtered = append(filtered, p)
					}
				}
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: filtered})
			case "/api/v1/namespaces/apps/events", "/api/v1/events":
				filtered := make([]corev1.Event, 0, len(events))
				for _, ev := range events {
					if allNS || ev.Namespace == "apps" {
						filtered = append(filtered, ev)
					}
				}
				_ = json.NewEncoder(w).Encode(corev1.EventList{Items: filtered})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}
	}

	// Single-namespace ("apps") mode: PV events must be empty.
	clientApps := newIncidentTestClient(t, makeHandler(false))
	snapApps, err := clientApps.GetStorageSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	rawApps, err := json.Marshal(snapApps)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawApps), "canary-") {
		t.Fatalf("canary leaked into storage snapshot: %s", rawApps)
	}
	if len(snapApps.Claims) != len(pvcs) {
		t.Fatalf("expected %d claims (no unreferenced PV rows), got %d", len(pvcs), len(snapApps.Claims))
	}
	byName := make(map[string]StorageClaim, len(snapApps.Claims))
	for _, c := range snapApps.Claims {
		byName[c.Name] = c
	}

	cache := byName["store-cache"]
	if cache.Binding != StorageBindingVerified || cache.Volume == nil || cache.Volume.Name != "pv-store-cache" || len(cache.Volume.Events) != 0 {
		t.Fatalf("unexpected store-cache binding/volume in single-ns mode: %+v", cache)
	}
	if cache.StorageClass == nil || cache.StorageClass.Provisioner != "ebs.csi.aws.com" || cache.StorageClass.ReclaimPolicy != "Retain" {
		t.Fatalf("unexpected storageClass on store-cache: %+v", cache.StorageClass)
	}
	if len(cache.Consumers) != 3 {
		t.Fatalf("expected 3 active same-ns consumers, got %+v", cache.Consumers)
	}
	consMap := map[string]StorageConsumer{}
	for _, cons := range cache.Consumers {
		consMap[cons.Name] = cons
	}
	if !consMap["store-reader"].ReadOnly || !consMap["store-all-ro-mounts"].ReadOnly || consMap["store-api"].ReadOnly {
		t.Fatalf("unexpected consumer readOnly flags: %+v", cache.Consumers)
	}
	if len(consMap["store-api"].Events) != 1 || consMap["store-api"].Events[0].Reason != "FailedMount" {
		t.Fatalf("expected only FailedMount (no stale UID) on store-api, got %+v", consMap["store-api"].Events)
	}

	if mm := byName["store-mismatch"]; mm.Binding != StorageBindingMismatch || mm.Volume != nil {
		t.Fatalf("mismatch must withhold volume details, got %+v", mm)
	}
	if miss := byName["store-missing"]; miss.Binding != StorageBindingMissing || miss.Volume != nil {
		t.Fatalf("expected missing binding, got %+v", miss)
	}
	if unv := byName["store-unverified"]; unv.Binding != StorageBindingUnverified || unv.Volume == nil {
		t.Fatalf("expected unverified binding with same-ns/name PV, got %+v", unv)
	}
	if noref := byName["store-noref"]; noref.Binding != StorageBindingUnverified || noref.Volume != nil {
		t.Fatalf("expected unverified binding withholding nil-claimRef PV, got %+v", noref)
	}
	if lazy := byName["store-lazy"]; !lazy.WaitingForConsumer {
		t.Fatalf("expected store-lazy waitingForConsumer=true, got %+v", lazy)
	}
	if broken := byName["store-broken"]; broken.WaitingForConsumer || len(broken.Events) != 5 {
		t.Fatalf("expected store-broken waitingForConsumer=false despite failure event being >5th, got %+v", broken)
	}
	if boundNoVol := byName["data-pvc"]; boundNoVol.Binding != StorageBindingUnverified || boundNoVol.Volume != nil {
		t.Fatalf("Bound PVC without volumeName must be unverified with no volume, got %+v", boundNoVol)
	}
	if pendingNoVol := byName["store-pending-novol"]; pendingNoVol.Binding != StorageBindingUnbound || pendingNoVol.Volume != nil {
		t.Fatalf("Pending PVC without volumeName must be unbound, got %+v", pendingNoVol)
	}
	if lazySelected := byName["store-lazy-selected"]; lazySelected.WaitingForConsumer {
		t.Fatalf("WFFC Pending PVC with selected-node annotation must have waitingForConsumer=false, got %+v", lazySelected)
	}
	if lazyVolSet := byName["store-lazy-volset"]; lazyVolSet.WaitingForConsumer || lazyVolSet.Binding != StorageBindingMissing {
		t.Fatalf("WFFC Pending PVC with volumeName set must have waitingForConsumer=false, got %+v", lazyVolSet)
	}

	// All-namespace ("*") mode: cluster-scoped PV event MUST attach to verified PV.
	clientAll := newIncidentTestClient(t, makeHandler(true))
	snapAll, err := clientAll.GetStorageSnapshot(t.Context(), "*")
	if err != nil {
		t.Fatal(err)
	}
	var allCache StorageClaim
	for _, c := range snapAll.Claims {
		if c.Name == "store-cache" {
			allCache = c
		}
	}
	if allCache.Volume == nil || len(allCache.Volume.Events) != 1 || allCache.Volume.Events[0].Reason != "ExternalExpanding" {
		t.Fatalf("expected cluster-scoped PV event in all-ns mode, got %+v", allCache.Volume)
	}
	if !slices.Equal(allCache.AccessModes, []string{"ReadWriteOnce"}) {
		t.Fatalf("unexpected accessModes: %v", allCache.AccessModes)
	}
}

func TestGetStorageSnapshotDegradationLimitsBudgetAndAuth(t *testing.T) {
	origMaxPVCs := storageMaxPVCs
	storageMaxPVCs = 1
	t.Cleanup(func() { storageMaxPVCs = origMaxPVCs })

	t.Run("forbidden PVs/SC/events degrade without false absence", func(t *testing.T) {
		storageMaxPVCs = 10
		scLazy := "lazy-wffc"
		client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/namespaces/apps/persistentvolumeclaims":
				_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{{
					ObjectMeta: metav1.ObjectMeta{Name: "pvc-1", Namespace: "apps", UID: "u1"},
					Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-1", StorageClassName: &scLazy},
					Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
				}}})
			case "/api/v1/persistentvolumes", "/apis/storage.k8s.io/v1/storageclasses", "/api/v1/namespaces/apps/events":
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
			case "/api/v1/namespaces/apps/pods":
				_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		snap, err := client.GetStorageSnapshot(t.Context(), "apps")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Sources.PVs != StorageSourceForbidden || snap.Sources.StorageClasses != StorageSourceForbidden || snap.Sources.Events != StorageSourceForbidden {
			t.Fatalf("unexpected sources: %+v", snap.Sources)
		}
		if len(snap.Claims) != 1 || snap.Claims[0].Binding != StorageBindingUnknown || snap.Claims[0].WaitingForConsumer {
			t.Fatalf("expected unknown binding and waitingForConsumer=false when sources forbidden, got %+v", snap.Claims)
		}
	})

	t.Run("pvc limit and output byte cap", func(t *testing.T) {
		storageMaxPVCs = 1
		client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/persistentvolumeclaims":
				_ = json.NewEncoder(w).Encode(corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{
					{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "apps"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "apps"}},
				}})
			default:
				_, _ = fmt.Fprint(w, `{"items":[]}`)
			}
		})
		snap, err := client.GetStorageSnapshot(t.Context(), "*")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Sources.PVCs != StorageSourceLimit || len(snap.Claims) != 0 {
			t.Fatalf("expected limit and empty claims, got sources=%+v claims=%d", snap.Sources, len(snap.Claims))
		}
		total := storageMaxOutputBytes - 5
		if err := addStorageOutputBytes(&total, 6); err == nil {
			t.Fatal("expected LIMIT_EXCEEDED on budget overflow")
		}
	})

	t.Run("unauthorized canceled and invalid namespace", func(t *testing.T) {
		unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
		})
		if _, err := unauth.GetStorageSnapshot(t.Context(), "apps"); !apierrors.IsUnauthorized(err) {
			t.Fatalf("expected 401 error, got %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		canceled := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			t.Error("unexpected upstream call on canceled ctx")
		})
		if _, err := canceled.GetStorageSnapshot(ctx, "apps"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if _, err := canceled.GetStorageSnapshot(t.Context(), "Bad_NS"); err == nil {
			t.Fatal("expected error for invalid namespace")
		}
	})
}
