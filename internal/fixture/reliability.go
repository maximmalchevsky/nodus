package fixture

import (
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// EnableReliabilityScenarios adds opt-in synthetic fixtures for Stages 22-24 in namespace apps:
// colocated Deployment rel-api (2 Ready Pods on node-worker-1, missing readinessProbe, stale-owner Pod),
// single-replica StatefulSet rel-solo (missing readinessProbe), GET-only policy/v1 PDBs (fresh and stale),
// local volumes (emptyDir, hostPath, verified reciprocal local PV) plus unverified PVC/PV, and
// rel-client -> rel-server TCP 443 NetworkPolicies using named target port and numeric endPort.
// Additive, idempotent, and composable with operations and storage scenarios.
func (f *FakeK8sServer) EnableReliabilityScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reliabilityScenarios.Store(true)

	now := metav1.Now()
	if len(f.pods) > 0 && !f.pods[0].CreationTimestamp.IsZero() {
		now = f.pods[0].CreationTimestamp
	}
	earlier := metav1.NewTime(now.Add(-15 * time.Minute))

	for i := range f.nsList {
		if f.nsList[i].Name == "apps" {
			if f.nsList[i].Labels == nil {
				f.nsList[i].Labels = map[string]string{}
			}
			f.nsList[i].Labels["kubernetes.io/metadata.name"] = "apps"
		}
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
	addPodIfMissing := func(p corev1.Pod) {
		if slices.ContainsFunc(f.pods, func(e corev1.Pod) bool {
			return e.Namespace == p.Namespace && e.Name == p.Name
		}) {
			return
		}
		f.pods = append(f.pods, p)
	}
	addPVIfMissing := func(pv corev1.PersistentVolume) {
		if slices.ContainsFunc(f.persistentVolumes, func(e corev1.PersistentVolume) bool {
			return e.Name == pv.Name
		}) {
			return
		}
		f.persistentVolumes = append(f.persistentVolumes, pv)
	}
	addPVCIfMissing := func(pvc corev1.PersistentVolumeClaim) {
		if slices.ContainsFunc(f.pvcs, func(e corev1.PersistentVolumeClaim) bool {
			return e.Namespace == pvc.Namespace && e.Name == pvc.Name
		}) {
			return
		}
		f.pvcs = append(f.pvcs, pvc)
	}
	addPolicyIfMissing := func(np networkingv1.NetworkPolicy) {
		if slices.ContainsFunc(f.networkPolicies, func(e networkingv1.NetworkPolicy) bool {
			return e.Namespace == np.Namespace && e.Name == np.Name
		}) {
			return
		}
		f.networkPolicies = append(f.networkPolicies, np)
	}

	controller := true
	two := int32(2)
	one := int32(1)
	tcp := corev1.ProtocolTCP
	httpsPort := intstr.FromString("https")
	rangeStart := intstr.FromInt32(440)
	rangeEnd := int32(450)

	// Verified local PV + PVC pair for maintenance localVolumes detection.
	addPVIfMissing(corev1.PersistentVolume{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolume"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "pv-rel-local",
			UID:               "rel-local-pv-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7101",
		},
		Spec: corev1.PersistentVolumeSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Capacity:    corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")},
			ClaimRef: &corev1.ObjectReference{
				Kind:      "PersistentVolumeClaim",
				Namespace: "apps",
				Name:      "rel-local-pvc",
				UID:       "rel-local-pvc-uid",
			},
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				Local: &corev1.LocalVolumeSource{Path: "/mnt/ssd/rel"},
			},
			NodeAffinity: &corev1.VolumeNodeAffinity{
				Required: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpIn, Values: []string{"node-worker-1"}},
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
			Name:              "rel-local-pvc",
			Namespace:         "apps",
			UID:               "rel-local-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7102",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			VolumeName:  "pv-rel-local",
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	})

	// Unverified PVC referencing missing PV -> storageUnknown: true.
	addPVCIfMissing(corev1.PersistentVolumeClaim{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-unverified-pvc",
			Namespace:         "apps",
			UID:               "rel-unverified-pvc-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7103",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			VolumeName:  "pv-rel-missing",
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	})

	// Stage 22 & 23: Colocated Deployment rel-api (missing readinessProbe) -> RS -> 2 Pods on node-worker-1.
	addDeploymentIfMissing(appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-api",
			Namespace:         "apps",
			UID:               "rel-api-deploy-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7104",
			Annotations:       map[string]string{"example.io/note": "rel-annotation-marker"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-api"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "rel-api"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "api",
							Image: "ghcr.io/nodus/rel-api:v1.0",
							Env:   []corev1.EnvVar{{Name: "REL_ENV", Value: "rel-env-marker"}},
						},
					},
				},
			},
		},
		Status: appsv1.DeploymentStatus{
			Replicas:          2,
			ReadyReplicas:     2,
			AvailableReplicas: 2,
		},
	})

	addRSIfMissing(appsv1.ReplicaSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-api-7b1",
			Namespace:         "apps",
			UID:               "rel-api-rs-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7105",
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "Deployment", Name: "rel-api", UID: "rel-api-deploy-uid", Controller: &controller},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-api"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "rel-api"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/rel-api:v1.0"}},
				},
			},
		},
		Status: appsv1.ReplicaSetStatus{Replicas: 2, ReadyReplicas: 2, AvailableReplicas: 2},
	})

	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-api-7b1-a",
			Namespace:         "apps",
			UID:               "rel-api-pod-uid-a",
			CreationTimestamp: earlier,
			ResourceVersion:   "7106",
			Labels:            map[string]string{"app": "rel-api"},
			Annotations:       map[string]string{"example.io/note": "rel-annotation-marker"},
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rel-api-7b1", UID: "rel-api-rs-uid", Controller: &controller},
			},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-1",
			Containers: []corev1.Container{
				{
					Name:  "api",
					Image: "ghcr.io/nodus/rel-api:v1.0",
					Env:   []corev1.EnvVar{{Name: "REL_ENV", Value: "rel-env-marker"}},
				},
			},
			Volumes: []corev1.Volume{
				{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				{Name: "host-logs", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/var/log/rel-api"}}},
				{Name: "local-data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "rel-local-pvc"}}},
			},
		},
		Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "api", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: earlier}}}},
		},
	})

	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-api-7b1-b",
			Namespace:         "apps",
			UID:               "rel-api-pod-uid-b",
			CreationTimestamp: earlier,
			ResourceVersion:   "7107",
			Labels:            map[string]string{"app": "rel-api"},
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rel-api-7b1", UID: "rel-api-rs-uid", Controller: &controller},
			},
		},
		Spec: corev1.PodSpec{
			NodeName:   "node-worker-1",
			Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/rel-api:v1.0"}},
		},
		Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "api", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: earlier}}}},
		},
	})

	// Stale-owner Pod claiming rel-api-7b1 with wrong RS UID (must not join rel-api).
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-api-stale-pod",
			Namespace:         "apps",
			UID:               "rel-api-pod-uid-stale",
			CreationTimestamp: earlier,
			ResourceVersion:   "7108",
			Labels:            map[string]string{"app": "rel-api"},
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rel-api-7b1", UID: "rel-api-rs-uid-stale", Controller: &controller},
			},
		},
		Spec: corev1.PodSpec{
			NodeName:   "node-worker-2",
			Containers: []corev1.Container{{Name: "api", Image: "ghcr.io/nodus/rel-api:v1.0"}},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}},
		},
	})

	// Single-replica StatefulSet rel-solo (missing readinessProbe) + Pod mounting unverified PVC.
	addSTSIfMissing(appsv1.StatefulSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-solo",
			Namespace:         "apps",
			UID:               "rel-solo-sts-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7109",
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-solo"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "rel-solo"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "solo", Image: "ghcr.io/nodus/rel-solo:v1.0"}},
				},
			},
		},
		Status: appsv1.StatefulSetStatus{Replicas: 1, ReadyReplicas: 1},
	})

	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-solo-0",
			Namespace:         "apps",
			UID:               "rel-solo-pod-uid-0",
			CreationTimestamp: earlier,
			ResourceVersion:   "7110",
			Labels:            map[string]string{"app": "rel-solo"},
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "rel-solo", UID: "rel-solo-sts-uid", Controller: &controller},
			},
		},
		Spec: corev1.PodSpec{
			NodeName:   "node-worker-1",
			Containers: []corev1.Container{{Name: "solo", Image: "ghcr.io/nodus/rel-solo:v1.0"}},
			Volumes: []corev1.Volume{
				{Name: "mystery", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "rel-unverified-pvc"}}},
			},
		},
		Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "solo", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: earlier}}}},
		},
	})

	// Stage 24: rel-client -> rel-server TCP 443 with named port + numeric endPort NetworkPolicies.
	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-client",
			Namespace:         "apps",
			UID:               "rel-client-pod-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7201",
			Labels:            map[string]string{"role": "rel-client"},
		},
		Spec: corev1.PodSpec{
			NodeName:   "node-worker-2",
			Containers: []corev1.Container{{Name: "client", Image: "ghcr.io/nodus/rel-client:v1.0"}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	addPodIfMissing(corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-server",
			Namespace:         "apps",
			UID:               "rel-server-pod-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7202",
			Labels:            map[string]string{"role": "rel-server"},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-worker-2",
			Containers: []corev1.Container{
				{
					Name:  "server",
					Image: "ghcr.io/nodus/rel-server:v1.0",
					Ports: []corev1.ContainerPort{{Name: "https", ContainerPort: 443, Protocol: corev1.ProtocolTCP}},
				},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	})

	addPolicyIfMissing(networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-client-egress",
			Namespace:         "apps",
			UID:               "rel-np-egress-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7203",
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "rel-client"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{
						{
							NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "apps"}},
							PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": "rel-server"}},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &httpsPort},
					},
				},
			},
		},
	})

	addPolicyIfMissing(networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rel-server-ingress",
			Namespace:         "apps",
			UID:               "rel-np-ingress-uid",
			CreationTimestamp: earlier,
			ResourceVersion:   "7204",
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "rel-server"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From: []networkingv1.NetworkPolicyPeer{
						{
							NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "apps"}},
							PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"role": "rel-client"}},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &rangeStart, EndPort: &rangeEnd},
					},
				},
			},
		},
	})
}

func (f *FakeK8sServer) handleReliabilityFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.reliabilityScenarios.Load() {
		return false
	}
	const prefix = "/apis/policy/v1/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	rel := strings.TrimPrefix(r.URL.Path, prefix)
	if rel == "poddisruptionbudgets" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			apiFixtureStatus(w, http.StatusMethodNotAllowed)
			return true
		}
		apiFixtureJSON(w, syntheticPDBs(""))
		return true
	}
	if !strings.HasPrefix(rel, "namespaces/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(rel, "namespaces/"), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[1] != "poddisruptionbudgets" {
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
	list := syntheticPDBs(ns)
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

func syntheticPDBs(ns string) policyv1.PodDisruptionBudgetList {
	list := policyv1.PodDisruptionBudgetList{
		TypeMeta: metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudgetList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "7301"},
		Items:    []policyv1.PodDisruptionBudget{},
	}
	if ns != "" && ns != "apps" {
		return list
	}
	minOne := intstr.FromInt32(1)
	list.Items = []policyv1.PodDisruptionBudget{
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudget"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "rel-api-pdb",
				Namespace:       "apps",
				UID:             "rel-pdb-uid-api",
				Generation:      1,
				ResourceVersion: "7301",
			},
			Spec: policyv1.PodDisruptionBudgetSpec{
				MinAvailable: &minOne,
				Selector:     &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-api"}},
			},
			Status: policyv1.PodDisruptionBudgetStatus{
				ObservedGeneration: 1,
				CurrentHealthy:     2,
				DesiredHealthy:     1,
				DisruptionsAllowed: 1,
				ExpectedPods:       2,
			},
		},
		{
			TypeMeta: metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudget"},
			ObjectMeta: metav1.ObjectMeta{
				Name:            "rel-solo-pdb",
				Namespace:       "apps",
				UID:             "rel-pdb-uid-solo",
				Generation:      2,
				ResourceVersion: "7302",
			},
			Spec: policyv1.PodDisruptionBudgetSpec{
				MinAvailable: &minOne,
				Selector:     &metav1.LabelSelector{MatchLabels: map[string]string{"app": "rel-solo"}},
			},
			Status: policyv1.PodDisruptionBudgetStatus{
				ObservedGeneration: 1,
				CurrentHealthy:     1,
				DesiredHealthy:     1,
				DisruptionsAllowed: 0,
				ExpectedPods:       1,
			},
		},
	}
	return list
}
