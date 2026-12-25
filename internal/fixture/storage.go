package fixture

import (
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EnableStorageScenarios adds opt-in synthetic StorageClass -> PV -> PVC -> Pod
// relationships in namespace apps: verified bound store-cache / pv-store-cache (fast-ssd)
// mounted by consumer Pod store-api with current and stale UID FailedMount Events,
// normal WaitForFirstConsumer Pending PVC store-lazy (lazy-ssd), and Pending PVC
// store-broken with an explicit ProvisioningFailed Event.
// Additive, idempotent, and composable with EnableIncidentScenarios via the shared
// GET-only StorageClass handler.
func (f *FakeK8sServer) EnableStorageScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storageScenarios.Store(true)

	now := metav1.Now()
	if len(f.pods) > 0 && !f.pods[0].CreationTimestamp.IsZero() {
		now = f.pods[0].CreationTimestamp
	}
	earlier := metav1.NewTime(now.Add(-12 * time.Minute))
	recent := metav1.NewTime(now.Add(-2 * time.Minute))

	addPVIfMissing := func(pv corev1.PersistentVolume) {
		if slices.ContainsFunc(f.persistentVolumes, func(existing corev1.PersistentVolume) bool {
			return existing.Name == pv.Name
		}) {
			return
		}
		f.persistentVolumes = append(f.persistentVolumes, pv)
	}

	addPVCIfMissing := func(pvc corev1.PersistentVolumeClaim) {
		if slices.ContainsFunc(f.pvcs, func(existing corev1.PersistentVolumeClaim) bool {
			return existing.Namespace == pvc.Namespace && existing.Name == pvc.Name
		}) {
			return
		}
		f.pvcs = append(f.pvcs, pvc)
	}

	addPodIfMissing := func(p corev1.Pod) {
		if slices.ContainsFunc(f.pods, func(existing corev1.Pod) bool {
			return existing.Namespace == p.Namespace && existing.Name == p.Name
		}) {
			return
		}
		f.pods = append(f.pods, p)
	}

	addEventIfMissing := func(ev corev1.Event) {
		if slices.ContainsFunc(f.events, func(existing corev1.Event) bool {
			return existing.Namespace == ev.Namespace && existing.Name == ev.Name
		}) {
			return
		}
		f.events = append(f.events, ev)
	}

	fastSC := "fast-ssd"
	lazySC := "lazy-ssd"

	// Verified bound PV <-> PVC pair (reciprocal volumeName + claimRef namespace/name/UID).
	addPVIfMissing(corev1.PersistentVolume{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolume"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "pv-store-cache",
			UID:               "store-cache-pv-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "5101",
			Annotations:       map[string]string{"example.io/note": "store-annotation-marker"},
		},
		Spec: corev1.PersistentVolumeSpec{
			StorageClassName:              fastSC,
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Capacity: corev1.ResourceList{
				corev1.ResourceStorage: resource.MustParse("10Gi"),
			},
			ClaimRef: &corev1.ObjectReference{
				Kind:      "PersistentVolumeClaim",
				Namespace: "apps",
				Name:      "store-cache",
				UID:       "store-cache-pvc-uid",
			},
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				HostPath: &corev1.HostPathVolumeSource{Path: "/data/store-cache"},
			},
			NodeAffinity: &corev1.VolumeNodeAffinity{
				Required: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "kubernetes.io/hostname",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"node-worker-1"},
								},
							},
						},
					},
				},
			},
		},
		Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
	})

	addPVCIfMissing(corev1.PersistentVolumeClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-cache",
			Namespace:         "apps",
			UID:               "store-cache-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "5102",
			Annotations:       map[string]string{"example.io/note": "store-annotation-marker"},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &fastSC,
			VolumeName:       "pv-store-cache",
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase:       corev1.ClaimBound,
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Capacity: corev1.ResourceList{
				corev1.ResourceStorage: resource.MustParse("10Gi"),
			},
		},
	})

	// Consumer Pod mounting store-cache with current and stale UID FailedMount Events.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-api",
			Namespace:         "apps",
			UID:               "store-api-pod-uid-current",
			CreationTimestamp: earlier,
			ResourceVersion:   "5103",
			Labels:            map[string]string{"app": "store-api"},
			Annotations:       map[string]string{"example.io/note": "store-annotation-marker"},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-1",
			Containers: []corev1.Container{
				{
					Name:  "api",
					Image: "ghcr.io/nodus/store-api:v1.0",
					Env:   []corev1.EnvVar{{Name: "STORE_ENV", Value: "store-env-marker"}},
					VolumeMounts: []corev1.VolumeMount{
						{Name: "cache", MountPath: "/var/cache", ReadOnly: false},
					},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: "cache",
					VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: "store-cache",
							ReadOnly:  false,
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	})

	// Normal Pending PVC with WaitForFirstConsumer (no failure Event).
	addPVCIfMissing(corev1.PersistentVolumeClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-lazy",
			Namespace:         "apps",
			UID:               "store-lazy-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "5104",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &lazySC,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	})

	// Pending PVC with explicit ProvisioningFailed Event.
	addPVCIfMissing(corev1.PersistentVolumeClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-broken",
			Namespace:         "apps",
			UID:               "store-broken-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "5105",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &fastSC,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("50Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	})

	// Events with distinct harmless marker strings (including matching vs stale Pod UID).
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-api-failed-mount",
			Namespace:         "apps",
			UID:               "store-ev-uid-01",
			CreationTimestamp: recent,
			ResourceVersion:   "5201",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "apps",
			Name:      "store-api",
			UID:       "store-api-pod-uid-current",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "FailedMount",
		Message:       "store-mount-current-marker",
		Count:         4,
		LastTimestamp: recent,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-api-stale-mount",
			Namespace:         "apps",
			UID:               "store-ev-uid-02",
			CreationTimestamp: earlier,
			ResourceVersion:   "5202",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "apps",
			Name:      "store-api",
			UID:       "store-api-pod-uid-stale",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "StaleFailedMount",
		Message:       "store-mount-stale-marker",
		Count:         9,
		LastTimestamp: earlier,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-broken-provisioning-failed",
			Namespace:         "apps",
			UID:               "store-ev-uid-03",
			CreationTimestamp: recent,
			ResourceVersion:   "5203",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "PersistentVolumeClaim",
			Namespace: "apps",
			Name:      "store-broken",
			UID:       "store-broken-pvc-uid",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "ProvisioningFailed",
		Message:       "store-broken-prov-marker",
		Count:         5,
		LastTimestamp: recent,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "store-cache-pv-resize",
			Namespace:         "default",
			UID:               "store-ev-uid-04",
			CreationTimestamp: recent,
			ResourceVersion:   "5204",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind: "PersistentVolume",
			Name: "pv-store-cache",
			UID:  "store-cache-pv-uid",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "VolumeResizePending",
		Message:       "store-pv-event-marker",
		Count:         2,
		LastTimestamp: recent,
	})
}
