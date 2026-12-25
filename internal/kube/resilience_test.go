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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetResilienceSnapshotPlacementReadinessAndGuards(t *testing.T) {
	origNow := resilienceNow
	fixedNow := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	resilienceNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { resilienceNow = origNow })

	restartAlways := corev1.ContainerRestartPolicyAlways
	delTime := metav1.NewTime(fixedNow.Add(-time.Minute))
	probe := &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{}}}

	deps := []appsv1.Deployment{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "rel-api", Namespace: "apps", UID: "dep-1"},
			Spec: appsv1.DeploymentSpec{
				// nil Replicas defaults to 1.
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{
							{Name: "init-once"}, // non-restartable init ignored
							{Name: "sidecar", RestartPolicy: &restartAlways}, // restartable init missing readiness!
							{Name: "sidecar-ok", RestartPolicy: &restartAlways, ReadinessProbe: probe},
						},
						Containers: []corev1.Container{
							{Name: "api"},
							{Name: "proxy", ReadinessProbe: probe},
						},
					},
				},
			},
			Status: appsv1.DeploymentStatus{ReadyReplicas: 1},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "zero-dep", Namespace: "apps", UID: "dep-zero"},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(0)},
		},
	}
	stss := []appsv1.StatefulSet{{
		ObjectMeta: metav1.ObjectMeta{Name: "rel-db", Namespace: "apps", UID: "sts-1"},
		Spec: appsv1.StatefulSetSpec{
			Replicas: int32Ptr(1),
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", ReadinessProbe: probe}}},
			},
		},
		Status: appsv1.StatefulSetStatus{ReadyReplicas: 0},
	}}
	rss := []appsv1.ReplicaSet{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-rs", Namespace: "apps", UID: "rs-1",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "rel-api", UID: "dep-1", Controller: boolTruePtr()}},
			},
		},
		{
			// Stale namesake Deployment UID -> must NOT attach!
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-rs-old", Namespace: "apps", UID: "rs-old",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "rel-api", UID: "dep-old", Controller: boolTruePtr()}},
			},
		},
	}
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-1", Namespace: "apps", UID: "p1",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rel-api-rs", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec: corev1.PodSpec{NodeName: "node-worker-1"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		},
		{
			// Terminating pod -> excluded!
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-term", Namespace: "apps", UID: "p-term", DeletionTimestamp: &delTime,
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rel-api-rs", UID: "rs-1", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-worker-1"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Stale RS owner pod -> excluded!
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-api-stale", Namespace: "apps", UID: "p-stale",
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rel-api-rs-old", UID: "rs-old", Controller: boolTruePtr()}},
			},
			Spec:   corev1.PodSpec{NodeName: "node-worker-2"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{
			// Unscheduled StatefulSet pod -> included with empty nodeName and ready=false!
			ObjectMeta: metav1.ObjectMeta{
				Name: "rel-db-0", Namespace: "apps", UID: "p-db",
				OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "rel-db", UID: "sts-1", Controller: boolTruePtr()}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
	}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/apps/deployments":
			_ = json.NewEncoder(w).Encode(appsv1.DeploymentList{Items: deps})
		case "/apis/apps/v1/namespaces/apps/statefulsets":
			_ = json.NewEncoder(w).Encode(appsv1.StatefulSetList{Items: stss})
		case "/apis/apps/v1/namespaces/apps/replicasets":
			_ = json.NewEncoder(w).Encode(appsv1.ReplicaSetList{Items: rss})
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := client.GetResilienceSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || len(snap.Items) != 3 {
		t.Fatalf("unexpected resilience snapshot: %+v", snap)
	}
	api := snap.Items[0]
	if api.Kind != "Deployment" || api.Name != "rel-api" || api.Desired != 1 || api.Ready != 1 {
		t.Fatalf("unexpected rel-api: %+v", api)
	}
	if !slices.Equal(api.MissingReadiness, []string{"api", "init:sidecar"}) {
		t.Fatalf("unexpected missingReadiness: %v", api.MissingReadiness)
	}
	if len(api.Pods) != 1 || api.Pods[0].Name != "rel-api-1" || !api.Pods[0].Ready || api.Pods[0].NodeName != "node-worker-1" {
		t.Fatalf("unexpected rel-api pods: %+v", api.Pods)
	}
	zero := snap.Items[1]
	if zero.Name != "zero-dep" || zero.Desired != 0 || len(zero.Pods) != 0 {
		t.Fatalf("scaled-to-zero deployment should remain visible: %+v", zero)
	}
	db := snap.Items[2]
	if db.Kind != "StatefulSet" || len(db.Pods) != 1 || db.Pods[0].NodeName != "" || db.Pods[0].Ready {
		t.Fatalf("unexpected rel-db: %+v", db)
	}

	// Partial forbidden + validation + budget + 401 + cancel.
	forb := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/apps/v1/namespaces/apps/replicasets" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"items":[]}`)
	})
	fs, err := forb.GetResilienceSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if fs.Sources.ReplicaSets != IncidentSourceForbidden || fs.Sources.Deployments != IncidentSourceOK {
		t.Fatalf("unexpected degraded sources: %+v", fs.Sources)
	}
	if _, err := forb.GetResilienceSnapshot(t.Context(), "*"); err == nil {
		t.Fatal("expected error for '*' namespace")
	}
	total := resilienceMaxOutputBytes - 1
	if err := addResilienceOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetResilienceSnapshot(t.Context(), "apps"); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.GetResilienceSnapshot(ctx, "apps"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}
