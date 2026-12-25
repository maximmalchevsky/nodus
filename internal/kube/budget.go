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

const (
	budgetMaxOutputBytes = 4 << 20 // 4 MiB hard cap on escaped JSON estimate
)

var (
	budgetMaxQuotas      = 500
	budgetMaxLimits      = 500
	budgetMaxPods        = 5000
	budgetMaxReplicaSets = 5000
	budgetNow            = time.Now
)

type BudgetSources struct {
	Quotas      IncidentSource `json:"quotas"`
	Limits      IncidentSource `json:"limits"`
	Pods        IncidentSource `json:"pods"`
	ReplicaSets IncidentSource `json:"replicaSets"`
}

type BudgetQuotaResource struct {
	Name      string `json:"name"`
	Used      string `json:"used"`
	Hard      string `json:"hard"`
	Remaining string `json:"remaining"`
}

type BudgetQuota struct {
	Name      string                `json:"name"`
	Scopes    []string              `json:"scopes"`
	Resources []BudgetQuotaResource `json:"resources"`
}

type BudgetLimit struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Resource       string `json:"resource"`
	Min            string `json:"min"`
	Max            string `json:"max"`
	DefaultRequest string `json:"defaultRequest"`
	DefaultLimit   string `json:"defaultLimit"`
	MaxRatio       string `json:"maxRatio"`
}

type BudgetWorkload struct {
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Pods          int    `json:"pods"`
	CPUMilli      int64  `json:"cpuMilli"`
	MemoryBytes   int64  `json:"memoryBytes"`
	MissingCPU    int    `json:"missingCPU"`
	MissingMemory int    `json:"missingMemory"`
}

type BudgetSnapshot struct {
	Namespace string           `json:"namespace"`
	AsOf      int64            `json:"asOf"`
	Sources   BudgetSources    `json:"sources"`
	Quotas    []BudgetQuota    `json:"quotas"`
	Limits    []BudgetLimit    `json:"limits"`
	Workloads []BudgetWorkload `json:"workloads"`
}

func addBudgetOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > budgetMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Budget output exceeds the size limit")
	}
	*total += delta
	return nil
}

func safeBudgetToken(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	return sanitizeCompactToken(raw, maxLen)
}

func formatBudgetScopes(q *corev1.ResourceQuota) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(q.Spec.Scopes))
	add := func(s string) {
		if s == "" {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, sc := range q.Spec.Scopes {
		add(safeBudgetToken(string(sc), 64))
	}
	if q.Spec.ScopeSelector != nil {
		for _, expr := range q.Spec.ScopeSelector.MatchExpressions {
			entry := safeBudgetToken(string(expr.ScopeName), 64) + " " + safeBudgetToken(string(expr.Operator), 32)
			if len(expr.Values) > 0 {
				vals := make([]string, 0, min(len(expr.Values), 4))
				for i := 0; i < len(expr.Values) && i < 4; i++ {
					vals = append(vals, safeBudgetToken(expr.Values[i], 64))
				}
				suffix := ""
				if len(expr.Values) > 4 {
					suffix = ",..."
				}
				entry += " [" + strings.Join(vals, ",") + suffix + "]"
			}
			add(entry)
		}
	}
	slices.Sort(out)
	return out
}

func projectBudgetQuotas(quotas []corev1.ResourceQuota) []BudgetQuota {
	sorted := make([]*corev1.ResourceQuota, len(quotas))
	for i := range quotas {
		sorted[i] = &quotas[i]
	}
	slices.SortFunc(sorted, func(a, b *corev1.ResourceQuota) int {
		return strings.Compare(a.Name, b.Name)
	})
	out := make([]BudgetQuota, 0, len(sorted))
	for _, q := range sorted {
		hardMap := q.Status.Hard
		if len(hardMap) == 0 {
			hardMap = q.Spec.Hard
		}
		usedMap := q.Status.Used
		nameSet := make(map[string]struct{}, len(hardMap)+len(usedMap))
		for k := range hardMap {
			name := string(k)
			if len(validation.IsQualifiedName(name)) == 0 {
				nameSet[name] = struct{}{}
			}
		}
		for k := range usedMap {
			name := string(k)
			if len(validation.IsQualifiedName(name)) == 0 {
				nameSet[name] = struct{}{}
			}
		}
		names := make([]string, 0, len(nameSet))
		for name := range nameSet {
			names = append(names, name)
		}
		slices.Sort(names)

		resources := make([]BudgetQuotaResource, 0, len(names))
		for _, name := range names {
			rn := corev1.ResourceName(name)
			hardQ, hasHard := hardMap[rn]
			usedQ, hasUsed := usedMap[rn]
			hardStr, usedStr, remStr := "", "", ""
			if hasHard {
				hardStr = safeBudgetToken(hardQ.String(), 64)
			}
			if hasUsed {
				usedStr = safeBudgetToken(usedQ.String(), 64)
			}
			if hasHard && hasUsed {
				rem := hardQ.DeepCopy()
				rem.Sub(usedQ)
				remStr = safeBudgetToken(rem.String(), 64)
			}
			resources = append(resources, BudgetQuotaResource{
				Name:      name,
				Used:      usedStr,
				Hard:      hardStr,
				Remaining: remStr,
			})
		}
		out = append(out, BudgetQuota{
			Name:      safeBudgetToken(q.Name, validation.DNS1123SubdomainMaxLength),
			Scopes:    formatBudgetScopes(q),
			Resources: resources,
		})
	}
	return out
}

func projectBudgetLimits(ranges []corev1.LimitRange) []BudgetLimit {
	out := make([]BudgetLimit, 0)
	for i := range ranges {
		lr := &ranges[i]
		lrName := safeBudgetToken(lr.Name, validation.DNS1123SubdomainMaxLength)
		for j := range lr.Spec.Limits {
			item := &lr.Spec.Limits[j]
			itemType := sanitizeReasonToken(string(item.Type))
			nameSet := make(map[string]struct{})
			for _, m := range []corev1.ResourceList{item.Min, item.Max, item.DefaultRequest, item.Default, item.MaxLimitRequestRatio} {
				for k := range m {
					name := string(k)
					if len(validation.IsQualifiedName(name)) == 0 {
						nameSet[name] = struct{}{}
					}
				}
			}
			names := make([]string, 0, len(nameSet))
			for name := range nameSet {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				rn := corev1.ResourceName(name)
				getStr := func(m corev1.ResourceList) string {
					if q, ok := m[rn]; ok {
						return safeBudgetToken(q.String(), 64)
					}
					return ""
				}
				out = append(out, BudgetLimit{
					Name:           lrName,
					Type:           itemType,
					Resource:       name,
					Min:            getStr(item.Min),
					Max:            getStr(item.Max),
					DefaultRequest: getStr(item.DefaultRequest),
					DefaultLimit:   getStr(item.Default),
					MaxRatio:       getStr(item.MaxLimitRequestRatio),
				})
			}
		}
	}
	slices.SortFunc(out, func(a, b BudgetLimit) int {
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Type, b.Type); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Resource, b.Resource)
	})
	return out
}

type budgetWorkloadKey struct {
	kind   string
	name   string
	uidKey string
}

func resolveBudgetWorkloadKey(pod *corev1.Pod, rsByUID map[string]*appsv1.ReplicaSet) budgetWorkloadKey {
	selfKey := func() budgetWorkloadKey {
		uk := "self:" + string(pod.UID)
		if pod.UID == "" {
			uk = "self:name:" + pod.Name
		}
		return budgetWorkloadKey{
			kind:   "Pod",
			name:   safeBudgetToken(pod.Name, validation.DNS1123SubdomainMaxLength),
			uidKey: uk,
		}
	}
	ctrl := incidentControllerRef(pod.OwnerReferences)
	if ctrl == nil {
		return selfKey()
	}
	if ctrl.Kind == "ReplicaSet" {
		if rs, ok := rsByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && rs.Name == ctrl.Name {
			if rsCtrl := incidentControllerRef(rs.OwnerReferences); rsCtrl != nil && rsCtrl.Kind == "Deployment" {
				if depName := sanitizeOwnerName(rsCtrl.Name); depName != "" {
					return budgetWorkloadKey{
						kind:   "Deployment",
						name:   depName,
						uidKey: "uid:" + string(rsCtrl.UID),
					}
				}
			}
			return budgetWorkloadKey{
				kind:   "ReplicaSet",
				name:   safeBudgetToken(rs.Name, validation.DNS1123SubdomainMaxLength),
				uidKey: "uid:" + string(rs.UID),
			}
		}
	}
	kind := sanitizeOwnerKind(ctrl.Kind)
	name := sanitizeOwnerName(ctrl.Name)
	if kind == "" || name == "" {
		return selfKey()
	}
	return budgetWorkloadKey{
		kind:   kind,
		name:   name,
		uidKey: "uid:" + string(ctrl.UID),
	}
}

// GetBudgetSnapshot collects ResourceQuotas, LimitRanges, and active Pod
// request rollups grouped by controller (resolving ReplicaSet -> Deployment by UID).
func (c *K8sClient) GetBudgetSnapshot(ctx context.Context, namespace string) (BudgetSnapshot, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return BudgetSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}

	var sources BudgetSources

	quotasRaw, quotaSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.ResourceQuota]{
		maxItems: budgetMaxQuotas,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.ResourceQuota, string, error) {
			list, err := c.unaryClientset.CoreV1().ResourceQuotas(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.ResourceQuota) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return BudgetSnapshot{}, err
	}
	sources.Quotas = quotaSrc

	limitsRaw, limitSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.LimitRange]{
		maxItems: budgetMaxLimits,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.LimitRange, string, error) {
			list, err := c.unaryClientset.CoreV1().LimitRanges(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.LimitRange) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return BudgetSnapshot{}, err
	}
	sources.Limits = limitSrc

	podsRaw, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: budgetMaxPods,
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
		return BudgetSnapshot{}, err
	}
	sources.Pods = podSrc

	rsRaw, rsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.ReplicaSet]{
		maxItems: budgetMaxReplicaSets,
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
		return BudgetSnapshot{}, err
	}
	sources.ReplicaSets = rsSrc

	totalBytes := 0
	if err := addBudgetOutputBytes(&totalBytes, 256+estimateJSONStringBytes(namespace)); err != nil {
		return BudgetSnapshot{}, err
	}

	quotas := make([]BudgetQuota, 0)
	if quotaSrc == IncidentSourceOK {
		quotas = projectBudgetQuotas(quotasRaw)
		for i := range quotas {
			q := &quotas[i]
			cost := 64 + estimateJSONStringBytes(q.Name) + estimateStringSliceBytes(q.Scopes)
			for _, r := range q.Resources {
				cost += 64 + estimateJSONStringBytes(r.Name) + estimateJSONStringBytes(r.Used) + estimateJSONStringBytes(r.Hard) + estimateJSONStringBytes(r.Remaining)
			}
			if err := addBudgetOutputBytes(&totalBytes, cost); err != nil {
				return BudgetSnapshot{}, err
			}
		}
	}

	limits := make([]BudgetLimit, 0)
	if limitSrc == IncidentSourceOK {
		limits = projectBudgetLimits(limitsRaw)
		for i := range limits {
			l := &limits[i]
			cost := 128 +
				estimateJSONStringBytes(l.Name) +
				estimateJSONStringBytes(l.Type) +
				estimateJSONStringBytes(l.Resource) +
				estimateJSONStringBytes(l.Min) +
				estimateJSONStringBytes(l.Max) +
				estimateJSONStringBytes(l.DefaultRequest) +
				estimateJSONStringBytes(l.DefaultLimit) +
				estimateJSONStringBytes(l.MaxRatio)
			if err := addBudgetOutputBytes(&totalBytes, cost); err != nil {
				return BudgetSnapshot{}, err
			}
		}
	}

	workloads := make([]BudgetWorkload, 0)
	if podSrc == IncidentSourceOK {
		rsByUID := make(map[string]*appsv1.ReplicaSet)
		if rsSrc == IncidentSourceOK {
			for i := range rsRaw {
				rs := &rsRaw[i]
				if rs.UID != "" {
					rsByUID[rs.Namespace+"/"+string(rs.UID)] = rs
				}
			}
		}
		groups := make(map[budgetWorkloadKey]*budgetAcc)
		for i := range podsRaw {
			pod := &podsRaw[i]
			if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
				continue
			}
			key := resolveBudgetWorkloadKey(pod, rsByUID)
			acc := groups[key]
			if acc == nil {
				acc = &budgetAcc{}
				groups[key] = acc
			}
			acc.add(computePodBudget(pod))
		}
		keys := make([]budgetWorkloadKey, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b budgetWorkloadKey) int {
			if cmp := strings.Compare(a.kind, b.kind); cmp != 0 {
				return cmp
			}
			if cmp := strings.Compare(a.name, b.name); cmp != 0 {
				return cmp
			}
			return strings.Compare(a.uidKey, b.uidKey)
		})
		workloads = make([]BudgetWorkload, 0, len(keys))
		for _, k := range keys {
			acc := groups[k]
			w := BudgetWorkload{
				Kind:          k.kind,
				Name:          k.name,
				Pods:          acc.pods,
				CPUMilli:      acc.cpuReq.MilliValue(),
				MemoryBytes:   acc.memReq.Value(),
				MissingCPU:    acc.missingCPUReq,
				MissingMemory: acc.missingMemReq,
			}
			cost := 160 + estimateJSONStringBytes(w.Kind) + estimateJSONStringBytes(w.Name)
			if err := addBudgetOutputBytes(&totalBytes, cost); err != nil {
				return BudgetSnapshot{}, err
			}
			workloads = append(workloads, w)
		}
	}

	return BudgetSnapshot{
		Namespace: namespace,
		AsOf:      budgetNow().UTC().UnixMilli(),
		Sources:   sources,
		Quotas:    quotas,
		Limits:    limits,
		Workloads: workloads,
	}, nil
}
