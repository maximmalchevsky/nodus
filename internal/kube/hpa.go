package kube

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	hpaMaxOutputBytes = 4 << 20 // 4 MiB hard cap on escaped JSON estimate
)

var (
	hpaMaxItems = 2000
	hpaNow      = time.Now
)

type HPASources struct {
	HPAs IncidentSource `json:"hpas"`
}

type HPAMetric struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	Container string `json:"container"`
	Unit      string `json:"unit"`
	Current   string `json:"current"`
	Target    string `json:"target"`
}

type HPACondition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type HPAItem struct {
	Name        string         `json:"name"`
	TargetKind  string         `json:"targetKind"`
	TargetName  string         `json:"targetName"`
	Min         int32          `json:"min"`
	Max         int32          `json:"max"`
	Current     int32          `json:"current"`
	Desired     int32          `json:"desired"`
	LastScaleAt int64          `json:"lastScaleAt"`
	Metrics     []HPAMetric    `json:"metrics"`
	Conditions  []HPACondition `json:"conditions"`
}

type HPASnapshot struct {
	Namespace string     `json:"namespace"`
	AsOf      int64      `json:"asOf"`
	Sources   HPASources `json:"sources"`
	Items     []HPAItem  `json:"items"`
}

func addHPAOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > hpaMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "HPA output exceeds the size limit")
	}
	*total += delta
	return nil
}

// canonicalSelectorKey builds an internal match-only string for LabelSelectors
// so metrics with identical names and different selectors never mismatch.
// It is never emitted in API responses.
func canonicalSelectorKey(sel *metav1.LabelSelector) string {
	if sel == nil {
		return ""
	}
	var b strings.Builder
	if len(sel.MatchLabels) > 0 {
		keys := make([]string, 0, len(sel.MatchLabels))
		for k := range sel.MatchLabels {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			b.WriteString("L:")
			b.WriteString(strconv.Itoa(len(k)))
			b.WriteByte(':')
			b.WriteString(k)
			b.WriteByte('=')
			v := sel.MatchLabels[k]
			b.WriteString(strconv.Itoa(len(v)))
			b.WriteByte(':')
			b.WriteString(v)
			b.WriteByte(';')
		}
	}
	if len(sel.MatchExpressions) > 0 {
		exprs := make([]string, 0, len(sel.MatchExpressions))
		for _, ex := range sel.MatchExpressions {
			vals := slices.Clone(ex.Values)
			slices.Sort(vals)
			exprs = append(exprs, ex.Key+"|"+string(ex.Operator)+"|"+strings.Join(vals, ","))
		}
		slices.Sort(exprs)
		b.WriteString("E:")
		b.WriteString(strings.Join(exprs, ";"))
	}
	return b.String()
}

type hpaMetricKey struct {
	metricType     string
	name           string
	container      string
	describedAPIV  string
	describedKind  string
	describedName  string
	selectorDigest string
}

func hpaMetricSpecKey(m *autoscalingv2.MetricSpec) (hpaMetricKey, bool) {
	switch m.Type {
	case autoscalingv2.ResourceMetricSourceType:
		if m.Resource == nil {
			return hpaMetricKey{}, false
		}
		return hpaMetricKey{metricType: string(m.Type), name: string(m.Resource.Name)}, true
	case autoscalingv2.ContainerResourceMetricSourceType:
		if m.ContainerResource == nil {
			return hpaMetricKey{}, false
		}
		return hpaMetricKey{
			metricType: string(m.Type),
			name:       string(m.ContainerResource.Name),
			container:  m.ContainerResource.Container,
		}, true
	case autoscalingv2.PodsMetricSourceType:
		if m.Pods == nil {
			return hpaMetricKey{}, false
		}
		return hpaMetricKey{
			metricType:     string(m.Type),
			name:           m.Pods.Metric.Name,
			selectorDigest: canonicalSelectorKey(m.Pods.Metric.Selector),
		}, true
	case autoscalingv2.ObjectMetricSourceType:
		if m.Object == nil {
			return hpaMetricKey{}, false
		}
		return hpaMetricKey{
			metricType:     string(m.Type),
			name:           m.Object.Metric.Name,
			describedAPIV:  m.Object.DescribedObject.APIVersion,
			describedKind:  m.Object.DescribedObject.Kind,
			describedName:  m.Object.DescribedObject.Name,
			selectorDigest: canonicalSelectorKey(m.Object.Metric.Selector),
		}, true
	case autoscalingv2.ExternalMetricSourceType:
		if m.External == nil {
			return hpaMetricKey{}, false
		}
		return hpaMetricKey{
			metricType:     string(m.Type),
			name:           m.External.Metric.Name,
			selectorDigest: canonicalSelectorKey(m.External.Metric.Selector),
		}, true
	default:
		return hpaMetricKey{}, false
	}
}

func hpaMetricStatusKey(m *autoscalingv2.MetricStatus) (hpaMetricKey, *autoscalingv2.MetricValueStatus, bool) {
	switch m.Type {
	case autoscalingv2.ResourceMetricSourceType:
		if m.Resource == nil {
			return hpaMetricKey{}, nil, false
		}
		return hpaMetricKey{metricType: string(m.Type), name: string(m.Resource.Name)}, &m.Resource.Current, true
	case autoscalingv2.ContainerResourceMetricSourceType:
		if m.ContainerResource == nil {
			return hpaMetricKey{}, nil, false
		}
		return hpaMetricKey{
			metricType: string(m.Type),
			name:       string(m.ContainerResource.Name),
			container:  m.ContainerResource.Container,
		}, &m.ContainerResource.Current, true
	case autoscalingv2.PodsMetricSourceType:
		if m.Pods == nil {
			return hpaMetricKey{}, nil, false
		}
		return hpaMetricKey{
			metricType:     string(m.Type),
			name:           m.Pods.Metric.Name,
			selectorDigest: canonicalSelectorKey(m.Pods.Metric.Selector),
		}, &m.Pods.Current, true
	case autoscalingv2.ObjectMetricSourceType:
		if m.Object == nil {
			return hpaMetricKey{}, nil, false
		}
		return hpaMetricKey{
			metricType:     string(m.Type),
			name:           m.Object.Metric.Name,
			describedAPIV:  m.Object.DescribedObject.APIVersion,
			describedKind:  m.Object.DescribedObject.Kind,
			describedName:  m.Object.DescribedObject.Name,
			selectorDigest: canonicalSelectorKey(m.Object.Metric.Selector),
		}, &m.Object.Current, true
	case autoscalingv2.ExternalMetricSourceType:
		if m.External == nil {
			return hpaMetricKey{}, nil, false
		}
		return hpaMetricKey{
			metricType:     string(m.Type),
			name:           m.External.Metric.Name,
			selectorDigest: canonicalSelectorKey(m.External.Metric.Selector),
		}, &m.External.Current, true
	default:
		return hpaMetricKey{}, nil, false
	}
}

func hpaMetricTarget(m *autoscalingv2.MetricSpec) (unit, val string) {
	var target *autoscalingv2.MetricTarget
	switch m.Type {
	case autoscalingv2.ResourceMetricSourceType:
		if m.Resource != nil {
			target = &m.Resource.Target
		}
	case autoscalingv2.ContainerResourceMetricSourceType:
		if m.ContainerResource != nil {
			target = &m.ContainerResource.Target
		}
	case autoscalingv2.PodsMetricSourceType:
		if m.Pods != nil {
			target = &m.Pods.Target
		}
	case autoscalingv2.ObjectMetricSourceType:
		if m.Object != nil {
			target = &m.Object.Target
		}
	case autoscalingv2.ExternalMetricSourceType:
		if m.External != nil {
			target = &m.External.Target
		}
	}
	if target == nil {
		return "", ""
	}
	switch target.Type {
	case autoscalingv2.UtilizationMetricType:
		if target.AverageUtilization != nil {
			return "Utilization", strconv.Itoa(int(*target.AverageUtilization))
		}
		return "Utilization", ""
	case autoscalingv2.AverageValueMetricType:
		if target.AverageValue != nil {
			return "AverageValue", safeBudgetToken(target.AverageValue.String(), 64)
		}
		return "AverageValue", ""
	case autoscalingv2.ValueMetricType:
		if target.Value != nil {
			return "Value", safeBudgetToken(target.Value.String(), 64)
		}
		return "Value", ""
	default:
		return "", ""
	}
}

func hpaCurrentForUnit(cur *autoscalingv2.MetricValueStatus, unit string) string {
	if cur == nil {
		return ""
	}
	switch unit {
	case "Utilization":
		if cur.AverageUtilization != nil {
			return strconv.Itoa(int(*cur.AverageUtilization))
		}
	case "AverageValue":
		if cur.AverageValue != nil {
			return safeBudgetToken(cur.AverageValue.String(), 64)
		}
	case "Value":
		if cur.Value != nil {
			return safeBudgetToken(cur.Value.String(), 64)
		}
	}
	return ""
}

func projectHPAItem(hpa *autoscalingv2.HorizontalPodAutoscaler) HPAItem {
	// Index current metrics by full identity; mark ambiguous keys as nil so we never mismatch.
	type statusEntry struct {
		val       *autoscalingv2.MetricValueStatus
		ambiguous bool
	}
	statusByKey := make(map[hpaMetricKey]statusEntry, len(hpa.Status.CurrentMetrics))
	for i := range hpa.Status.CurrentMetrics {
		key, val, ok := hpaMetricStatusKey(&hpa.Status.CurrentMetrics[i])
		if !ok {
			continue
		}
		if prev, exists := statusByKey[key]; exists {
			prev.ambiguous = true
			prev.val = nil
			statusByKey[key] = prev
			continue
		}
		statusByKey[key] = statusEntry{val: val}
	}

	metrics := make([]HPAMetric, 0, len(hpa.Spec.Metrics))
	for i := range hpa.Spec.Metrics {
		spec := &hpa.Spec.Metrics[i]
		key, ok := hpaMetricSpecKey(spec)
		if !ok {
			continue
		}
		unit, target := hpaMetricTarget(spec)
		current := ""
		if st, exists := statusByKey[key]; exists && !st.ambiguous {
			current = hpaCurrentForUnit(st.val, unit)
		}
		metrics = append(metrics, HPAMetric{
			Type:      sanitizeReasonToken(key.metricType),
			Name:      safeBudgetToken(key.name, incidentMaxTokenLen),
			Container: safeBudgetToken(key.container, validation.DNS1123LabelMaxLength),
			Unit:      unit,
			Current:   current,
			Target:    target,
		})
	}

	conditions := make([]HPACondition, 0, len(hpa.Status.Conditions))
	for i := range hpa.Status.Conditions {
		cond := &hpa.Status.Conditions[i]
		conditions = append(conditions, HPACondition{
			Type:   sanitizeReasonToken(string(cond.Type)),
			Status: sanitizeReasonToken(string(cond.Status)),
			Reason: sanitizeReasonToken(cond.Reason),
		})
	}

	minReplicas := int32(1)
	if hpa.Spec.MinReplicas != nil {
		minReplicas = *hpa.Spec.MinReplicas
	}

	return HPAItem{
		Name:        safeBudgetToken(hpa.Name, validation.DNS1123SubdomainMaxLength),
		TargetKind:  sanitizeOwnerKind(hpa.Spec.ScaleTargetRef.Kind),
		TargetName:  safeBudgetToken(hpa.Spec.ScaleTargetRef.Name, validation.DNS1123SubdomainMaxLength),
		Min:         minReplicas,
		Max:         hpa.Spec.MaxReplicas,
		Current:     hpa.Status.CurrentReplicas,
		Desired:     hpa.Status.DesiredReplicas,
		LastScaleAt: metaTimeUnixMilli(hpa.Status.LastScaleTime),
		Metrics:     metrics,
		Conditions:  conditions,
	}
}

// GetHPASnapshot lists autoscaling/v2 HorizontalPodAutoscalers for a single namespace.
func (c *K8sClient) GetHPASnapshot(ctx context.Context, namespace string) (HPASnapshot, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return HPASnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}

	raw, src, err := listIncidentSource(ctx, incidentSourceAdapter[autoscalingv2.HorizontalPodAutoscaler]{
		maxItems: hpaMaxItems,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]autoscalingv2.HorizontalPodAutoscaler, string, error) {
			list, err := c.unaryClientset.AutoscalingV2().HorizontalPodAutoscalers(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *autoscalingv2.HorizontalPodAutoscaler) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return HPASnapshot{}, err
	}

	items := make([]HPAItem, 0)
	if src == IncidentSourceOK {
		slices.SortFunc(raw, func(a, b autoscalingv2.HorizontalPodAutoscaler) int {
			return strings.Compare(a.Name, b.Name)
		})
		totalBytes := 0
		if err := addHPAOutputBytes(&totalBytes, 256+estimateJSONStringBytes(namespace)); err != nil {
			return HPASnapshot{}, err
		}
		items = make([]HPAItem, 0, len(raw))
		for i := range raw {
			item := projectHPAItem(&raw[i])
			cost := 192 + estimateJSONStringBytes(item.Name) + estimateJSONStringBytes(item.TargetKind) + estimateJSONStringBytes(item.TargetName)
			for _, m := range item.Metrics {
				cost += 96 + estimateJSONStringBytes(m.Type) + estimateJSONStringBytes(m.Name) + estimateJSONStringBytes(m.Container) + estimateJSONStringBytes(m.Unit) + estimateJSONStringBytes(m.Current) + estimateJSONStringBytes(m.Target)
			}
			for _, cond := range item.Conditions {
				cost += 64 + estimateJSONStringBytes(cond.Type) + estimateJSONStringBytes(cond.Status) + estimateJSONStringBytes(cond.Reason)
			}
			if err := addHPAOutputBytes(&totalBytes, cost); err != nil {
				return HPASnapshot{}, err
			}
			items = append(items, item)
		}
	}

	return HPASnapshot{
		Namespace: namespace,
		AsOf:      hpaNow().UTC().UnixMilli(),
		Sources:   HPASources{HPAs: src},
		Items:     items,
	}, nil
}
