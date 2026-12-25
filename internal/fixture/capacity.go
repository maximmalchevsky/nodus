package fixture

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EnableCapacityScenarios adds opt-in synthetic node allocatable/cordon state and
// workload Pods across apps and default for capacity planning verification.
// Additive and idempotent with existing scenarios (including --telemetry-scenarios).
func (f *FakeK8sServer) EnableCapacityScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()

	now := metav1.Now()
	if len(f.pods) > 0 && !f.pods[0].CreationTimestamp.IsZero() {
		now = f.pods[0].CreationTimestamp
	}

	for i := range f.nodes {
		switch f.nodes[i].Name {
		case "node-worker-1":
			f.nodes[i].Spec.Unschedulable = false
			f.nodes[i].Status.Allocatable = corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("3"),
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			}
			ensureNodeReady(&f.nodes[i])
		case "node-worker-2":
			f.nodes[i].Spec.Unschedulable = true
			f.nodes[i].Status.Allocatable = corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			}
			ensureNodeReady(&f.nodes[i])
		}
	}

	for i := range f.pods {
		if f.pods[i].Namespace != "apps" {
			continue
		}
		switch f.pods[i].Name {
		case "web-frontend-7f98d":
			f.pods[i].Spec.NodeName = "node-worker-1"
			if len(f.pods[i].Spec.Containers) > 0 {
				c := &f.pods[i].Spec.Containers[0]
				c.Resources.Requests = corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("250m"),
					corev1.ResourceMemory: resource.MustParse("64Mi"),
				}
				if c.Resources.Limits == nil {
					c.Resources.Limits = corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					}
				}
			}
		case "backend-api-54a8b":
			f.pods[i].Spec.NodeName = "node-worker-1"
			if len(f.pods[i].Spec.Containers) > 0 {
				c := &f.pods[i].Spec.Containers[0]
				c.Resources.Requests = corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				}
				c.Resources.Limits = nil
			}
		}
	}

	addPodIfMissing := func(pod corev1.Pod) {
		if slices.ContainsFunc(f.pods, func(existing corev1.Pod) bool {
			return existing.Namespace == pod.Namespace && existing.Name == pod.Name
		}) {
			return
		}
		f.pods = append(f.pods, pod)
	}

	// Assigned to cordoned node-worker-2 with requests exceeding allocatable (deficit).
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "capacity-worker-cordon",
			Namespace:         "apps",
			UID:               "pod-uid-cap-cordon-01",
			CreationTimestamp: now,
			ResourceVersion:   "3501",
			Labels:            map[string]string{"app": "capacity-worker"},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-2",
			Containers: []corev1.Container{
				{
					Name:  "worker",
					Image: "ghcr.io/nodus/worker:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("1500m"),
							corev1.ResourceMemory: resource.MustParse("1536Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("2Gi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// Assigned workload in a second namespace (default) with missing limits.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "capacity-cache",
			Namespace:         "default",
			UID:               "pod-uid-cap-cache-01",
			CreationTimestamp: now,
			ResourceVersion:   "3502",
			Labels:            map[string]string{"app": "capacity-cache"},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-1",
			Containers: []corev1.Container{
				{
					Name:  "cache",
					Image: "redis:7-alpine",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("250m"),
							corev1.ResourceMemory: resource.MustParse("256Mi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	// Unscheduled Pending demand in apps.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "capacity-pending",
			Namespace:         "apps",
			UID:               "pod-uid-cap-pending-01",
			CreationTimestamp: now,
			ResourceVersion:   "3503",
			Labels:            map[string]string{"app": "capacity-pending"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "pending",
					Image: "ghcr.io/nodus/batch:v1.0",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("1"),
							corev1.ResourceMemory: resource.MustParse("1Gi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	})

	// Non-terminal Pod referencing a missing node in default with missing requests and limits.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "capacity-missing-node",
			Namespace:         "default",
			UID:               "pod-uid-cap-missing-01",
			CreationTimestamp: now,
			ResourceVersion:   "3504",
			Labels:            map[string]string{"app": "capacity-missing"},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-missing",
			Containers: []corev1.Container{
				{
					Name:  "agent",
					Image: "busybox:1.36",
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	})

	// Completed Pod with large resources that must be excluded from all aggregates.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "capacity-completed",
			Namespace:         "apps",
			UID:               "pod-uid-cap-done-01",
			CreationTimestamp: now,
			ResourceVersion:   "3505",
			Labels:            map[string]string{"app": "capacity-done"},
		},
		Spec: corev1.PodSpec{
			NodeName:      "node-worker-1",
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{
				{
					Name:  "job",
					Image: "busybox:1.36",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
	})
}

func ensureNodeReady(node *corev1.Node) {
	for i := range node.Status.Conditions {
		if node.Status.Conditions[i].Type == corev1.NodeReady {
			node.Status.Conditions[i].Status = corev1.ConditionTrue
			return
		}
	}
	node.Status.Conditions = append(node.Status.Conditions, corev1.NodeCondition{
		Type:   corev1.NodeReady,
		Status: corev1.ConditionTrue,
		Reason: "KubeletReady",
	})
}
