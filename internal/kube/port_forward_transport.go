package kube

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/streaming/pkg/httpstream"
	"nodus/internal/portforward"
	"nodus/internal/security"
)

const forwardClientLimit = 16
const forwardCheckInterval = 5 * time.Second

var errForwardClosed = errors.New("Kubernetes port-forward stream closed")

func (c *K8sClient) RunPortForward(ctx context.Context, address string, attempt portforward.Attempt, ready func() bool) error {
	return c.runPortForward(ctx, address, attempt, ready, forwardCheckInterval)
}

func (c *K8sClient) runPortForward(ctx context.Context, address string, attempt portforward.Attempt, ready func() bool, checkInterval time.Duration) error {
	host, port, err := net.SplitHostPort(address)
	number, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || parseErr != nil || host != portforward.Loopback || number < 1024 || ready == nil {
		return portforward.ErrInvalidTarget
	}
	verify := func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		var choice *PortForwardPodChoice
		if attempt.Target.Resource == "services" {
			choice = &PortForwardPodChoice{Name: attempt.Pod.Name, UID: attempt.Pod.UID}
		}
		current, err := c.ResolvePortForwardTarget(ctx, attempt.Target, choice)
		if err != nil {
			switch security.SanitizeK8sError(err).Status {
			case 401:
				return portforward.ErrUnauthorized
			case 403:
				return portforward.ErrForbidden
			case 400, 404, 409:
				return portforward.ErrTargetChanged
			default:
				return errForwardClosed
			}
		}
		if current != attempt.Pod {
			return portforward.ErrTargetChanged
		}
		return nil
	}
	if err := verify(ctx); err != nil {
		return err
	}
	wire, err := c.openPortForward(ctx, attempt.Pod, verify)
	if err != nil {
		return err
	}
	defer wire.close()
	if err := verify(ctx); err != nil {
		return err
	}
	select {
	case <-wire.streams.CloseChan():
		return errForwardClosed
	default:
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	if ctx.Err() != nil || !ready() {
		return ctx.Err()
	}

	ctx, cancel := context.WithCancelCause(ctx)
	var workers sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { _ = listener.Close(); _ = wire.raw.Close() })
	defer func() { cancel(nil); _ = listener.Close(); _ = wire.raw.Close(); workers.Wait(); stop() }()
	workers.Go(func() {
		tick := time.NewTicker(checkInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wire.streams.CloseChan():
				cancel(errForwardClosed)
				return
			case <-tick.C:
				if err := verify(ctx); err != nil {
					cancel(err)
					return
				}
			}
		}
	})
	slots := make(chan struct{}, forwardClientLimit)
	var requestID uint64
	for {
		local, err := listener.Accept()
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return errForwardClosed
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = local.Close()
			continue
		}
		requestID++
		id := requestID
		workers.Go(func() {
			defer func() { <-slots }()
			defer local.Close()
			closeOnCancel := context.AfterFunc(ctx, func() { _ = local.Close() })
			defer closeOnCancel()
			if err := verify(ctx); err != nil {
				cancel(err)
				return
			}
			if ctx.Err() == nil {
				forwardLocalTCP(ctx, wire.streams, local, attempt.Pod.Port, id)
			}
		})
	}
}

func forwardLocalTCP(ctx context.Context, streams httpstream.Connection, local net.Conn, port uint16, id uint64) {
	headers := http.Header{}
	headers.Set(corev1.PortHeader, strconv.Itoa(int(port)))
	headers.Set(corev1.PortForwardRequestIDHeader, strconv.FormatUint(id, 10))
	headers.Set(corev1.StreamType, corev1.StreamTypeError)
	errStream, err := streams.CreateStream(headers)
	if err != nil {
		return
	}
	defer streams.RemoveStreams(errStream)
	defer errStream.Reset()
	if err := errStream.Close(); err != nil {
		return
	}
	headers = headers.Clone()
	headers.Set(corev1.StreamType, corev1.StreamTypeData)
	data, err := streams.CreateStream(headers)
	if err != nil {
		return
	}
	defer streams.RemoveStreams(data)
	var copyWorkers sync.WaitGroup
	defer func() { _ = local.Close(); _ = data.Reset(); _ = errStream.Reset(); copyWorkers.Wait() }()
	remoteDone, broken := make(chan struct{}), make(chan struct{}, 2)
	copyWorkers.Go(func() {
		// Reading one byte suffices to detect failure; upstream messages are not retained.
		var b [1]byte
		if n, err := io.ReadFull(errStream, b[:]); n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
			broken <- struct{}{}
		}
	})
	copyWorkers.Go(func() {
		defer close(remoteDone)
		_, _ = io.Copy(local, data)
	})
	copyWorkers.Go(func() {
		if _, err := io.Copy(data, local); err != nil {
			broken <- struct{}{}
		}
		_ = data.Close()
	})
	select {
	case <-ctx.Done():
	case <-remoteDone:
	case <-broken:
	}
}
