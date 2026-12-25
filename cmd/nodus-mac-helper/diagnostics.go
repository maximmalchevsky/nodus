package main

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
)

type PodDiagnosticsResponse struct {
	Diagnostics PodDiagnostics `json:"diagnostics"`
}

type PodDiagnostics struct {
	Reason     string                   `json:"reason"`
	Containers []PodContainerDiagnostic `json:"containers"`
	Conditions []PodConditionDiagnostic `json:"conditions"`
}

type PodContainerDiagnostic struct {
	Name           string `json:"name"`
	IsInit         bool   `json:"isInit"`
	Ready          *bool  `json:"ready,omitempty"`
	Restarts       *int   `json:"restarts,omitempty"`
	State          string `json:"state"`
	Reason         string `json:"reason"`
	ExitCode       *int   `json:"exitCode,omitempty"`
	LastReason     string `json:"lastReason"`
	LastExitCode   *int   `json:"lastExitCode,omitempty"`
	LastFinishedAt *int64 `json:"lastFinishedAt,omitempty"`
}

type PodConditionDiagnostic struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

func runPodDiagnostics(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "pods" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Namespace == "" || req.Name == "" || req.UID == "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if len(validation.IsDNS1123Label(req.Namespace)) > 0 || len(validation.IsDNS1123Subdomain(req.Name)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	pod, err := client.GetPod(ctx, req.Namespace, req.Name)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	if string(pod.UID) != req.UID || pod.Name != req.Name || pod.Namespace != req.Namespace {
		return ErrorResponse{Error: errChanged}
	}

	return PodDiagnosticsResponse{
		Diagnostics: mapPodDiagnostics(pod),
	}
}

func mapPodDiagnostics(pod *corev1.Pod) PodDiagnostics {
	regStatuses := make(map[string]*corev1.ContainerStatus, len(pod.Status.ContainerStatuses))
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		regStatuses[cs.Name] = cs
	}
	initStatuses := make(map[string]*corev1.ContainerStatus, len(pod.Status.InitContainerStatuses))
	for i := range pod.Status.InitContainerStatuses {
		cs := &pod.Status.InitContainerStatuses[i]
		initStatuses[cs.Name] = cs
	}

	containers := make([]PodContainerDiagnostic, 0, len(pod.Spec.Containers)+len(pod.Spec.InitContainers))
	for i := range pod.Spec.Containers {
		name := pod.Spec.Containers[i].Name
		containers = append(containers, mapContainerDiagnostic(name, false, regStatuses[name]))
	}
	for i := range pod.Spec.InitContainers {
		name := pod.Spec.InitContainers[i].Name
		containers = append(containers, mapContainerDiagnostic(name, true, initStatuses[name]))
	}

	conditions := make([]PodConditionDiagnostic, 0, len(pod.Status.Conditions))
	for i := range pod.Status.Conditions {
		c := &pod.Status.Conditions[i]
		conditions = append(conditions, PodConditionDiagnostic{
			Type:   string(c.Type),
			Status: string(c.Status),
			Reason: c.Reason,
		})
	}

	return PodDiagnostics{
		Reason:     pod.Status.Reason,
		Containers: containers,
		Conditions: conditions,
	}
}

func mapContainerDiagnostic(name string, isInit bool, cs *corev1.ContainerStatus) PodContainerDiagnostic {
	out := PodContainerDiagnostic{
		Name:   name,
		IsInit: isInit,
		State:  "Unknown",
	}
	if cs == nil {
		return out
	}

	ready := cs.Ready
	restarts := int(cs.RestartCount)
	out.Ready = &ready
	out.Restarts = &restarts

	switch {
	case cs.State.Waiting != nil:
		out.State = "Waiting"
		out.Reason = cs.State.Waiting.Reason
	case cs.State.Running != nil:
		out.State = "Running"
	case cs.State.Terminated != nil:
		out.State = "Terminated"
		out.Reason = cs.State.Terminated.Reason
		exit := int(cs.State.Terminated.ExitCode)
		out.ExitCode = &exit
	}

	if last := cs.LastTerminationState.Terminated; last != nil {
		out.LastReason = last.Reason
		exit := int(last.ExitCode)
		out.LastExitCode = &exit
		if !last.FinishedAt.IsZero() {
			ts := last.FinishedAt.Unix()
			out.LastFinishedAt = &ts
		}
	}

	return out
}

func runPreviousLogs(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Container == "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Namespace == "" || req.Name == "" || req.UID == "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if len(validation.IsDNS1123Label(req.Namespace)) > 0 ||
		len(validation.IsDNS1123Subdomain(req.Name)) > 0 ||
		len(validation.IsDNS1123Label(req.Container)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	snap, err := client.ReadPreviousLogs(ctx, req.Namespace, req.Name, req.UID, req.Container, logTailLines)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}

	return LogsResponse{
		Logs:      snap.Text,
		Truncated: snap.Truncated,
	}
}
