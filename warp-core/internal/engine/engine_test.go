package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]error
}

func (f *fakeRunner) Try(ctx context.Context, stage string) error {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = []string{}
	}
	f.calls = append(f.calls, stage)
	f.mu.Unlock()
	if err, ok := f.fail[stage]; ok {
		return err
	}
	return nil
}

func (f *fakeRunner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeRegistrar struct {
	mu    sync.Mutex
	has   bool
	calls int
	errs  []error
}

func (f *fakeRegistrar) HasDevice() bool { return f.has }

func (f *fakeRegistrar) Register(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		if len(f.errs) > 1 {
			f.errs = f.errs[1:]
		}
		return err
	}
	return nil
}

func (f *fakeRegistrar) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeClock struct {
	t      time.Time
	sleeps []time.Duration
}

func (c *fakeClock) now() time.Time { return c.t }

func (c *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.sleeps = append(c.sleeps, d)
	c.t = c.t.Add(d)
	return nil
}

func newTestEngine(t *testing.T, opts Options) (*Engine, *fakeClock) {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	if opts.Now == nil {
		opts.Now = clock.now
	}
	if opts.Sleep == nil {
		opts.Sleep = clock.sleep
	}
	if opts.Random == nil {
		opts.Random = func() float64 { return 0.5 }
	}
	if opts.Runner == nil {
		opts.Runner = &fakeRunner{}
	}
	e, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e, clock
}

func TestConnectFirstStageSucceeds(t *testing.T) {
	runner := &fakeRunner{}
	e, clock := newTestEngine(t, Options{Chain: []string{config.StageWireGuard, config.StageWorker}, Runner: runner})

	res, err := e.Connect(context.Background())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if res.Stage != config.StageWireGuard || res.Attempts != 1 || res.Rounds != 1 {
		t.Fatalf("result = %+v", res)
	}
	if len(clock.sleeps) != 0 {
		t.Fatalf("a first-attempt success must not sleep: %v", clock.sleeps)
	}
	if runner.callCount() != 1 {
		t.Fatalf("runner calls = %d, want 1", runner.callCount())
	}
}

func TestConnectFailsOverToNextStage(t *testing.T) {
	boom := errors.New("handshake timeout")
	runner := &fakeRunner{fail: map[string]error{config.StageWireGuard: boom}}
	e, clock := newTestEngine(t, Options{
		Chain:    []string{config.StageWireGuard, config.StageMasqueH3},
		Attempts: map[string]int{config.StageWireGuard: 2},
		Runner:   runner,
	})

	res, err := e.Connect(context.Background())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if res.Stage != config.StageMasqueH3 {
		t.Fatalf("stage = %s, want the MASQUE fallback", res.Stage)
	}
	if res.Attempts != 3 {
		t.Fatalf("attempts = %d, want 2 failures + 1 success", res.Attempts)
	}
	if len(res.Failures) != 2 || res.Failures[0].Stage != config.StageWireGuard {
		t.Fatalf("failures not recorded: %+v", res.Failures)
	}
	// Failover inside a round is immediate: the chain exists to be fast.
	if len(clock.sleeps) != 0 {
		t.Fatalf("no backoff is due inside a round: %v", clock.sleeps)
	}
}

func TestConnectExhaustsChainWithBackoff(t *testing.T) {
	boom := errors.New("blocked")
	runner := &fakeRunner{fail: map[string]error{
		config.StageWireGuard: boom,
		config.StageMasqueH3:  boom,
	}}
	e, clock := newTestEngine(t, Options{
		Chain:                  []string{config.StageWireGuard, config.StageMasqueH3},
		Attempts:               map[string]int{config.StageWireGuard: 2, config.StageMasqueH3: 1},
		MaxRounds:              3,
		MaxConsecutiveFailures: 3,
		Backoff:                config.Backoff{BaseMs: 1000, Factor: 2, MaxMs: 30000, Jitter: 0},
		Runner:                 runner,
	})

	res, err := e.Connect(context.Background())
	if err == nil {
		t.Fatalf("expected a failure, got %+v", res)
	}

	// Exactly stage_attempts per stage per round, and exactly MaxRounds rounds.
	if runner.callCount() != 3*3 {
		t.Fatalf("runner calls = %d, want 9 (3 rounds x 3 attempts)", runner.callCount())
	}
	if len(clock.sleeps) != 2 {
		t.Fatalf("backoff sleeps = %v, want two between three rounds", clock.sleeps)
	}
	if clock.sleeps[0] != time.Second || clock.sleeps[1] != 2*time.Second {
		t.Fatalf("backoff series = %v, want 1s then 2s", clock.sleeps)
	}

	var engErr *Error
	if !errors.As(err, &engErr) {
		t.Fatalf("error type = %T, want *engine.Error", err)
	}
	if !errors.Is(err, boom) {
		t.Fatal("the underlying cause must stay reachable via errors.Is")
	}
	if !strings.Contains(err.Error(), "3 round") {
		t.Fatalf("message should count the rounds: %v", err)
	}
}

func TestConnectStopsAtMaxConsecutiveFailures(t *testing.T) {
	boom := errors.New("blocked")
	runner := &fakeRunner{fail: map[string]error{config.StageWireGuard: boom}}
	e, _ := newTestEngine(t, Options{
		Chain:                  []string{config.StageWireGuard},
		MaxRounds:              10,
		MaxConsecutiveFailures: 2,
		Runner:                 runner,
	})

	res, err := e.Connect(context.Background())
	if err == nil {
		t.Fatal("expected a failure")
	}
	if res.Rounds != 2 {
		t.Fatalf("rounds = %d, want the max_consecutive_failures cap of 2", res.Rounds)
	}
	if runner.callCount() != 2 {
		t.Fatalf("runner calls = %d, want 2", runner.callCount())
	}
}

func TestConnectRespectsStageTimeout(t *testing.T) {
	probe := &deadlineRunner{}
	e, _ := newTestEngine(t, Options{
		Chain:    []string{config.StageWireGuard},
		Timeouts: map[string]time.Duration{config.StageWireGuard: time.Second},
		MaxRounds: 1,
		Runner:   probe,
	})
	if _, err := e.Connect(context.Background()); err == nil {
		t.Fatal("expected a failure")
	}
	if probe.got < 500*time.Millisecond || probe.got > 2*time.Second {
		t.Fatalf("stage saw a %v deadline, want about 1s", probe.got)
	}
}

type deadlineRunner struct {
	got time.Duration
}

func (r *deadlineRunner) Try(ctx context.Context, stage string) error {
	if deadline, ok := ctx.Deadline(); ok {
		r.got = time.Until(deadline)
	}
	return errors.New("no handshake")
}

func TestConnectCancelledContext(t *testing.T) {
	runner := &fakeRunner{fail: map[string]error{config.StageWireGuard: errors.New("blocked")}}
	e, _ := newTestEngine(t, Options{Chain: []string{config.StageWireGuard}, Runner: runner})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := e.Connect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if runner.callCount() != 0 {
		t.Fatalf("a cancelled context must not start an attempt, got %d", runner.callCount())
	}
}

// I9 — the API answers 429 with Retry-After: we wait what it asked (capped),
// we never spin, and we stop.
func TestConnectHonoursRateLimit(t *testing.T) {
	limited := &register.Error{Kind: register.KindRateLimited, Status: 429, RetryAfter: 5 * time.Minute}
	reg := &fakeRegistrar{errs: []error{limited}}
	runner := &fakeRunner{}
	e, clock := newTestEngine(t, Options{
		Chain:     []string{config.StageWireGuard},
		Registrar: reg,
		MaxRounds: 3,
		Backoff:   config.Backoff{BaseMs: 1000, Factor: 2, MaxMs: 30000, Jitter: 0},
		Runner:    runner,
	})

	res, err := e.Connect(context.Background())
	if err == nil {
		t.Fatalf("expected the rate limit to surface, got %+v", res)
	}
	if !register.IsKind(err, register.KindRateLimited) {
		t.Fatalf("error type lost: %v", err)
	}
	if runner.callCount() != 0 {
		t.Fatal("no tunnel attempt may start while registration is rate limited")
	}
	if reg.callCount() != 3 {
		t.Fatalf("register calls = %d, want one per round (3)", reg.callCount())
	}
	if len(clock.sleeps) != 2 {
		t.Fatalf("waits = %v, want two", clock.sleeps)
	}
	for i, d := range clock.sleeps {
		// Retry-After said five minutes; the cap is 30s from the config.
		if d != 30*time.Second {
			t.Fatalf("wait %d = %v, want the 30s cap", i, d)
		}
	}
}

// I10 — an expired token (401) is renewed exactly once, never in a loop.
func TestConnectRenewsExpiredTokenOnce(t *testing.T) {
	expired := &register.Error{Kind: register.KindAuth, Status: 401}
	reg := &fakeRegistrar{errs: []error{expired, expired}}
	runner := &fakeRunner{}
	e, _ := newTestEngine(t, Options{
		Chain:     []string{config.StageWireGuard},
		Registrar: reg,
		MaxRounds: 5,
		Runner:    runner,
	})

	res, err := e.Connect(context.Background())
	if err == nil {
		t.Fatalf("a token that keeps failing must surface, got %+v", res)
	}
	if !register.IsKind(err, register.KindAuth) {
		t.Fatalf("error type lost: %v", err)
	}
	if reg.callCount() != 2 {
		t.Fatalf("register calls = %d, want exactly 2 (one renewal)", reg.callCount())
	}
	if res.RegisterCalls != 2 {
		t.Fatalf("result should report the calls it made: %+v", res)
	}

	// And when the renewal works, the connection proceeds.
	second := &fakeRegistrar{errs: []error{expired, nil}}
	e2, _ := newTestEngine(t, Options{Chain: []string{config.StageWireGuard}, Registrar: second, Runner: runner})
	if _, err := e2.Connect(context.Background()); err != nil {
		t.Fatalf("a successful renewal should connect: %v", err)
	}
	if second.callCount() != 2 {
		t.Fatalf("register calls = %d, want 2", second.callCount())
	}
}

func TestNewValidatesOptions(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("an empty chain must be rejected")
	}
	if _, err := New(Options{Chain: []string{config.StageWireGuard}}); err == nil {
		t.Fatal("a missing runner must be rejected")
	}
	if _, err := New(Options{Chain: []string{"carrier-pigeon"}, Runner: &fakeRunner{}}); err == nil {
		t.Fatal("an unknown stage must be rejected")
	}

	e, err := New(Options{Chain: []string{config.StageWireGuard, config.StageWireGuard}, Runner: &fakeRunner{}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := e.Chain(); len(got) != 1 {
		t.Fatalf("duplicates must collapse: %v", got)
	}
}
