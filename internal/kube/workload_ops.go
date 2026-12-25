package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	"nodus/internal/security"
)

const (
	manualJobPrefix          = "manual-"
	manualJobAnnotation      = "cronjob.kubernetes.io/instantiate"
	deploymentRevisionKey    = "deployment.kubernetes.io/revision"
	podTemplateHashLabel     = "pod-template-hash"
	workloadOpMaxObjectBytes = 4 * MaxActionManifestSize
)

type WorkloadReplicaSetRef struct {
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	Revision        string `json:"revision"`
}

type WorkloadOpIntent struct {
	Action          string                 `json:"action"`
	Namespace       string                 `json:"namespace"`
	Name            string                 `json:"name"`
	UID             string                 `json:"uid"`
	ResourceVersion string                 `json:"resourceVersion"`
	JobName         *string                `json:"jobName,omitempty"`
	ReplicaSet      *WorkloadReplicaSetRef `json:"replicaSet,omitempty"`
}

type WorkloadOpSummary struct {
	Before string
	After  string
}

func (i WorkloadOpIntent) Resource() string {
	switch i.Action {
	case "runJob":
		return "cronjobs"
	case "rollback":
		return "deployments"
	default:
		return ""
	}
}

func (i WorkloadOpIntent) Validate() error {
	if len(validation.IsDNS1123Label(i.Namespace)) != 0 ||
		len(validation.IsDNS1123Subdomain(i.Name)) != 0 ||
		!validObjectIdentityToken(i.UID, 128) ||
		!validObjectIdentityToken(i.ResourceVersion, 1024) {
		return workloadInvalid("Invalid workload target identity")
	}
	switch i.Action {
	case "runJob":
		if i.JobName == nil || i.ReplicaSet != nil {
			return workloadInvalid("runJob requires only jobName")
		}
		if !strings.HasPrefix(*i.JobName, manualJobPrefix) || len(validation.IsDNS1123Label(*i.JobName)) != 0 {
			return workloadInvalid("jobName must start with manual- and be a valid DNS-1123 label")
		}
	case "rollback":
		if i.ReplicaSet == nil || i.JobName != nil {
			return workloadInvalid("rollback requires only replicaSet")
		}
		rs := i.ReplicaSet
		if len(validation.IsDNS1123Subdomain(rs.Name)) != 0 ||
			!validObjectIdentityToken(rs.UID, 128) ||
			!validObjectIdentityToken(rs.ResourceVersion, 1024) {
			return workloadInvalid("Invalid ReplicaSet identity")
		}
		if _, ok := parseWorkloadRevision(rs.Revision); !ok {
			return workloadInvalid("Invalid ReplicaSet revision")
		}
	default:
		return workloadInvalid("Unsupported workload operation")
	}
	return nil
}

func validObjectIdentityToken(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) || r == '/' || r == '?' || r == '#' || r == '\\' {
			return false
		}
	}
	return true
}

func parseWorkloadRevision(s string) (int64, bool) {
	if len(s) == 0 || len(s) > 20 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	rev, err := strconv.ParseInt(s, 10, 64)
	if err != nil || rev <= 0 || strconv.FormatInt(rev, 10) != s {
		return 0, false
	}
	return rev, true
}

func validSummaryText(s string, maxLen int, allowSpace bool) bool {
	if len(s) == 0 || len(s) > maxLen || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
		if unicode.IsSpace(r) && !(allowSpace && r == ' ') {
			return false
		}
	}
	return true
}

func (c *K8sClient) workloadOpsClient() (*kubernetes.Clientset, error) {
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 20 * time.Second
	cfg.ContentType = runtime.ContentTypeJSON
	cfg.AcceptContentTypes = runtime.ContentTypeJSON
	// Admission warnings are arbitrary upstream text; do not log them.
	cfg.WarningHandlerWithContext = rest.NoWarnings{}
	httpClient, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return kubernetes.NewForConfigAndClient(cfg, httpClient)
}

func decodeBoundedJSON(result rest.Result, out any) error {
	raw, err := result.Raw()
	if err != nil {
		return err
	}
	if len(raw) > workloadOpMaxObjectBytes {
		return security.NewAPIError(http.StatusBadGateway, security.ErrCodeLimitExceeded, "Kubernetes response is too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(out); err != nil || decoder.Decode(new(any)) != io.EOF {
		return workloadBadUpstream("Kubernetes returned an invalid workload payload")
	}
	return nil
}

func workloadBadUpstream(message string) error {
	return security.NewAPIError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", message)
}

func workloadOpConflict(message string) error {
	return security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, message)
}

func classifyWorkloadOpError(err error, commit bool, alreadyExistsMsg string) error {
	var apiErr *security.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	switch {
	case apierrors.IsAlreadyExists(err):
		if alreadyExistsMsg != "" {
			return workloadOpConflict(alreadyExistsMsg)
		}
		return workloadOpConflict("Workload changed; refresh and request a new preview")
	case apierrors.IsConflict(err):
		return workloadOpConflict("Workload changed; refresh and request a new preview")
	case apierrors.IsNotFound(err):
		if commit {
			return workloadOpConflict("Workload changed or is no longer present; refresh and request a new preview")
		}
		return security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Resource not found")
	case apierrors.IsUnauthorized(err):
		return security.NewAPIError(http.StatusUnauthorized, security.ErrCodeUnauthorized, "Kubernetes authentication failed")
	case apierrors.IsForbidden(err):
		return security.NewAPIError(http.StatusForbidden, security.ErrCodeForbidden, "Forbidden: insufficient permissions")
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return security.NewAPIError(http.StatusUnprocessableEntity, security.ErrCodeInvalidRequest, "Kubernetes rejected the proposed workload change")
	case apierrors.IsTooManyRequests(err):
		return security.NewAPIError(http.StatusTooManyRequests, security.ErrCodeLimitExceeded, "Kubernetes API rate limit exceeded")
	case apierrors.IsMethodNotSupported(err):
		return security.NewAPIError(http.StatusMethodNotAllowed, security.ErrCodeInvalidRequest, "Kubernetes API does not support this operation")
	}
	if commit {
		return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the workload before taking another action")
	}
	var statusErr *apierrors.StatusError
	if errors.As(err, &statusErr) {
		return security.NewAPIError(http.StatusBadGateway, security.ErrCodeInternal, "Kubernetes API request failed")
	}
	return err
}

func hasValidPodTemplate(tpl corev1.PodTemplateSpec) bool {
	if len(tpl.Spec.Containers) == 0 {
		return false
	}
	for _, c := range tpl.Spec.InitContainers {
		if c.Name == "" || c.Image == "" {
			return false
		}
	}
	for _, c := range tpl.Spec.Containers {
		if c.Name == "" || c.Image == "" {
			return false
		}
	}
	return true
}

func sanitizeSummaryToken(s string) string {
	if !validSummaryText(s, 256, false) || strings.ContainsAny(s, "?#\\") {
		return "<redacted>"
	}
	return s
}

func podImageMap(tpl corev1.PodTemplateSpec) map[string]string {
	out := make(map[string]string, len(tpl.Spec.InitContainers)+len(tpl.Spec.Containers))
	for _, c := range tpl.Spec.InitContainers {
		out["init:"+sanitizeSummaryToken(c.Name)] = sanitizeSummaryToken(c.Image)
	}
	for _, c := range tpl.Spec.Containers {
		out[sanitizeSummaryToken(c.Name)] = sanitizeSummaryToken(c.Image)
	}
	return out
}

func formatImageList(images map[string]string) string {
	keys := make([]string, 0, len(images))
	for k := range images {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+images[k])
	}
	return strings.Join(parts, ", ")
}

func formatImageDiff(before, after map[string]string) string {
	keySet := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keySet[k] = struct{}{}
	}
	for k := range after {
		keySet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	changes := make([]string, 0, len(keys))
	for _, k := range keys {
		oldImg, hadOld := before[k]
		newImg, hasNew := after[k]
		if hadOld && hasNew && oldImg == newImg {
			continue
		}
		if !hadOld {
			oldImg = "(none)"
		}
		if !hasNew {
			newImg = "(none)"
		}
		changes = append(changes, k+": "+oldImg+" -> "+newImg)
	}
	if len(changes) == 0 {
		return "none (pod template differs)"
	}
	return strings.Join(changes, "; ")
}

type manualJobMetadata struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations"`
}

type manualJobPayload struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   manualJobMetadata `json:"metadata"`
	Spec       batchv1.JobSpec   `json:"spec"`
}

func buildManualJob(cj *batchv1.CronJob, jobName string) ([]byte, error) {
	labels := maps.Clone(cj.Spec.JobTemplate.Labels)
	annotations := maps.Clone(cj.Spec.JobTemplate.Annotations)
	if annotations == nil {
		annotations = make(map[string]string, 1)
	}
	annotations[manualJobAnnotation] = "manual"
	payload := manualJobPayload{
		APIVersion: "batch/v1",
		Kind:       "Job",
		Metadata: manualJobMetadata{
			Name:        jobName,
			Namespace:   cj.Namespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: *cj.Spec.JobTemplate.Spec.DeepCopy(),
	}
	return json.Marshal(payload)
}

func readCronJobForOp(ctx context.Context, client rest.Interface, i WorkloadOpIntent, commit bool) (*batchv1.CronJob, error) {
	var cj batchv1.CronJob
	result := client.Get().Namespace(i.Namespace).Resource("cronjobs").Name(i.Name).
		SetHeader("Accept", runtime.ContentTypeJSON).MaxRetries(0).Do(ctx)
	if err := decodeBoundedJSON(result, &cj); err != nil {
		return nil, classifyWorkloadOpError(err, commit, "")
	}
	if cj.APIVersion != "batch/v1" || cj.Kind != "CronJob" || cj.Namespace != i.Namespace || cj.Name != i.Name || cj.UID == "" || cj.ResourceVersion == "" {
		return nil, workloadBadUpstream("CronJob identity is missing or inconsistent")
	}
	if string(cj.UID) != i.UID || cj.ResourceVersion != i.ResourceVersion {
		return nil, workloadOpConflict("CronJob changed; refresh and request a new preview")
	}
	if cj.DeletionTimestamp != nil {
		return nil, workloadOpConflict("CronJob is terminating")
	}
	if !validSummaryText(cj.Spec.Schedule, 128, true) || strings.TrimSpace(cj.Spec.Schedule) == "" {
		return nil, workloadInvalid("CronJob schedule is missing or malformed")
	}
	if !hasValidPodTemplate(cj.Spec.JobTemplate.Spec.Template) {
		return nil, workloadInvalid("CronJob job template is missing valid containers")
	}
	return &cj, nil
}

func postManualJob(ctx context.Context, client rest.Interface, namespace, jobName string, body []byte, dryRun bool) error {
	options := metav1.CreateOptions{FieldValidation: metav1.FieldValidationStrict}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	result := client.Post().Namespace(namespace).Resource("jobs").
		VersionedParams(&options, scheme.ParameterCodec).
		SetHeader("Content-Type", runtime.ContentTypeJSON).
		SetHeader("Accept", runtime.ContentTypeJSON).
		Body(body).MaxRetries(0).Do(ctx)
	var created batchv1.Job
	if err := decodeBoundedJSON(result, &created); err != nil {
		if !dryRun {
			var apiErr *security.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "INVALID_UPSTREAM_RESPONSE" {
				return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the workload before taking another action")
			}
		}
		return classifyWorkloadOpError(err, !dryRun, "A Job with this name already exists; choose a different job name")
	}
	if created.APIVersion != "batch/v1" || created.Kind != "Job" || created.Namespace != namespace || created.Name != jobName || created.Annotations[manualJobAnnotation] != "manual" {
		if dryRun {
			return security.NewAPIError(http.StatusUnprocessableEntity, "PREVIEW_CHANGED", "Kubernetes did not preserve the requested Job during dry-run")
		}
		return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the workload before taking another action")
	}
	return nil
}

func cronJobSummary(cj *batchv1.CronJob, jobName string) WorkloadOpSummary {
	suspended := ""
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
		suspended = ", suspended"
	}
	images := formatImageList(podImageMap(cj.Spec.JobTemplate.Spec.Template))
	return WorkloadOpSummary{
		Before: fmt.Sprintf("CronJob %s/%s (schedule: %s%s)", cj.Namespace, cj.Name, cj.Spec.Schedule, suspended),
		After:  fmt.Sprintf("Create Job %s/%s from CronJob %s/%s (schedule: %s%s)\nImages: %s", cj.Namespace, jobName, cj.Namespace, cj.Name, cj.Spec.Schedule, suspended, images),
	}
}

func hasSingleDeploymentController(owners []metav1.OwnerReference, dep *appsv1.Deployment) bool {
	var controller *metav1.OwnerReference
	for idx := range owners {
		owner := &owners[idx]
		if owner.Controller != nil && *owner.Controller {
			if controller != nil {
				return false
			}
			controller = owner
		}
	}
	return controller != nil &&
		controller.APIVersion == "apps/v1" &&
		controller.Kind == "Deployment" &&
		controller.Name == dep.Name &&
		controller.UID == dep.UID
}

func readDeploymentForOp(ctx context.Context, client rest.Interface, i WorkloadOpIntent, commit bool) (*appsv1.Deployment, int64, error) {
	var dep appsv1.Deployment
	result := client.Get().Namespace(i.Namespace).Resource("deployments").Name(i.Name).
		SetHeader("Accept", runtime.ContentTypeJSON).MaxRetries(0).Do(ctx)
	if err := decodeBoundedJSON(result, &dep); err != nil {
		return nil, 0, classifyWorkloadOpError(err, commit, "")
	}
	if dep.APIVersion != "apps/v1" || dep.Kind != "Deployment" || dep.Namespace != i.Namespace || dep.Name != i.Name || dep.UID == "" || dep.ResourceVersion == "" {
		return nil, 0, workloadBadUpstream("Deployment identity is missing or inconsistent")
	}
	if string(dep.UID) != i.UID || dep.ResourceVersion != i.ResourceVersion {
		return nil, 0, workloadOpConflict("Deployment changed; refresh and request a new preview")
	}
	if dep.DeletionTimestamp != nil {
		return nil, 0, workloadOpConflict("Deployment is terminating")
	}
	if dep.Spec.Paused {
		return nil, 0, workloadInvalid("Cannot rollback a paused Deployment")
	}
	depRev, ok := parseWorkloadRevision(dep.Annotations[deploymentRevisionKey])
	if !ok {
		return nil, 0, workloadInvalid("Deployment revision is missing or invalid")
	}
	return &dep, depRev, nil
}

func readReplicaSetForOp(ctx context.Context, client rest.Interface, i WorkloadOpIntent, dep *appsv1.Deployment, depRev int64, commit bool) (*appsv1.ReplicaSet, int64, error) {
	ref := i.ReplicaSet
	var rs appsv1.ReplicaSet
	result := client.Get().Namespace(i.Namespace).Resource("replicasets").Name(ref.Name).
		SetHeader("Accept", runtime.ContentTypeJSON).MaxRetries(0).Do(ctx)
	if err := decodeBoundedJSON(result, &rs); err != nil {
		return nil, 0, classifyWorkloadOpError(err, commit, "")
	}
	if rs.APIVersion != "apps/v1" || rs.Kind != "ReplicaSet" || rs.Namespace != i.Namespace || rs.Name != ref.Name || rs.UID == "" || rs.ResourceVersion == "" {
		return nil, 0, workloadBadUpstream("ReplicaSet identity is missing or inconsistent")
	}
	if string(rs.UID) != ref.UID || rs.ResourceVersion != ref.ResourceVersion {
		return nil, 0, workloadOpConflict("ReplicaSet changed; refresh and request a new preview")
	}
	if rs.DeletionTimestamp != nil {
		return nil, 0, workloadOpConflict("ReplicaSet is terminating")
	}
	if !hasSingleDeploymentController(rs.OwnerReferences, dep) {
		return nil, 0, workloadInvalid("ReplicaSet is not controlled by the target Deployment")
	}
	rawRev := rs.Annotations[deploymentRevisionKey]
	rsRev, ok := parseWorkloadRevision(rawRev)
	if !ok {
		return nil, 0, workloadInvalid("ReplicaSet revision is missing or invalid")
	}
	if rawRev != ref.Revision {
		return nil, 0, workloadOpConflict("ReplicaSet revision changed; refresh and request a new preview")
	}
	if rsRev >= depRev {
		return nil, 0, workloadInvalid("Selected ReplicaSet must be an earlier revision than the Deployment")
	}
	return &rs, rsRev, nil
}

func prepareRollbackTemplate(dep *appsv1.Deployment, rs *appsv1.ReplicaSet) (corev1.PodTemplateSpec, error) {
	targetTemplate := *rs.Spec.Template.DeepCopy()
	if targetTemplate.Labels != nil {
		delete(targetTemplate.Labels, podTemplateHashLabel)
		if len(targetTemplate.Labels) == 0 {
			targetTemplate.Labels = nil
		}
	}
	if !hasValidPodTemplate(targetTemplate) {
		return corev1.PodTemplateSpec{}, workloadInvalid("ReplicaSet pod template is missing valid containers")
	}
	if equality.Semantic.DeepEqual(dep.Spec.Template, targetTemplate) {
		return corev1.PodTemplateSpec{}, workloadInvalid("Selected ReplicaSet template matches the current Deployment template")
	}
	return targetTemplate, nil
}

func buildRollbackPatch(dep *appsv1.Deployment, targetTemplate corev1.PodTemplateSpec) ([]byte, error) {
	patch := []workloadPatchOp{
		{Op: "test", Path: "/metadata/uid", Value: string(dep.UID)},
		{Op: "test", Path: "/metadata/resourceVersion", Value: dep.ResourceVersion},
		{Op: "replace", Path: "/spec/template", Value: targetTemplate},
	}
	return json.Marshal(patch)
}

func patchDeploymentRollback(ctx context.Context, client rest.Interface, dep *appsv1.Deployment, targetTemplate corev1.PodTemplateSpec, body []byte, dryRun bool) error {
	options := metav1.PatchOptions{FieldValidation: metav1.FieldValidationStrict}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	result := client.Patch(types.JSONPatchType).Namespace(dep.Namespace).Resource("deployments").Name(dep.Name).
		VersionedParams(&options, scheme.ParameterCodec).
		SetHeader("Accept", runtime.ContentTypeJSON).
		Body(body).MaxRetries(0).Do(ctx)
	var updated appsv1.Deployment
	if err := decodeBoundedJSON(result, &updated); err != nil {
		return checkRollbackPatchError(ctx, client, dep, err, dryRun)
	}
	_, hasHash := updated.Spec.Template.Labels[podTemplateHashLabel]
	valid := updated.APIVersion == "apps/v1" &&
		updated.Kind == "Deployment" &&
		updated.Namespace == dep.Namespace &&
		updated.Name == dep.Name &&
		updated.UID == dep.UID &&
		!hasHash &&
		equality.Semantic.DeepEqual(updated.Spec.Template, targetTemplate)
	if dryRun {
		valid = valid &&
			updated.Spec.Paused == dep.Spec.Paused &&
			equality.Semantic.DeepEqual(updated.Spec.Replicas, dep.Spec.Replicas) &&
			equality.Semantic.DeepEqual(updated.Spec.Selector, dep.Spec.Selector)
	}
	if !valid {
		if dryRun {
			return security.NewAPIError(http.StatusUnprocessableEntity, "PREVIEW_CHANGED", "Kubernetes did not preserve the requested rollback during dry-run")
		}
		return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the workload before taking another action")
	}
	return nil
}

func checkRollbackPatchError(ctx context.Context, client rest.Interface, dep *appsv1.Deployment, err error, dryRun bool) error {
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return workloadOpConflict("Deployment changed; refresh and request a new preview")
	}
	if apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) {
		// Kubernetes can report a failed JSON Patch test as 422 or 400.
		// Re-read only to classify the failure; never repeat the patch.
		var latest appsv1.Deployment
		readResult := client.Get().Namespace(dep.Namespace).Resource("deployments").Name(dep.Name).
			SetHeader("Accept", runtime.ContentTypeJSON).MaxRetries(0).Do(ctx)
		readErr := decodeBoundedJSON(readResult, &latest)
		validLatest := readErr == nil &&
			latest.APIVersion == "apps/v1" &&
			latest.Kind == "Deployment" &&
			latest.Namespace == dep.Namespace &&
			latest.Name == dep.Name &&
			latest.UID != "" &&
			latest.ResourceVersion != ""
		if apierrors.IsNotFound(readErr) || (validLatest && (latest.UID != dep.UID || latest.ResourceVersion != dep.ResourceVersion)) {
			return workloadOpConflict("Deployment changed; refresh and request a new preview")
		}
	}
	if !dryRun {
		var apiErr *security.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "INVALID_UPSTREAM_RESPONSE" {
			return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the workload before taking another action")
		}
	}
	return classifyWorkloadOpError(err, !dryRun, "")
}

func rollbackSummary(dep *appsv1.Deployment, depRev int64, rs *appsv1.ReplicaSet, rsRev int64, targetTemplate corev1.PodTemplateSpec) WorkloadOpSummary {
	beforeImages := podImageMap(dep.Spec.Template)
	afterImages := podImageMap(targetTemplate)
	return WorkloadOpSummary{
		Before: fmt.Sprintf("Deployment %s/%s (revision %d)\nImages: %s", dep.Namespace, dep.Name, depRev, formatImageList(beforeImages)),
		After:  fmt.Sprintf("Rollback Deployment %s/%s to ReplicaSet %s/%s (revision %d)\nImages: %s\nImage changes: %s", dep.Namespace, dep.Name, rs.Namespace, rs.Name, rsRev, formatImageList(afterImages), formatImageDiff(beforeImages, afterImages)),
	}
}

func (c *K8sClient) PreviewWorkloadOp(ctx context.Context, i WorkloadOpIntent) (WorkloadOpSummary, error) {
	var summary WorkloadOpSummary
	if err := i.Validate(); err != nil {
		return summary, err
	}
	clientset, err := c.workloadOpsClient()
	if err != nil {
		return summary, err
	}
	if i.Action == "runJob" {
		batchClient := clientset.BatchV1().RESTClient()
		cj, err := readCronJobForOp(ctx, batchClient, i, false)
		if err != nil {
			return summary, err
		}
		body, err := buildManualJob(cj, *i.JobName)
		if err != nil {
			return summary, err
		}
		if err := postManualJob(ctx, batchClient, cj.Namespace, *i.JobName, body, true); err != nil {
			return summary, err
		}
		return cronJobSummary(cj, *i.JobName), nil
	}
	appsClient := clientset.AppsV1().RESTClient()
	dep, depRev, err := readDeploymentForOp(ctx, appsClient, i, false)
	if err != nil {
		return summary, err
	}
	rs, rsRev, err := readReplicaSetForOp(ctx, appsClient, i, dep, depRev, false)
	if err != nil {
		return summary, err
	}
	targetTemplate, err := prepareRollbackTemplate(dep, rs)
	if err != nil {
		return summary, err
	}
	patch, err := buildRollbackPatch(dep, targetTemplate)
	if err != nil {
		return summary, err
	}
	if err := patchDeploymentRollback(ctx, appsClient, dep, targetTemplate, patch, true); err != nil {
		return summary, err
	}
	return rollbackSummary(dep, depRev, rs, rsRev, targetTemplate), nil
}

func (c *K8sClient) CommitWorkloadOp(ctx context.Context, i WorkloadOpIntent) error {
	if err := i.Validate(); err != nil {
		return err
	}
	clientset, err := c.workloadOpsClient()
	if err != nil {
		return err
	}
	if i.Action == "runJob" {
		batchClient := clientset.BatchV1().RESTClient()
		cj, err := readCronJobForOp(ctx, batchClient, i, true)
		if err != nil {
			return err
		}
		body, err := buildManualJob(cj, *i.JobName)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return postManualJob(ctx, batchClient, cj.Namespace, *i.JobName, body, false)
	}
	appsClient := clientset.AppsV1().RESTClient()
	dep, depRev, err := readDeploymentForOp(ctx, appsClient, i, true)
	if err != nil {
		return err
	}
	rs, _, err := readReplicaSetForOp(ctx, appsClient, i, dep, depRev, true)
	if err != nil {
		return err
	}
	targetTemplate, err := prepareRollbackTemplate(dep, rs)
	if err != nil {
		return err
	}
	patch, err := buildRollbackPatch(dep, targetTemplate)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return patchDeploymentRollback(ctx, appsClient, dep, targetTemplate, patch, false)
}
