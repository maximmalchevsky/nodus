package fixture

import (
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EnableOperationsScenarios adds opt-in synthetic fixtures for Stages 15-17 in namespace apps:
// overlapping ResourceQuotas and LimitRanges (served GET-only), mixed workload requests
// including init/overhead/missing requests and RS->Deployment resolution, ConfigMap app-config,
// Secret app-secret, and existing PVC data-pvc references across all workload kinds and pod spec
// locations (env, envFrom, volumes, projected, init/ephemeral, imagePullSecrets), plus CronJob
// ops-nightly (with current/stale UID Jobs and Pods) and suspended CronJob ops-weekly.
// Additive, idempotent, and composable with incident and storage scenarios.
func (f *FakeK8sServer) EnableOperationsScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operationsScenarios.Store(true)

	now := metav1.Now()
	if len(f.pods) > 0 && !f.pods[0].CreationTimestamp.IsZero() {
		now = f.pods[0].CreationTimestamp
	}
	earlier := metav1.NewTime(now.Add(-45 * time.Minute))
	mid := metav1.NewTime(now.Add(-20 * time.Minute))
	recent := metav1.NewTime(now.Add(-3 * time.Minute))

	addSecretIfMissing := func(s corev1.Secret) {
		if slices.ContainsFunc(f.secrets, func(e corev1.Secret) bool {
			return e.Namespace == s.Namespace && e.Name == s.Name
		}) {
			return
		}
		f.secrets = append(f.secrets, s)
	}
	addDeploymentIfMissing := func(d appsv1.Deployment) {
		if slices.ContainsFunc(f.deployments, func(e appsv1.Deployment) bool {
			return e.Namespace == d.Namespace && e.Name == d.Name
		}) {
			return
		}
		f.deployments = append(f.deployments, d)
	}
	addRSIfMissing := func(rs appsv1.ReplicaSet) {
		if slices.ContainsFunc(f.replicaSets, func(e appsv1.ReplicaSet) bool {
			return e.Namespace == rs.Namespace && e.Name == rs.Name
		}) {
			return
		}
		f.replicaSets = append(f.replicaSets, rs)
	}
	addSTSIfMissing := func(sts appsv1.StatefulSet) {
		if slices.ContainsFunc(f.statefulSets, func(e appsv1.StatefulSet) bool {
			return e.Namespace == sts.Namespace && e.Name == sts.Name
		}) {
			return
		}
		f.statefulSets = append(f.statefulSets, sts)
	}
	addDSIfMissing := func(ds appsv1.DaemonSet) {
		if slices.ContainsFunc(f.daemonSets, func(e appsv1.DaemonSet) bool {
			return e.Namespace == ds.Namespace && e.Name == ds.Name
		}) {
			return
		}
		f.daemonSets = append(f.daemonSets, ds)
	}
	addPodIfMissing := func(p corev1.Pod) {
		if slices.ContainsFunc(f.pods, func(e corev1.Pod) bool {
			return e.Namespace == p.Namespace && e.Name == p.Name
		}) {
			return
		}
		f.pods = append(f.pods, p)
	}
	addJobIfMissing := func(j batchv1.Job) {
		if slices.ContainsFunc(f.jobs, func(e batchv1.Job) bool {
			return e.Namespace == j.Namespace && e.Name == j.Name
		}) {
			return
		}
		f.jobs = append(f.jobs, j)
	}
	addCronJobIfMissing := func(cj batchv1.CronJob) {
		if slices.ContainsFunc(f.cronJobs, func(e batchv1.CronJob) bool {
			return e.Namespace == cj.Namespace && e.Name == cj.Name
		}) {
			return
		}
		f.cronJobs = append(f.cronJobs, cj)
	}

	controller := true
	two := int32(2)
	one := int32(1)
	suspendTrue := true
	suspendFalse := false
	tzUTC := "UTC"

	// Canary Secret apps/app-secret (usage must never fetch or leak its contents).
	addSecretIfMissing(corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "app-secret",
			Namespace:         "apps",
			UID:               "ops-secret-uid-01",
			CreationTimestamp: earlier,
			ResourceVersion:   "6101",
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"token": []byte("ops-secret-canary-do-not-leak"),
		},
	})

	// Stage 16: Deployment referencing app-config, app-secret, data-pvc via imagePullSecrets, init env, envFrom, projected, PVC.
	addDeploymentIfMissing(appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-api",
			Namespace:         "apps",
			UID:               "ops-api-deploy-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "6102",
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ops-api"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "ops-api"}},
				Spec: corev1.PodSpec{
					ImagePullSecrets: []corev1.LocalObjectReference{{Name: "app-secret"}},
					InitContainers: []corev1.Container{
						{
							Name:  "init-db",
							Image: "ghcr.io/nodus/ops-init:v1.0",
							Env: []corev1.EnvVar{
								{
									Name: "INIT_TOKEN",
									ValueFrom: &corev1.EnvVarSource{
										SecretKeyRef: &corev1.SecretKeySelector{
											LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"},
											Key:                  "token",
										},
									},
								},
							},
						},
					},
					Containers: []corev1.Container{
						{
							Name:  "api",
							Image: "ghcr.io/nodus/ops-api:v1.0",
							EnvFrom: []corev1.EnvFromSource{
								{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}},
							},
							Env: []corev1.EnvVar{
								{Name: "PLAIN_CANARY", Value: "ops-env-canary-do-not-leak"},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "bundle",
							VolumeSource: corev1.VolumeSource{
								Projected: &corev1.ProjectedVolumeSource{
									Sources: []corev1.VolumeProjection{
										{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}},
										{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"}}},
									},
								},
							},
						},
						{
							Name: "data",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-pvc"},
							},
						},
					},
				},
			},
		},
	})

	// ReplicaSet owned by ops-api Deployment UID.
	addRSIfMissing(appsv1.ReplicaSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-api-7a1",
			Namespace:         "apps",
			UID:               "ops-api-rs-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "6103",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "ops-api",
					UID:        "ops-api-deploy-uid",
					Controller: &controller,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ops-api"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "ops-api"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/ops-api:v1.0"}},
					Volumes: []corev1.Volume{
						{Name: "cfg", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}}},
						{Name: "sec", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "app-secret"}}},
					},
				},
			},
		},
	})

	// Active Pod 1 under ops-api-7a1 with init, regular, and Pod overhead requests + env/envFrom/PVC refs.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-api-7a1-p1",
			Namespace:         "apps",
			UID:               "ops-api-pod-uid-1",
			CreationTimestamp: earlier,
			ResourceVersion:   "6104",
			Labels:            map[string]string{"app": "ops-api"},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       "ops-api-7a1",
					UID:        "ops-api-rs-uid",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			Overhead: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("50m"),
				corev1.ResourceMemory: resource.MustParse("64Mi"),
			},
			InitContainers: []corev1.Container{
				{
					Name:  "init-cfg",
					Image: "ghcr.io/nodus/ops-init:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("64Mi"),
						},
					},
				},
			},
			Containers: []corev1.Container{
				{
					Name:  "api",
					Image: "ghcr.io/nodus/ops-api:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("250m"),
							corev1.ResourceMemory: resource.MustParse("256Mi"),
						},
					},
					Env: []corev1.EnvVar{
						{
							Name: "CFG_KEY",
							ValueFrom: &corev1.EnvVarSource{
								ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"},
									Key:                  "config.json",
								},
							},
						},
						{
							Name: "SEC_KEY",
							ValueFrom: &corev1.EnvVarSource{
								SecretKeyRef: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"},
									Key:                  "token",
								},
							},
						},
						{Name: "PLAIN_CANARY", Value: "ops-env-canary-do-not-leak"},
					},
					EnvFrom: []corev1.EnvFromSource{
						{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}},
						{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"}}},
					},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: "data",
					VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-pvc"},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// Active Pod 2 under ops-api-7a1 with missing CPU and memory requests.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-api-7a1-p2",
			Namespace:         "apps",
			UID:               "ops-api-pod-uid-2",
			CreationTimestamp: earlier,
			ResourceVersion:   "6105",
			Labels:            map[string]string{"app": "ops-api"},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       "ops-api-7a1",
					UID:        "ops-api-rs-uid",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: "api", Image: "ghcr.io/nodus/ops-api:v1.0"},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// Completed Pod under ops-api-7a1 (must be excluded from active budget workloads).
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-api-done",
			Namespace:         "apps",
			UID:               "ops-api-pod-uid-done",
			CreationTimestamp: earlier,
			ResourceVersion:   "6106",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       "ops-api-7a1",
					UID:        "ops-api-rs-uid",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "api",
					Image: "ghcr.io/nodus/ops-api:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("10"),
							corev1.ResourceMemory: resource.MustParse("10Gi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
	})

	// Standalone Pod with ephemeralContainer referencing app-config and app-secret.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-worker",
			Namespace:         "apps",
			UID:               "ops-worker-pod-uid-1",
			CreationTimestamp: mid,
			ResourceVersion:   "6107",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "worker",
					Image: "ghcr.io/nodus/ops-worker:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("150m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
					},
				},
			},
			EphemeralContainers: []corev1.EphemeralContainer{
				{
					EphemeralContainerCommon: corev1.EphemeralContainerCommon{
						Name:  "debug",
						Image: "ghcr.io/nodus/debug:v1.0",
						Env: []corev1.EnvVar{
							{
								Name: "DBG_CFG",
								ValueFrom: &corev1.EnvVarSource{
									ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"},
										Key:                  "config.json",
									},
								},
							},
							{
								Name: "DBG_SEC",
								ValueFrom: &corev1.EnvVarSource{
									SecretKeyRef: &corev1.SecretKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"},
										Key:                  "token",
									},
								},
							},
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// Unrelated Pod with no references to app-config, app-secret, or data-pvc.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-unrelated",
			Namespace:         "apps",
			UID:               "ops-unrelated-pod-uid",
			CreationTimestamp: mid,
			ResourceVersion:   "6108",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "noop",
					Image: "ghcr.io/nodus/noop:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("64Mi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// StatefulSet, DaemonSet, Job referencing app-config/app-secret/data-pvc.
	addSTSIfMissing(appsv1.StatefulSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-store",
			Namespace:         "apps",
			UID:               "ops-sts-uid-01",
			CreationTimestamp: earlier,
			ResourceVersion:   "6109",
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ops-store"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "ops-store"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "store",
							Image: "ghcr.io/nodus/ops-store:v1.0",
							EnvFrom: []corev1.EnvFromSource{
								{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"}}},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "data",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-pvc"},
							},
						},
					},
				},
			},
		},
	})

	addDSIfMissing(appsv1.DaemonSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-agent",
			Namespace:         "apps",
			UID:               "ops-ds-uid-01",
			CreationTimestamp: earlier,
			ResourceVersion:   "6110",
		},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ops-agent"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "ops-agent"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "agent", Image: "ghcr.io/nodus/ops-agent:v1.0"}},
					Volumes: []corev1.Volume{
						{Name: "cfg", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}}},
					},
				},
			},
		},
	})

	addJobIfMissing(batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-migrate",
			Namespace:         "apps",
			UID:               "ops-migrate-job-uid",
			CreationTimestamp: mid,
			ResourceVersion:   "6111",
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:  "migrate",
							Image: "ghcr.io/nodus/ops-migrate:v1.0",
							Env: []corev1.EnvVar{
								{
									Name: "MIGRATE_TOKEN",
									ValueFrom: &corev1.EnvVarSource{
										SecretKeyRef: &corev1.SecretKeySelector{
											LocalObjectReference: corev1.LocalObjectReference{Name: "app-secret"},
											Key:                  "token",
										},
									},
								},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "data",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-pvc"},
							},
						},
					},
				},
			},
		},
		Status: batchv1.JobStatus{
			Succeeded: 1,
			Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: mid},
			},
		},
	})

	// Stage 17: CronJobs + owned Jobs/Pods + stale UID Job/Pod.
	addCronJobIfMissing(batchv1.CronJob{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly",
			Namespace:         "apps",
			UID:               "ops-cron-uid-current",
			CreationTimestamp: earlier,
			ResourceVersion:   "6201",
		},
		Spec: batchv1.CronJobSpec{
			Schedule:          "*/15 * * * *",
			TimeZone:          &tzUTC,
			Suspend:           &suspendFalse,
			ConcurrencyPolicy: batchv1.ForbidConcurrent,
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							RestartPolicy: corev1.RestartPolicyOnFailure,
							Containers:    []corev1.Container{{Name: "runner", Image: "ghcr.io/nodus/ops-runner:v1.0"}},
							Volumes: []corev1.Volume{
								{Name: "cfg", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}}},
								{Name: "sec", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "app-secret"}}},
								{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-pvc"}}},
							},
						},
					},
				},
			},
		},
		Status: batchv1.CronJobStatus{
			LastScheduleTime:   &recent,
			LastSuccessfulTime: &mid,
		},
	})

	addCronJobIfMissing(batchv1.CronJob{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-weekly",
			Namespace:         "apps",
			UID:               "ops-cron-uid-weekly",
			CreationTimestamp: earlier,
			ResourceVersion:   "6202",
		},
		Spec: batchv1.CronJobSpec{
			Schedule:          "0 3 * * 0",
			Suspend:           &suspendTrue,
			ConcurrencyPolicy: batchv1.ReplaceConcurrent,
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							RestartPolicy: corev1.RestartPolicyNever,
							Containers:    []corev1.Container{{Name: "weekly", Image: "ghcr.io/nodus/ops-weekly:v1.0"}},
						},
					},
				},
			},
		},
	})

	addJobIfMissing(batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly-run-2",
			Namespace:         "apps",
			UID:               "ops-job-uid-2",
			CreationTimestamp: recent,
			ResourceVersion:   "6203",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "CronJob",
					Name:       "ops-nightly",
					UID:        "ops-cron-uid-current",
					Controller: &controller,
				},
			},
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyOnFailure,
					Containers:    []corev1.Container{{Name: "runner", Image: "ghcr.io/nodus/ops-runner:v1.0"}},
				},
			},
		},
		Status: batchv1.JobStatus{
			Active:    1,
			StartTime: &recent,
		},
	})

	addJobIfMissing(batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly-run-1",
			Namespace:         "apps",
			UID:               "ops-job-uid-1",
			CreationTimestamp: earlier,
			ResourceVersion:   "6204",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "CronJob",
					Name:       "ops-nightly",
					UID:        "ops-cron-uid-current",
					Controller: &controller,
				},
			},
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyOnFailure,
					Containers:    []corev1.Container{{Name: "runner", Image: "ghcr.io/nodus/ops-runner:v1.0"}},
				},
			},
		},
		Status: batchv1.JobStatus{
			Succeeded:      1,
			StartTime:      &earlier,
			CompletionTime: &mid,
			Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: mid},
			},
		},
	})

	// Stale-UID Job claiming owner ops-nightly.
	addJobIfMissing(batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly-stale-job",
			Namespace:         "apps",
			UID:               "ops-job-uid-stale",
			CreationTimestamp: earlier,
			ResourceVersion:   "6205",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "CronJob",
					Name:       "ops-nightly",
					UID:        "ops-cron-uid-stale",
					Controller: &controller,
				},
			},
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers:    []corev1.Container{{Name: "runner", Image: "ghcr.io/nodus/ops-runner:v1.0"}},
				},
			},
		},
	})

	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly-run-2-pod",
			Namespace:         "apps",
			UID:               "ops-job-pod-uid-2",
			CreationTimestamp: recent,
			ResourceVersion:   "6206",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "Job",
					Name:       "ops-nightly-run-2",
					UID:        "ops-job-uid-2",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "runner",
					Image: "ghcr.io/nodus/ops-runner:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// Stale-UID Pod claiming owner ops-nightly-run-2.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly-run-2-stale",
			Namespace:         "apps",
			UID:               "ops-job-pod-uid-stale",
			CreationTimestamp: earlier,
			ResourceVersion:   "6207",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "Job",
					Name:       "ops-nightly-run-2",
					UID:        "ops-job-uid-stale",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "runner", Image: "ghcr.io/nodus/ops-runner:v1.0"}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	})

	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ops-nightly-run-1-pod",
			Namespace:         "apps",
			UID:               "ops-job-pod-uid-1",
			CreationTimestamp: earlier,
			ResourceVersion:   "6208",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "Job",
					Name:       "ops-nightly-run-1",
					UID:        "ops-job-uid-1",
					Controller: &controller,
				},
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "runner", Image: "ghcr.io/nodus/ops-runner:v1.0"}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
	})
}

func (f *FakeK8sServer) handleOperationsFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.operationsScenarios.Load() {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/apis/autoscaling/v2/namespaces/") {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/apis/autoscaling/v2/namespaces/"), "/")
		if len(parts) < 2 || len(parts) > 3 || parts[1] != "horizontalpodautoscalers" {
			return false
		}
		ns := parts[0]
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			apiFixtureStatus(w, http.StatusMethodNotAllowed)
			return true
		}
		if ns == "forbidden" {
			apiFixtureStatus(w, http.StatusForbidden)
			return true
		}
		list := syntheticHPAs(ns)
		if len(parts) == 2 {
			apiFixtureJSON(w, list)
			return true
		}
		for i := range list.Items {
			if list.Items[i].Name == parts[2] {
				apiFixtureJSON(w, list.Items[i])
				return true
			}
		}
		apiFixtureStatus(w, http.StatusNotFound)
		return true
	}
	const prefix = "/api/v1/namespaces/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	ns, res := parts[0], parts[1]
	if res != "resourcequotas" && res != "limitranges" {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return true
	}
	if ns == "forbidden" {
		apiFixtureStatus(w, http.StatusForbidden)
		return true
	}

	switch res {
	case "resourcequotas":
		list := syntheticResourceQuotas(ns)
		if len(parts) == 2 {
			apiFixtureJSON(w, list)
			return true
		}
		for i := range list.Items {
			if list.Items[i].Name == parts[2] {
				apiFixtureJSON(w, list.Items[i])
				return true
			}
		}
		apiFixtureStatus(w, http.StatusNotFound)
		return true
	case "limitranges":
		list := syntheticLimitRanges(ns)
		if len(parts) == 2 {
			apiFixtureJSON(w, list)
			return true
		}
		for i := range list.Items {
			if list.Items[i].Name == parts[2] {
				apiFixtureJSON(w, list.Items[i])
				return true
			}
		}
		apiFixtureStatus(w, http.StatusNotFound)
		return true
	}
	return false
}

func syntheticResourceQuotas(ns string) corev1.ResourceQuotaList {
	list := corev1.ResourceQuotaList{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuotaList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "6301"},
		Items:    []corev1.ResourceQuota{},
	}
	if ns != "apps" {
		return list
	}
	list.Items = []corev1.ResourceQuota{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuota"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "ops-compute-quota",
				Namespace:       "apps",
				UID:             "ops-rq-uid-01",
				ResourceVersion: "6301",
			},
			Spec: corev1.ResourceQuotaSpec{
				Scopes: []corev1.ResourceQuotaScope{corev1.ResourceQuotaScopeNotTerminating},
				Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("2"),
					corev1.ResourceRequestsMemory: resource.MustParse("2Gi"),
					corev1.ResourcePods:           resource.MustParse("10"),
				},
			},
			Status: corev1.ResourceQuotaStatus{
				Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("2"),
					corev1.ResourceRequestsMemory: resource.MustParse("2Gi"),
					corev1.ResourcePods:           resource.MustParse("10"),
				},
				Used: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("2500m"),
					corev1.ResourceRequestsMemory: resource.MustParse("1Gi"),
					corev1.ResourcePods:           resource.MustParse("4"),
				},
			},
		},
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuota"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "ops-overlap-quota",
				Namespace:       "apps",
				UID:             "ops-rq-uid-02",
				ResourceVersion: "6302",
			},
			Spec: corev1.ResourceQuotaSpec{
				Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("4"),
				},
			},
			Status: corev1.ResourceQuotaStatus{
				Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("4"),
				},
				Used: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("2500m"),
				},
			},
		},
	}
	return list
}

func syntheticLimitRanges(ns string) corev1.LimitRangeList {
	list := corev1.LimitRangeList{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "LimitRangeList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "6303"},
		Items:    []corev1.LimitRange{},
	}
	if ns != "apps" {
		return list
	}
	list.Items = []corev1.LimitRange{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "LimitRange"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "ops-default-limits",
				Namespace:       "apps",
				UID:             "ops-lr-uid-01",
				ResourceVersion: "6303",
			},
			Spec: corev1.LimitRangeSpec{
				Limits: []corev1.LimitRangeItem{
					{
						Type: corev1.LimitTypeContainer,
						Min: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("50m"),
							corev1.ResourceMemory: resource.MustParse("64Mi"),
						},
						Max: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("2Gi"),
						},
						DefaultRequest: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
						Default: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
						MaxLimitRequestRatio: corev1.ResourceList{
							corev1.ResourceCPU: resource.MustParse("5"),
						},
					},
				},
			},
		},
	}
	return list
}

func syntheticHPAs(ns string) autoscalingv2.HorizontalPodAutoscalerList {
	list := autoscalingv2.HorizontalPodAutoscalerList{
		TypeMeta: metav1.TypeMeta{APIVersion: "autoscaling/v2", Kind: "HorizontalPodAutoscalerList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "6401"},
		Items:    []autoscalingv2.HorizontalPodAutoscaler{},
	}
	if ns != "apps" {
		return list
	}
	minTwo := int32(2)
	minOne := int32(1)
	cpuTarget := int32(70)
	cpuCurrent := int32(92)
	workerTarget := int32(80)
	memAvgTarget := resource.MustParse("256Mi")
	lastScale := metav1.NewTime(time.Now().UTC().Add(-4 * time.Minute))

	list.Items = []autoscalingv2.HorizontalPodAutoscaler{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "autoscaling/v2", Kind: "HorizontalPodAutoscaler"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "ops-api-hpa",
				Namespace:       "apps",
				UID:             "ops-hpa-uid-01",
				ResourceVersion: "6401",
			},
			Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "ops-api",
				},
				MinReplicas: &minTwo,
				MaxReplicas: 5,
				Metrics: []autoscalingv2.MetricSpec{
					{
						Type: autoscalingv2.ResourceMetricSourceType,
						Resource: &autoscalingv2.ResourceMetricSource{
							Name: corev1.ResourceCPU,
							Target: autoscalingv2.MetricTarget{
								Type:               autoscalingv2.UtilizationMetricType,
								AverageUtilization: &cpuTarget,
							},
						},
					},
				},
			},
			Status: autoscalingv2.HorizontalPodAutoscalerStatus{
				CurrentReplicas: 5,
				DesiredReplicas: 5,
				LastScaleTime:   &lastScale,
				CurrentMetrics: []autoscalingv2.MetricStatus{
					{
						Type: autoscalingv2.ResourceMetricSourceType,
						Resource: &autoscalingv2.ResourceMetricStatus{
							Name: corev1.ResourceCPU,
							Current: autoscalingv2.MetricValueStatus{
								AverageUtilization: &cpuCurrent,
							},
						},
					},
				},
				Conditions: []autoscalingv2.HorizontalPodAutoscalerCondition{
					{Type: autoscalingv2.AbleToScale, Status: corev1.ConditionTrue, Reason: "ReadyForNewScale", Message: "ops-hpa-ready-msg-marker"},
					{Type: autoscalingv2.ScalingActive, Status: corev1.ConditionTrue, Reason: "ValidMetricFound", Message: "ops-hpa-active-msg-marker"},
					{Type: autoscalingv2.ScalingLimited, Status: corev1.ConditionTrue, Reason: "TooManyReplicas", Message: "ops-hpa-max-msg-marker"},
				},
			},
		},
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "autoscaling/v2", Kind: "HorizontalPodAutoscaler"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "ops-worker-hpa",
				Namespace:       "apps",
				UID:             "ops-hpa-uid-02",
				ResourceVersion: "6402",
			},
			Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "ops-worker-deploy",
				},
				MinReplicas: &minOne,
				MaxReplicas: 4,
				Metrics: []autoscalingv2.MetricSpec{
					{
						Type: autoscalingv2.ResourceMetricSourceType,
						Resource: &autoscalingv2.ResourceMetricSource{
							Name: corev1.ResourceMemory,
							Target: autoscalingv2.MetricTarget{
								Type:         autoscalingv2.AverageValueMetricType,
								AverageValue: &memAvgTarget,
							},
						},
					},
					{
						Type: autoscalingv2.ContainerResourceMetricSourceType,
						ContainerResource: &autoscalingv2.ContainerResourceMetricSource{
							Name:      corev1.ResourceCPU,
							Container: "worker",
							Target: autoscalingv2.MetricTarget{
								Type:               autoscalingv2.UtilizationMetricType,
								AverageUtilization: &workerTarget,
							},
						},
					},
				},
			},
			Status: autoscalingv2.HorizontalPodAutoscalerStatus{
				CurrentReplicas: 1,
				DesiredReplicas: 1,
				CurrentMetrics:  []autoscalingv2.MetricStatus{},
				Conditions: []autoscalingv2.HorizontalPodAutoscalerCondition{
					{Type: autoscalingv2.AbleToScale, Status: corev1.ConditionTrue, Reason: "SucceededGetScale", Message: "ops-hpa-missing-msg-marker"},
					{Type: autoscalingv2.ScalingActive, Status: corev1.ConditionFalse, Reason: "FailedGetResourceMetric", Message: "ops-hpa-failed-metric-msg-marker"},
				},
			},
		},
	}
	return list
}
