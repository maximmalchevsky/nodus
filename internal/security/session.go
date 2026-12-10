package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

const (
	SessionCookieName = "nodus_session"
	DefaultSessionTTL = 24 * time.Hour
)

type Session struct {
	ID        string
	CSRFToken string
	CreatedAt time.Time
	ExpiresAt time.Time
}

type SessionManager struct {
	secret    []byte
	ttl       time.Duration
	mu        sync.RWMutex
	store     map[string]*Session
	stopPrune chan struct{}
}

func NewSessionManager(ttl time.Duration) *SessionManager {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	sm := &SessionManager{
		secret:    secret,
		ttl:       ttl,
		store:     make(map[string]*Session),
		stopPrune: make(chan struct{}),
	}
	go sm.pruneLoop()
	return sm
}

func (sm *SessionManager) Close() {
	select {
	case <-sm.stopPrune:
	default:
		close(sm.stopPrune)
	}
}

func (sm *SessionManager) generateID() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (sm *SessionManager) generateCSRF(sessionID string) string {
	mac := hmac.New(sha256.New, sm.secret)
	mac.Write([]byte(sessionID))
	return hex.EncodeToString(mac.Sum(nil))
}

func (sm *SessionManager) CreateSession() *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	id := sm.generateID()
	csrf := sm.generateCSRF(id)
	now := time.Now()
	s := &Session{
		ID:        id,
		CSRFToken: csrf,
		CreatedAt: now,
		ExpiresAt: now.Add(sm.ttl),
	}
	sm.store[id] = s
	return s
}

func (sm *SessionManager) GetSession(sessionID string) (*Session, bool) {
	if sessionID == "" {
		return nil, false
	}
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	s, exists := sm.store[sessionID]
	if !exists || time.Now().After(s.ExpiresAt) {
		return nil, false
	}
	return s, true
}

func (sm *SessionManager) ValidateCSRF(sessionID, csrfToken string) bool {
	if sessionID == "" || csrfToken == "" {
		return false
	}
	s, ok := sm.GetSession(sessionID)
	if !ok {
		return false
	}
	expected := sm.generateCSRF(sessionID)
	return hmac.Equal([]byte(s.CSRFToken), []byte(csrfToken)) && hmac.Equal([]byte(expected), []byte(csrfToken))
}

func (sm *SessionManager) pruneLoop() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-sm.stopPrune:
			return
		case <-ticker.C:
			sm.prune()
		}
	}
}

func (sm *SessionManager) prune() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	now := time.Now()
	for id, s := range sm.store {
		if now.After(s.ExpiresAt) {
			delete(sm.store, id)
		}
	}
}
