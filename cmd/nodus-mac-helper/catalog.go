package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"nodus/internal/kube"
)

type CatalogItem struct {
	UID       string              `json:"uid"`
	Name      string              `json:"name"`
	Namespace string              `json:"namespace"`
	CreatedAt int64               `json:"createdAt"`
	Fields    map[string]string   `json:"fields"`
	Lists     map[string][]string `json:"lists"`
}

type CatalogResponse struct {
	Items     []CatalogItem `json:"items"`
	Truncated bool          `json:"truncated"`
}

func isCatalogAction(action string) bool {
	switch action {
	case "namespaceList",
		"replicaSets",
		"statefulSets",
		"daemonSets",
		"jobs",
		"cronJobs",
		"networkPolicies",
		"configMaps",
		"secrets",
		"persistentVolumeClaims",
		"persistentVolumes":
		return true
	default:
		return false
	}
}

func handleCatalog(ctx context.Context, parsed *kube.ParsedConfig, req Request) (any, bool) {
	if !isCatalogAction(req.Action) {
		return nil, false
	}

	clusterScoped := req.Action == "namespaceList" || req.Action == "persistentVolumes"
	if clusterScoped {
		if req.Namespace != "" {
			return ErrorResponse{Error: errInvalidRequest}, true
		}
	} else if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}, true
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}, true
	}

	var items []CatalogItem
	var truncated bool

	switch req.Action {
	case "namespaceList":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Namespace, string, error) {
			l, err := client.Clientset().CoreV1().Namespaces().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapNamespaceItem)
	case "replicaSets":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
			l, err := client.Clientset().AppsV1().ReplicaSets(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapReplicaSetItem)
	case "statefulSets":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			l, err := client.Clientset().AppsV1().StatefulSets(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapStatefulSetItem)
	case "daemonSets":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
			l, err := client.Clientset().AppsV1().DaemonSets(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapDaemonSetItem)
	case "jobs":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
			l, err := client.Clientset().BatchV1().Jobs(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapJobItem)
	case "cronJobs":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.CronJob, string, error) {
			l, err := client.Clientset().BatchV1().CronJobs(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapCronJobItem)
	case "networkPolicies":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]networkingv1.NetworkPolicy, string, error) {
			l, err := client.Clientset().NetworkingV1().NetworkPolicies(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapNetworkPolicyItem)
	case "configMaps":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.ConfigMap, string, error) {
			l, err := client.Clientset().CoreV1().ConfigMaps(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapConfigMapItem)
	case "secrets":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Secret, string, error) {
			l, err := client.Clientset().CoreV1().Secrets(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapSecretItem)
	case "persistentVolumeClaims":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolumeClaim, string, error) {
			l, err := client.Clientset().CoreV1().PersistentVolumeClaims(req.Namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapPVCItem)
	case "persistentVolumes":
		items, truncated, errCode = fetchCatalog(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolume, string, error) {
			l, err := client.Clientset().CoreV1().PersistentVolumes().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		}, mapPVItem)
	}

	if errCode != "" {
		return ErrorResponse{Error: errCode}, true
	}
	return CatalogResponse{Items: items, Truncated: truncated}, true
}

func fetchCatalog[T any](
	ctx context.Context,
	fetch func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error),
	mapItem func(*T) CatalogItem,
) ([]CatalogItem, bool, string) {
	return listBounded(ctx, fetch, mapItem)
}

func newCatalogItem(meta metav1.ObjectMeta) CatalogItem {
	var createdAt int64
	if !meta.CreationTimestamp.IsZero() {
		createdAt = meta.CreationTimestamp.Unix()
	}
	return CatalogItem{
		UID:       string(meta.UID),
		Name:      meta.Name,
		Namespace: meta.Namespace,
		CreatedAt: createdAt,
		Fields:    make(map[string]string),
		Lists:     make(map[string][]string),
	}
}

func setIfNotEmpty(fields map[string]string, key, value string) {
	if value != "" {
		fields[key] = value
	}
}

func containerImages(containers []corev1.Container) []string {
	seen := make(map[string]struct{})
	images := make([]string, 0, len(containers))
	for i := range containers {
		images = appendUnique(images, seen, containers[i].Image)
	}
	return images
}

func sortedMapKeys[V any](seen map[string]struct{}, maps ...map[string]V) {
	for _, m := range maps {
		for k := range m {
			if k != "" {
				seen[k] = struct{}{}
			}
		}
	}
}

func keysSlice(seen map[string]struct{}) []string {
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func formatAccessModes(modes []corev1.PersistentVolumeAccessMode) string {
	if len(modes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(modes))
	for _, m := range modes {
		if m != "" {
			parts = append(parts, string(m))
		}
	}
	return strings.Join(parts, ", ")
}

func mapNamespaceItem(ns *corev1.Namespace) CatalogItem {
	item := newCatalogItem(ns.ObjectMeta)
	status := string(ns.Status.Phase)
	if status == "" {
		status = string(corev1.NamespaceActive)
	}
	item.Fields["status"] = status
	return item
}

func mapReplicaSetItem(rs *appsv1.ReplicaSet) CatalogItem {
	item := newCatalogItem(rs.ObjectMeta)
	desired := int32(0)
	if rs.Spec.Replicas != nil {
		desired = *rs.Spec.Replicas
	}
	item.Fields["desired"] = strconv.Itoa(int(desired))
	item.Fields["current"] = strconv.Itoa(int(rs.Status.Replicas))
	item.Fields["ready"] = strconv.Itoa(int(rs.Status.ReadyReplicas))
	item.Lists["images"] = containerImages(rs.Spec.Template.Spec.Containers)
	return item
}

func mapStatefulSetItem(ss *appsv1.StatefulSet) CatalogItem {
	item := newCatalogItem(ss.ObjectMeta)
	desired := int32(1)
	if ss.Spec.Replicas != nil {
		desired = *ss.Spec.Replicas
	}
	item.Fields["desired"] = strconv.Itoa(int(desired))
	item.Fields["current"] = strconv.Itoa(int(ss.Status.Replicas))
	item.Fields["ready"] = strconv.Itoa(int(ss.Status.ReadyReplicas))
	item.Fields["updated"] = strconv.Itoa(int(ss.Status.UpdatedReplicas))
	item.Lists["images"] = containerImages(ss.Spec.Template.Spec.Containers)
	return item
}

func mapDaemonSetItem(ds *appsv1.DaemonSet) CatalogItem {
	item := newCatalogItem(ds.ObjectMeta)
	item.Fields["desired"] = strconv.Itoa(int(ds.Status.DesiredNumberScheduled))
	item.Fields["current"] = strconv.Itoa(int(ds.Status.CurrentNumberScheduled))
	item.Fields["ready"] = strconv.Itoa(int(ds.Status.NumberReady))
	item.Fields["updated"] = strconv.Itoa(int(ds.Status.UpdatedNumberScheduled))
	item.Fields["available"] = strconv.Itoa(int(ds.Status.NumberAvailable))
	item.Lists["images"] = containerImages(ds.Spec.Template.Spec.Containers)
	return item
}

func mapJobItem(job *batchv1.Job) CatalogItem {
	item := newCatalogItem(job.ObjectMeta)
	desired := int32(1)
	if job.Spec.Completions != nil {
		desired = *job.Spec.Completions
	}
	item.Fields["completions"] = fmt.Sprintf("%d/%d", job.Status.Succeeded, desired)
	if job.Status.StartTime != nil && !job.Status.StartTime.IsZero() &&
		job.Status.CompletionTime != nil && !job.Status.CompletionTime.IsZero() {
		sec := int64(job.Status.CompletionTime.Sub(job.Status.StartTime.Time).Seconds())
		if sec < 0 {
			sec = 0
		}
		item.Fields["duration"] = strconv.FormatInt(sec, 10)
	}
	item.Fields["active"] = strconv.Itoa(int(job.Status.Active))
	item.Fields["failed"] = strconv.Itoa(int(job.Status.Failed))
	item.Fields["status"] = jobStatus(job, desired)
	item.Lists["images"] = containerImages(job.Spec.Template.Spec.Containers)
	return item
}

func jobStatus(job *batchv1.Job, desired int32) string {
	suspended := job.Spec.Suspend != nil && *job.Spec.Suspend
	for i := range job.Status.Conditions {
		c := &job.Status.Conditions[i]
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobSuspended:
			return "Suspended"
		case batchv1.JobComplete:
			return "Complete"
		case batchv1.JobFailed:
			return "Failed"
		}
	}
	if suspended {
		return "Suspended"
	}
	if job.Status.Active > 0 {
		return "Running"
	}
	if desired > 0 && job.Status.Succeeded >= desired {
		return "Complete"
	}
	if job.Status.Failed > 0 {
		return "Failed"
	}
	return "Pending"
}

func mapCronJobItem(cj *batchv1.CronJob) CatalogItem {
	item := newCatalogItem(cj.ObjectMeta)
	setIfNotEmpty(item.Fields, "schedule", cj.Spec.Schedule)
	item.Fields["suspend"] = strconv.FormatBool(cj.Spec.Suspend != nil && *cj.Spec.Suspend)
	item.Fields["active"] = strconv.Itoa(len(cj.Status.Active))
	if cj.Status.LastScheduleTime != nil && !cj.Status.LastScheduleTime.IsZero() {
		item.Fields["lastSchedule"] = strconv.FormatInt(cj.Status.LastScheduleTime.Unix(), 10)
	}
	if cj.Spec.TimeZone != nil {
		setIfNotEmpty(item.Fields, "timeZone", *cj.Spec.TimeZone)
	}
	item.Lists["images"] = containerImages(cj.Spec.JobTemplate.Spec.Template.Spec.Containers)
	return item
}

func mapNetworkPolicyItem(np *networkingv1.NetworkPolicy) CatalogItem {
	item := newCatalogItem(np.ObjectMeta)
	item.Fields["podSelector"] = formatLabelSelector(np.Spec.PodSelector)
	item.Fields["ingressRules"] = strconv.Itoa(len(np.Spec.Ingress))
	item.Fields["egressRules"] = strconv.Itoa(len(np.Spec.Egress))

	policyTypes := make([]string, 0, len(np.Spec.PolicyTypes))
	for _, pt := range np.Spec.PolicyTypes {
		if pt != "" {
			policyTypes = append(policyTypes, string(pt))
		}
	}
	item.Lists["policyTypes"] = policyTypes
	return item
}

func formatLabelSelector(sel metav1.LabelSelector) string {
	parts := make([]string, 0, len(sel.MatchLabels)+len(sel.MatchExpressions))
	if len(sel.MatchLabels) > 0 {
		keys := make([]string, 0, len(sel.MatchLabels))
		for k := range sel.MatchLabels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%s", k, sel.MatchLabels[k]))
		}
	}
	if len(sel.MatchExpressions) > 0 {
		exprs := make([]string, 0, len(sel.MatchExpressions))
		for _, expr := range sel.MatchExpressions {
			if expr.Operator == metav1.LabelSelectorOpIn || expr.Operator == metav1.LabelSelectorOpNotIn {
				vals := append([]string(nil), expr.Values...)
				sort.Strings(vals)
				exprs = append(exprs, fmt.Sprintf("%s %s (%s)", expr.Key, expr.Operator, strings.Join(vals, ",")))
			} else {
				exprs = append(exprs, fmt.Sprintf("%s %s", expr.Key, expr.Operator))
			}
		}
		sort.Strings(exprs)
		parts = append(parts, exprs...)
	}
	if len(parts) == 0 {
		return "<all>"
	}
	return strings.Join(parts, ", ")
}

func mapConfigMapItem(cm *corev1.ConfigMap) CatalogItem {
	// Never expose ConfigMap data or binaryData values — key names only.
	item := newCatalogItem(cm.ObjectMeta)
	seen := make(map[string]struct{}, len(cm.Data)+len(cm.BinaryData))
	sortedMapKeys(seen, cm.Data)
	sortedMapKeys(seen, cm.BinaryData)
	keys := keysSlice(seen)
	item.Fields["dataCount"] = strconv.Itoa(len(keys))
	item.Fields["immutable"] = strconv.FormatBool(cm.Immutable != nil && *cm.Immutable)
	item.Lists["dataKeys"] = keys
	return item
}

func mapSecretItem(sec *corev1.Secret) CatalogItem {
	// Never expose Secret data or stringData values — type, key names, and immutability only.
	item := newCatalogItem(sec.ObjectMeta)
	seen := make(map[string]struct{}, len(sec.Data)+len(sec.StringData))
	sortedMapKeys(seen, sec.Data)
	sortedMapKeys(seen, sec.StringData)
	keys := keysSlice(seen)
	secType := string(sec.Type)
	if secType == "" {
		secType = string(corev1.SecretTypeOpaque)
	}
	item.Fields["type"] = secType
	item.Fields["dataCount"] = strconv.Itoa(len(keys))
	item.Fields["immutable"] = strconv.FormatBool(sec.Immutable != nil && *sec.Immutable)
	item.Lists["dataKeys"] = keys
	return item
}

func mapPVCItem(pvc *corev1.PersistentVolumeClaim) CatalogItem {
	item := newCatalogItem(pvc.ObjectMeta)
	status := string(pvc.Status.Phase)
	if status == "" {
		status = string(corev1.ClaimPending)
	}
	item.Fields["status"] = status
	setIfNotEmpty(item.Fields, "volume", pvc.Spec.VolumeName)
	if q := pvc.Status.Capacity.Storage(); q != nil && !q.IsZero() {
		item.Fields["capacity"] = q.String()
	} else if q := pvc.Spec.Resources.Requests.Storage(); q != nil && !q.IsZero() {
		item.Fields["capacity"] = q.String()
	}
	setIfNotEmpty(item.Fields, "accessModes", formatAccessModes(pvc.Spec.AccessModes))
	if pvc.Spec.StorageClassName != nil {
		setIfNotEmpty(item.Fields, "storageClass", *pvc.Spec.StorageClassName)
	}
	return item
}

func mapPVItem(pv *corev1.PersistentVolume) CatalogItem {
	// Never expose hostPath, CSI secrets, or raw volume source attributes.
	item := newCatalogItem(pv.ObjectMeta)
	status := string(pv.Status.Phase)
	if status == "" {
		status = string(corev1.VolumeAvailable)
	}
	item.Fields["status"] = status
	if q := pv.Spec.Capacity.Storage(); q != nil && !q.IsZero() {
		item.Fields["capacity"] = q.String()
	}
	setIfNotEmpty(item.Fields, "accessModes", formatAccessModes(pv.Spec.AccessModes))
	setIfNotEmpty(item.Fields, "reclaimPolicy", string(pv.Spec.PersistentVolumeReclaimPolicy))
	if pv.Spec.ClaimRef != nil {
		claim := pv.Spec.ClaimRef.Name
		if pv.Spec.ClaimRef.Namespace != "" && claim != "" {
			claim = pv.Spec.ClaimRef.Namespace + "/" + claim
		}
		setIfNotEmpty(item.Fields, "claim", claim)
	}
	setIfNotEmpty(item.Fields, "storageClass", pv.Spec.StorageClassName)
	return item
}
