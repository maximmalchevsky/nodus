package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"

	"nodus/internal/security"
)

func strPtr(s string) *string { return &s }

func testWorkloadOpsClient(t *testing.T, handler http.Handler) *K8sClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &K8sClient{
		restConfig: &rest.Config{
			Host:        srv.URL,
			BearerToken: "test-token",
		},
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", runtime.ContentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeK8sStatus(w http.ResponseWriter, status int, reason metav1.StatusReason, message string) {
	writeJSON(w, status, metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
		Status:   metav1.StatusFailure,
		Code:     int32(status),
		Reason:   reason,
		Message:  message,
	})
}

func sampleCronJob() batchv1.CronJob {
	suspended := true
	return batchv1.CronJob{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            "backup-nightly",
			Namespace:       "apps",
			UID:             "cron-uid-01",
			ResourceVersion: "1401",
			Labels:          map[string]string{"cron-only": "ignored"},
			Annotations:     map[string]string{"secret-cron-note": "CRON_ANNOTATION_SECRET"},
		},
		Spec: batchv1.CronJobSpec{
			Schedule: "0 2 * * *",
			Suspend:  &suspended,
			JobTemplate: batchv1.JobTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "template-name-ignored",
					Namespace:       "other-ns-ignored",
					GenerateName:    "ignored-",
					UID:             "tpl-uid-ignored",
					ResourceVersion: "999",
					Finalizers:      []string{"example.com/ignored"},
					OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "ignored", UID: "x"}},
					Labels:          map[string]string{"job-label": "from-template"},
					Annotations: map[string]string{
						"job-note":          "JOB_ANNOTATION_SECRET",
						manualJobAnnotation: "scheduled",
					},
				},
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Annotations: map[string]string{"pod-note": "POD_ANNOTATION_SECRET"},
						},
						Spec: corev1.PodSpec{
							RestartPolicy: corev1.RestartPolicyOnFailure,
							Containers: []corev1.Container{{
								Name:  "backup",
								Image: "ghcr.io/nodus/backup:v1",
								Env:   []corev1.EnvVar{{Name: "DB_PASSWORD", Value: "ENV_SECRET_VALUE"}},
							}},
						},
					},
				},
			},
		},
		Status: batchv1.CronJobStatus{Active: []corev1.ObjectReference{{Name: "old-active"}}},
	}
}

func sampleDeploymentAndRS() (appsv1.Deployment, appsv1.ReplicaSet) {
	controller := true
	replicas := int32(3)
	dep := appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-frontend",
			Namespace:       "apps",
			UID:             "deploy-uid-01",
			ResourceVersion: "901",
			Annotations: map[string]string{
				deploymentRevisionKey: "2",
				"dep-secret-note":     "DEP_ANNOTATION_SECRET",
			},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      map[string]string{"app": "frontend"},
					Annotations: map[string]string{"pod-secret-note": "POD_SECRET_V2"},
				},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Name: "init", Image: "ghcr.io/nodus/init:v2"}},
					Containers: []corev1.Container{
						{
							Name:  "frontend",
							Image: "ghcr.io/nodus/frontend:v2.0-rc1",
							Env:   []corev1.EnvVar{{Name: "API_TOKEN", Value: "ENV_SECRET_V2"}},
						},
						{Name: "extra", Image: "ghcr.io/nodus/extra:v2"},
					},
				},
			},
		},
	}
	rs := appsv1.ReplicaSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-frontend-7f98d",
			Namespace:       "apps",
			UID:             "rs-uid-01",
			ResourceVersion: "1001",
			Annotations: map[string]string{
				deploymentRevisionKey: "1",
				"rs-secret-note":      "RS_ANNOTATION_SECRET",
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
				Name:       dep.Name,
				UID:        dep.UID,
				Controller: &controller,
			}},
		},
		Spec: appsv1.ReplicaSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"app":                "frontend",
						podTemplateHashLabel: "7f98d",
					},
					Annotations: map[string]string{"pod-secret-note": "POD_SECRET_V1"},
				},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Name: "init", Image: "ghcr.io/nodus/init:v1"}},
					Containers: []corev1.Container{
						{
							Name:  "frontend",
							Image: "ghcr.io/nodus/frontend:v1.0",
							Env:   []corev1.EnvVar{{Name: "API_TOKEN", Value: "ENV_SECRET_V1"}},
						},
						{Name: "sidecar", Image: "ghcr.io/nodus/sidecar:v1"},
					},
				},
			},
		},
	}
	return dep, rs
}

func assertAPIError(t *testing.T, err error, wantStatus int, wantCode security.ErrorCode, forbiddenSubstrings ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected APIError %d/%s, got nil", wantStatus, wantCode)
	}
	var apiErr *security.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *security.APIError, got %T: %v", err, err)
	}
	if apiErr.Status != wantStatus || apiErr.Code != wantCode {
		t.Fatalf("got APIError %d/%s (%q), want %d/%s", apiErr.Status, apiErr.Code, apiErr.Message, wantStatus, wantCode)
	}
	for _, s := range forbiddenSubstrings {
		if strings.Contains(apiErr.Message, s) {
			t.Fatalf("APIError leaked %q: %q", s, apiErr.Message)
		}
	}
}

func TestWorkloadOpIntentValidation(t *testing.T) {
	validRS := &WorkloadReplicaSetRef{Name: "web-frontend-7f98d", UID: "rs-uid-01", ResourceVersion: "1001", Revision: "1"}
	maxJob := "manual-" + strings.Repeat("a", 63-len("manual-"))
	tooLongJob := "manual-" + strings.Repeat("a", 64-len("manual-"))

	cases := []struct {
		name   string
		intent WorkloadOpIntent
		valid  bool
	}{
		{"valid runJob", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup-nightly", UID: "cron-uid-01", ResourceVersion: "1401", JobName: strPtr(maxJob)}, true},
		{"valid rollback", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web-frontend", UID: "deploy-uid-01", ResourceVersion: "901", ReplicaSet: validRS}, true},
		{"bad action", WorkloadOpIntent{Action: "delete", Namespace: "apps", Name: "x", UID: "u", ResourceVersion: "1"}, false},
		{"invalid namespace", WorkloadOpIntent{Action: "runJob", Namespace: "Apps_Bad", Name: "backup", UID: "u", ResourceVersion: "1", JobName: strPtr("manual-1")}, false},
		{"invalid name", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "BAD/NAME", UID: "u", ResourceVersion: "1", JobName: strPtr("manual-1")}, false},
		{"uid whitespace", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u 1", ResourceVersion: "1", JobName: strPtr("manual-1")}, false},
		{"rv slash", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1/2", JobName: strPtr("manual-1")}, false},
		{"runJob missing jobName", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1"}, false},
		{"runJob extra replicaSet", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1", JobName: strPtr("manual-1"), ReplicaSet: validRS}, false},
		{"runJob no manual prefix", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1", JobName: strPtr("backup-1")}, false},
		{"runJob bare manual-", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1", JobName: strPtr("manual-")}, false},
		{"runJob too long", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1", JobName: strPtr(tooLongJob)}, false},
		{"runJob uppercase", WorkloadOpIntent{Action: "runJob", Namespace: "apps", Name: "backup", UID: "u", ResourceVersion: "1", JobName: strPtr("manual-Abc")}, false},
		{"rollback missing replicaSet", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1"}, false},
		{"rollback extra jobName", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1", JobName: strPtr("manual-1"), ReplicaSet: validRS}, false},
		{"rollback rev zero", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1", ReplicaSet: &WorkloadReplicaSetRef{Name: "rs-1", UID: "r", ResourceVersion: "1", Revision: "0"}}, false},
		{"rollback rev leading zero", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1", ReplicaSet: &WorkloadReplicaSetRef{Name: "rs-1", UID: "r", ResourceVersion: "1", Revision: "01"}}, false},
		{"rollback rev negative", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1", ReplicaSet: &WorkloadReplicaSetRef{Name: "rs-1", UID: "r", ResourceVersion: "1", Revision: "-1"}}, false},
		{"rollback rev non-numeric", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1", ReplicaSet: &WorkloadReplicaSetRef{Name: "rs-1", UID: "r", ResourceVersion: "1", Revision: "abc"}}, false},
		{"rollback bad rs uid", WorkloadOpIntent{Action: "rollback", Namespace: "apps", Name: "web", UID: "u", ResourceVersion: "1", ReplicaSet: &WorkloadReplicaSetRef{Name: "rs-1", UID: "r\n1", ResourceVersion: "1", Revision: "1"}}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.intent.Validate()
			if tc.valid && err != nil {
				t.Fatalf("expected valid intent, got error: %v", err)
			}
			if !tc.valid {
				assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
			}
		})
	}
}

func TestRunJobPreviewAndCommitJSONWire(t *testing.T) {
	cj := sampleCronJob()
	var sawDryRun, sawCommit bool
	var capturedBody map[string]any

	client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != runtime.ContentTypeJSON {
			t.Errorf("expected JSON Accept header, got %q", got)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/batch/v1/namespaces/apps/cronjobs/backup-nightly":
			writeJSON(w, http.StatusOK, cj)
		case r.Method == http.MethodPost && r.URL.Path == "/apis/batch/v1/namespaces/apps/jobs":
			if got := r.Header.Get("Content-Type"); got != runtime.ContentTypeJSON {
				t.Errorf("expected JSON Content-Type header, got %q", got)
			}
			if got := r.URL.Query().Get("fieldValidation"); got != "Strict" {
				t.Errorf("expected fieldValidation=Strict, got %q", got)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(body, &capturedBody); err != nil {
				t.Fatalf("invalid Job JSON: %v", err)
			}
			var job batchv1.Job
			if err := json.Unmarshal(body, &job); err != nil {
				t.Fatalf("decode Job: %v", err)
			}
			if r.URL.Query().Get("dryRun") == "All" {
				sawDryRun = true
			} else {
				sawCommit = true
			}
			job.UID = types.UID("created-job-uid")
			job.ResourceVersion = "2001"
			writeJSON(w, http.StatusCreated, job)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	intent := WorkloadOpIntent{
		Action:          "runJob",
		Namespace:       "apps",
		Name:            "backup-nightly",
		UID:             "cron-uid-01",
		ResourceVersion: "1401",
		JobName:         strPtr("manual-backup-01"),
	}
	summary, err := client.PreviewWorkloadOp(context.Background(), intent)
	if err != nil {
		t.Fatalf("PreviewWorkloadOp failed: %v", err)
	}
	if !sawDryRun || sawCommit {
		t.Fatalf("expected dryRun only on preview (dryRun=%v commit=%v)", sawDryRun, sawCommit)
	}
	if !strings.Contains(summary.Before, "0 2 * * *") || !strings.Contains(summary.Before, "suspended") {
		t.Fatalf("preview before missing schedule/suspended: %q", summary.Before)
	}
	if !strings.Contains(summary.After, "manual-backup-01") || !strings.Contains(summary.After, "0 2 * * *") || !strings.Contains(summary.After, "ghcr.io/nodus/backup:v1") {
		t.Fatalf("preview after missing job name/schedule/image: %q", summary.After)
	}
	combined := summary.Before + "\n" + summary.After
	for _, secret := range []string{"CRON_ANNOTATION_SECRET", "JOB_ANNOTATION_SECRET", "POD_ANNOTATION_SECRET", "ENV_SECRET_VALUE", "DB_PASSWORD"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("summary leaked %q: %s", secret, combined)
		}
	}

	// Verify strict Job payload constructed only from spec.jobTemplate + metadata labels/annotations + manual marker.
	if _, hasStatus := capturedBody["status"]; hasStatus {
		t.Fatalf("Job payload must not include status: %v", capturedBody)
	}
	meta := capturedBody["metadata"].(map[string]any)
	if meta["name"] != "manual-backup-01" || meta["namespace"] != "apps" {
		t.Fatalf("unexpected Job identity: %v", meta)
	}
	for _, forbidden := range []string{"uid", "resourceVersion", "generateName", "finalizers", "ownerReferences", "creationTimestamp", "managedFields"} {
		if _, exists := meta[forbidden]; exists {
			t.Fatalf("Job metadata must not include %q: %v", forbidden, meta)
		}
	}
	labels := meta["labels"].(map[string]any)
	if len(labels) != 1 || labels["job-label"] != "from-template" {
		t.Fatalf("unexpected Job labels: %v", labels)
	}
	anns := meta["annotations"].(map[string]any)
	if anns["job-note"] != "JOB_ANNOTATION_SECRET" || anns[manualJobAnnotation] != "manual" {
		t.Fatalf("unexpected Job annotations: %v", anns)
	}

	if err := client.CommitWorkloadOp(context.Background(), intent); err != nil {
		t.Fatalf("CommitWorkloadOp failed: %v", err)
	}
	if !sawCommit {
		t.Fatal("expected commit POST without dryRun")
	}
}

func TestRunJobRejectsConflictsMalformedAndNoRetryOnCommit(t *testing.T) {
	baseIntent := WorkloadOpIntent{
		Action:          "runJob",
		Namespace:       "apps",
		Name:            "backup-nightly",
		UID:             "cron-uid-01",
		ResourceVersion: "1401",
		JobName:         strPtr("manual-backup-02"),
	}

	t.Run("changed RV", func(t *testing.T) {
		cj := sampleCronJob()
		cj.ResourceVersion = "1402"
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, cj)
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged)
	})

	t.Run("deleting cronjob", func(t *testing.T) {
		cj := sampleCronJob()
		now := metav1.Now()
		cj.DeletionTimestamp = &now
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, cj)
		}))
		err := client.CommitWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged)
	})

	t.Run("malformed cronjob missing containers", func(t *testing.T) {
		cj := sampleCronJob()
		cj.Spec.JobTemplate.Spec.Template.Spec.Containers = nil
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, cj)
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("malformed cronjob schedule newline", func(t *testing.T) {
		cj := sampleCronJob()
		cj.Spec.Schedule = "0 2 * * *\nsecret"
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, cj)
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("already exists", func(t *testing.T) {
		cj := sampleCronJob()
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				writeJSON(w, http.StatusOK, cj)
				return
			}
			writeK8sStatus(w, http.StatusConflict, metav1.StatusReasonAlreadyExists, "UPSTREAM_SECRET_BODY")
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged, "UPSTREAM_SECRET_BODY")
	})

	t.Run("commit 500 does not retry or leak body", func(t *testing.T) {
		cj := sampleCronJob()
		var posts atomic.Int32
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				writeJSON(w, http.StatusOK, cj)
				return
			}
			posts.Add(1)
			writeK8sStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError, "UPSTREAM_SECRET_500_404")
		}))
		err := client.CommitWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadGateway, "OUTCOME_UNKNOWN", "UPSTREAM_SECRET_500_404")
		if posts.Load() != 1 {
			t.Fatalf("expected exactly 1 POST attempt, got %d", posts.Load())
		}
	})

	t.Run("dryRun missing manual marker rejected", func(t *testing.T) {
		cj := sampleCronJob()
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				writeJSON(w, http.StatusOK, cj)
				return
			}
			var job batchv1.Job
			_ = json.NewDecoder(r.Body).Decode(&job)
			delete(job.Annotations, manualJobAnnotation)
			writeJSON(w, http.StatusCreated, job)
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusUnprocessableEntity, "PREVIEW_CHANGED")
	})

	t.Run("preview 500 status does not leak body or misclassify 404", func(t *testing.T) {
		cj := sampleCronJob()
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				writeJSON(w, http.StatusOK, cj)
				return
			}
			writeK8sStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError, "SECRET_TEXT_404")
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadGateway, security.ErrCodeInternal, "SECRET_TEXT_404")
	})
}

func TestRollbackPreviewAndCommitJSONPatch(t *testing.T) {
	dep, rs := sampleDeploymentAndRS()
	var capturedOps []map[string]any
	var sawDryRun, sawCommit bool

	client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != runtime.ContentTypeJSON {
			t.Errorf("expected JSON Accept header, got %q", got)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web-frontend":
			writeJSON(w, http.StatusOK, dep)
		case r.Method == http.MethodGet && r.URL.Path == "/apis/apps/v1/namespaces/apps/replicasets/web-frontend-7f98d":
			writeJSON(w, http.StatusOK, rs)
		case r.Method == http.MethodPatch && r.URL.Path == "/apis/apps/v1/namespaces/apps/deployments/web-frontend":
			if got := r.Header.Get("Content-Type"); got != string(types.JSONPatchType) {
				t.Errorf("expected JSONPatch Content-Type, got %q", got)
			}
			if got := r.URL.Query().Get("fieldValidation"); got != "Strict" {
				t.Errorf("expected fieldValidation=Strict, got %q", got)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(body, &capturedOps); err != nil {
				t.Fatalf("invalid patch JSON: %v", err)
			}
			if r.URL.Query().Get("dryRun") == "All" {
				sawDryRun = true
			} else {
				sawCommit = true
			}
			updated := dep.DeepCopy()
			tplBytes, _ := json.Marshal(capturedOps[2]["value"])
			updated.Spec.Template = corev1.PodTemplateSpec{}
			if err := json.Unmarshal(tplBytes, &updated.Spec.Template); err != nil {
				t.Fatalf("unmarshal patched template: %v", err)
			}
			writeJSON(w, http.StatusOK, updated)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	intent := WorkloadOpIntent{
		Action:          "rollback",
		Namespace:       "apps",
		Name:            "web-frontend",
		UID:             "deploy-uid-01",
		ResourceVersion: "901",
		ReplicaSet: &WorkloadReplicaSetRef{
			Name:            "web-frontend-7f98d",
			UID:             "rs-uid-01",
			ResourceVersion: "1001",
			Revision:        "1",
		},
	}

	summary, err := client.PreviewWorkloadOp(context.Background(), intent)
	if err != nil {
		t.Fatalf("PreviewWorkloadOp failed: %v", err)
	}
	if !sawDryRun || sawCommit {
		t.Fatalf("expected dryRun only on preview (dryRun=%v commit=%v)", sawDryRun, sawCommit)
	}
	if len(capturedOps) != 3 {
		t.Fatalf("expected exactly 3 patch ops, got %d: %v", len(capturedOps), capturedOps)
	}
	if capturedOps[0]["op"] != "test" || capturedOps[0]["path"] != "/metadata/uid" || capturedOps[0]["value"] != "deploy-uid-01" {
		t.Fatalf("unexpected op[0]: %v", capturedOps[0])
	}
	if capturedOps[1]["op"] != "test" || capturedOps[1]["path"] != "/metadata/resourceVersion" || capturedOps[1]["value"] != "901" {
		t.Fatalf("unexpected op[1]: %v", capturedOps[1])
	}
	if capturedOps[2]["op"] != "replace" || capturedOps[2]["path"] != "/spec/template" {
		t.Fatalf("unexpected op[2]: %v", capturedOps[2])
	}
	tplMap := capturedOps[2]["value"].(map[string]any)
	tplLabels := tplMap["metadata"].(map[string]any)["labels"].(map[string]any)
	if _, hasHash := tplLabels[podTemplateHashLabel]; hasHash {
		t.Fatalf("pod-template-hash must be removed from replacement template labels: %v", tplLabels)
	}
	if !strings.Contains(summary.Before, "revision 2") || !strings.Contains(summary.After, "revision 1") ||
		!strings.Contains(summary.After, "frontend: ghcr.io/nodus/frontend:v2.0-rc1 -> ghcr.io/nodus/frontend:v1.0") ||
		!strings.Contains(summary.After, "init:init: ghcr.io/nodus/init:v2 -> ghcr.io/nodus/init:v1") ||
		!strings.Contains(summary.After, "extra: ghcr.io/nodus/extra:v2 -> (none)") ||
		!strings.Contains(summary.After, "sidecar: (none) -> ghcr.io/nodus/sidecar:v1") {
		t.Fatalf("unexpected rollback summary:\nbefore=%q\nafter=%q", summary.Before, summary.After)
	}
	combined := summary.Before + "\n" + summary.After
	for _, secret := range []string{"DEP_ANNOTATION_SECRET", "RS_ANNOTATION_SECRET", "POD_SECRET_V1", "POD_SECRET_V2", "ENV_SECRET_V1", "ENV_SECRET_V2", "API_TOKEN"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("rollback summary leaked %q: %s", secret, combined)
		}
	}

	if err := client.CommitWorkloadOp(context.Background(), intent); err != nil {
		t.Fatalf("CommitWorkloadOp failed: %v", err)
	}
	if !sawCommit {
		t.Fatal("expected commit PATCH without dryRun")
	}
}

func TestRollbackGuardsAndEdgeCases(t *testing.T) {
	baseIntent := WorkloadOpIntent{
		Action:          "rollback",
		Namespace:       "apps",
		Name:            "web-frontend",
		UID:             "deploy-uid-01",
		ResourceVersion: "901",
		ReplicaSet: &WorkloadReplicaSetRef{
			Name:            "web-frontend-7f98d",
			UID:             "rs-uid-01",
			ResourceVersion: "1001",
			Revision:        "1",
		},
	}

	newServer := func(dep appsv1.Deployment, rs appsv1.ReplicaSet) *K8sClient {
		return testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/apis/apps/v1/namespaces/apps/deployments/web-frontend":
				writeJSON(w, http.StatusOK, dep)
			case "/apis/apps/v1/namespaces/apps/replicasets/web-frontend-7f98d":
				writeJSON(w, http.StatusOK, rs)
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
	}

	t.Run("paused deployment rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		dep.Spec.Paused = true
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("deleting deployment rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		now := metav1.Now()
		dep.DeletionTimestamp = &now
		err := newServer(dep, rs).CommitWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged)
	})

	t.Run("deleting replicaset rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		now := metav1.Now()
		rs.DeletionTimestamp = &now
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged)
	})

	t.Run("changed RS RV rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.ResourceVersion = "1002"
		err := newServer(dep, rs).CommitWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged)
	})

	t.Run("changed RS revision rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.Annotations[deploymentRevisionKey] = "0"
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
		rs.Annotations[deploymentRevisionKey] = "2"
		intent := baseIntent
		rsCopy := *baseIntent.ReplicaSet
		rsCopy.Revision = "1"
		intent.ReplicaSet = &rsCopy
		_, err = newServer(dep, rs).PreviewWorkloadOp(context.Background(), intent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged)
	})

	t.Run("same or newer revision rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.Annotations[deploymentRevisionKey] = "2"
		intent := baseIntent
		rsCopy := *baseIntent.ReplicaSet
		rsCopy.Revision = "2"
		intent.ReplicaSet = &rsCopy
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), intent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("controller owner UID mismatch rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.OwnerReferences[0].UID = "other-deploy-uid"
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("non-controller owner rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		f := false
		rs.OwnerReferences[0].Controller = &f
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("multiple controllers rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.OwnerReferences = append(rs.OwnerReferences, rs.OwnerReferences[0])
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("identical template after removing pod-template-hash rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.Spec.Template = *dep.Spec.Template.DeepCopy()
		rs.Spec.Template.Labels[podTemplateHashLabel] = "samehash"
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("labels cleared when pod-template-hash was sole label", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		dep.Spec.Template.Labels = nil
		rs.Spec.Template = *dep.Spec.Template.DeepCopy()
		rs.Spec.Template.Labels = map[string]string{podTemplateHashLabel: "only"}
		_, err := newServer(dep, rs).PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadRequest, security.ErrCodeInvalidRequest)
	})

	t.Run("identical images with differing template reports generic diff", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		rs.Spec.Template = *dep.Spec.Template.DeepCopy()
		rs.Spec.Template.Labels[podTemplateHashLabel] = "abc"
		rs.Spec.Template.Spec.Containers[0].Env[0].Value = "DIFFERENT_SECRET_VALUE"
		tpl, err := prepareRollbackTemplate(&dep, &rs)
		if err != nil {
			t.Fatalf("expected non-identical template, got: %v", err)
		}
		summary := rollbackSummary(&dep, 2, &rs, 1, tpl)
		if !strings.Contains(summary.After, "none (pod template differs)") || strings.Contains(summary.After, "DIFFERENT_SECRET_VALUE") {
			t.Fatalf("unexpected non-image diff summary: %q", summary.After)
		}
	})

	t.Run("dryRun clobbering replicas rejected", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/deployments/"):
				writeJSON(w, http.StatusOK, dep)
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/replicasets/"):
				writeJSON(w, http.StatusOK, rs)
			case r.Method == http.MethodPatch:
				var ops []map[string]any
				_ = json.NewDecoder(r.Body).Decode(&ops)
				updated := dep.DeepCopy()
				zero := int32(0)
				updated.Spec.Replicas = &zero
				tplBytes, _ := json.Marshal(ops[2]["value"])
				updated.Spec.Template = corev1.PodTemplateSpec{}
				_ = json.Unmarshal(tplBytes, &updated.Spec.Template)
				writeJSON(w, http.StatusOK, updated)
			}
		}))
		_, err := client.PreviewWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusUnprocessableEntity, "PREVIEW_CHANGED")
	})

	t.Run("commit 422 reclassified to 409 when target changed without retry", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		var depReads, patches atomic.Int32
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/deployments/"):
				cur := dep.DeepCopy()
				if depReads.Add(1) > 1 {
					cur.ResourceVersion = "902"
				}
				writeJSON(w, http.StatusOK, cur)
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/replicasets/"):
				writeJSON(w, http.StatusOK, rs)
			case r.Method == http.MethodPatch:
				patches.Add(1)
				writeK8sStatus(w, http.StatusUnprocessableEntity, metav1.StatusReasonInvalid, "PATCH_TEST_FAILED_SECRET")
			}
		}))
		err := client.CommitWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusConflict, security.ErrCodeResourceChanged, "PATCH_TEST_FAILED_SECRET")
		if patches.Load() != 1 {
			t.Fatalf("expected exactly 1 PATCH attempt, got %d", patches.Load())
		}
	})

	t.Run("commit 500 returns OUTCOME_UNKNOWN with single PATCH", func(t *testing.T) {
		dep, rs := sampleDeploymentAndRS()
		var patches atomic.Int32
		client := testWorkloadOpsClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/deployments/"):
				writeJSON(w, http.StatusOK, dep)
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/replicasets/"):
				writeJSON(w, http.StatusOK, rs)
			case r.Method == http.MethodPatch:
				patches.Add(1)
				writeK8sStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError, "INTERNAL_SECRET")
			}
		}))
		err := client.CommitWorkloadOp(context.Background(), baseIntent)
		assertAPIError(t, err, http.StatusBadGateway, "OUTCOME_UNKNOWN", "INTERNAL_SECRET")
		if patches.Load() != 1 {
			t.Fatalf("expected exactly 1 PATCH attempt, got %d", patches.Load())
		}
	})
}
