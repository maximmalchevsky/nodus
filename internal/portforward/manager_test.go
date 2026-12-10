package portforward

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

var testTarget = Target{Resource: "pods", Namespace: "apps", Name: "demo", UID: "pod-1", Port: 8080}
var testPod = Pod{Namespace: "apps", Name: "demo", UID: "pod-1", Port: 8080}

func connection(t *testing.T, id string, gen uint64) (Connection, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return Connection{ID: id, Generation: gen, Context: ctx}, cancel
}
func manager(t *testing.T, conf Config, r Runner) *Manager {
	t.Helper()
	m, err := New(conf, r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := m.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return m
}
func waitState(t *testing.T, m *Manager, c Connection, id string, want State) Session {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	timer := time.NewTicker(time.Millisecond)
	defer timer.Stop()
	for {
		for _, s := range m.List(c) {
			if s.ID == id && s.State == want {
				return s
			}
		}
		select {
		case <-timer.C:
		case <-deadline.C:
			t.Fatalf("session never reached %q: %+v", want, m.List(c))
		}
	}
}
func start(t *testing.T, m *Manager, c Connection) Session {
	t.Helper()
	s, err := m.Start(c, testTarget, testPod)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestConcurrentPoolAllocation(t *testing.T) {
	m := manager(t, Config{FirstPort: 18080, LastPort: 18083}, func(ctx context.Context, address string, a Attempt, ready func() bool) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil || host != Loopback || a.Pod != testPod || a.Target != testTarget {
			t.Errorf("invalid runner configuration: %s, %+v", address, a.Pod)
		}
		if ready() {
			<-ctx.Done()
		}
		return nil
	})
	c, _ := connection(t, "cluster", 1)
	var group sync.WaitGroup
	out := make(chan Session, 16)
	errs := make(chan error, 16)
	for range 16 {
		group.Go(func() {
			s, err := m.Start(c, testTarget, testPod)
			if err != nil {
				errs <- err
			} else {
				out <- s
			}
		})
	}
	group.Wait()
	close(out)
	close(errs)
	seen := map[uint16]bool{}
	for s := range out {
		active := waitState(t, m, c, s.ID, Ready)
		if active.LocalPort < 18080 || active.LocalPort > 18083 || seen[active.LocalPort] {
			t.Fatalf("invalid lease: %+v", active)
		}
		seen[active.LocalPort] = true
	}
	if len(seen) != 4 || len(errs) != 12 {
		t.Fatalf("ready leases=%d rejected=%d", len(seen), len(errs))
	}
	for err := range errs {
		if !errors.Is(err, ErrPoolExhausted) {
			t.Fatal(err)
		}
	}
}

func TestStopDoesNotReleaseBeforeRunnerCloses(t *testing.T) {
	canceled := make(chan struct{}, 2)
	closed := make(chan struct{})
	var closeOnce sync.Once
	release := func() { closeOnce.Do(func() { close(closed) }) }
	defer release()
	m := manager(t, Config{FirstPort: 18080, LastPort: 18080}, func(ctx context.Context, _ string, _ Attempt, ready func() bool) error {
		if ready() {
			<-ctx.Done()
			canceled <- struct{}{}
			<-closed
		}
		return nil
	})
	c, _ := connection(t, "cluster", 1)
	s := start(t, m, c)
	waitState(t, m, c, s.ID, Ready)
	for range 2 {
		if err := m.Stop(c, s.ID); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("cancel not delivered")
	}
	if _, err := m.Start(c, testTarget, testPod); !errors.Is(err, ErrPoolExhausted) {
		t.Fatal("reserved port was reused during cleanup")
	}
	release()
	ended := waitState(t, m, c, s.ID, Stopped)
	if ended.LocalPort != 0 || ended.Reason != "STOPPED" {
		t.Fatalf("bad terminal status: %+v", ended)
	}
	again := start(t, m, c)
	if got := waitState(t, m, c, again.ID, Ready).LocalPort; got != 18080 {
		t.Fatalf("wanted returned port, got %d", got)
	}
}

func TestOccupiedPortFallbackDoesNotCloseForeignListener(t *testing.T) {
	// Find two consecutive usable local ports and hold the first as a foreign listener.
	var occupied net.Listener
	var first uint16
	for range 20 {
		hold, err := net.Listen("tcp4", Loopback+":0")
		if err != nil {
			t.Fatal(err)
		}
		p := hold.Addr().(*net.TCPAddr).Port
		if p < 65535 {
			next, err := net.Listen("tcp4", net.JoinHostPort(Loopback, strconv.Itoa(p+1)))
			if err == nil {
				_ = next.Close()
				occupied, first = hold, uint16(p)
				break
			}
		}
		_ = hold.Close()
	}
	if occupied == nil {
		t.Fatal("could not allocate consecutive loopback test ports")
	}
	defer occupied.Close()
	m := manager(t, Config{FirstPort: first, LastPort: first + 1}, func(ctx context.Context, address string, _ Attempt, ready func() bool) error {
		listener, err := net.Listen("tcp4", address)
		if err != nil {
			return err
		}
		defer listener.Close()
		if ready() {
			<-ctx.Done()
		}
		return nil
	})
	c, _ := connection(t, "cluster", 1)
	s := start(t, m, c)
	active := waitState(t, m, c, s.ID, Ready)
	if active.LocalPort != first+1 {
		t.Fatal("did not skip occupied port")
	}
	probe, err := net.DialTimeout("tcp4", occupied.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("foreign listener was affected: %v", err)
	}
	_ = probe.Close()
	if err := m.Stop(c, s.ID); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, c, s.ID, Stopped)
	replacement, err := net.Listen("tcp4", net.JoinHostPort(Loopback, strconv.Itoa(int(first)+1)))
	if err != nil {
		t.Fatalf("listener leaked after stop: %v", err)
	}
	_ = replacement.Close()
}

func TestScopedCancellationAndNoUnsafeFallback(t *testing.T) {
	m := manager(t, Config{}, func(ctx context.Context, _ string, _ Attempt, ready func() bool) error {
		if ready() {
			<-ctx.Done()
		}
		return nil
	})
	c, cancel := connection(t, "cluster", 1)
	replacement, _ := connection(t, "cluster", 1)
	different, _ := connection(t, "different", 1)
	nextGeneration, _ := connection(t, "cluster", 2)
	s := start(t, m, c)
	waitState(t, m, c, s.ID, Ready)
	for _, other := range []Connection{replacement, different, nextGeneration} {
		if len(m.List(other)) != 0 || !errors.Is(m.Stop(other, s.ID), ErrSessionNotFound) {
			t.Fatal("session escaped connection scope")
		}
	}
	cancel()
	if s := waitState(t, m, c, s.ID, Stopped); s.Reason != "CONNECTION_CLOSED" {
		t.Fatalf("unexpected reason: %+v", s)
	}
	if _, err := m.Start(c, testTarget, testPod); !errors.Is(err, ErrConnectionClosed) {
		t.Fatal("closed connection accepted")
	}
	calls := 0
	denied := manager(t, Config{}, func(context.Context, string, Attempt, func() bool) error {
		calls++
		return errors.New("do not expose upstream text")
	})
	deniedSession := start(t, denied, replacement)
	end := waitState(t, denied, replacement, deniedSession.ID, Failed)
	if end.Reason != "TRANSPORT_CLOSED" || calls != 1 {
		t.Fatal("unsafe retry or leaked upstream error")
	}
}

func TestShutdownWaitsForActiveRunner(t *testing.T) {
	cleanup := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(cleanup) }) }
	defer release()
	m := manager(t, Config{}, func(ctx context.Context, _ string, _ Attempt, ready func() bool) error {
		if ready() {
			<-ctx.Done()
			<-cleanup
		}
		return nil
	})
	c, _ := connection(t, "cluster", 1)
	s := start(t, m, c)
	waitState(t, m, c, s.ID, Ready)
	deadline, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := m.Shutdown(deadline); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown did not wait for cleanup: %v", err)
	}
	if _, err := m.Start(c, testTarget, testPod); !errors.Is(err, ErrManagerClosed) {
		t.Fatal("accepted a new session during shutdown")
	}
	release()
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, c, s.ID, Stopped)
}

func TestTimeoutsShutdownAndPoolExhaustion(t *testing.T) {
	for _, tc := range []struct {
		name              string
		lifetime, timeout time.Duration
		runner            Runner
		state             State
		reason            string
	}{
		{"startup", time.Second, 25 * time.Millisecond, func(ctx context.Context, _ string, _ Attempt, _ func() bool) error { <-ctx.Done(); return ctx.Err() }, Failed, "START_TIMEOUT"},
		{"expiry", 40 * time.Millisecond, time.Second, func(ctx context.Context, _ string, _ Attempt, ready func() bool) error {
			ready()
			<-ctx.Done()
			return ctx.Err()
		}, Stopped, "EXPIRED"},
		{"exhausted", time.Second, time.Second, func(context.Context, string, Attempt, func() bool) error { return syscall.EADDRINUSE }, Failed, "POOL_EXHAUSTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager(t, Config{FirstPort: 18080, LastPort: 18081, Lifetime: tc.lifetime, StartTimeout: tc.timeout}, tc.runner)
			c, _ := connection(t, "cluster", 1)
			s := start(t, m, c)
			got := waitState(t, m, c, s.ID, tc.state)
			if got.Reason != tc.reason || got.LocalPort != 0 {
				t.Fatalf("unexpected terminal state: %+v", got)
			}
			if err := m.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Start(c, testTarget, testPod); !errors.Is(err, ErrManagerClosed) {
				t.Fatal("accepted after shutdown")
			}
		})
	}
}
