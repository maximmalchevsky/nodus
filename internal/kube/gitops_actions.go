package kube

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/security"
)

const (
	argoRefresh = "argocd.argoproj.io/refresh"
	fluxRequest = "reconcile.fluxcd.io/requestedAt"
)

type GitOpsIntent struct {
	ResourceTarget
	Action          string `json:"action"`
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
}

type GitOpsChange struct{ Before, After, RequestTime string }

func gitOpsConflict() error {
	return security.NewAPIError(409, security.ErrCodeResourceChanged, "GitOps resource changed. Refresh and request a new preview.")
}

func (c *K8sClient) gitOpsObject(ctx context.Context, i GitOpsIntent) (GitOpsItem, error) {
	if len(validation.IsDNS1123Label(i.Namespace)) != 0 || len(validation.IsDNS1123Subdomain(i.Name)) != 0 ||
		i.UID == "" || len(i.UID) > 128 || i.ResourceVersion == "" || len(i.ResourceVersion) > 1024 {
		return GitOpsItem{}, workloadInvalid("Invalid GitOps object identity")
	}
	discovery, err := c.Discover(ctx, false)
	if err != nil {
		return GitOpsItem{}, err
	}
	index := slices.IndexFunc(discovery.Resources, func(d DiscoveredResource) bool {
		return d.ResourceTarget == i.ResourceTarget && slices.ContainsFunc(gitOpsTypes, func(g gitOpsType) bool { return g.matches(d) })
	})
	if index < 0 {
		return GitOpsItem{}, workloadInvalid("Unsupported GitOps type or version")
	}
	d := discovery.Resources[index]
	if !hasVerb(d, "get") || !hasVerb(d, "patch") {
		return GitOpsItem{}, workloadInvalid("API does not support GitOps changes")
	}
	raw, _, err := c.genericGET(ctx, i.ResourceTarget, i.Namespace, i.Name, "application/json", nil)
	if err != nil {
		return GitOpsItem{}, err
	}
	var obj gitOpsObject
	if json.Unmarshal(raw, &obj) != nil {
		return GitOpsItem{}, badPayload()
	}
	item, err := obj.project(d, i.Namespace, true)
	if err != nil {
		return GitOpsItem{}, err
	}
	if item.Name != i.Name || item.UID != i.UID || item.ResourceVersion != i.ResourceVersion {
		return GitOpsItem{}, gitOpsConflict()
	}
	if !slices.Contains(item.Actions, i.Action) {
		return GitOpsItem{}, workloadInvalid("Action unavailable for the current controller state")
	}
	return item, nil
}

// The browser never supplies a patch, source URL, sync strategy or revision.
// Both stages resolve the current object, and the write carries UID and RV.
func (c *K8sClient) ApplyGitOps(ctx context.Context, i GitOpsIntent, preview bool, requestTime string) (GitOpsChange, error) {
	var change GitOpsChange
	item, err := c.gitOpsObject(ctx, i)
	if err != nil {
		return change, err
	}
	meta := map[string]any{"uid": item.UID, "resourceVersion": item.ResourceVersion}
	patch := map[string]any{"metadata": meta}
	opts := metav1.PatchOptions{FieldValidation: metav1.FieldValidationStrict, FieldManager: "nodus-gitops"}
	if preview {
		opts.DryRun = []string{metav1.DryRunAll}
		requestTime = time.Now().UTC().Format(time.RFC3339Nano)
	}
	change.RequestTime = requestTime
	var check func(*unstructured.Unstructured) bool
	switch i.Action {
	case "refresh", "reconcile":
		key, value := argoRefresh, "normal"
		if i.Action == "reconcile" {
			key, value = fluxRequest, requestTime
		}
		meta["annotations"] = map[string]string{key: value}
		valueBefore := "—"
		if i.Action == "reconcile" && item.lastRequest != "" {
			valueBefore = item.lastRequest
		}
		change.Before = "metadata.annotations[" + key + "]: " + valueBefore
		change.After = "metadata.annotations[" + key + "]: " + value
		check = func(u *unstructured.Unstructured) bool { return u.GetAnnotations()[key] == value }
	case "suspend", "resume":
		suspended := i.Action == "suspend"
		patch["spec"] = map[string]bool{"suspend": suspended}
		change.Before = "spec.suspend: " + strconv.FormatBool(item.Suspended)
		change.After = "spec.suspend: " + strconv.FormatBool(suspended)
		check = func(u *unstructured.Unstructured) bool {
			value, found, err := unstructured.NestedBool(u.Object, "spec", "suspend")
			return err == nil && found && value == suspended
		}
	case "sync":
		patch["operation"] = map[string]any{"sync": map[string]any{"revision": item.Revision, "prune": false, "syncStrategy": map[string]any{"hook": map[string]bool{"force": false}}}}
		change.Before = "operation: —"
		change.After = "operation.sync.revision: " + item.Revision + "\noperation.sync.prune: false\noperation.sync.syncStrategy.hook.force: false"
		check = func(u *unstructured.Unstructured) bool {
			revision, _, err := unstructured.NestedString(u.Object, "operation", "sync", "revision")
			prune, _, e1 := unstructured.NestedBool(u.Object, "operation", "sync", "prune")
			force, _, e2 := unstructured.NestedBool(u.Object, "operation", "sync", "syncStrategy", "hook", "force")
			return err == nil && e1 == nil && e2 == nil && revision == item.Revision && !prune && !force
		}
	default:
		return change, workloadInvalid("Unsupported GitOps action")
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return change, err
	}
	client, err := c.dynamicResource(i.ResourceTarget, true, i.Namespace)
	if err != nil {
		return change, err
	}
	updated, err := client.Patch(ctx, i.Name, types.MergePatchType, data, opts)
	if err != nil {
		return change, err
	}
	if updated.GetAPIVersion() != apiVersion(item.ResourceTarget) || updated.GetKind() != item.Kind || updated.GetNamespace() != item.Namespace ||
		updated.GetName() != item.Name || string(updated.GetUID()) != item.UID || !check(updated) {
		return change, badPayload()
	}
	return change, nil
}
