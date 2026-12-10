package kube

import (
	"context"
	"encoding/json"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/rest"

	"nodus/internal/security"
)

// PrepareDeleteTarget resolves a single fixed, namespaced resource. A delete
// intent has no manifest, selector or caller-controlled Kubernetes options.
func PrepareDeleteTarget(i WorkloadIntent) (*ActionManifest, error) {
	desc, ok := createActionDescriptor(i.Resource)
	if !ok || i.Action != "delete" || i.Replicas != nil || len(validation.IsDNS1123Label(i.Namespace)) != 0 || len(validation.IsDNS1123Subdomain(i.Name)) != 0 {
		return nil, workloadInvalid("Unsupported delete operation or target")
	}
	return &ActionManifest{intent: i, desc: desc}, nil
}

func resourceDelete(ctx context.Context, client rest.Interface, target *ActionManifest, version WorkloadVersion, dryRun bool) error {
	if version.UID == "" || version.ResourceVersion == "" {
		return workloadConflict()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	uid, rv := types.UID(version.UID), version.ResourceVersion
	policy := metav1.DeletePropagationForeground
	options := metav1.DeleteOptions{
		TypeMeta:          metav1.TypeMeta{APIVersion: "v1", Kind: "DeleteOptions"},
		Preconditions:     &metav1.Preconditions{UID: &uid, ResourceVersion: &rv},
		PropagationPolicy: &policy,
	}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	body, err := json.Marshal(options)
	if err != nil {
		return err
	}
	err = client.Delete().Namespace(target.intent.Namespace).Resource(target.intent.Resource).Name(target.intent.Name).
		SetHeader("Content-Type", "application/json").SetHeader("Accept", "application/json").Body(body).MaxRetries(0).Do(ctx).Error()
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Resource changed or is no longer present; request a new preview")
	}
	if err == nil || dryRun || apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) || apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsTooManyRequests(err) || apierrors.IsMethodNotSupported(err) {
		return err
	}
	return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The delete result is unknown; reload the resource before taking another action")
}

func (c *K8sClient) PreviewResourceDelete(ctx context.Context, target *ActionManifest) (WorkloadPreview, error) {
	var out WorkloadPreview
	if target == nil || target.intent.Action != "delete" {
		return out, workloadInvalid("A delete target is required")
	}
	client, err := c.manifestRESTClient(target)
	if err != nil {
		return out, err
	}
	object, version, err := readEditableResource(ctx, client, target)
	if err != nil {
		return out, err
	}
	meta := object["metadata"].(map[string]any)
	if meta["deletionTimestamp"] != nil {
		return out, security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Resource is already terminating")
	}
	if err := resourceDelete(ctx, client, target, version, true); err != nil {
		return out, err
	}
	return WorkloadPreview{Version: version, Effect: "Delete this resource using Foreground propagation. Managed dependents may also be deleted. Finalizers can delay completion."}, nil
}

func (c *K8sClient) CommitResourceDelete(ctx context.Context, target *ActionManifest, version WorkloadVersion) error {
	if target == nil || target.intent.Action != "delete" {
		return workloadInvalid("A delete target is required")
	}
	client, err := c.manifestRESTClient(target)
	if err != nil {
		return err
	}
	return resourceDelete(ctx, client, target, version, false)
}
