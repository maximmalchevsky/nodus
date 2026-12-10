package kube

import (
	"bytes"
	"context"
	"io"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const previousLogLimit int64 = 512 * 1024

type PreviousLogSnapshot struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (c *K8sClient) ReadPreviousLogs(ctx context.Context, ns, name, uid, container string, lines int64) (PreviousLogSnapshot, error) {
	var out PreviousLogSnapshot
	if ns == "" || !safePathSegment(container) || (lines != 200 && lines != 500 && lines != 1000) {
		return out, telemetryError(400, "INVALID_REQUEST", "Invalid previous log target or line limit")
	}
	obj, err := c.readTelemetryObject(ctx, ns, name, uid)
	if err != nil {
		return out, err
	}
	_, regular := obj.regular[container]
	_, init := obj.init[container]
	if !regular && !init {
		return out, telemetryError(400, "INVALID_REQUEST", "Container does not belong to the selected Pod")
	}
	hc, err := c.telemetryHTTP()
	if err != nil {
		return out, err
	}
	cfg := rest.CopyConfig(c.restConfig)
	cfg.Timeout = hc.Timeout
	cfg.WarningHandlerWithContext = rest.NoWarnings{}
	client, err := kubernetes.NewForConfigAndClient(cfg, hc)
	if err != nil {
		return out, err
	}
	limit := previousLogLimit
	stream, err := client.CoreV1().Pods(ns).GetLogs(name, &corev1.PodLogOptions{Container: container, Previous: true, Follow: false, Timestamps: true, TailLines: &lines, LimitBytes: &limit}).MaxRetries(0).Stream(ctx)
	if err != nil {
		switch {
		case apierrors.IsUnauthorized(err):
			return out, telemetryError(401, "UNAUTHORIZED", "Kubernetes authentication failed")
		case apierrors.IsForbidden(err):
			return out, telemetryError(403, "FORBIDDEN", "Insufficient permission to read Pod logs")
		case apierrors.IsBadRequest(err) || apierrors.IsNotFound(err):
			if _, err = c.readTelemetryObject(ctx, ns, name, uid); err != nil {
				return out, err
			}
			return out, telemetryError(404, "PREVIOUS_LOGS_MISSING", "No previous logs are available for this container")
		case apierrors.IsTooManyRequests(err):
			return out, telemetryError(429, "LIMIT_EXCEEDED", "Kubernetes API is rate limiting log requests")
		default:
			return out, telemetryError(502, "PREVIOUS_LOGS_UNAVAILABLE", "Kubernetes API did not return previous logs")
		}
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, previousLogLimit+1))
	if err != nil {
		return out, telemetryError(502, "PREVIOUS_LOGS_UNAVAILABLE", "Failed to read previous logs")
	}
	_ = stream.Close()
	if _, err = c.readTelemetryObject(ctx, ns, name, uid); err != nil {
		return out, err
	}
	out.Truncated = int64(len(data)) >= previousLogLimit
	if int64(len(data)) > previousLogLimit {
		data = data[:previousLogLimit]
	}
	count := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		count++
	}
	for ; count > int(lines); count-- {
		first := bytes.IndexByte(data, '\n')
		if first < 0 {
			break
		}
		data = data[first+1:]
		out.Truncated = true
	}
	out.Text = string(bytes.ToValidUTF8(data, []byte{'?'}))
	return out, nil
}
