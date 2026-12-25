package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	UsageKindConfigMaps = "configmaps"
	UsageKindSecrets    = "secrets"
	UsageKindPVCs       = "persistentvolumeclaims"

	usageMaxOutputBytes = 4 << 20 // 4 MiB hard cap on escaped JSON estimate
)

var (
	usageMaxPods         = 5000
	usageMaxDeployments  = 2000
	usageMaxReplicaSets  = 5000
	usageMaxStatefulSets = 2000
	usageMaxDaemonSets   = 2000
	usageMaxJobs         = 2000
	usageMaxCronJobs     = 2000
	usageNow             = time.Now
)

type UsageSources struct {
	Pods         IncidentSource `json:"pods"`
	Deployments  IncidentSource `json:"deployments"`
	ReplicaSets  IncidentSource `json:"replicasets"`
	StatefulSets IncidentSource `json:"statefulsets"`
	DaemonSets   IncidentSource `json:"daemonsets"`
	Jobs         IncidentSource `json:"jobs"`
	CronJobs     IncidentSource `json:"cronjobs"`
}

type UsageEntry struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Locations []string `json:"locations"`
}

type UsageSnapshot struct {
	Namespace string       `json:"namespace"`
	AsOf      int64        `json:"asOf"`
	Kind      string       `json:"kind"`
	Name      string       `json:"name"`
	Sources   UsageSources `json:"sources"`
	Usages    []UsageEntry `json:"usages"`
}

func isAllowedUsageKind(kind string) bool {
	return kind == UsageKindConfigMaps || kind == UsageKindSecrets || kind == UsageKindPVCs
}

func addUsageOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > usageMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Usage output exceeds the size limit")
	}
	*total += delta
	return nil
}

func findPodSpecUsages(spec *corev1.PodSpec, targetKind, targetName string) []string {
	if spec == nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(loc string) {
		if _, dup := seen[loc]; dup {
			return
		}
		seen[loc] = struct{}{}
		out = append(out, loc)
	}

	inspectContainerEnv := func(prefix, ctrName string, env []corev1.EnvVar, envFrom []corev1.EnvFromSource) {
		if targetKind == UsageKindPVCs {
			return
		}
		safeCtr := sanitizeCompactToken(ctrName, 64)
		for i := range env {
			vf := env[i].ValueFrom
			if vf == nil {
				continue
			}
			var matched bool
			switch targetKind {
			case UsageKindConfigMaps:
				matched = vf.ConfigMapKeyRef != nil && vf.ConfigMapKeyRef.Name == targetName
			case UsageKindSecrets:
				matched = vf.SecretKeyRef != nil && vf.SecretKeyRef.Name == targetName
			}
			if matched {
				add(prefix + safeCtr + ".env." + sanitizeCompactToken(env[i].Name, 64))
			}
		}
		for i := range envFrom {
			ef := &envFrom[i]
			var matched bool
			switch targetKind {
			case UsageKindConfigMaps:
				matched = ef.ConfigMapRef != nil && ef.ConfigMapRef.Name == targetName
			case UsageKindSecrets:
				matched = ef.SecretRef != nil && ef.SecretRef.Name == targetName
			}
			if matched {
				add(prefix + safeCtr + ".envFrom")
			}
		}
	}

	for i := range spec.InitContainers {
		c := &spec.InitContainers[i]
		inspectContainerEnv("init:", c.Name, c.Env, c.EnvFrom)
	}
	for i := range spec.Containers {
		c := &spec.Containers[i]
		inspectContainerEnv("", c.Name, c.Env, c.EnvFrom)
	}
	for i := range spec.EphemeralContainers {
		c := &spec.EphemeralContainers[i]
		inspectContainerEnv("ephemeral:", c.Name, c.Env, c.EnvFrom)
	}

	if targetKind == UsageKindSecrets {
		for i := range spec.ImagePullSecrets {
			if spec.ImagePullSecrets[i].Name == targetName {
				add("imagePullSecrets")
				break
			}
		}
	}

	for i := range spec.Volumes {
		vol := &spec.Volumes[i]
		safeVol := sanitizeCompactToken(vol.Name, 64)
		switch targetKind {
		case UsageKindConfigMaps:
			if vol.ConfigMap != nil && vol.ConfigMap.Name == targetName {
				add("volume." + safeVol)
			}
			if vol.Projected != nil {
				for j := range vol.Projected.Sources {
					if vol.Projected.Sources[j].ConfigMap != nil && vol.Projected.Sources[j].ConfigMap.Name == targetName {
						add("projected." + safeVol)
					}
				}
			}
		case UsageKindSecrets:
			if vol.Secret != nil && vol.Secret.SecretName == targetName {
				add("volume." + safeVol)
			}
			if vol.Projected != nil {
				for j := range vol.Projected.Sources {
					if vol.Projected.Sources[j].Secret != nil && vol.Projected.Sources[j].Secret.Name == targetName {
						add("projected." + safeVol)
					}
				}
			}
		case UsageKindPVCs:
			if vol.PersistentVolumeClaim != nil && vol.PersistentVolumeClaim.ClaimName == targetName {
				add("volume." + safeVol)
			}
		}
	}

	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}

// GetUsageSnapshot scans PodSpecs across Pods, Deployments, ReplicaSets,
// StatefulSets, DaemonSets, Jobs, and CronJobs in a single namespace for
// references to targetKind/targetName without ever fetching the target object.
func (c *K8sClient) GetUsageSnapshot(ctx context.Context, namespace, targetKind, targetName string) (UsageSnapshot, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 || !isAllowedUsageKind(targetKind) || len(validation.IsDNS1123Subdomain(targetName)) != 0 {
		return UsageSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Valid namespace, kind, and target name are required")
	}

	var sources UsageSources
	usages := make([]UsageEntry, 0)
	totalBytes := 0
	if err := addUsageOutputBytes(&totalBytes, 256+estimateJSONStringBytes(namespace)+estimateJSONStringBytes(targetKind)+estimateJSONStringBytes(targetName)); err != nil {
		return UsageSnapshot{}, err
	}

	appendEntry := func(kind, name string, locs []string) error {
		if len(locs) == 0 {
			return nil
		}
		entry := UsageEntry{
			Kind:      kind,
			Name:      sanitizeCompactToken(name, validation.DNS1123SubdomainMaxLength),
			Locations: locs,
		}
		cost := 64 + estimateJSONStringBytes(entry.Kind) + estimateJSONStringBytes(entry.Name) + estimateStringSliceBytes(entry.Locations)
		if err := addUsageOutputBytes(&totalBytes, cost); err != nil {
			return err
		}
		usages = append(usages, entry)
		return nil
	}

	pods, src, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: usageMaxPods,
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
		return UsageSnapshot{}, err
	}
	sources.Pods = src
	if src == IncidentSourceOK {
		for i := range pods {
			if err := appendEntry("pods", pods[i].Name, findPodSpecUsages(&pods[i].Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	deps, src, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.Deployment]{
		maxItems: usageMaxDeployments,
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
		return UsageSnapshot{}, err
	}
	sources.Deployments = src
	if src == IncidentSourceOK {
		for i := range deps {
			if err := appendEntry("deployments", deps[i].Name, findPodSpecUsages(&deps[i].Spec.Template.Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	rss, src, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.ReplicaSet]{
		maxItems: usageMaxReplicaSets,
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
		return UsageSnapshot{}, err
	}
	sources.ReplicaSets = src
	if src == IncidentSourceOK {
		for i := range rss {
			if err := appendEntry("replicasets", rss[i].Name, findPodSpecUsages(&rss[i].Spec.Template.Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	stss, src, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.StatefulSet]{
		maxItems: usageMaxStatefulSets,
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
		return UsageSnapshot{}, err
	}
	sources.StatefulSets = src
	if src == IncidentSourceOK {
		for i := range stss {
			if err := appendEntry("statefulsets", stss[i].Name, findPodSpecUsages(&stss[i].Spec.Template.Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	dss, src, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.DaemonSet]{
		maxItems: usageMaxDaemonSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
			list, err := c.unaryClientset.AppsV1().DaemonSets(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.DaemonSet) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return UsageSnapshot{}, err
	}
	sources.DaemonSets = src
	if src == IncidentSourceOK {
		for i := range dss {
			if err := appendEntry("daemonsets", dss[i].Name, findPodSpecUsages(&dss[i].Spec.Template.Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	jobs, src, err := listIncidentSource(ctx, incidentSourceAdapter[batchv1.Job]{
		maxItems: usageMaxJobs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
			list, err := c.unaryClientset.BatchV1().Jobs(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *batchv1.Job) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return UsageSnapshot{}, err
	}
	sources.Jobs = src
	if src == IncidentSourceOK {
		for i := range jobs {
			if err := appendEntry("jobs", jobs[i].Name, findPodSpecUsages(&jobs[i].Spec.Template.Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	cjs, src, err := listIncidentSource(ctx, incidentSourceAdapter[batchv1.CronJob]{
		maxItems: usageMaxCronJobs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.CronJob, string, error) {
			list, err := c.unaryClientset.BatchV1().CronJobs(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *batchv1.CronJob) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return UsageSnapshot{}, err
	}
	sources.CronJobs = src
	if src == IncidentSourceOK {
		for i := range cjs {
			if err := appendEntry("cronjobs", cjs[i].Name, findPodSpecUsages(&cjs[i].Spec.JobTemplate.Spec.Template.Spec, targetKind, targetName)); err != nil {
				return UsageSnapshot{}, err
			}
		}
	}

	slices.SortFunc(usages, func(a, b UsageEntry) int {
		if cmp := strings.Compare(a.Kind, b.Kind); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	return UsageSnapshot{
		Namespace: namespace,
		AsOf:      usageNow().UTC().UnixMilli(),
		Kind:      targetKind,
		Name:      targetName,
		Sources:   sources,
		Usages:    usages,
	}, nil
}
