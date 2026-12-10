// Package portforward manages native loopback leases. Kubernetes authorization,
// target resolution and the actual tunnel are responsibilities of its caller.
package portforward

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const (
	Loopback            = "127.0.0.1"
	DefaultFirstPort    = 18080
	DefaultLastPort     = 18087
	MaxPoolSize         = 32
	MaxLifetime         = time.Hour
	DefaultStartTimeout = 10 * time.Second
	terminalLimit       = 64
)

var (
	ErrInvalidConfig    = errors.New("invalid port-forward manager configuration")
	ErrInvalidTarget    = errors.New("invalid port-forward target")
	ErrConnectionClosed = errors.New("cluster connection is closed")
	ErrPoolExhausted    = errors.New("port-forward pool exhausted")
	ErrSessionNotFound  = errors.New("port-forward session not found")
	ErrManagerClosed    = errors.New("port-forward manager is closed")
	ErrUnauthorized     = errors.New("Kubernetes port-forward authentication failed")
	ErrForbidden        = errors.New("Kubernetes port-forward is forbidden")
	ErrTargetChanged    = errors.New("Kubernetes port-forward target changed")
	ErrUpgrade          = errors.New("Kubernetes port-forward upgrade failed")
	errStopped          = errors.New("port-forward stopped")
	errExpired          = errors.New("port-forward expired")
	errStartTimeout     = errors.New("port-forward startup timed out")
)

type State string

const (
	Starting State = "starting"
	Ready    State = "ready"
	Stopped  State = "stopped"
	Failed   State = "failed"
)

type Connection struct {
	ID         string
	Generation uint64
	Context    context.Context
}

type Target struct {
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Port      uint16 `json:"port"`
}

type Pod struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Port      uint16 `json:"port"`
}

type Session struct {
	ID        string    `json:"id"`
	Target    Target    `json:"target"`
	Pod       Pod       `json:"pod"`
	State     State     `json:"state"`
	LocalPort uint16    `json:"localPort,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
	Reason    string    `json:"reason,omitempty"`
}

// Runner owns a single listener and the transport. It must honor cancellation,
// call ready only after all readiness checks, and close the listener and every
// accepted connection before returning. It may return syscall.EADDRINUSE for a
// failed local bind before readiness; only that failure can try another port.
// If ready returns false (for instance the session was stopped), close and return.
// Never return while another goroutine still has authority to call ready.
type Runner func(ctx context.Context, localAddress string, attempt Attempt, ready func() bool) error

// Attempt pins both the original resource and the resolved Pod to one connection generation.
type Attempt struct {
	Connection Connection
	Target     Target
	Pod        Pod
}

type Config struct {
	FirstPort    uint16
	LastPort     uint16
	Lifetime     time.Duration
	StartTimeout time.Duration
}

type entry struct {
	session     Session
	clusterID   string
	generation  uint64
	clusterDone <-chan struct{}
	cancel      context.CancelCauseFunc
	done        chan struct{}
	finished    time.Time
	leased      uint16
}

type Manager struct {
	mu      sync.Mutex
	config  Config
	runner  Runner
	entries map[string]*entry
	leases  map[uint16]struct{}
	active  int
	closed  bool
}

func New(config Config, runner Runner) (*Manager, error) {
	if config.FirstPort == 0 && config.LastPort == 0 {
		config.FirstPort, config.LastPort = DefaultFirstPort, DefaultLastPort
	}
	if config.Lifetime == 0 {
		config.Lifetime = MaxLifetime
	}
	if config.StartTimeout == 0 {
		config.StartTimeout = DefaultStartTimeout
	}
	if runner == nil || config.FirstPort < 1024 || config.LastPort < config.FirstPort || int(config.LastPort)-int(config.FirstPort)+1 > MaxPoolSize || config.Lifetime <= 0 || config.Lifetime > MaxLifetime || config.StartTimeout <= 0 || config.StartTimeout > time.Minute {
		return nil, ErrInvalidConfig
	}
	return &Manager{config: config, runner: runner, entries: make(map[string]*entry), leases: make(map[uint16]struct{})}, nil
}

func (m *Manager) Start(conn Connection, target Target, pod Pod) (Session, error) {
	if conn.ID == "" || conn.Generation == 0 || conn.Context == nil || conn.Context.Done() == nil || (target.Resource != "pods" && target.Resource != "services") || target.Namespace == "" || target.Name == "" || target.UID == "" || target.Port == 0 || pod.Name == "" || pod.UID == "" || pod.Port == 0 || pod.Namespace != target.Namespace {
		return Session{}, ErrInvalidTarget
	}
	if target.Resource == "pods" && (target.Name != pod.Name || target.UID != pod.UID || target.Port != pod.Port) {
		return Session{}, ErrInvalidTarget
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Session{}, err
	}
	id := hex.EncodeToString(random[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Session{}, ErrManagerClosed
	}
	if conn.Context.Err() != nil {
		return Session{}, ErrConnectionClosed
	}
	if m.active >= int(m.config.LastPort)-int(m.config.FirstPort)+1 {
		return Session{}, ErrPoolExhausted
	}
	if _, exists := m.entries[id]; exists {
		return Session{}, errors.New("port-forward session ID collision")
	}
	expires := time.Now().Add(m.config.Lifetime)
	deadline, releaseDeadline := context.WithDeadlineCause(conn.Context, expires, errExpired)
	ctx, cancel := context.WithCancelCause(deadline)
	initial := Session{ID: id, Target: target, Pod: pod, State: Starting, ExpiresAt: expires.UTC()}
	e := &entry{session: initial, clusterID: conn.ID, generation: conn.Generation, clusterDone: conn.Context.Done(), cancel: cancel, done: make(chan struct{})}
	m.entries[id] = e
	m.active++
	startup := time.AfterFunc(m.config.StartTimeout, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if e.session.State == Starting && e.finished.IsZero() {
			cancel(errStartTimeout)
		}
	})
	go func() {
		defer releaseDeadline()
		defer cancel(nil)
		defer startup.Stop()
		m.run(ctx, e, Attempt{Connection: conn, Target: target, Pod: pod}, startup)
	}()
	return initial, nil
}

func (m *Manager) run(ctx context.Context, e *entry, attempt Attempt, startup *time.Timer) {
	attempted := make(map[uint16]bool)
	var result error
	for ctx.Err() == nil {
		port := m.acquire(e, attempted)
		if port == 0 {
			result = ErrPoolExhausted
			break
		}
		attempted[port] = true
		result = m.runner(ctx, net.JoinHostPort(Loopback, strconv.Itoa(int(port))), attempt, func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			if e.leased != port || ctx.Err() != nil || e.session.State != Starting {
				return false
			}
			startup.Stop()
			e.session.State = Ready
			e.session.LocalPort = port
			return true
		})
		m.mu.Lock()
		retry := e.session.State == Starting && ctx.Err() == nil && errors.Is(result, syscall.EADDRINUSE)
		if retry {
			m.release(e)
		}
		m.mu.Unlock()
		if !retry {
			break
		}
	}
	m.finish(ctx, e, result)
}

func (m *Manager) acquire(e *entry, attempted map[uint16]bool) uint16 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0
	}
	for p := int(m.config.FirstPort); p <= int(m.config.LastPort); p++ {
		port := uint16(p)
		if _, busy := m.leases[port]; busy || attempted[port] {
			continue
		}
		m.leases[port] = struct{}{}
		e.leased = port
		return port
	}
	return 0
}

// Caller holds m.mu. A lease is only released after the owning runner returns.
func (m *Manager) release(e *entry) {
	if e.leased != 0 {
		delete(m.leases, e.leased)
		e.leased = 0
	}
	e.session.LocalPort = 0
}

func (m *Manager) finish(ctx context.Context, e *entry, result error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.release(e)
	e.session.State, e.session.Reason = Failed, "TRANSPORT_CLOSED"
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errExpired):
		e.session.State, e.session.Reason = Stopped, "EXPIRED"
	case errors.Is(cause, errStartTimeout):
		e.session.Reason = "START_TIMEOUT"
	case errors.Is(cause, errStopped):
		e.session.State, e.session.Reason = Stopped, "STOPPED"
	case cause != nil:
		e.session.State, e.session.Reason = Stopped, "CONNECTION_CLOSED"
	case errors.Is(result, ErrPoolExhausted):
		e.session.Reason = "POOL_EXHAUSTED"
	case errors.Is(result, ErrUnauthorized):
		e.session.Reason = "KUBERNETES_UNAUTHORIZED"
	case errors.Is(result, ErrForbidden):
		e.session.Reason = "KUBERNETES_FORBIDDEN"
	case errors.Is(result, ErrTargetChanged):
		e.session.Reason = "TARGET_CHANGED"
	case errors.Is(result, ErrUpgrade):
		e.session.Reason = "UPGRADE_FAILED"
	}
	e.finished = time.Now()
	e.cancel = nil
	m.active--
	close(e.done)
	if len(m.entries)-m.active > terminalLimit {
		var oldest *entry
		for _, candidate := range m.entries {
			if !candidate.finished.IsZero() && (oldest == nil || candidate.finished.Before(oldest.finished)) {
				oldest = candidate
			}
		}
		delete(m.entries, oldest.session.ID)
	}
}

func matches(e *entry, conn Connection) bool {
	return conn.Context != nil && conn.Context.Done() != nil && e.clusterID == conn.ID && e.generation == conn.Generation && e.clusterDone == conn.Context.Done()
}

func (m *Manager) List(conn Connection) []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Session, 0)
	for _, e := range m.entries {
		if matches(e, conn) {
			out = append(out, e.session)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ExpiresAt.Equal(out[j].ExpiresAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].ExpiresAt.Before(out[j].ExpiresAt)
	})
	return out
}

// Stop initiates cancellation without waiting on network cleanup.
func (m *Manager) Stop(conn Connection, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok || !matches(e, conn) {
		return ErrSessionNotFound
	}
	if e.finished.IsZero() {
		e.cancel(errStopped)
	}
	return nil
}

// Shutdown prevents new leases and waits for all workers, subject to ctx.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	var pending []<-chan struct{}
	for _, e := range m.entries {
		if e.finished.IsZero() {
			e.cancel(errStopped)
			pending = append(pending, e.done)
		}
	}
	m.mu.Unlock()
	for _, done := range pending {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
