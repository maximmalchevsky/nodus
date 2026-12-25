package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetHPASnapshotMetricMatchingRedactionAndGuards(t *testing.T) {
	origNow := hpaNow
	fixedNow := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	hpaNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { hpaNow = origNow })

	util70 := int32(70)
	util55 := int32(55)
	util80 := int32(80)
	util60 := int32(60)
	avgTarget := resource.MustParse("100m")
	avgCur := resource.MustParse("120m")
	valTarget := resource.MustParse("10")
	valCurA := resource.MustParse("5")
	valCurB := resource.MustParse("25")
	lastScale := metav1.NewTime(fixedNow.Add(-5 * time.Minute))

	hpas := []autoscalingv2.HorizontalPodAutoscaler{{
		ObjectMeta: metav1.ObjectMeta{Name: "web-hpa", Namespace: "apps"},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Deployment", Name: "web"},
			// MinReplicas intentionally nil -> defaults to 1.
			MaxReplicas: 10,
			Metrics: []autoscalingv2.MetricSpec{
				{
					Type:     autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{Name: corev1.ResourceCPU, Target: autoscalingv2.MetricTarget{Type: autoscalingv2.UtilizationMetricType, AverageUtilization: &util70}},
				},
				{
					Type: autoscalingv2.ContainerResourceMetricSourceType,
					ContainerResource: &autoscalingv2.ContainerResourceMetricSource{
						Name: corev1.ResourceCPU, Container: "api",
						Target: autoscalingv2.MetricTarget{Type: autoscalingv2.UtilizationMetricType, AverageUtilization: &util80},
					},
				},
				{
					Type: autoscalingv2.ContainerResourceMetricSourceType,
					ContainerResource: &autoscalingv2.ContainerResourceMetricSource{
						Name: corev1.ResourceCPU, Container: "worker",
						Target: autoscalingv2.MetricTarget{Type: autoscalingv2.AverageValueMetricType, AverageValue: &avgTarget},
					},
				},
				{
					// Two External metrics with same name "queue_depth" and DIFFERENT selectors!
					Type: autoscalingv2.ExternalMetricSourceType,
					External: &autoscalingv2.ExternalMetricSource{
						Metric: autoscalingv2.MetricIdentifier{
							Name:     "queue_depth",
							Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"queue": "canary-sel-a"}},
						},
						Target: autoscalingv2.MetricTarget{Type: autoscalingv2.ValueMetricType, Value: &valTarget},
					},
				},
				{
					Type: autoscalingv2.ExternalMetricSourceType,
					External: &autoscalingv2.ExternalMetricSource{
						Metric: autoscalingv2.MetricIdentifier{
							Name:     "queue_depth",
							Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"queue": "canary-sel-b"}},
						},
						Target: autoscalingv2.MetricTarget{Type: autoscalingv2.ValueMetricType, Value: &valTarget},
					},
				},
				{
					// Object metric with ambiguous duplicate status entries -> current must be "".
					Type: autoscalingv2.ObjectMetricSourceType,
					Object: &autoscalingv2.ObjectMetricSource{
						DescribedObject: autoscalingv2.CrossVersionObjectReference{APIVersion: "v1", Kind: "Service", Name: "web"},
						Metric:          autoscalingv2.MetricIdentifier{Name: "rps"},
						Target:          autoscalingv2.MetricTarget{Type: autoscalingv2.ValueMetricType, Value: &valTarget},
					},
				},
				{
					// Pods metric where status provides AverageUtilization instead of AverageValue -> current must be "".
					Type: autoscalingv2.PodsMetricSourceType,
					Pods: &autoscalingv2.PodsMetricSource{
						Metric: autoscalingv2.MetricIdentifier{Name: "inflight"},
						Target: autoscalingv2.MetricTarget{Type: autoscalingv2.AverageValueMetricType, AverageValue: &avgTarget},
					},
				},
			},
		},
		Status: autoscalingv2.HorizontalPodAutoscalerStatus{
			CurrentReplicas: 3,
			DesiredReplicas: 4,
			LastScaleTime:   &lastScale,
			// Intentionally scrambled order relative to Spec.Metrics!
			CurrentMetrics: []autoscalingv2.MetricStatus{
				{
					Type: autoscalingv2.ExternalMetricSourceType,
					External: &autoscalingv2.ExternalMetricStatus{
						Metric:  autoscalingv2.MetricIdentifier{Name: "queue_depth", Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"queue": "canary-sel-b"}}},
						Current: autoscalingv2.MetricValueStatus{Value: &valCurB},
					},
				},
				{
					Type: autoscalingv2.ContainerResourceMetricSourceType,
					ContainerResource: &autoscalingv2.ContainerResourceMetricStatus{
						Name: corev1.ResourceCPU, Container: "worker",
						Current: autoscalingv2.MetricValueStatus{AverageValue: &avgCur},
					},
				},
				{
					Type: autoscalingv2.ContainerResourceMetricSourceType,
					ContainerResource: &autoscalingv2.ContainerResourceMetricStatus{
						Name: corev1.ResourceCPU, Container: "api",
						Current: autoscalingv2.MetricValueStatus{AverageUtilization: &util60},
					},
				},
				{
					Type:     autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricStatus{Name: corev1.ResourceCPU, Current: autoscalingv2.MetricValueStatus{AverageUtilization: &util55}},
				},
				{
					Type: autoscalingv2.ExternalMetricSourceType,
					External: &autoscalingv2.ExternalMetricStatus{
						Metric:  autoscalingv2.MetricIdentifier{Name: "queue_depth", Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"queue": "canary-sel-a"}}},
						Current: autoscalingv2.MetricValueStatus{Value: &valCurA},
					},
				},
				// Ambiguous duplicate Object statuses for same key.
				{
					Type: autoscalingv2.ObjectMetricSourceType,
					Object: &autoscalingv2.ObjectMetricStatus{
						DescribedObject: autoscalingv2.CrossVersionObjectReference{APIVersion: "v1", Kind: "Service", Name: "web"},
						Metric:          autoscalingv2.MetricIdentifier{Name: "rps"},
						Current:         autoscalingv2.MetricValueStatus{Value: &valCurA},
					},
				},
				{
					Type: autoscalingv2.ObjectMetricSourceType,
					Object: &autoscalingv2.ObjectMetricStatus{
						DescribedObject: autoscalingv2.CrossVersionObjectReference{APIVersion: "v1", Kind: "Service", Name: "web"},
						Metric:          autoscalingv2.MetricIdentifier{Name: "rps"},
						Current:         autoscalingv2.MetricValueStatus{Value: &valCurB},
					},
				},
				// Mismatched unit on Pods metric.
				{
					Type: autoscalingv2.PodsMetricSourceType,
					Pods: &autoscalingv2.PodsMetricStatus{
						Metric:  autoscalingv2.MetricIdentifier{Name: "inflight"},
						Current: autoscalingv2.MetricValueStatus{AverageUtilization: &util55},
					},
				},
			},
			Conditions: []autoscalingv2.HorizontalPodAutoscalerCondition{{
				Type:    autoscalingv2.AbleToScale,
				Status:  corev1.ConditionTrue,
				Reason:  "SucceededRescale",
				Message: "canary-cond-msg",
			}},
		},
	}}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/autoscaling/v2/namespaces/apps/horizontalpodautoscalers" {
			_ = json.NewEncoder(w).Encode(autoscalingv2.HorizontalPodAutoscalerList{Items: hpas})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	snap, err := client.GetHPASnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "canary-") {
		t.Fatalf("selector or condition message leaked: %s", raw)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || snap.Sources.HPAs != IncidentSourceOK || len(snap.Items) != 1 {
		t.Fatalf("unexpected snap: %+v", snap)
	}
	it := snap.Items[0]
	if it.Min != 1 || it.Max != 10 || it.Current != 3 || it.Desired != 4 || it.LastScaleAt != lastScale.UTC().UnixMilli() {
		t.Fatalf("unexpected HPA replicas/times: %+v", it)
	}
	wantMetrics := []HPAMetric{
		{Type: "Resource", Name: "cpu", Container: "", Unit: "Utilization", Current: "55", Target: "70"},
		{Type: "ContainerResource", Name: "cpu", Container: "api", Unit: "Utilization", Current: "60", Target: "80"},
		{Type: "ContainerResource", Name: "cpu", Container: "worker", Unit: "AverageValue", Current: "120m", Target: "100m"},
		{Type: "External", Name: "queue_depth", Container: "", Unit: "Value", Current: "5", Target: "10"},
		{Type: "External", Name: "queue_depth", Container: "", Unit: "Value", Current: "25", Target: "10"},
		{Type: "Object", Name: "rps", Container: "", Unit: "Value", Current: "", Target: "10"},
		{Type: "Pods", Name: "inflight", Container: "", Unit: "AverageValue", Current: "", Target: "100m"},
	}
	if !slices.Equal(it.Metrics, wantMetrics) {
		t.Fatalf("metrics mismatch:\ngot:  %+v\nwant: %+v", it.Metrics, wantMetrics)
	}
	if len(it.Conditions) != 1 || it.Conditions[0].Reason != "SucceededRescale" {
		t.Fatalf("unexpected conditions: %+v", it.Conditions)
	}

	// Forbidden, validation, budget, 401, cancel.
	forb := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
	})
	fs, err := forb.GetHPASnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if fs.Sources.HPAs != IncidentSourceForbidden || len(fs.Items) != 0 {
		t.Fatalf("expected forbidden empty items, got %+v", fs)
	}
	for _, bad := range []string{"", "*", "Apps"} {
		if _, err := forb.GetHPASnapshot(t.Context(), bad); err == nil {
			t.Fatalf("expected error for ns %q", bad)
		}
	}
	total := hpaMaxOutputBytes - 1
	if err := addHPAOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetHPASnapshot(t.Context(), "apps"); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.GetHPASnapshot(ctx, "apps"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}
