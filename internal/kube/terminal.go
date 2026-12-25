package kube

import (
	"context"
	"errors"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

var ErrTerminalTarget = errors.New("terminal requires the selected running container")

type TerminalTarget struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	UID       string `json:"uid"`
	Container string `json:"container"`
	Shell     string `json:"shell"`
}

// OpenTerminal never runs a command on the Nodus host. Validate the live Pod
// immediately before the name-addressed Kubernetes exec upgrade.
func (c *K8sClient) OpenTerminal(ctx context.Context, t TerminalTarget, streams remotecommand.StreamOptions) error {
	if len(validation.IsDNS1123Label(t.Namespace)) != 0 || len(validation.IsDNS1123Subdomain(t.Pod)) != 0 ||
		len(validation.IsDNS1123Label(t.Container)) != 0 || t.UID == "" || len(t.UID) > 128 ||
		(t.Shell != "/bin/sh" && t.Shell != "/bin/bash") {
		return ErrTerminalTarget
	}
	pod, err := c.Clientset().CoreV1().Pods(t.Namespace).Get(ctx, t.Pod, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if string(pod.UID) != t.UID || pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning {
		return ErrTerminalTarget
	}
	running := false
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == t.Container && status.State.Running != nil {
			running = true
			break
		}
	}
	if !running {
		return ErrTerminalTarget
	}
	req := c.streamingClientset.CoreV1().RESTClient().Get().Namespace(t.Namespace).Resource("pods").Name(t.Pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: t.Container, Command: []string{t.Shell}, Stdin: true, Stdout: true, TTY: true,
		}, scheme.ParameterCodec)
	executor, err := remotecommand.NewWebSocketExecutor(c.restConfig, http.MethodGet, req.URL().String())
	if err != nil {
		return err
	}
	streams.Tty = true
	return executor.StreamWithContext(ctx, streams)
}
