package fixture

import (
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EnableAcceptanceScenarios enriches only explicitly launched test fixtures.
// Default seeds and the production application remain unchanged.
func (f *FakeK8sServer) EnableAcceptanceScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	controller := true
	deployment := &f.deployments[0]
	rsOld := &f.replicaSets[0]
	one := int32(1)
	two := int32(2)
	three := int32(3)
	now := rsOld.CreationTimestamp

	deployment.Generation = 2
	if deployment.Annotations == nil {
		deployment.Annotations = map[string]string{}
	}
	deployment.Annotations["deployment.kubernetes.io/revision"] = "2"
	deployment.Spec.Replicas = &three
	deployment.Spec.Template = corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "frontend"}},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "frontend", Image: "ghcr.io/nodus/frontend:v2.0-rc1"}},
		},
	}
	deployment.Status = appsv1.DeploymentStatus{
		ObservedGeneration:  2,
		Replicas:            3,
		ReadyReplicas:       2,
		AvailableReplicas:   2,
		UpdatedReplicas:     2,
		UnavailableReplicas: 1,
		Conditions: []appsv1.DeploymentCondition{
			{
				Type:               appsv1.DeploymentAvailable,
				Status:             corev1.ConditionTrue,
				Reason:             "MinimumReplicasAvailable",
				Message:            "Deployment has minimum availability.",
				LastUpdateTime:     now,
				LastTransitionTime: now,
			},
			{
				Type:               appsv1.DeploymentProgressing,
				Status:             corev1.ConditionTrue,
				Reason:             "ReplicaSetUpdated",
				Message:            `ReplicaSet "web-frontend-6b4c9" is progressing.`,
				LastUpdateTime:     now,
				LastTransitionTime: now,
			},
		},
	}

	rsOld.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "apps/v1",
		Kind:       "Deployment",
		Name:       deployment.Name,
		UID:        deployment.UID,
		Controller: &controller,
	}}
	if rsOld.Annotations == nil {
		rsOld.Annotations = map[string]string{}
	}
	rsOld.Annotations["deployment.kubernetes.io/revision"] = "1"
	rsOld.Spec.Replicas = &one
	rsOld.Status = appsv1.ReplicaSetStatus{
		Replicas:          1,
		ReadyReplicas:     1,
		AvailableReplicas: 1,
	}

	var nodeName string
	if len(f.nodes) > 0 {
		nodeName = f.nodes[0].Name
	}

	for i := range f.pods {
		pod := &f.pods[i]
		if pod.Name == "web-frontend-7f98d" {
			pod.Spec.NodeName = nodeName
			pod.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "ReplicaSet",
				Name:       rsOld.Name,
				UID:        rsOld.UID,
				Controller: &controller,
			}}
			if !slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
				return c.Type == corev1.PodReady
			}) {
				pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
					Type:   corev1.PodReady,
					Status: corev1.ConditionTrue,
				})
			}
		}
		if pod.Name == "backend-api-54a8b" {
			if !slices.ContainsFunc(pod.Spec.Containers, func(c corev1.Container) bool { return c.Name == "sidecar" }) {
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "sidecar", Image: "test/sidecar:v1"})
			}
			if !slices.ContainsFunc(pod.Status.ContainerStatuses, func(cs corev1.ContainerStatus) bool { return cs.Name == "sidecar" }) {
				pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{Name: "sidecar", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}})
			}
			if !slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == "setup" }) {
				pod.Spec.InitContainers = []corev1.Container{{Name: "setup", Image: "test/setup:v1"}}
				pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "setup", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}}}
			}
		}
	}

	const rsNewName = "web-frontend-6b4c9"
	const rsNewUID = "rs-uid-02"

	if !slices.ContainsFunc(f.replicaSets, func(rs appsv1.ReplicaSet) bool {
		return rs.Namespace == "apps" && rs.Name == rsNewName
	}) {
		f.replicaSets = append(f.replicaSets, appsv1.ReplicaSet{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              rsNewName,
				Namespace:         "apps",
				UID:               rsNewUID,
				CreationTimestamp: now,
				ResourceVersion:   "502",
				Labels: map[string]string{
					"app":               "frontend",
					"pod-template-hash": "6b4c9",
				},
				Annotations: map[string]string{
					"deployment.kubernetes.io/revision": "2",
				},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       deployment.Name,
					UID:        deployment.UID,
					Controller: &controller,
				}},
			},
			Spec: appsv1.ReplicaSetSpec{
				Replicas: &two,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Labels: map[string]string{
							"app":               "frontend",
							"pod-template-hash": "6b4c9",
						},
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: "frontend", Image: "ghcr.io/nodus/frontend:v2.0-rc1"},
						},
					},
				},
			},
			Status: appsv1.ReplicaSetStatus{
				Replicas:          2,
				ReadyReplicas:     1,
				AvailableReplicas: 1,
			},
		})
	}

	const livePodName = "web-frontend-6b4c9-live"
	const livePodUID = "pod-uid-frontend-03"
	if !slices.ContainsFunc(f.pods, func(p corev1.Pod) bool {
		return p.Namespace == "apps" && p.Name == livePodName
	}) {
		f.pods = append(f.pods, corev1.Pod{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              livePodName,
				Namespace:         "apps",
				UID:               livePodUID,
				CreationTimestamp: now,
				ResourceVersion:   "304",
				Labels: map[string]string{
					"app":               "frontend",
					"pod-template-hash": "6b4c9",
				},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       rsNewName,
					UID:        rsNewUID,
					Controller: &controller,
				}},
			},
			Spec: corev1.PodSpec{
				NodeName: nodeName,
				Containers: []corev1.Container{
					{Name: "frontend", Image: "ghcr.io/nodus/frontend:v2.0-rc1"},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "frontend",
						Ready: true,
						State: corev1.ContainerState{
							Running: &corev1.ContainerStateRunning{StartedAt: now},
						},
					},
				},
			},
		})
	}

	const brokenPodName = "web-frontend-6b4c9-broken"
	const brokenPodUID = "pod-uid-frontend-02"
	if !slices.ContainsFunc(f.pods, func(p corev1.Pod) bool {
		return p.Namespace == "apps" && p.Name == brokenPodName
	}) {
		f.pods = append(f.pods, corev1.Pod{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              brokenPodName,
				Namespace:         "apps",
				UID:               brokenPodUID,
				CreationTimestamp: now,
				ResourceVersion:   "303",
				Labels: map[string]string{
					"app": "frontend",
				},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       rsNewName,
					UID:        rsNewUID,
					Controller: &controller,
				}},
			},
			Spec: corev1.PodSpec{
				NodeName: nodeName,
				Containers: []corev1.Container{
					{Name: "frontend", Image: "ghcr.io/nodus/frontend:v2.0-rc1"},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:    corev1.PodReady,
						Status:  corev1.ConditionFalse,
						Reason:  "ContainersNotReady",
						Message: "containers with unready status: [frontend]",
					},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:         "frontend",
						Ready:        false,
						RestartCount: 4,
						State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{
								Reason:  "CrashLoopBackOff",
								Message: "back-off 40s restarting failed container=frontend",
							},
						},
						LastTerminationState: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								Reason:   "Error",
								ExitCode: 1,
								Message:  "config validation failed: missing UPSTREAM_URL",
							},
						},
					},
				},
			},
		})
	}

	const brokenEventName = "web-frontend-broken-backoff"
	if !slices.ContainsFunc(f.events, func(e corev1.Event) bool {
		return e.Namespace == "apps" && e.Name == brokenEventName
	}) {
		f.events = append(f.events, corev1.Event{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              brokenEventName,
				Namespace:         "apps",
				UID:               "event-uid-frontend-02",
				CreationTimestamp: now,
				ResourceVersion:   "402",
			},
			InvolvedObject: corev1.ObjectReference{
				Kind:      "Pod",
				Namespace: "apps",
				Name:      brokenPodName,
				UID:       brokenPodUID,
			},
			Reason:  "BackOff",
			Message: "Back-off restarting failed container frontend in pod web-frontend-6b4c9-broken_apps",
			Type:    "Warning",
		})
	}

	const scalingEventName = "web-frontend-scaling"
	if !slices.ContainsFunc(f.events, func(e corev1.Event) bool {
		return e.Namespace == "apps" && e.Name == scalingEventName
	}) {
		f.events = append(f.events, corev1.Event{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              scalingEventName,
				Namespace:         "apps",
				UID:               "event-uid-deploy-01",
				CreationTimestamp: now,
				ResourceVersion:   "403",
			},
			InvolvedObject: corev1.ObjectReference{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
				Namespace:  "apps",
				Name:       deployment.Name,
				UID:        deployment.UID,
			},
			Reason:  "ScalingReplicaSet",
			Message: "Scaled up replica set web-frontend-6b4c9 to 2 from 0",
			Type:    "Normal",
		})
	}
	f.networkRelationScenarios.Store(true)
}
