package fixture

import (
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EnableIncidentScenarios adds opt-in synthetic incidents in namespace apps:
// Deployment diag-shop with 2 unhealthy Pods joined via ReplicaSet UID,
// unscheduled standalone Pod diag-queue with matching and stale scheduler Events,
// failed Job diag-backup, Pending PVCs (normal WaitForFirstConsumer diag-lazy and
// provisioning-failed diag-data), typed StorageClasses, and node taints.
// Additive and idempotent with existing scenarios.
func (f *FakeK8sServer) EnableIncidentScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.incidentScenarios.Store(true)

	now := metav1.Now()
	if len(f.pods) > 0 && !f.pods[0].CreationTimestamp.IsZero() {
		now = f.pods[0].CreationTimestamp
	}
	earlier := metav1.NewTime(now.Add(-10 * time.Minute))
	recent := metav1.NewTime(now.Add(-1 * time.Minute))

	addTaintIfMissing := func(node *corev1.Node, taint corev1.Taint) {
		if slices.ContainsFunc(node.Spec.Taints, func(existing corev1.Taint) bool {
			return existing.Key == taint.Key && existing.Effect == taint.Effect
		}) {
			return
		}
		node.Spec.Taints = append(node.Spec.Taints, taint)
	}

	for i := range f.nodes {
		switch f.nodes[i].Name {
		case "node-worker-1":
			addTaintIfMissing(&f.nodes[i], corev1.Taint{
				Key:    "env",
				Value:  "prod",
				Effect: corev1.TaintEffectNoSchedule,
			})
		case "node-worker-2":
			addTaintIfMissing(&f.nodes[i], corev1.Taint{
				Key:    "dedicated",
				Value:  "gpu",
				Effect: corev1.TaintEffectPreferNoSchedule,
			})
		}
	}

	addDeploymentIfMissing := func(d appsv1.Deployment) {
		if slices.ContainsFunc(f.deployments, func(existing appsv1.Deployment) bool {
			return existing.Namespace == d.Namespace && existing.Name == d.Name
		}) {
			return
		}
		f.deployments = append(f.deployments, d)
	}

	addRSIfMissing := func(rs appsv1.ReplicaSet) {
		if slices.ContainsFunc(f.replicaSets, func(existing appsv1.ReplicaSet) bool {
			return existing.Namespace == rs.Namespace && existing.Name == rs.Name
		}) {
			return
		}
		f.replicaSets = append(f.replicaSets, rs)
	}

	addPodIfMissing := func(p corev1.Pod) {
		if slices.ContainsFunc(f.pods, func(existing corev1.Pod) bool {
			return existing.Namespace == p.Namespace && existing.Name == p.Name
		}) {
			return
		}
		f.pods = append(f.pods, p)
	}

	addJobIfMissing := func(j batchv1.Job) {
		if slices.ContainsFunc(f.jobs, func(existing batchv1.Job) bool {
			return existing.Namespace == j.Namespace && existing.Name == j.Name
		}) {
			return
		}
		f.jobs = append(f.jobs, j)
	}

	addPVCIfMissing := func(pvc corev1.PersistentVolumeClaim) {
		if slices.ContainsFunc(f.pvcs, func(existing corev1.PersistentVolumeClaim) bool {
			return existing.Namespace == pvc.Namespace && existing.Name == pvc.Name
		}) {
			return
		}
		f.pvcs = append(f.pvcs, pvc)
	}

	addEventIfMissing := func(ev corev1.Event) {
		if slices.ContainsFunc(f.events, func(existing corev1.Event) bool {
			return existing.Namespace == ev.Namespace && existing.Name == ev.Name
		}) {
			return
		}
		f.events = append(f.events, ev)
	}

	controller := true
	two := int32(2)
	backoffLimit := int32(2)
	lazySC := "lazy-ssd"
	fastSC := "fast-ssd"

	// Deployment apps/diag-shop with 0/2 available replicas.
	addDeploymentIfMissing(appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-shop",
			Namespace:         "apps",
			UID:               "diag-shop-deploy-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "4101",
			Annotations:       map[string]string{"example.io/note": "diag-annotation-marker"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "diag-shop"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "diag-shop"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "api",
							Image: "ghcr.io/nodus/shop-api:v1.4.2",
							Env:   []corev1.EnvVar{{Name: "DIAG_ENV", Value: "diag-env-marker"}},
						},
					},
				},
			},
		},
		Status: appsv1.DeploymentStatus{
			Replicas:            2,
			ReadyReplicas:       0,
			AvailableReplicas:   0,
			UnavailableReplicas: 2,
			Conditions: []appsv1.DeploymentCondition{
				{
					Type:               appsv1.DeploymentAvailable,
					Status:             corev1.ConditionFalse,
					Reason:             "MinimumReplicasUnavailable",
					Message:            "Deployment does not have minimum availability.",
					LastUpdateTime:     recent,
					LastTransitionTime: earlier,
				},
				{
					Type:               appsv1.DeploymentProgressing,
					Status:             corev1.ConditionFalse,
					Reason:             "ProgressDeadlineExceeded",
					Message:            `ReplicaSet "diag-shop-7f89c" has timed out progressing.`,
					LastUpdateTime:     recent,
					LastTransitionTime: recent,
				},
			},
		},
	})

	// ReplicaSet owned by diag-shop Deployment UID.
	addRSIfMissing(appsv1.ReplicaSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-shop-7f89c",
			Namespace:         "apps",
			UID:               "diag-shop-rs-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "4102",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "diag-shop",
					UID:        "diag-shop-deploy-uid",
					Controller: &controller,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "diag-shop"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "diag-shop"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "api", Image: "ghcr.io/nodus/shop-api:v1.4.2"},
					},
				},
			},
		},
		Status: appsv1.ReplicaSetStatus{
			Replicas:          2,
			ReadyReplicas:     0,
			AvailableReplicas: 0,
		},
	})

	// Unhealthy Pod 1 joined to diag-shop via RS UID (CrashLoopBackOff).
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-shop-7f89c-a1",
			Namespace:         "apps",
			UID:               "diag-shop-pod-uid-1",
			CreationTimestamp: earlier,
			ResourceVersion:   "4103",
			Labels:            map[string]string{"app": "diag-shop"},
			Annotations:       map[string]string{"example.io/note": "diag-annotation-marker"},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       "diag-shop-7f89c",
					UID:        "diag-shop-rs-uid",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-1",
			Containers: []corev1.Container{
				{
					Name:  "api",
					Image: "ghcr.io/nodus/shop-api:v1.4.2",
					Env:   []corev1.EnvVar{{Name: "DIAG_ENV", Value: "diag-env-marker"}},
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:         "api",
					Image:        "ghcr.io/nodus/shop-api:v1.4.2",
					Ready:        false,
					RestartCount: 5,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason:  "CrashLoopBackOff",
							Message: "back-off restarting failed container",
						},
					},
					LastTerminationState: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode: 137,
							Reason:   "OOMKilled",
						},
					},
				},
			},
		},
	})

	// Unhealthy Pod 2 joined to diag-shop via RS UID (ImagePullBackOff).
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-shop-7f89c-b2",
			Namespace:         "apps",
			UID:               "diag-shop-pod-uid-2",
			CreationTimestamp: earlier,
			ResourceVersion:   "4104",
			Labels:            map[string]string{"app": "diag-shop"},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       "diag-shop-7f89c",
					UID:        "diag-shop-rs-uid",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-2",
			Containers: []corev1.Container{
				{Name: "api", Image: "ghcr.io/nodus/shop-api:v1.4.2"},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  "api",
					Image: "ghcr.io/nodus/shop-api:v1.4.2",
					Ready: false,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason:  "ImagePullBackOff",
							Message: "Back-off pulling image",
						},
					},
				},
			},
		},
	})

	// Unscheduled standalone Pod apps/diag-queue with requests, selector, affinity, toleration, PVC ref.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-queue",
			Namespace:         "apps",
			UID:               "diag-queue-pod-uid-current",
			CreationTimestamp: earlier,
			ResourceVersion:   "4105",
			Labels:            map[string]string{"app": "diag-queue"},
			Annotations:       map[string]string{"example.io/note": "diag-annotation-marker"},
		},
		Spec: corev1.PodSpec{
			NodeSelector: map[string]string{"workload": "queue"},
			Tolerations: []corev1.Toleration{
				{
					Key:      "dedicated",
					Operator: corev1.TolerationOpEqual,
					Value:    "gpu",
					Effect:   corev1.TaintEffectPreferNoSchedule,
				},
			},
			Affinity: &corev1.Affinity{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      "topology.kubernetes.io/zone",
										Operator: corev1.NodeSelectorOpIn,
										Values:   []string{"eu-west-1a"},
									},
								},
							},
						},
					},
				},
			},
			Containers: []corev1.Container{
				{
					Name:  "worker",
					Image: "ghcr.io/nodus/queue-worker:v2.1",
					Env:   []corev1.EnvVar{{Name: "DIAG_ENV", Value: "diag-env-marker"}},
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
					},
					VolumeMounts: []corev1.VolumeMount{
						{Name: "data", MountPath: "/var/lib/queue"},
					},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: "data",
					VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: "diag-data",
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{
				{
					Type:               corev1.PodScheduled,
					Status:             corev1.ConditionFalse,
					Reason:             "Unschedulable",
					Message:            "0/2 nodes are available: 1 node(s) had untolerated taint {env: prod}, 1 node(s) didn't match Pod's node affinity/selector.",
					LastTransitionTime: earlier,
				},
			},
		},
	})

	// Failed Job apps/diag-backup (Failed=True).
	addJobIfMissing(batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-backup",
			Namespace:         "apps",
			UID:               "diag-backup-job-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "4106",
			Annotations:       map[string]string{"example.io/note": "diag-annotation-marker"},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:  "backup",
							Image: "ghcr.io/nodus/backup:v1.1",
							Env:   []corev1.EnvVar{{Name: "DIAG_ENV", Value: "diag-env-marker"}},
						},
					},
				},
			},
		},
		Status: batchv1.JobStatus{
			Active:    0,
			Succeeded: 0,
			Failed:    3,
			Conditions: []batchv1.JobCondition{
				{
					Type:               batchv1.JobFailed,
					Status:             corev1.ConditionTrue,
					Reason:             "BackoffLimitExceeded",
					Message:            "Job has reached the specified backoff limit",
					LastProbeTime:      recent,
					LastTransitionTime: recent,
				},
			},
		},
	})

	// Normal WaitForFirstConsumer Pending PVC (no failure event -> excluded from problems).
	addPVCIfMissing(corev1.PersistentVolumeClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-lazy",
			Namespace:         "apps",
			UID:               "diag-lazy-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "4107",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &lazySC,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	})

	// Pending PVC with explicit provisioning failure event.
	addPVCIfMissing(corev1.PersistentVolumeClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-data",
			Namespace:         "apps",
			UID:               "diag-data-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "4108",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &fastSC,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	})

	// Events with distinct harmless marker strings (including matching vs stale UID for diag-queue).
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-shop-a1-backoff",
			Namespace:         "apps",
			UID:               "diag-ev-uid-01",
			CreationTimestamp: recent,
			ResourceVersion:   "4201",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "apps",
			Name:      "diag-shop-7f89c-a1",
			UID:       "diag-shop-pod-uid-1",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "BackOff",
		Message:       "diag-shop-backoff-marker",
		Count:         5,
		LastTimestamp: recent,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-shop-b2-imagepull",
			Namespace:         "apps",
			UID:               "diag-ev-uid-02",
			CreationTimestamp: recent,
			ResourceVersion:   "4202",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "apps",
			Name:      "diag-shop-7f89c-b2",
			UID:       "diag-shop-pod-uid-2",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "Failed",
		Message:       "diag-shop-imagepull-marker",
		Count:         3,
		LastTimestamp: recent,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-queue-failed-scheduling",
			Namespace:         "apps",
			UID:               "diag-ev-uid-03",
			CreationTimestamp: recent,
			ResourceVersion:   "4203",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "apps",
			Name:      "diag-queue",
			UID:       "diag-queue-pod-uid-current",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "FailedScheduling",
		Message:       "0/2 nodes are available: diag-queue-match-marker",
		Count:         4,
		LastTimestamp: recent,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-queue-stale-scheduling",
			Namespace:         "apps",
			UID:               "diag-ev-uid-04",
			CreationTimestamp: earlier,
			ResourceVersion:   "4204",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: "apps",
			Name:      "diag-queue",
			UID:       "diag-queue-pod-uid-stale",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "StaleFailedScheduling",
		Message:       "0/2 nodes are available: diag-queue-stale-marker",
		Count:         9,
		LastTimestamp: earlier,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-backup-backoff-limit",
			Namespace:         "apps",
			UID:               "diag-ev-uid-05",
			CreationTimestamp: recent,
			ResourceVersion:   "4205",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Job",
			Namespace: "apps",
			Name:      "diag-backup",
			UID:       "diag-backup-job-uid",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "BackoffLimitExceeded",
		Message:       "diag-backup-event-marker",
		Count:         1,
		LastTimestamp: recent,
	})
	addEventIfMissing(corev1.Event{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "diag-data-provisioning-failed",
			Namespace:         "apps",
			UID:               "diag-ev-uid-06",
			CreationTimestamp: recent,
			ResourceVersion:   "4206",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "PersistentVolumeClaim",
			Namespace: "apps",
			Name:      "diag-data",
			UID:       "diag-data-pvc-uid",
		},
		Type:          corev1.EventTypeWarning,
		Reason:        "ProvisioningFailed",
		Message:       "diag-data-prov-fail-marker",
		Count:         6,
		LastTimestamp: recent,
	})
}

func (f *FakeK8sServer) handleStorageClassFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.incidentScenarios.Load() && !f.storageScenarios.Load() {
		return false
	}
	const prefix = "/apis/storage.k8s.io/v1/storageclasses"
	if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return true
	}
	list := syntheticStorageClasses()
	if r.URL.Path == prefix {
		apiFixtureJSON(w, list)
		return true
	}
	name := strings.TrimPrefix(r.URL.Path, prefix+"/")
	for i := range list.Items {
		if list.Items[i].Name == name {
			apiFixtureJSON(w, list.Items[i])
			return true
		}
	}
	apiFixtureStatus(w, http.StatusNotFound)
	return true
}

func syntheticStorageClasses() storagev1.StorageClassList {
	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	immediate := storagev1.VolumeBindingImmediate
	reclaimDelete := corev1.PersistentVolumeReclaimDelete
	reclaimRetain := corev1.PersistentVolumeReclaimRetain
	return storagev1.StorageClassList{
		TypeMeta: metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClassList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "4301"},
		Items: []storagev1.StorageClass{
			{
				TypeMeta:          metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass"},
				ObjectMeta:        metav1.ObjectMeta{Name: "lazy-ssd", UID: "sc-uid-lazy-01", ResourceVersion: "4301"},
				Provisioner:       "example.invalid/csi",
				VolumeBindingMode: &wffc,
				ReclaimPolicy:     &reclaimDelete,
			},
			{
				TypeMeta:          metav1.TypeMeta{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass"},
				ObjectMeta:        metav1.ObjectMeta{Name: "fast-ssd", UID: "sc-uid-fast-01", ResourceVersion: "4302"},
				Provisioner:       "example.invalid/csi",
				VolumeBindingMode: &immediate,
				ReclaimPolicy:     &reclaimRetain,
			},
		},
	}
}
