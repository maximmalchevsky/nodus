package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"nodus/internal/security"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
)

const restartAnnotationKey = "kubectl.kubernetes.io/restartedAt"

type WorkloadIntent struct {
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Replicas  *int32 `json:"replicas,omitempty"`
}

type WorkloadVersion struct {
	UID               string
	ResourceVersion   string
	RestartAnnotation string
}

type WorkloadPreview struct {
	Version WorkloadVersion
	Before  any
	After   any
	Effect  string
}

func (i WorkloadIntent) Kind() string {
	switch i.Resource {
	case "deployments":
		return "Deployment"
	case "statefulsets":
		return "StatefulSet"
	default:
		return ""
	}
}

func (i WorkloadIntent) Validate() error {
	if i.Kind() == "" || len(validation.IsDNS1123Label(i.Namespace)) != 0 || len(validation.IsDNS1123Subdomain(i.Name)) != 0 {
		return workloadInvalid("Unsupported workload or invalid target")
	}
	switch i.Action {
	case "scale":
		if i.Replicas == nil || *i.Replicas < 0 {
			return workloadInvalid("Scale requires a nonnegative replica count")
		}
	case "restart":
		if i.Replicas != nil {
			return workloadInvalid("Restart does not accept replicas")
		}
	default:
		return workloadInvalid("Unsupported operation")
	}
	return nil
}

func workloadInvalid(message string) error {
	return security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, message)
}

func workloadConflict() error {
	return security.NewAPIError(http.StatusConflict, security.ErrCodeResourceChanged, "Workload changed; request a new preview")
}

type workloadSnapshot struct {
	uid, rv     string
	replicas    int32
	annotations map[string]string
}

func (c *K8sClient) workloadRESTClient() (rest.Interface, error) {
	client, err := c.resourceActionsClient()
	if err != nil {
		return nil, err
	}
	return client.AppsV1().RESTClient(), nil
}

func (c *K8sClient) resourceActionsClient() (*kubernetes.Clientset, error) {
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = 20 * time.Second
	// Admission warnings are arbitrary upstream text; do not log them.
	cfg.WarningHandlerWithContext = rest.NoWarnings{}
	httpClient, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return kubernetes.NewForConfigAndClient(cfg, httpClient)
}

func workloadRead(ctx context.Context, client rest.Interface, i WorkloadIntent, checkPolicy bool) (workloadSnapshot, error) {
	request := client.Get().Namespace(i.Namespace).Resource(i.Resource).Name(i.Name).MaxRetries(0)
	var meta metav1.Object
	var snap workloadSnapshot
	switch {
	case i.Action == "scale":
		var scale autoscalingv1.Scale
		if err := request.SubResource("scale").Do(ctx).Into(&scale); err != nil {
			return snap, err
		}
		meta = &scale
		snap.replicas = scale.Spec.Replicas
	case i.Resource == "deployments":
		var deployment appsv1.Deployment
		if err := request.Do(ctx).Into(&deployment); err != nil {
			return snap, err
		}
		if checkPolicy && deployment.Spec.Paused {
			return snap, workloadInvalid("Cannot restart a paused Deployment")
		}
		meta = &deployment
		snap.annotations = deployment.Spec.Template.Annotations
	default:
		var set appsv1.StatefulSet
		if err := request.Do(ctx).Into(&set); err != nil {
			return snap, err
		}
		strategy := set.Spec.UpdateStrategy
		if checkPolicy && (strategy.Type == appsv1.OnDeleteStatefulSetStrategyType || strategy.RollingUpdate != nil && strategy.RollingUpdate.Partition != nil && *strategy.RollingUpdate.Partition > 0) {
			return snap, workloadInvalid("Cannot restart a StatefulSet with OnDelete or a nonzero partition")
		}
		meta = &set
		snap.annotations = set.Spec.Template.Annotations
	}
	if meta.GetUID() == "" || meta.GetResourceVersion() == "" || meta.GetName() != i.Name || meta.GetNamespace() != i.Namespace {
		return snap, security.NewAPIError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Workload identity is missing or inconsistent")
	}
	snap.uid, snap.rv = string(meta.GetUID()), meta.GetResourceVersion()
	return snap, nil
}

type workloadPatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

func workloadPatch(ctx context.Context, client rest.Interface, i WorkloadIntent, previous workloadSnapshot, version WorkloadVersion, dryRun bool) error {
	patch := []workloadPatchOp{{"test", "/metadata/uid", version.UID}, {"test", "/metadata/resourceVersion", version.ResourceVersion}}
	request := client.Patch(types.JSONPatchType).Namespace(i.Namespace).Resource(i.Resource).Name(i.Name).MaxRetries(0)
	if i.Action == "scale" {
		request.SubResource("scale")
		patch = append(patch, workloadPatchOp{"replace", "/spec/replicas", *i.Replicas})
	} else if previous.annotations == nil {
		patch = append(patch, workloadPatchOp{"add", "/spec/template/metadata/annotations", map[string]string{restartAnnotationKey: version.RestartAnnotation}})
	} else {
		patch = append(patch, workloadPatchOp{"add", "/spec/template/metadata/annotations/kubectl.kubernetes.io~1restartedAt", version.RestartAnnotation})
	}
	body, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	options := metav1.PatchOptions{FieldValidation: metav1.FieldValidationStrict}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	result := request.VersionedParams(&options, scheme.ParameterCodec).Body(body).Do(ctx)
	if err := result.Error(); err != nil {
		return err
	}
	if !dryRun {
		return nil
	}
	var accepted bool
	switch {
	case i.Action == "scale":
		var scale autoscalingv1.Scale
		accepted = result.Into(&scale) == nil && scale.Spec.Replicas == *i.Replicas
	case i.Resource == "deployments":
		var deployment appsv1.Deployment
		accepted = result.Into(&deployment) == nil && deployment.Spec.Template.Annotations[restartAnnotationKey] == version.RestartAnnotation
	default:
		var set appsv1.StatefulSet
		accepted = result.Into(&set) == nil && set.Spec.Template.Annotations[restartAnnotationKey] == version.RestartAnnotation
	}
	if !accepted {
		return security.NewAPIError(http.StatusUnprocessableEntity, "PREVIEW_CHANGED", "Kubernetes did not preserve the requested change during dry-run")
	}
	return nil
}

func (c *K8sClient) PreviewWorkloadAction(ctx context.Context, i WorkloadIntent) (WorkloadPreview, error) {
	var preview WorkloadPreview
	if err := i.Validate(); err != nil {
		return preview, err
	}
	client, err := c.workloadRESTClient()
	if err != nil {
		return preview, err
	}
	snapshot, err := workloadRead(ctx, client, i, true)
	if err != nil {
		return preview, err
	}
	preview.Version = WorkloadVersion{UID: snapshot.uid, ResourceVersion: snapshot.rv}
	if i.Action == "scale" {
		preview.Before, preview.After = snapshot.replicas, *i.Replicas
		preview.Effect = "Change desired replica count"
		if *i.Replicas == 0 {
			preview.Effect = "Scale to zero; the workload will have no desired replicas"
		}
	} else {
		preview.Version.RestartAnnotation = time.Now().UTC().Format(time.RFC3339Nano)
		preview.Before, preview.After = snapshot.annotations[restartAnnotationKey], preview.Version.RestartAnnotation
		preview.Effect = "Request a rolling restart; completion is not guaranteed by this request"
	}
	if err := workloadPatch(ctx, client, i, snapshot, preview.Version, true); err != nil {
		return WorkloadPreview{}, checkWorkloadPatchError(ctx, client, i, preview.Version, err)
	}
	return preview, nil
}

func (c *K8sClient) CommitWorkloadAction(ctx context.Context, i WorkloadIntent, version WorkloadVersion) error {
	if err := i.Validate(); err != nil {
		return err
	}
	if version.UID == "" || version.ResourceVersion == "" || i.Action == "restart" && version.RestartAnnotation == "" {
		return workloadConflict()
	}
	client, err := c.workloadRESTClient()
	if err != nil {
		return err
	}
	snapshot, err := workloadRead(ctx, client, i, false)
	if apierrors.IsNotFound(err) {
		return workloadConflict()
	}
	if err != nil {
		return err
	}
	if snapshot.uid != version.UID || snapshot.rv != version.ResourceVersion {
		return workloadConflict()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := workloadPatch(ctx, client, i, snapshot, version, false); err != nil {
		classified := checkWorkloadPatchError(ctx, client, i, version, err)
		if apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err) || apierrors.IsNotFound(err) || apierrors.IsConflict(err) || apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsTooManyRequests(err) || apierrors.IsMethodNotSupported(err) {
			return classified
		}
		return security.NewAPIError(http.StatusBadGateway, "OUTCOME_UNKNOWN", "The write result is unknown; reload the workload before taking another action")
	}
	return nil
}

func checkWorkloadPatchError(ctx context.Context, client rest.Interface, i WorkloadIntent, version WorkloadVersion, err error) error {
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return workloadConflict()
	}
	if apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) {
		// Kubernetes can report a failed JSON Patch test as 422 or 400.
		// Re-read only to classify the failure; never repeat the patch.
		current, readErr := workloadRead(ctx, client, i, false)
		if apierrors.IsNotFound(readErr) || readErr == nil && (current.uid != version.UID || current.rv != version.ResourceVersion) {
			return workloadConflict()
		}
	}
	return err
}
