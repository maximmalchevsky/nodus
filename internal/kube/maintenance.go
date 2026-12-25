package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
)

const maintenanceMaxOutputBytes = 4 << 20

var (
	maintenanceMaxPods         = 5000
	maintenanceMaxPDBs         = 2000
	maintenanceMaxPVCs         = 5000
	maintenanceMaxPVs          = 5000
	maintenanceMaxReplicaSets  = 5000
	maintenanceMaxDeployments  = 2000
	maintenanceMaxStatefulSets = 2000
	maintenanceNow             = time.Now
)

type MaintenanceSources struct {
	Pods         IncidentSource `json:"pods"`
	PDBs         IncidentSource `json:"pdbs"`
	PVCs         IncidentSource `json:"pvcs"`
	PVs          IncidentSource `json:"pvs"`
	ReplicaSets  IncidentSource `json:"replicasets"`
	Deployments  IncidentSource `json:"deployments"`
	StatefulSets IncidentSource `json:"statefulsets"`
}

type MaintenancePDB struct {
	Name               string `json:"name"`
	DisruptionsAllowed *int32 `json:"disruptionsAllowed"`
}

type MaintenancePod struct {
	Namespace      string           `json:"namespace"`
	Name           string           `json:"name"`
	OwnerKind      string           `json:"ownerKind"`
	OwnerName      string           `json:"ownerName"`
	Replicas       *int32           `json:"replicas"`
	PDBs           []MaintenancePDB `json:"pdbs"`
	LocalVolumes   []string         `json:"localVolumes"`
	StorageUnknown bool             `json:"storageUnknown"`
}

type MaintenanceSnapshot struct {
	Node    string             `json:"node"`
	AsOf    int64              `json:"asOf"`
	Sources MaintenanceSources `json:"sources"`
	Pods    []MaintenancePod   `json:"pods"`
}

func addMaintenanceOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > maintenanceMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Maintenance output exceeds the size limit")
	}
	*total += delta
	return nil
}

type compiledPDB struct {
	namespace string
	name      string
	selector  labels.Selector
	allowed   *int32
}

func compilePDBs(pdbs []policyv1.PodDisruptionBudget) []compiledPDB {
	out := make([]compiledPDB, 0, len(pdbs))
	for i := range pdbs {
		p := &pdbs[i]
		// In policy/v1, a nil selector matches NO pods; empty selector {} matches all pods.
		if p.Spec.Selector == nil {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(p.Spec.Selector)
		if err != nil {
			continue
		}
		var allowed *int32
		if p.Status.ObservedGeneration == p.Generation {
			v := p.Status.DisruptionsAllowed
			allowed = &v
		}
		out = append(out, compiledPDB{
			namespace: p.Namespace,
			name:      safeBudgetToken(p.Name, validation.DNS1123SubdomainMaxLength),
			selector:  sel,
			allowed:   allowed,
		})
	}
	return out
}

func resolveMaintenanceOwner(
	pod *corev1.Pod,
	rsByUID map[string]*appsv1.ReplicaSet,
	depByUID map[string]*appsv1.Deployment,
	stsByUID map[string]*appsv1.StatefulSet,
) (ownerKind, ownerName string, replicas *int32) {
	ctrl := incidentControllerRef(pod.OwnerReferences)
	if ctrl == nil {
		return "", "", nil
	}
	kind := sanitizeOwnerKind(ctrl.Kind)
	name := sanitizeOwnerName(ctrl.Name)
	if kind == "" || name == "" {
		return "", "", nil
	}
	switch ctrl.Kind {
	case "ReplicaSet":
		if rs, ok := rsByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && rs.Name == ctrl.Name {
			if rsCtrl := incidentControllerRef(rs.OwnerReferences); rsCtrl != nil && rsCtrl.Kind == "Deployment" {
				depName := sanitizeOwnerName(rsCtrl.Name)
				if depName != "" {
					var reps *int32
					if dep, ok := depByUID[pod.Namespace+"/"+string(rsCtrl.UID)]; ok && dep.Name == rsCtrl.Name {
						v := desiredReplicasOrDefault(dep.Spec.Replicas)
						reps = &v
					}
					return "Deployment", depName, reps
				}
			}
			v := desiredReplicasOrDefault(rs.Spec.Replicas)
			return "ReplicaSet", safeBudgetToken(rs.Name, validation.DNS1123SubdomainMaxLength), &v
		}
		return "ReplicaSet", name, nil
	case "Deployment":
		var reps *int32
		if dep, ok := depByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && dep.Name == ctrl.Name {
			v := desiredReplicasOrDefault(dep.Spec.Replicas)
			reps = &v
		}
		return "Deployment", name, reps
	case "StatefulSet":
		var reps *int32
		if sts, ok := stsByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && sts.Name == ctrl.Name {
			v := desiredReplicasOrDefault(sts.Spec.Replicas)
			reps = &v
		}
		return "StatefulSet", name, reps
	default:
		return kind, name, nil
	}
}

func inspectMaintenanceVolumes(
	pod *corev1.Pod,
	pvcSrc, pvSrc IncidentSource,
	pvcByKey map[string]*corev1.PersistentVolumeClaim,
	pvByName map[string]*corev1.PersistentVolume,
) (localVols []string, storageUnknown bool) {
	seen := make(map[string]struct{})
	localVols = make([]string, 0)
	addLocal := func(name string) {
		safe := safeBudgetToken(name, validation.DNS1123SubdomainMaxLength)
		if _, dup := seen[safe]; dup {
			return
		}
		seen[safe] = struct{}{}
		localVols = append(localVols, safe)
	}
	for i := range pod.Spec.Volumes {
		vol := &pod.Spec.Volumes[i]
		if vol.HostPath != nil || vol.EmptyDir != nil {
			addLocal(vol.Name)
			continue
		}
		if vol.PersistentVolumeClaim == nil {
			continue
		}
		if pvcSrc != IncidentSourceOK || pvSrc != IncidentSourceOK {
			storageUnknown = true
			continue
		}
		pvc, exists := pvcByKey[pod.Namespace+"/"+vol.PersistentVolumeClaim.ClaimName]
		if !exists {
			storageUnknown = true
			continue
		}
		binding, pv := evaluateStorageBinding(pvc, pvSrc, pvByName)
		if binding != StorageBindingVerified || pv == nil {
			storageUnknown = true
			continue
		}
		if pv.Spec.Local != nil || pv.Spec.HostPath != nil {
			addLocal(vol.Name)
		}
	}
	slices.Sort(localVols)
	return localVols, storageUnknown
}

// GetMaintenanceSnapshot inspects active Pods scheduled on a single node across
// all namespaces with UID-verified controller replicas, same-namespace PDBs, and local volume checks.
func (c *K8sClient) GetMaintenanceSnapshot(ctx context.Context, node string) (MaintenanceSnapshot, error) {
	if len(validation.IsDNS1123Subdomain(node)) != 0 {
		return MaintenanceSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid node name is required")
	}

	var sources MaintenanceSources

	nodeSelector := fields.OneTermEqualSelector("spec.nodeName", node).String()
	podsRaw, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: maintenanceMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			opts.FieldSelector = nodeSelector
			list, err := c.unaryClientset.CoreV1().Pods(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.Pods = podSrc

	pdbsRaw, pdbSrc, err := listIncidentSource(ctx, incidentSourceAdapter[policyv1.PodDisruptionBudget]{
		maxItems: maintenanceMaxPDBs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]policyv1.PodDisruptionBudget, string, error) {
			list, err := c.unaryClientset.PolicyV1().PodDisruptionBudgets(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *policyv1.PodDisruptionBudget) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, "*")
		},
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.PDBs = pdbSrc

	pvcsRaw, pvcSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.PersistentVolumeClaim]{
		maxItems: maintenanceMaxPVCs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolumeClaim, string, error) {
			list, err := c.unaryClientset.CoreV1().PersistentVolumeClaims(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.PersistentVolumeClaim) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, "*")
		},
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.PVCs = pvcSrc

	pvsRaw, pvSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.PersistentVolume]{
		maxItems: maintenanceMaxPVs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolume, string, error) {
			list, err := c.unaryClientset.CoreV1().PersistentVolumes().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.PersistentVolume) (string, bool) {
			if item.Name == "" {
				return "", false
			}
			return item.Name, true
		},
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.PVs = pvSrc

	rsRaw, rsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.ReplicaSet]{
		maxItems: maintenanceMaxReplicaSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
			list, err := c.unaryClientset.AppsV1().ReplicaSets(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.ReplicaSet) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.ReplicaSets = rsSrc

	depsRaw, depSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.Deployment]{
		maxItems: maintenanceMaxDeployments,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := c.unaryClientset.AppsV1().Deployments(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.Deployment) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.Deployments = depSrc

	stssRaw, stsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.StatefulSet]{
		maxItems: maintenanceMaxStatefulSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			list, err := c.unaryClientset.AppsV1().StatefulSets(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.StatefulSet) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return MaintenanceSnapshot{}, err
	}
	sources.StatefulSets = stsSrc

	outPods := make([]MaintenancePod, 0)
	if podSrc != IncidentSourceOK {
		return MaintenanceSnapshot{
			Node:    node,
			AsOf:    maintenanceNow().UTC().UnixMilli(),
			Sources: sources,
			Pods:    outPods,
		}, nil
	}

	var pdbsByNS map[string][]compiledPDB
	if pdbSrc == IncidentSourceOK {
		pdbsByNS = make(map[string][]compiledPDB)
		for _, cp := range compilePDBs(pdbsRaw) {
			pdbsByNS[cp.namespace] = append(pdbsByNS[cp.namespace], cp)
		}
	}

	pvcByKey := make(map[string]*corev1.PersistentVolumeClaim)
	if pvcSrc == IncidentSourceOK {
		for i := range pvcsRaw {
			pvcByKey[pvcsRaw[i].Namespace+"/"+pvcsRaw[i].Name] = &pvcsRaw[i]
		}
	}

	pvByName := make(map[string]*corev1.PersistentVolume)
	if pvSrc == IncidentSourceOK {
		for i := range pvsRaw {
			pvByName[pvsRaw[i].Name] = &pvsRaw[i]
		}
	}

	rsByUID := make(map[string]*appsv1.ReplicaSet)
	if rsSrc == IncidentSourceOK {
		for i := range rsRaw {
			if rsRaw[i].UID != "" {
				rsByUID[rsRaw[i].Namespace+"/"+string(rsRaw[i].UID)] = &rsRaw[i]
			}
		}
	}

	depByUID := make(map[string]*appsv1.Deployment)
	if depSrc == IncidentSourceOK {
		for i := range depsRaw {
			if depsRaw[i].UID != "" {
				depByUID[depsRaw[i].Namespace+"/"+string(depsRaw[i].UID)] = &depsRaw[i]
			}
		}
	}

	stsByUID := make(map[string]*appsv1.StatefulSet)
	if stsSrc == IncidentSourceOK {
		for i := range stssRaw {
			if stssRaw[i].UID != "" {
				stsByUID[stssRaw[i].Namespace+"/"+string(stssRaw[i].UID)] = &stssRaw[i]
			}
		}
	}

	selected := make([]*corev1.Pod, 0)
	for i := range podsRaw {
		pod := &podsRaw[i]
		if pod.Spec.NodeName != node || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		selected = append(selected, pod)
	}
	slices.SortFunc(selected, func(a, b *corev1.Pod) int {
		if cmp := strings.Compare(a.Namespace, b.Namespace); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	totalBytes := 0
	if err := addMaintenanceOutputBytes(&totalBytes, 256+estimateJSONStringBytes(node)); err != nil {
		return MaintenanceSnapshot{}, err
	}

	for _, pod := range selected {
		ownerKind, ownerName, replicas := resolveMaintenanceOwner(pod, rsByUID, depByUID, stsByUID)
		matchedPDBs := make([]MaintenancePDB, 0)
		if pdbsByNS != nil {
			podLabels := labels.Set(pod.Labels)
			for _, cp := range pdbsByNS[pod.Namespace] {
				if cp.selector.Matches(podLabels) {
					matchedPDBs = append(matchedPDBs, MaintenancePDB{
						Name:               cp.name,
						DisruptionsAllowed: cp.allowed,
					})
				}
			}
			slices.SortFunc(matchedPDBs, func(a, b MaintenancePDB) int {
				return strings.Compare(a.Name, b.Name)
			})
		}
		localVols, storageUnknown := inspectMaintenanceVolumes(pod, pvcSrc, pvSrc, pvcByKey, pvByName)
		entry := MaintenancePod{
			Namespace:      pod.Namespace,
			Name:           safeBudgetToken(pod.Name, validation.DNS1123SubdomainMaxLength),
			OwnerKind:      ownerKind,
			OwnerName:      ownerName,
			Replicas:       replicas,
			PDBs:           matchedPDBs,
			LocalVolumes:   localVols,
			StorageUnknown: storageUnknown,
		}
		cost := 160 + estimateJSONStringBytes(entry.Namespace) + estimateJSONStringBytes(entry.Name) +
			estimateJSONStringBytes(entry.OwnerKind) + estimateJSONStringBytes(entry.OwnerName) +
			estimateStringSliceBytes(entry.LocalVolumes)
		for _, p := range entry.PDBs {
			cost += 64 + estimateJSONStringBytes(p.Name)
		}
		if err := addMaintenanceOutputBytes(&totalBytes, cost); err != nil {
			return MaintenanceSnapshot{}, err
		}
		outPods = append(outPods, entry)
	}

	return MaintenanceSnapshot{
		Node:    node,
		AsOf:    maintenanceNow().UTC().UnixMilli(),
		Sources: sources,
		Pods:    outPods,
	}, nil
}
