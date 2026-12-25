package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetBudgetSnapshotQuotasLimitsWorkloadsAndDegradation(t *testing.T) {
	origNow := budgetNow
	fixedNow := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	budgetNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { budgetNow = origNow })

	quotas := []corev1.ResourceQuota{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "quota-a", Namespace: "apps"},
			Spec: corev1.ResourceQuotaSpec{
				Scopes: []corev1.ResourceQuotaScope{corev1.ResourceQuotaScopeNotTerminating},
				ScopeSelector: &corev1.ScopeSelector{
					MatchExpressions: []corev1.ScopedResourceSelectorRequirement{{
						ScopeName: corev1.ResourceQuotaScopePriorityClass,
						Operator:  corev1.ScopeSelectorOpIn,
						Values:    []string{"high"},
					}},
				},
			},
			Status: corev1.ResourceQuotaStatus{
				Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("1"),
					corev1.ResourceRequestsMemory: resource.MustParse("1Gi"),
					corev1.ResourcePods:           resource.MustParse("10"),
				},
				Used: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("1500m"), // over quota -> negative remaining!
					corev1.ResourceRequestsMemory: resource.MustParse("256Mi"),
					// pods intentionally absent in Used -> remaining must be ""
				},
			},
		},
		{
			// Overlapping quota on requests.cpu -> must remain separate!
			ObjectMeta: metav1.ObjectMeta{Name: "quota-b", Namespace: "apps"},
			Spec: corev1.ResourceQuotaSpec{
				Hard: corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse("4")},
			},
			Status: corev1.ResourceQuotaStatus{
				Hard: corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse("4")},
				Used: corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse("1")},
			},
		},
	}

	limits := []corev1.LimitRange{{
		ObjectMeta: metav1.ObjectMeta{Name: "lr-default", Namespace: "apps"},
		Spec: corev1.LimitRangeSpec{
			Limits: []corev1.LimitRangeItem{{
				Type:                 corev1.LimitTypeContainer,
				Min:                  corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")},
				Max:                  corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
				DefaultRequest:       corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
				Default:              corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
				MaxLimitRequestRatio: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")},
			}},
		},
	}}

	rsLive := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-rs1", Namespace: "apps", UID: "rs-1",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "web", UID: "dep-1", Controller: boolTruePtr()}},
		},
	}
	rsOld := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-rs-old", Namespace: "apps", UID: "rs-old",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "web", UID: "dep-old", Controller: boolTruePtr()}},
		},
	}

	pods := []corev1.Pod{
		{
			// Active pod with initContainer (larger CPU than container) + overhead!
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-1", Namespace: "apps", UID: "p-1",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-rs1", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				Overhead: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("50m"),
					corev1.ResourceMemory: resource.MustParse("64Mi"),
				},
				InitContainers: []corev1.Container{{
					Name: "init",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("300m"),
					}},
				}},
				Containers: []corev1.Container{{
					Name: "app",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("200m"),
						corev1.ResourceMemory: resource.MustParse("256Mi"),
					}},
				}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Same Deployment UID, missing memory request.
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-2", Namespace: "apps", UID: "p-2",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-rs1", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name: "app",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("100m"),
					}},
				}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{
			// Old Deployment UID namesake "web" -> MUST be a separate workload row!
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-old", Namespace: "apps", UID: "p-old",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-rs-old", UID: "rs-old", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app"}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Terminal Succeeded pod -> MUST be excluded!
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-done", Namespace: "apps", UID: "p-done",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-rs1", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name: "app",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("9"),
					}},
				}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
	}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/resourcequotas":
			_ = json.NewEncoder(w).Encode(corev1.ResourceQuotaList{Items: quotas})
		case "/api/v1/namespaces/apps/limitranges":
			_ = json.NewEncoder(w).Encode(corev1.LimitRangeList{Items: limits})
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{Items: []appsv1.ReplicaSet{rsLive, rsOld}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := client.GetBudgetSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || snap.Namespace != "apps" {
		t.Fatalf("unexpected header: %+v", snap)
	}
	if len(snap.Quotas) != 2 {
		t.Fatalf("expected 2 separate overlapping quotas, got %+v", snap.Quotas)
	}
	qa := snap.Quotas[0]
	if !slices.Equal(qa.Scopes, []string{"NotTerminating", "PriorityClass In [high]"}) {
		t.Fatalf("unexpected quota-a scopes: %v", qa.Scopes)
	}
	resMap := map[string]BudgetQuotaResource{}
	for _, r := range qa.Resources {
		resMap[r.Name] = r
	}
	if resMap["requests.cpu"].Remaining != "-500m" {
		t.Fatalf("expected exact negative remaining -500m, got %+v", resMap["requests.cpu"])
	}
	if resMap["requests.memory"].Remaining != "768Mi" {
		t.Fatalf("expected exact remaining 768Mi, got %+v", resMap["requests.memory"])
	}
	if resMap["pods"].Used != "" || resMap["pods"].Remaining != "" {
		t.Fatalf("expected unknown empty used/remaining for pods, got %+v", resMap["pods"])
	}
	if len(snap.Limits) != 1 || snap.Limits[0].MaxRatio != "4" || snap.Limits[0].DefaultRequest != "100m" || snap.Limits[0].DefaultLimit != "500m" {
		t.Fatalf("unexpected limits: %+v", snap.Limits)
	}
	if len(snap.Workloads) != 2 {
		t.Fatalf("expected 2 separate Deployment/web rows (dep-1 vs dep-old), got %+v", snap.Workloads)
	}
	// Sorted by uidKey: "uid:dep-1" comes before "uid:dep-old".
	liveW := snap.Workloads[0]
	// web-1: max(init 300m, app 200m) + overhead 50m = 350m; mem 256Mi + 64Mi = 320Mi
	// web-2: 100m; missing mem
	// total: 450m, 320Mi = 335544320 bytes, 2 pods, missingCPU=1 (init has no mem but has cpu, web-1 app has cpu), missingMemory=2
	wantMem := int64(320 * 1024 * 1024)
	if liveW.Pods != 2 || liveW.CPUMilli != 450 || liveW.MemoryBytes != wantMem || liveW.MissingCPU != 0 || liveW.MissingMemory != 2 {
		t.Fatalf("unexpected live Deployment/web rollup: %+v (want mem=%d)", liveW, wantMem)
	}
	oldW := snap.Workloads[1]
	if oldW.Pods != 1 || oldW.MissingCPU != 1 || oldW.MissingMemory != 1 {
		t.Fatalf("unexpected old Deployment/web rollup: %+v", oldW)
	}

	// Partial forbidden + invalid ns + auth propagation.
	degraded := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/resourcequotas":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		case "/apis/apps/v1/namespaces/apps/replicasets":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		default:
			_, _ = fmt.Fprint(w, `{"items":[]}`)
		}
	})
	ds, err := degraded.GetBudgetSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if ds.Sources.Quotas != IncidentSourceForbidden || ds.Sources.ReplicaSets != IncidentSourceForbidden || ds.Sources.Pods != IncidentSourceOK {
		t.Fatalf("unexpected degraded budget sources: %+v", ds.Sources)
	}
	for _, badNS := range []string{"", "*", "Apps"} {
		if _, err := degraded.GetBudgetSnapshot(t.Context(), badNS); err == nil {
			t.Fatalf("expected error for namespace %q", badNS)
		}
	}
	total := budgetMaxOutputBytes - 1
	if err := addBudgetOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}

	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetBudgetSnapshot(t.Context(), "apps"); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.GetBudgetSnapshot(ctx, "apps"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}
