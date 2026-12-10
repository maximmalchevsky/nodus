package streams

import (
	"context"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/watch"
	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

// sendGenericWatchEvent reports a lost frame without blocking the watcher.
func (s *WSSession) sendGenericWatchEvent(env ServerEnvelope) bool {
	if s.sendDataEnvelope(env) {
		return true
	}
	env.Type = "resync-required"
	env.Payload = ResyncRequiredPayload{Reason: "overflow"}
	s.sendControlEnvelope(env)
	return false
}

func (s *WSSession) runGenericResourceWatch(ctx context.Context, cluster *clusters.ClusterInstance, sub *activeSub, msg ClientMessage) {
	defer s.handleUnsubscribeSub(sub)
	envelope := func(kind string, payload any, err error) ServerEnvelope {
		env := ServerEnvelope{Type: kind, SubscriptionID: msg.SubscriptionID, Generation: msg.Generation, ClusterID: msg.ClusterID, Resource: msg.Target.Resource, Target: msg.Target, Namespace: msg.Namespace, Payload: payload}
		if err != nil {
			safe := security.SanitizeK8sError(err)
			env.Error = &security.ErrorDetail{Code: safe.Code, Message: safe.Message}
		}
		return env
	}
	watcher, desc, err := cluster.Client.WatchGeneric(ctx, *msg.Target, msg.Namespace, msg.ResourceVersion)
	if err != nil {
		if ctx.Err() == nil {
			if apierrors.IsResourceExpired(err) {
				s.sendControlEnvelope(envelope("resync-required", ResyncRequiredPayload{Reason: "expired"}, nil))
			} else {
				s.sendControlEnvelope(envelope("error", nil, err))
			}
		}
		return
	}
	defer watcher.Stop()
	for {
		select {
		case <-ctx.Done():
			if s.ctx.Err() == nil && cluster.Context().Err() != nil {
				s.sendControlEnvelope(envelope("resync-required", ResyncRequiredPayload{Reason: "disconnected"}, nil))
			}
			return
		case event, ok := <-watcher.ResultChan():
			if !ok {
				if ctx.Err() == nil {
					s.sendControlEnvelope(envelope("resync-required", ResyncRequiredPayload{Reason: "disconnected"}, nil))
				}
				return
			}
			if event.Type == watch.Error {
				s.sendControlEnvelope(envelope("resync-required", ResyncRequiredPayload{Reason: "expired"}, nil))
				return
			}
			obj, err := kube.GenericEventObject(desc, event.Object, msg.Namespace, event.Type == watch.Bookmark)
			if err != nil {
				s.sendControlEnvelope(envelope("error", nil, err))
				return
			}
			if !s.sendGenericWatchEvent(envelope("resource-event", ResourceEventPayload{EventType: string(event.Type), Object: obj}, nil)) {
				return
			}
		}
	}
}
