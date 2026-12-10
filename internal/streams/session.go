package streams

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/fasthttp/websocket"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/watch"

	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/security"
)

const (
	MaxIncomingFrameSize = 64 * 1024 // 64KiB
	MaxSubscriptions     = 8
	WriteWait            = 5 * time.Second
	PongWait             = 30 * time.Second
	PingPeriod           = (PongWait * 9) / 10
	OutQueueBuffer       = 256
	ControlQueueBuffer   = 32
	MaxLogLineLength     = 64 * 1024 // 64KiB
)

type activeSub struct {
	id         string
	generation int64
	clusterID  string
	resource   string
	namespace  string
	topic      string
	cancel     context.CancelFunc
}

type WSSession struct {
	conn         *websocket.Conn
	registry     *clusters.Registry
	outQueue     chan []byte
	controlQueue chan []byte
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	subs         map[string]*activeSub
	closedOnce   sync.Once
}

func NewWSSession(conn *websocket.Conn, registry *clusters.Registry) *WSSession {
	ctx, cancel := context.WithCancel(context.Background())
	s := &WSSession{
		conn:         conn,
		registry:     registry,
		outQueue:     make(chan []byte, OutQueueBuffer),
		controlQueue: make(chan []byte, ControlQueueBuffer),
		ctx:          ctx,
		cancel:       cancel,
		subs:         make(map[string]*activeSub),
	}
	return s
}

func (s *WSSession) Run() {
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		s.writePump()
	}()

	go func() {
		defer wg.Done()
		s.readPump()
	}()

	wg.Wait()
	s.Close()
}

func (s *WSSession) Close() {
	s.closedOnce.Do(func() {
		s.cancel()

		s.mu.Lock()
		for _, sub := range s.subs {
			sub.cancel()
		}
		s.subs = make(map[string]*activeSub)
		s.mu.Unlock()

		_ = s.conn.Close()
	})
}

// sendDataEnvelope enqueues regular data envelopes. Returns false if queue is full.
func (s *WSSession) sendDataEnvelope(env ServerEnvelope) bool {
	data, err := MarshalEnvelope(env)
	if err != nil {
		return false
	}

	select {
	case <-s.ctx.Done():
		return false
	case s.outQueue <- data:
		return true
	default:
		return false
	}
}

// sendControlEnvelope sends guaranteed control envelope via controlQueue.
// If controlQueue is also full, connection is closed to force client resync.
func (s *WSSession) sendControlEnvelope(env ServerEnvelope) bool {
	data, err := MarshalEnvelope(env)
	if err != nil {
		return false
	}

	select {
	case <-s.ctx.Done():
		return false
	case s.controlQueue <- data:
		return true
	default:
		// Control queue overflow: close connection so client reconnects and resyncs
		_ = s.conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "resync-required: overflow"),
			time.Now().Add(time.Second),
		)
		s.Close()
		return false
	}
}

// writePump writes ONE JSON per WebSocket message (no NDJSON batching).
func (s *WSSession) writePump() {
	ticker := time.NewTicker(PingPeriod)
	defer func() {
		ticker.Stop()
		s.Close()
	}()

	for {
		select {
		case <-s.ctx.Done():
			return

		// High priority control messages
		case cMsg, ok := <-s.controlQueue:
			_ = s.conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if !ok {
				return
			}
			if err := s.conn.WriteMessage(websocket.TextMessage, cMsg); err != nil {
				return
			}

		// Normal data messages (one JSON envelope per WebSocket frame)
		case dMsg, ok := <-s.outQueue:
			_ = s.conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if !ok {
				_ = s.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := s.conn.WriteMessage(websocket.TextMessage, dMsg); err != nil {
				return
			}

		case <-ticker.C:
			_ = s.conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if err := s.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (s *WSSession) readPump() {
	defer s.Close()

	s.conn.SetReadLimit(MaxIncomingFrameSize)
	_ = s.conn.SetReadDeadline(time.Now().Add(PongWait))
	s.conn.SetPongHandler(func(string) error {
		_ = s.conn.SetReadDeadline(time.Now().Add(PongWait))
		return nil
	})

	for {
		_, message, err := s.conn.ReadMessage()
		if err != nil {
			break
		}

		var clientMsg ClientMessage
		if err := json.Unmarshal(message, &clientMsg); err != nil {
			s.sendControlEnvelope(ServerEnvelope{
				Type:  "error",
				Error: &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: "Malformed JSON message"},
			})
			continue
		}

		s.handleClientMessage(clientMsg)
	}
}

func (s *WSSession) handleClientMessage(msg ClientMessage) {
	switch msg.Type {
	case "subscribe":
		s.handleSubscribe(msg)
	case "unsubscribe":
		s.handleUnsubscribe(msg.SubscriptionID)
	default:
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: fmt.Sprintf("Unknown message type %q", msg.Type)},
		})
	}
}

func (s *WSSession) handleUnsubscribe(subID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sub, ok := s.subs[subID]; ok {
		sub.cancel()
		delete(s.subs, subID)
	}
}

// handleUnsubscribeSub cleans up only if the active subscription is the exact same instance.
// This prevents a delayed exit of an old goroutine from canceling a newly resubscribed sub with the same ID.
func (s *WSSession) handleUnsubscribeSub(sub *activeSub) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if current, ok := s.subs[sub.id]; ok && current == sub {
		sub.cancel()
		delete(s.subs, sub.id)
	}
}

func (s *WSSession) handleSubscribe(msg ClientMessage) {
	if msg.SubscriptionID == "" {
		s.sendControlEnvelope(ServerEnvelope{
			Type:  "error",
			Error: &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: "Missing subscriptionId"},
		})
		return
	}

	switch msg.Topic {
	case "resources":
		desc, ok := kube.LookupDescriptor(msg.Resource)
		if !ok {
			s.sendControlEnvelope(ServerEnvelope{
				Type:           "error",
				SubscriptionID: msg.SubscriptionID,
				Generation:     msg.Generation,
				ClusterID:      msg.ClusterID,
				Target:         msg.Target,
				Resource:       msg.Resource,
				Namespace:      msg.Namespace,
				Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: fmt.Sprintf("Unsupported resource type %q", msg.Resource)},
			})
			return
		}
		if err := kube.ValidateScope(desc, msg.Namespace, false); err != nil {
			s.sendControlEnvelope(ServerEnvelope{
				Type:           "error",
				SubscriptionID: msg.SubscriptionID,
				Generation:     msg.Generation,
				ClusterID:      msg.ClusterID,
				Target:         msg.Target,
				Resource:       msg.Resource,
				Namespace:      msg.Namespace,
				Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: err.Error()},
			})
			return
		}
	case "api-resources":
		if msg.Target == nil {
			s.sendControlEnvelope(ServerEnvelope{Type: "error", SubscriptionID: msg.SubscriptionID, Generation: msg.Generation, ClusterID: msg.ClusterID, Error: &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: "Missing API resource target"}})
			return
		}
		if err := kube.ValidateGenericTarget(*msg.Target); err != nil {
			apiErr := security.SanitizeK8sError(err)
			s.sendControlEnvelope(ServerEnvelope{Type: "error", SubscriptionID: msg.SubscriptionID, Generation: msg.Generation, ClusterID: msg.ClusterID, Target: msg.Target, Error: &security.ErrorDetail{Code: apiErr.Code, Message: apiErr.Message}})
			return
		}
		msg.Resource = msg.Target.Resource
	case "logs":
		if msg.Resource != "" && msg.Resource != "pods" {
			s.sendControlEnvelope(ServerEnvelope{
				Type:           "error",
				SubscriptionID: msg.SubscriptionID,
				Generation:     msg.Generation,
				ClusterID:      msg.ClusterID,
				Target:         msg.Target,
				Resource:       msg.Resource,
				Namespace:      msg.Namespace,
				Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: "Logs are only supported for pods"},
			})
			return
		}
	default:
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: fmt.Sprintf("Unknown topic %q", msg.Topic)},
		})
		return
	}

	s.mu.Lock()
	if len(s.subs) >= MaxSubscriptions {
		s.mu.Unlock()
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: security.ErrCodeLimitExceeded, Message: "Maximum subscriptions exceeded"},
		})
		return
	}

	if _, exists := s.subs[msg.SubscriptionID]; exists {
		s.mu.Unlock()
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: "Subscription ID already active without unsubscribe"},
		})
		return
	}

	subCtx, subCancel := context.WithCancel(s.ctx)
	sub := &activeSub{
		id:         msg.SubscriptionID,
		generation: msg.Generation,
		clusterID:  msg.ClusterID,
		resource:   msg.Resource,
		namespace:  msg.Namespace,
		topic:      msg.Topic,
		cancel:     subCancel,
	}
	s.subs[msg.SubscriptionID] = sub
	s.mu.Unlock()

	// Confirm subscription accepted via control path
	s.sendControlEnvelope(ServerEnvelope{
		Type:           "subscribed",
		SubscriptionID: msg.SubscriptionID,
		Generation:     msg.Generation,
		ClusterID:      msg.ClusterID,
		Target:         msg.Target,
		Resource:       msg.Resource,
		Namespace:      msg.Namespace,
	})

	clusterInst, ok := s.registry.Get(msg.ClusterID)
	if !ok {
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: security.ErrCodeNotFound, Message: "Cluster not found"},
		})
		s.handleUnsubscribeSub(sub)
		return
	}

	// Link subscription context with cluster context BEFORE any upstream request
	combinedCtx, combinedCancel := context.WithCancel(subCtx)
	go func() {
		select {
		case <-clusterInst.Context().Done():
			combinedCancel()
		case <-subCtx.Done():
		}
	}()

	switch msg.Topic {
	case "api-resources":
		go func() {
			defer combinedCancel()
			s.runGenericResourceWatch(combinedCtx, clusterInst, sub, msg)
		}()
	case "resources":
		go func() {
			defer combinedCancel()
			s.runResourceWatch(combinedCtx, clusterInst, sub, msg)
		}()
	case "logs":
		go func() {
			defer combinedCancel()
			s.runLogStream(combinedCtx, clusterInst, sub, msg)
		}()
	default:
		combinedCancel()
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: security.ErrCodeInvalidRequest, Message: fmt.Sprintf("Unknown topic %q", msg.Topic)},
		})
		s.handleUnsubscribeSub(sub)
	}
}

func (s *WSSession) runResourceWatch(ctx context.Context, cluster *clusters.ClusterInstance, sub *activeSub, msg ClientMessage) {
	defer s.handleUnsubscribeSub(sub)

	watcher, err := cluster.Client.WatchResources(ctx, msg.Resource, msg.Namespace, msg.ResourceVersion)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return
		}
		apiErr := security.SanitizeK8sError(err)
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: apiErr.Code, Message: apiErr.Message},
		})
		return
	}
	defer watcher.Stop()

	for {
		select {
		case <-ctx.Done():
			// Only send resync-required if cluster context was canceled (disconnected/deleted)
			if s.ctx.Err() == nil && cluster.Context().Err() != nil {
				s.sendControlEnvelope(ServerEnvelope{
					Type:           "resync-required",
					SubscriptionID: msg.SubscriptionID,
					Generation:     msg.Generation,
					ClusterID:      msg.ClusterID,
					Target:         msg.Target,
					Resource:       msg.Resource,
					Namespace:      msg.Namespace,
					Payload:        ResyncRequiredPayload{Reason: "disconnected"},
				})
			}
			return
		case event, ok := <-watcher.ResultChan():
			if !ok {
				s.sendControlEnvelope(ServerEnvelope{
					Type:           "resync-required",
					SubscriptionID: msg.SubscriptionID,
					Generation:     msg.Generation,
					ClusterID:      msg.ClusterID,
					Target:         msg.Target,
					Resource:       msg.Resource,
					Namespace:      msg.Namespace,
					Payload:        ResyncRequiredPayload{Reason: "disconnected"},
				})
				return
			}

			if event.Type == watch.Error {
				s.sendControlEnvelope(ServerEnvelope{
					Type:           "resync-required",
					SubscriptionID: msg.SubscriptionID,
					Generation:     msg.Generation,
					ClusterID:      msg.ClusterID,
					Target:         msg.Target,
					Resource:       msg.Resource,
					Namespace:      msg.Namespace,
					Payload:        ResyncRequiredPayload{Reason: "expired"},
				})
				return
			}

			// Ensure TypeMeta is set, managedFields are stripped, and Secrets are sanitized
			normObj := kube.NormalizeObject(event.Object)

			sent := s.sendDataEnvelope(ServerEnvelope{
				Type:           "resource-event",
				SubscriptionID: msg.SubscriptionID,
				Generation:     msg.Generation,
				ClusterID:      msg.ClusterID,
				Target:         msg.Target,
				Resource:       msg.Resource,
				Namespace:      msg.Namespace,
				Payload: ResourceEventPayload{
					EventType: string(event.Type),
					Object:    normObj,
				},
			})

			if !sent {
				// Queue overflow on resource events: guaranteed resync-required via control queue
				s.sendControlEnvelope(ServerEnvelope{
					Type:           "resync-required",
					SubscriptionID: msg.SubscriptionID,
					Generation:     msg.Generation,
					ClusterID:      msg.ClusterID,
					Target:         msg.Target,
					Resource:       msg.Resource,
					Namespace:      msg.Namespace,
					Payload:        ResyncRequiredPayload{Reason: "overflow"},
				})
				return
			}
		}
	}
}

func verifyPodUID(ctx context.Context, cluster *clusters.ClusterInstance, namespace, name, expectedUID string) *security.APIError {
	if expectedUID == "" {
		return nil
	}
	res, err := cluster.Client.GetResource(ctx, "pods", namespace, name)
	if err != nil {
		return security.SanitizeK8sError(err)
	}
	if pod, ok := res.(*corev1.Pod); ok && string(pod.UID) != expectedUID {
		return security.NewAPIError(
			http.StatusNotFound,
			security.ErrCodeNotFound,
			fmt.Sprintf("Pod UID mismatch (expected %s, got %s)", expectedUID, pod.UID),
		)
	}
	return nil
}

func (s *WSSession) runLogStream(ctx context.Context, cluster *clusters.ClusterInstance, sub *activeSub, msg ClientMessage) {
	defer s.handleUnsubscribeSub(sub)

	tailLines := msg.TailLines
	if tailLines < 0 {
		tailLines = 200
	}

	// Verify UID before opening the log stream
	if apiErr := verifyPodUID(ctx, cluster, msg.Namespace, msg.Name, msg.UID); apiErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: apiErr.Code, Message: apiErr.Message},
		})
		return
	}

	reader, err := cluster.Client.GetPodLogsStream(ctx, msg.Namespace, msg.Name, msg.Container, msg.Follow, tailLines, msg.Timestamps)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return
		}
		apiErr := security.SanitizeK8sError(err)
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: apiErr.Code, Message: apiErr.Message},
		})
		return
	}
	defer reader.Close()

	// Re-verify Pod UID after opening the stream body and before forwarding any lines,
	// closing the stream if the same-named Pod was recreated in between (the upstream
	// /log endpoint itself does not accept a UID parameter).
	if apiErr := verifyPodUID(ctx, cluster, msg.Namespace, msg.Name, msg.UID); apiErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		s.sendControlEnvelope(ServerEnvelope{
			Type:           "error",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Error:          &security.ErrorDetail{Code: apiErr.Code, Message: apiErr.Message},
		})
		return
	}

	// Read lines
	scanner := bufio.NewScanner(reader)
	buf := make([]byte, MaxLogLineLength)
	scanner.Buffer(buf, MaxLogLineLength)

	linesBatch := make([]string, 0, 50)
	flush := func() {
		if len(linesBatch) == 0 {
			return
		}
		sent := s.sendDataEnvelope(ServerEnvelope{
			Type:           "log-lines",
			SubscriptionID: msg.SubscriptionID,
			Generation:     msg.Generation,
			ClusterID:      msg.ClusterID,
			Target:         msg.Target,
			Resource:       msg.Resource,
			Namespace:      msg.Namespace,
			Payload:        LogLinesPayload{Lines: linesBatch},
		})
		if !sent {
			// Notify log gap via control queue so it is guaranteed to be delivered
			s.sendControlEnvelope(ServerEnvelope{
				Type:           "log-gap",
				SubscriptionID: msg.SubscriptionID,
				Generation:     msg.Generation,
				ClusterID:      msg.ClusterID,
				Target:         msg.Target,
				Resource:       msg.Resource,
				Namespace:      msg.Namespace,
				Payload: LogGapPayload{
					DroppedLines: int64(len(linesBatch)),
					Reason:       "overflow",
				},
			})
		}
		linesBatch = make([]string, 0, 50)
	}

	lineChan := make(chan string, 100)
	readErrChan := make(chan error, 1)

	go func() {
		for scanner.Scan() {
			select {
			case <-ctx.Done():
				return
			case lineChan <- scanner.Text():
			}
		}
		scanErr := scanner.Err()
		close(lineChan)
		if scanErr != nil {
			readErrChan <- scanErr
		}
		close(readErrChan)
	}()

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	// Read loop: drain all lines completely before exiting
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			flush()
		case line, ok := <-lineChan:
			if !ok {
				// lineChan is closed and fully drained! Flush remainder
				flush()
				if err, hasErr := <-readErrChan; hasErr && err != nil && err != io.EOF {
					s.sendControlEnvelope(ServerEnvelope{
						Type:           "error",
						SubscriptionID: msg.SubscriptionID,
						Generation:     msg.Generation,
						ClusterID:      msg.ClusterID,
						Target:         msg.Target,
						Resource:       msg.Resource,
						Namespace:      msg.Namespace,
						Error:          &security.ErrorDetail{Code: security.ErrCodeInternal, Message: "Log read error"},
					})
				} else {
					// Normal EOF completion: send log-end in data queue (strictly ordered after log-lines, no dropping)
					data, err := MarshalEnvelope(ServerEnvelope{
						Type:           "log-end",
						SubscriptionID: msg.SubscriptionID,
						Generation:     msg.Generation,
						ClusterID:      msg.ClusterID,
						Target:         msg.Target,
						Resource:       msg.Resource,
						Namespace:      msg.Namespace,
						Payload:        LogEndPayload{Reason: "eof"},
					})
					if err == nil {
						select {
						case <-s.ctx.Done():
						case <-ctx.Done():
						case s.outQueue <- data:
						}
					}
				}
				return
			}
			linesBatch = append(linesBatch, line)
			if len(linesBatch) >= 50 {
				flush()
			}
		}
	}
}
