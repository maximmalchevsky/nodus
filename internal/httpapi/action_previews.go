package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	actionPreviewTTL   = 2 * time.Minute
	actionPreviewLimit = 256
)

var (
	errActionPreviewInvalid  = errors.New("resource action preview missing, expired or invalid")
	errActionPreviewCapacity = errors.New("resource action preview limit reached")
)

// A Done channel identifies one concrete cluster instance, even after a
// connection ID is deleted and reused. This does not retain the client or token.
type actionPreviewBinding struct {
	SessionID         string
	ClusterID         string
	ClusterGeneration uint64
	ClusterDone       <-chan struct{}
	Action            string
	Resource          string
	Namespace         string
	Name              string
	IntentHash        [sha256.Size]byte
}

type actionPreviewState struct {
	UID               string
	ResourceVersion   string
	RestartAnnotation string
	GitOpsRequestTime string
}

type actionPreview struct {
	binding   actionPreviewBinding
	state     actionPreviewState
	expiresAt time.Time
}

// No YAML, rendered diff, credentials or request body belongs in this store.
type actionPreviewStore struct {
	mu      sync.Mutex
	entries map[string]actionPreview
	now     func() time.Time
}

func newActionPreviewStore() *actionPreviewStore {
	return &actionPreviewStore{entries: make(map[string]actionPreview), now: time.Now}
}

func (s *actionPreviewStore) issue(binding actionPreviewBinding, state actionPreviewState) (string, time.Time, error) {
	if !validActionPreviewBinding(binding) {
		return "", time.Time{}, errActionPreviewInvalid
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", time.Time{}, err
	}
	id := base64.RawURLEncoding.EncodeToString(token[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	if !validActionPreviewBinding(binding) {
		return "", time.Time{}, errActionPreviewInvalid
	}
	if len(s.entries) >= actionPreviewLimit {
		return "", time.Time{}, errActionPreviewCapacity
	}
	if _, exists := s.entries[id]; exists {
		return "", time.Time{}, errors.New("resource action preview token collision")
	}
	expiresAt := now.Add(actionPreviewTTL)
	s.entries[id] = actionPreview{binding: binding, state: state, expiresAt: expiresAt}
	return id, expiresAt, nil
}

func (s *actionPreviewStore) consume(id string, binding actionPreviewBinding) (actionPreviewState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(s.now())
	entry, ok := s.entries[id]
	if !ok || entry.binding != binding || !validActionPreviewBinding(binding) {
		return actionPreviewState{}, errActionPreviewInvalid
	}
	delete(s.entries, id)
	return entry.state, nil
}

func (s *actionPreviewStore) prune(now time.Time) {
	for id, entry := range s.entries {
		if !now.Before(entry.expiresAt) || !validActionPreviewBinding(entry.binding) {
			delete(s.entries, id)
		}
	}
}

func validActionPreviewBinding(binding actionPreviewBinding) bool {
	if binding.SessionID == "" || binding.ClusterID == "" || binding.ClusterDone == nil || binding.ClusterGeneration == 0 || binding.Action == "" || binding.Resource == "" || binding.Namespace == "" || binding.Name == "" {
		return false
	}
	select {
	case <-binding.ClusterDone:
		return false
	default:
		return true
	}
}

func (s *Server) handleCapabilities(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	features := fiber.Map{"resourceActions": s.cfg.EnableResourceActions, "portForward": s.cfg.PortForward != nil}
	if s.cfg.EnableExec {
		features["exec"] = true
	}
	if s.prometheus != nil {
		features["prometheus"] = true
	}
	if s.loki != nil {
		features["loki"] = true
	}
	return c.JSON(features)
}
