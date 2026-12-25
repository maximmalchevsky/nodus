package main

import (
	"context"

	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
)

type HelmResponse struct {
	Helm    []kube.HelmRelease `json:"helm"`
	Skipped int                `json:"skipped"`
}

type GitOpsResponse struct {
	GitOps kube.GitOpsResult `json:"gitOps"`
}

func runHelm(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Name != "" || req.UID != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	ns := req.Namespace
	if ns == "" {
		ns = "*"
	}

	items, skipped, err := client.HelmReleases(ctx, ns, "")
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	if items == nil {
		items = make([]kube.HelmRelease, 0)
	}
	return HelmResponse{
		Helm:    items,
		Skipped: skipped,
	}
}

func runHelmHistory(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Namespace == "" || req.Name == "" || req.UID == "" || len(req.UID) > 128 {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if len(validation.IsDNS1123Label(req.Namespace)) > 0 ||
		len(req.Name) > 53 ||
		len(validation.IsDNS1123Subdomain(req.Name)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	items, skipped, err := client.HelmReleases(ctx, req.Namespace, req.Name)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	if len(items) == 0 {
		return ErrorResponse{Error: errNotFound}
	}
	if items[0].UID != req.UID || items[0].Namespace != req.Namespace || items[0].Name != req.Name {
		return ErrorResponse{Error: errChanged}
	}

	return HelmResponse{
		Helm:    items,
		Skipped: skipped,
	}
}

func runGitOps(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Name != "" || req.UID != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	ns := req.Namespace
	if ns == "" {
		ns = "*"
	}

	result, err := client.GitOps(ctx, ns, true, false)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	if result.Items == nil {
		result.Items = make([]kube.GitOpsItem, 0)
	}
	if result.Installed == nil {
		result.Installed = make([]string, 0)
	}
	if result.Issues == nil {
		result.Issues = make([]kube.GitOpsIssue, 0)
	}
	for i := range result.Items {
		if result.Items[i].Conditions == nil {
			result.Items[i].Conditions = make([]kube.GitOpsCondition, 0)
		}
		if result.Items[i].Actions == nil {
			result.Items[i].Actions = make([]string, 0)
		}
	}
	return GitOpsResponse{GitOps: result}
}
