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

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGetSchedulesSnapshotUIDMatchingOrderStatusesAndDegradation(t *testing.T) {
	origNow := schedulesNow
	fixedNow := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	schedulesNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { schedulesNow = origNow })

	tz := "UTC"
	suspendTrue := true
	t1 := metav1.NewTime(fixedNow.Add(-3 * time.Hour))
	t2 := metav1.NewTime(fixedNow.Add(-2 * time.Hour))
	t3 := metav1.NewTime(fixedNow.Add(-1 * time.Hour))
	t4 := metav1.NewTime(fixedNow.Add(-30 * time.Minute))

	cronJobs := []batchv1.CronJob{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "nightly-backup", Namespace: "apps", UID: "cj-1"},
			Spec: batchv1.CronJobSpec{
				Schedule:          "0 2 * * *",
				TimeZone:          &tz,
				Suspend:           &suspendTrue,
				ConcurrencyPolicy: batchv1.ForbidConcurrent,
			},
			Status: batchv1.CronJobStatus{
				LastScheduleTime:   &t3,
				LastSuccessfulTime: &t2,
			},
		},
	}

	jobs := []batchv1.Job{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-old-complete", Namespace: "apps", UID: "j-1", CreationTimestamp: t1,
				OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly-backup", UID: "cj-1", Controller: boolTruePtr()}},
			},
			Status: batchv1.JobStatus{
				StartTime:      &t1,
				CompletionTime: &t2,
				Conditions:     []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-mid-failed", Namespace: "apps", UID: "j-2", CreationTimestamp: t2,
				OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly-backup", UID: "cj-1", Controller: boolTruePtr()}},
			},
			Status: batchv1.JobStatus{
				StartTime:  &t2,
				Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: t3}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-running", Namespace: "apps", UID: "j-3", CreationTimestamp: t3,
				OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly-backup", UID: "cj-1", Controller: boolTruePtr()}},
			},
			Status: batchv1.JobStatus{StartTime: &t3, Active: 1},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-suspended", Namespace: "apps", UID: "j-4", CreationTimestamp: t4,
				OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly-backup", UID: "cj-1", Controller: boolTruePtr()}},
			},
			Spec:   batchv1.JobSpec{Suspend: &suspendTrue},
			Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobSuspended, Status: corev1.ConditionTrue}}},
		},
		{
			// Stale CronJob UID namesake -> MUST NOT attach!
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-stale-cj", Namespace: "apps", UID: "j-stale",
				OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly-backup", UID: "cj-old-uid", Controller: boolTruePtr()}},
			},
			Status: batchv1.JobStatus{Active: 1},
		},
		{
			// Unknown status job.
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-unknown", Namespace: "apps", UID: "j-unk", CreationTimestamp: t1,
				OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly-backup", UID: "cj-1", Controller: boolTruePtr()}},
			},
		},
	}

	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-running-b", Namespace: "apps",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "job-running", UID: "j-3", Controller: boolTruePtr()}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-running-a", Namespace: "apps",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "job-running", UID: "j-3", Controller: boolTruePtr()}},
			},
		},
		{
			// Stale Job UID namesake -> MUST NOT attach!
			ObjectMeta: metav1.ObjectMeta{
				Name: "job-running-stale", Namespace: "apps",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "job-running", UID: "j-old-uid", Controller: boolTruePtr()}},
			},
		},
	}

	client := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/batch/v1/namespaces/apps/cronjobs":
			_ = json.NewEncoder(w).Encode(batchv1.CronJobList{Items: cronJobs})
		case "/apis/batch/v1/namespaces/apps/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: jobs})
		case "/api/v1/namespaces/apps/pods":
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: pods})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	snap, err := client.GetSchedulesSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if snap.AsOf != fixedNow.UTC().UnixMilli() || len(snap.CronJobs) != 1 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	cj := snap.CronJobs[0]
	if !cj.Suspended || cj.TimeZone != "UTC" || cj.ConcurrencyPolicy != "Forbid" ||
		cj.LastScheduleAt != t3.UTC().UnixMilli() || cj.LastSuccessfulAt != t2.UTC().UnixMilli() {
		t.Fatalf("unexpected cronJob fields: %+v", cj)
	}
	if len(cj.Jobs) != 5 {
		t.Fatalf("expected 5 UID-matched jobs (excluding stale cj-old-uid), got %+v", cj.Jobs)
	}
	// Newest startedAt first: j-3 (t3), j-2 (t2), j-1 (t1); then unstarted newest createdAt first: j-4 (t4), j-unk (t1).
	wantOrder := []string{"job-running", "job-mid-failed", "job-old-complete", "job-suspended", "job-unknown"}
	gotOrder := make([]string, len(cj.Jobs))
	for i, j := range cj.Jobs {
		gotOrder[i] = j.Name
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("job order = %v, want %v", gotOrder, wantOrder)
	}
	if cj.Jobs[0].Status != "Running" || !slices.Equal(cj.Jobs[0].Pods, []string{"job-running-a", "job-running-b"}) {
		t.Fatalf("unexpected running job: %+v", cj.Jobs[0])
	}
	if cj.Jobs[1].Status != "Failed" || cj.Jobs[1].FinishedAt != t3.UTC().UnixMilli() {
		t.Fatalf("unexpected failed job: %+v", cj.Jobs[1])
	}
	if cj.Jobs[2].Status != "Complete" || cj.Jobs[2].FinishedAt != t2.UTC().UnixMilli() {
		t.Fatalf("unexpected complete job: %+v", cj.Jobs[2])
	}
	if cj.Jobs[3].Status != "Suspended" || cj.Jobs[3].StartedAt != 0 || cj.Jobs[3].FinishedAt != 0 {
		t.Fatalf("unexpected suspended job: %+v", cj.Jobs[3])
	}
	if cj.Jobs[4].Status != "Unknown" {
		t.Fatalf("unexpected unknown job: %+v", cj.Jobs[4])
	}

	// Partial forbidden pods, invalid ns, budget, 401, cancel.
	degraded := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/batch/v1/namespaces/apps/cronjobs":
			_ = json.NewEncoder(w).Encode(batchv1.CronJobList{Items: cronJobs})
		case "/apis/batch/v1/namespaces/apps/jobs":
			_ = json.NewEncoder(w).Encode(batchv1.JobList{Items: jobs})
		case "/api/v1/namespaces/apps/pods":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":403,"reason":"Forbidden"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ds, err := degraded.GetSchedulesSnapshot(t.Context(), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if ds.Sources.Pods != IncidentSourceForbidden || len(ds.CronJobs) != 1 || len(ds.CronJobs[0].Jobs[0].Pods) != 0 {
		t.Fatalf("unexpected degraded schedules snapshot: %+v", ds)
	}
	if _, err := degraded.GetSchedulesSnapshot(t.Context(), "*"); err == nil {
		t.Fatal("expected error for '*' namespace")
	}
	total := schedulesMaxOutputBytes - 1
	if err := addSchedulesOutputBytes(&total, 2); err == nil {
		t.Fatal("expected LIMIT_EXCEEDED")
	}
	unauth := newIncidentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":401,"reason":"Unauthorized"}`)
	})
	if _, err := unauth.GetSchedulesSnapshot(t.Context(), "apps"); !apierrors.IsUnauthorized(err) {
		t.Fatalf("expected 401, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unauth.GetSchedulesSnapshot(ctx, "apps"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}
