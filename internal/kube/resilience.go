package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const resilienceMaxOutputBytes = 4 << 20

var (
	resilienceMaxDeployments  = 2000
	resilienceMaxStatefulSets = 2000
	resilienceMaxReplicaSets  = 5000
	resilienceMaxPods         = 5000
	resilienceNow             = time.Now
)

type ResilienceSources struct {
	Deployments  IncidentSource `json:"deployments"`
	StatefulSets IncidentSource `json:"statefulsets"`
	ReplicaSets  IncidentSource `json:"replicasets"`
	Pods         IncidentSource `json:"pods"`
}

type ResiliencePod struct {
	Name     string `json:"name"`
	NodeName string `json:"nodeName"`
	Ready    bool   `json:"ready"`
}

type ResilienceItem struct {
	Kind             string          `json:"kind"` // Deployment | StatefulSet
	Name             string          `json:"name"`
	Desired          int32           `json:"desired"`
	Ready            int32           `json:"ready"`
	MissingReadiness []string        `json:"missingReadiness"`
	Pods             []ResiliencePod `json:"pods"`
}

type ResilienceSnapshot struct {
	Namespace string            `json:"namespace"`
	AsOf      int64             `json:"asOf"`
	Sources   ResilienceSources `json:"sources"`
	Items     []ResilienceItem  `json:"items"`
}

func addResilienceOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > resilienceMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Resilience output exceeds the size limit")
	}
	*total += delta
	return nil
}

func desiredReplicasOrDefault(p *int32) int32 {
	if p == nil {
		return 1
	}
	return *p
}

func collectMissingReadiness(spec *corev1.PodSpec) []string {
	if spec == nil {
		return make([]string, 0)
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(name string) {
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for i := range spec.InitContainers {
		c := &spec.InitContainers[i]
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways && c.ReadinessProbe == nil {
			add("init:" + safeBudgetToken(c.Name, validation.DNS1123LabelMaxLength))
		}
	}
	for i := range spec.Containers {
		c := &spec.Containers[i]
		if c.ReadinessProbe == nil {
			add(safeBudgetToken(c.Name, validation.DNS1123LabelMaxLength))
		}
	}
	slices.Sort(out)
	return out
}

func isPodReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	cond := findPodCondition(pod, corev1.PodReady)
	return cond != nil && cond.Status == corev1.ConditionTrue
}

// GetResilienceSnapshot reports Deployment/StatefulSet replica placement,
// missing readiness probes, and active non-terminating Pod readiness for one namespace.
func (c *K8sClient) GetResilienceSnapshot(ctx context.Context, namespace string) (ResilienceSnapshot, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return ResilienceSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}

	var sources ResilienceSources

	deps, depSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.Deployment]{
		maxItems: resilienceMaxDeployments,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := c.unaryClientset.AppsV1().Deployments(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.Deployment) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return ResilienceSnapshot{}, err
	}
	sources.Deployments = depSrc

	stss, stsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.StatefulSet]{
		maxItems: resilienceMaxStatefulSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			list, err := c.unaryClientset.AppsV1().StatefulSets(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.StatefulSet) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return ResilienceSnapshot{}, err
	}
	sources.StatefulSets = stsSrc

	rss, rsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.ReplicaSet]{
		maxItems: resilienceMaxReplicaSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
			list, err := c.unaryClientset.AppsV1().ReplicaSets(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.ReplicaSet) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return ResilienceSnapshot{}, err
	}
	sources.ReplicaSets = rsSrc

	pods, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: resilienceMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return ResilienceSnapshot{}, err
	}
	sources.Pods = podSrc

	type ownerKey struct {
		kind string
		name string
		uid  string
	}
	rsByUID := make(map[string]*appsv1.ReplicaSet)
	if rsSrc == IncidentSourceOK {
		for i := range rss {
			if rss[i].UID != "" {
				rsByUID[rss[i].Namespace+"/"+string(rss[i].UID)] = &rss[i]
			}
		}
	}
	depByUID := make(map[string]*appsv1.Deployment)
	if depSrc == IncidentSourceOK {
		for i := range deps {
			if deps[i].UID != "" {
				depByUID[deps[i].Namespace+"/"+string(deps[i].UID)] = &deps[i]
			}
		}
	}
	stsByUID := make(map[string]*appsv1.StatefulSet)
	if stsSrc == IncidentSourceOK {
		for i := range stss {
			if stss[i].UID != "" {
				stsByUID[stss[i].Namespace+"/"+string(stss[i].UID)] = &stss[i]
			}
		}
	}

	podsByOwner := make(map[ownerKey][]ResiliencePod)
	if podSrc == IncidentSourceOK {
		for i := range pods {
			pod := &pods[i]
			if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
				continue
			}
			ctrl := incidentControllerRef(pod.OwnerReferences)
			if ctrl == nil {
				continue
			}
			var target ownerKey
			matched := false
			switch ctrl.Kind {
			case "ReplicaSet":
				if rs, ok := rsByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && rs.Name == ctrl.Name {
					if rsCtrl := incidentControllerRef(rs.OwnerReferences); rsCtrl != nil && rsCtrl.Kind == "Deployment" {
						if dep, ok := depByUID[pod.Namespace+"/"+string(rsCtrl.UID)]; ok && dep.Name == rsCtrl.Name {
							target = ownerKey{kind: "Deployment", name: dep.Name, uid: string(dep.UID)}
							matched = true
						}
					}
				}
			case "StatefulSet":
				if sts, ok := stsByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && sts.Name == ctrl.Name {
					target = ownerKey{kind: "StatefulSet", name: sts.Name, uid: string(sts.UID)}
					matched = true
				}
			}
			if !matched {
				continue
			}
			nodeName := ""
			if pod.Spec.NodeName != "" {
				nodeName = safeBudgetToken(pod.Spec.NodeName, validation.DNS1123SubdomainMaxLength)
			}
			podsByOwner[target] = append(podsByOwner[target], ResiliencePod{
				Name:     safeBudgetToken(pod.Name, validation.DNS1123SubdomainMaxLength),
				NodeName: nodeName,
				Ready:    isPodReady(pod),
			})
		}
		for k := range podsByOwner {
			slices.SortFunc(podsByOwner[k], func(a, b ResiliencePod) int {
				return strings.Compare(a.Name, b.Name)
			})
		}
	}

	items := make([]ResilienceItem, 0)
	if depSrc == IncidentSourceOK {
		for i := range deps {
			d := &deps[i]
			pList := podsByOwner[ownerKey{kind: "Deployment", name: d.Name, uid: string(d.UID)}]
			if pList == nil {
				pList = make([]ResiliencePod, 0)
			}
			items = append(items, ResilienceItem{
				Kind:             "Deployment",
				Name:             safeBudgetToken(d.Name, validation.DNS1123SubdomainMaxLength),
				Desired:          desiredReplicasOrDefault(d.Spec.Replicas),
				Ready:            d.Status.ReadyReplicas,
				MissingReadiness: collectMissingReadiness(&d.Spec.Template.Spec),
				Pods:             pList,
			})
		}
	}
	if stsSrc == IncidentSourceOK {
		for i := range stss {
			st := &stss[i]
			pList := podsByOwner[ownerKey{kind: "StatefulSet", name: st.Name, uid: string(st.UID)}]
			if pList == nil {
				pList = make([]ResiliencePod, 0)
			}
			items = append(items, ResilienceItem{
				Kind:             "StatefulSet",
				Name:             safeBudgetToken(st.Name, validation.DNS1123SubdomainMaxLength),
				Desired:          desiredReplicasOrDefault(st.Spec.Replicas),
				Ready:            st.Status.ReadyReplicas,
				MissingReadiness: collectMissingReadiness(&st.Spec.Template.Spec),
				Pods:             pList,
			})
		}
	}

	slices.SortFunc(items, func(a, b ResilienceItem) int {
		if cmp := strings.Compare(a.Kind, b.Kind); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	totalBytes := 0
	if err := addResilienceOutputBytes(&totalBytes, 256+estimateJSONStringBytes(namespace)); err != nil {
		return ResilienceSnapshot{}, err
	}
	for i := range items {
		it := &items[i]
		cost := 128 + estimateJSONStringBytes(it.Kind) + estimateJSONStringBytes(it.Name) + estimateStringSliceBytes(it.MissingReadiness)
		for _, p := range it.Pods {
			cost += 64 + estimateJSONStringBytes(p.Name) + estimateJSONStringBytes(p.NodeName)
		}
		if err := addResilienceOutputBytes(&totalBytes, cost); err != nil {
			return ResilienceSnapshot{}, err
		}
	}

	return ResilienceSnapshot{
		Namespace: namespace,
		AsOf:      resilienceNow().UTC().UnixMilli(),
		Sources:   sources,
		Items:     items,
	}, nil
}
