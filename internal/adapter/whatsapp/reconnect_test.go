package whatsapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeClient: klien whatsmeow palsu. Sudah pairing, tidak tersambung, dan
// TryConnect gagal failN kali sebelum berhasil.
type fakeClient struct {
	mu        sync.Mutex
	paired    bool
	paused    bool
	connected bool
	failN     int
	attempts  int
	done      chan struct{}
}

func (f *fakeClient) NeedsReconnect() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paired && !f.paused && !f.connected
}

func (f *fakeClient) TryConnect() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts++
	if f.attempts <= f.failN {
		return errors.New("failed to dial whatsapp web websocket")
	}
	f.connected = true
	if f.done != nil {
		close(f.done)
		f.done = nil
	}
	return nil
}

func (f *fakeClient) snapshot() (attempts int, connected bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts, f.connected
}

type nopLogger struct{}

func (nopLogger) Infof(string, ...any) {}
func (nopLogger) Warnf(string, ...any) {}

var fastConfig = reconnectConfig{
	CheckInterval: time.Millisecond,
	MinBackoff:    time.Millisecond,
	MaxBackoff:    4 * time.Millisecond,
}

func TestSuperviseConnection_RecoversAfterFailures(t *testing.T) {
	f := &fakeClient{paired: true, failN: 5, done: make(chan struct{})}
	done := f.done

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go superviseConnection(ctx, f, fastConfig, nopLogger{})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		attempts, _ := f.snapshot()
		t.Fatalf("not connected after 2s, attempts=%d", attempts)
	}

	// Setelah tersambung, loop tidak boleh mencoba lagi.
	time.Sleep(20 * time.Millisecond)
	attempts, connected := f.snapshot()
	if !connected || attempts != 6 {
		t.Fatalf("want connected after 6 attempts, got connected=%v attempts=%d", connected, attempts)
	}
}

func TestSuperviseConnection_SkipsWhenNotNeeded(t *testing.T) {
	cases := map[string]*fakeClient{
		"not paired (needs QR pairing)": {paired: false},
		"paused (stream replaced)":      {paired: true, paused: true},
		"already connected":             {paired: true, connected: true},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			superviseConnection(ctx, f, fastConfig, nopLogger{})
			if attempts, _ := f.snapshot(); attempts != 0 {
				t.Fatalf("want no connect attempts, got %d", attempts)
			}
		})
	}
}

func TestSuperviseConnection_StopsOnContextCancel(t *testing.T) {
	f := &fakeClient{paired: true, failN: 1 << 30}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		superviseConnection(ctx, f, fastConfig, nopLogger{})
		close(stopped)
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("loop did not stop after context cancel")
	}
}

func TestBackoffDelay(t *testing.T) {
	cfg := reconnectConfig{MinBackoff: 5 * time.Second, MaxBackoff: 5 * time.Minute}
	want := []time.Duration{
		5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second,
		80 * time.Second, 160 * time.Second, 5 * time.Minute, 5 * time.Minute,
	}
	for i, w := range want {
		if got := cfg.backoffDelay(i+1, nil); got != w {
			t.Errorf("failures=%d: want %s, got %s", i+1, w, got)
		}
	}
	if got := cfg.backoffDelay(1000, nil); got != 5*time.Minute {
		t.Errorf("failures=1000: want cap 5m, got %s", got)
	}

	cfg.Jitter = 0.2
	for _, r := range []float64{0, 0.5, 0.999} {
		got := cfg.backoffDelay(3, func() float64 { return r })
		if got < 16*time.Second || got > 24*time.Second {
			t.Errorf("jitter r=%v: %s outside 20s±20%%", r, got)
		}
	}
}
