package streams

import (
	"encoding/json"

	"nodus/internal/kube"
	"nodus/internal/security"
)

type ClientMessage struct {
	Type            string               `json:"type"`           // subscribe | unsubscribe
	SubscriptionID  string               `json:"subscriptionId"` // client-assigned id
	Generation      int64                `json:"generation"`     // client generation counter
	Topic           string               `json:"topic"`          // resources | logs
	ClusterID       string               `json:"clusterId"`
	Resource        string               `json:"resource"` // pods | nodes | namespaces
	Target          *kube.ResourceTarget `json:"target,omitempty"`
	Namespace       string               `json:"namespace"`
	ResourceVersion string               `json:"resourceVersion"` // for resources topic

	// For logs topic
	Name       string `json:"name"`       // pod name
	UID        string `json:"uid"`        // pod uid
	Container  string `json:"container"`  // container name
	Follow     bool   `json:"follow"`     // follow logs
	TailLines  int64  `json:"tailLines"`  // initial tail lines (default 200)
	Timestamps bool   `json:"timestamps"` // include timestamps
}

type ServerEnvelope struct {
	Type           string                `json:"type"` // subscribed | resource-event | resync-required | log-lines | log-gap | log-end | error
	SubscriptionID string                `json:"subscriptionId"`
	Generation     int64                 `json:"generation"`
	ClusterID      string                `json:"clusterId"`
	Resource       string                `json:"resource"`
	Target         *kube.ResourceTarget  `json:"target,omitempty"`
	Namespace      string                `json:"namespace"`
	Payload        any                   `json:"payload,omitempty"`
	Error          *security.ErrorDetail `json:"error,omitempty"`
}

type ResourceEventPayload struct {
	EventType string `json:"eventType"` // ADDED | MODIFIED | DELETED | BOOKMARK
	Object    any    `json:"object"`
}

type ResyncRequiredPayload struct {
	Reason string `json:"reason"` // expired | disconnected | overflow
}

type LogLinesPayload struct {
	Lines []string `json:"lines"`
}

type LogGapPayload struct {
	DroppedLines int64  `json:"droppedLines"`
	Reason       string `json:"reason"` // overflow
}

type LogEndPayload struct {
	Reason string `json:"reason"` // eof
}

func MarshalEnvelope(env ServerEnvelope) ([]byte, error) {
	return json.Marshal(env)
}
