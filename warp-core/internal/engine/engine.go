// Package engine is the connection state machine: it walks the fallback chain
// (WARP-in-WARP → WireGuard → MASQUE h3 → MASQUE h2 → Worker), gives every stage
// exactly the number of attempts and the timeout the configuration promises, and
// backs off exponentially between rounds instead of hammering a filtered
// network.
//
// It owns no sockets and no routes. A Runner performs one attempt of one stage;
// the routes in internal/route/* implement it. That seam is what makes the two
// awkward behaviours of the registration API — 429 on the endpoint and 401 on an
// expired token — testable with a fake (tests I9 and I10).
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/logx"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
)

const (
	// defaultStageTimeout is used when the configuration says nothing.
	defaultStageTimeout = 5 * time.Second
	// defaultRounds is how many passes over the whole chain we make before
	// giving up. Three is enough to ride out a handshake that was lost in a
	// congested cell, and short enough that the UI is not stuck in
	// "connecting" for a minute.
	defaultRounds = 3
	// maxRegisterAttempts bounds registration inside one Connect call. A token
	// that expired is renewed once; a rate limit is honoured but never turned
	// into a loop.
	maxRegisterAttempts = 2
)

// Runner performs one attempt of one stage within the ctx deadline it is given.
type Runner interface {
	Try(ctx context.Context, stage string) error
}

// Options configures an Engine. Zero values fall back to the defaults above,
// and the chain is taken from a config.File through NewFromConfig.
type Options struct {
	Chain     []string
	Attempts  map[string]int
	Timeouts  map[string]time.Duration
	Backoff   config.Backoff
	MaxRounds int
	// MaxConsecutiveFailures ends the loop after that many fruitless rounds
	// (config.engine.max_consecutive_failures).
	MaxConsecutiveFailures int
	Runner                 Runner
	Registrar              Registrar
	Logger                 *logx.Logger
	Now                    func() time.Time
	Sleep                  func(ctx context.Context, d time.Duration) error
	Random                 func() float64
}

// Failure is one failed attempt, kept for the log and for the UI's "why".
type Failure struct {
	Stage   string
	Attempt int
	Err     error
}

// Result describes a successful connection.
type Result struct {
	Stage         string
	Rounds        int
	Attempts      int
	RegisterCalls int
	Elapsed       time.Duration
	Failures      []Failure
}

// Error is returned when every round failed. It keeps the last cause so that
// errors.Is/As still reach the registration error underneath.
type Error struct {
	Rounds   int
	Attempts int
	Last     error
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("engine: no route after %d round(s) and %d attempt(s)", e.Rounds, e.Attempts)
	if e.Last != nil {
		msg += ": " + e.Last.Error()
	}
	return msg
}

// Unwrap exposes the last attempt's error.
func (e *Error) Unwrap() error { return e.Last }

// Engine walks the chain. It is safe to reuse: the only mutable state is the
// per-call counters, which live in Connect.
type Engine struct {
	opts  Options
	chain []string
}

// New builds an engine from options, filling in defaults.
func New(opts Options) (*Engine, error) {
	if len(opts.Chain) == 0 {
		return nil, errors.New("engine: the chain is empty")
	}
	if opts.Runner == nil {
		return nil, errors.New("engine: a runner is required")
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now() }
	}
	if opts.Random == nil {
		opts.Random = func() float64 { return 0.5 }
	}
	if opts.MaxRounds <= 0 {
		opts.MaxRounds = defaultRounds
	}

	chain := make([]string, 0, len(opts.Chain))
	seen := make(map[string]bool, len(opts.Chain))
	for _, stage := range opts.Chain {
		if !knownStage(stage) {
			return nil, fmt.Errorf("engine: unknown stage %q", stage)
		}
		if seen[stage] {
			continue
		}
		seen[stage] = true
		chain = append(chain, stage)
	}

	return &Engine{opts: opts, chain: chain}, nil
}

// NewFromConfig builds an engine from a validated configuration.
func NewFromConfig(cfg *config.File, runner Runner) (*Engine, error) {
	chain, err := BuildChain(cfg)
	if err != nil {
		return nil, err
	}
	timeouts := make(map[string]time.Duration, len(cfg.Engine.StageTimeoutMs))
	for stage, ms := range cfg.Engine.StageTimeoutMs {
		if ms > 0 {
			timeouts[stage] = time.Duration(ms) * time.Millisecond
		}
	}
	return New(Options{
		Chain:                  chain,
		Attempts:               cfg.Engine.StageAttempts,
		Timeouts:               timeouts,
		Backoff:                cfg.Engine.Backoff,
		MaxRounds:              cfg.Engine.MaxConsecutiveFailures,
		MaxConsecutiveFailures: cfg.Engine.MaxConsecutiveFailures,
		Runner:                 runner,
	})
}

// Chain is the list of stages this engine will try, in order.
func (e *Engine) Chain() []string { return append([]string(nil), e.chain...) }

// Connect runs the chain until a stage succeeds, the rounds run out, or the
// context is cancelled.
func (e *Engine) Connect(ctx context.Context) (Result, error) {
	res := Result{}
	start := e.now()
	consecutive := 0
	registerCalls := 0

	for round := 1; round <= e.opts.MaxRounds; round++ {
		res.Rounds = round

		calls, err := e.ensureIdentity(ctx)
		registerCalls += calls
		if err != nil {
			res.RegisterCalls = registerCalls
			if wait, ok := rateLimit(err); ok && round < e.opts.MaxRounds {
				if sleepErr := e.sleep(ctx, e.capWait(wait)); sleepErr != nil {
					return res, sleepErr
				}
				continue
			}
			return res, err
		}

		for _, stage := range e.chain {
			attempts := e.attemptsFor(stage)
			for attempt := 1; attempt <= attempts; attempt++ {
				if err := ctx.Err(); err != nil {
					res.RegisterCalls = registerCalls
					return res, err
				}
				res.Attempts++
				err := e.try(ctx, stage)
				if err == nil {
					res.Stage = stage
					res.RegisterCalls = registerCalls
					res.Elapsed = e.now().Sub(start)
					return res, nil
				}
				res.Failures = append(res.Failures, Failure{Stage: stage, Attempt: attempt, Err: err})

				// A rate limit mid-stage means the API, not the endpoint, is
				// unhappy: wait the advertised time instead of burning the
				// remaining attempts against a wall.
				if wait, ok := rateLimit(err); ok {
					if sleepErr := e.sleep(ctx, e.capWait(wait)); sleepErr != nil {
						res.RegisterCalls = registerCalls
						return res, sleepErr
					}
				}
			}
		}

		consecutive++
		if e.opts.MaxConsecutiveFailures > 0 && consecutive >= e.opts.MaxConsecutiveFailures {
			break
		}
		if round < e.opts.MaxRounds {
			if sleepErr := e.sleep(ctx, BackoffFor(e.opts.Backoff, round-1, e.opts.Random())); sleepErr != nil {
				res.RegisterCalls = registerCalls
				return res, sleepErr
			}
		}
	}

	res.RegisterCalls = registerCalls
	res.Elapsed = e.now().Sub(start)
	return res, &Error{Rounds: res.Rounds, Attempts: res.Attempts, Last: lastError(res.Failures)}
}

// ensureIdentity makes sure a device exists, renewing an expired token at most
// once (test I10). It returns how many API calls it made.
func (e *Engine) ensureIdentity(ctx context.Context) (int, error) {
	r := e.opts.Registrar
	if r == nil {
		return 0, nil
	}
	if r.HasDevice() {
		return 0, nil
	}

	calls := 0
	var last error
	for calls < maxRegisterAttempts {
		calls++
		err := r.Register(ctx)
		if err == nil {
			return calls, nil
		}
		last = err
		// A 401 on a fresh registration means the stored token was rejected:
		// one clean re-registration is allowed, a second failure is final.
		if register.IsKind(err, register.KindAuth) {
			continue
		}
		break
	}
	if e.opts.Logger != nil {
		e.opts.Logger.Warn("engine.register_failed", logx.Field{Key: "error", Value: errorText(last)})
	}
	return calls, last
}

func (e *Engine) try(ctx context.Context, stage string) error {
	timeout := defaultStageTimeout
	if v, ok := e.opts.Timeouts[stage]; ok && v > 0 {
		timeout = v
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	err := e.opts.Runner.Try(sctx, stage)
	if e.opts.Logger != nil {
		if err != nil {
			e.opts.Logger.Warn("engine.stage_failed", logx.Field{Key: "stage", Value: stage}, logx.Field{Key: "error", Value: errorText(err)})
		} else {
			e.opts.Logger.Info("engine.stage_ok", logx.Field{Key: "stage", Value: stage})
		}
	}
	return err
}

func (e *Engine) attemptsFor(stage string) int {
	if n, ok := e.opts.Attempts[stage]; ok && n > 0 {
		return n
	}
	return 1
}

// capWait keeps a Retry-After header from parking the phone for ten minutes.
func (e *Engine) capWait(d time.Duration) time.Duration {
	max := time.Duration(e.opts.Backoff.MaxMs) * time.Millisecond
	if max <= 0 {
		max = time.Minute
	}
	if d <= 0 {
		return 0
	}
	if d > max {
		return max
	}
	return d
}

func (e *Engine) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if e.opts.Sleep != nil {
		return e.opts.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (e *Engine) now() time.Time { return e.opts.Now() }

func lastError(failures []Failure) error {
	if len(failures) == 0 {
		return nil
	}
	return failures[len(failures)-1].Err
}

// rateLimit extracts the Retry-After hint from a classified API error.
func rateLimit(err error) (time.Duration, bool) {
	var re *register.Error
	if errors.As(err, &re) && re.Kind == register.KindRateLimited {
		return re.RetryAfter, true
	}
	return 0, false
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
