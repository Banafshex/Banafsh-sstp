package engine

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
)

// Stage names come from config; these helpers keep the switch in one place.
func knownStage(stage string) bool {
	switch stage {
	case config.StageWarpInWarp, config.StageWireGuard, config.StageMasqueH3, config.StageMasqueH2, config.StageWorker:
		return true
	default:
		return false
	}
}

// BuildChain turns the configured fallback chain into the list this build can
// actually attempt, in the configured order.
//
// A chain that names the Worker while no Worker is configured is a normal,
// expected situation (config.Normalize already dropped it with a warning), so
// the stage is skipped here rather than failing the whole connection. Mode
// "worker" without a Worker, on the other hand, is a configuration error: the
// user asked for something that cannot happen.
func BuildChain(cfg *config.File) ([]string, error) {
	if cfg == nil {
		return nil, errors.New("engine: nil configuration")
	}
	if cfg.Mode == config.StageWorker && !cfg.WorkerReady() {
		return nil, errors.New("engine: mode is \"worker\" but worker.enabled is false or no instance is configured")
	}

	chain := make([]string, 0, len(cfg.FallbackChain))
	seen := make(map[string]bool, len(cfg.FallbackChain))
	for _, stage := range cfg.FallbackChain {
		if !knownStage(stage) {
			return nil, fmt.Errorf("engine: unknown stage %q in fallback_chain", stage)
		}
		if seen[stage] {
			continue
		}
		if stage == config.StageWorker && !cfg.WorkerReady() {
			continue
		}
		seen[stage] = true
		chain = append(chain, stage)
	}
	if len(chain) == 0 {
		return nil, errors.New("engine: the fallback chain has no usable stage")
	}
	return chain, nil
}

// BackoffFor is the delay before retry number attempt (0-based).
//
// r must be in [0,1) — it spreads the delay ±jitter around the nominal value so
// that a fleet of devices does not retry in lockstep. With r = 0.5 there is no
// spread, which is what the tests pin (U11).
func BackoffFor(b config.Backoff, attempt int, rand float64) time.Duration {
	base := time.Duration(b.BaseMs) * time.Millisecond
	if base <= 0 {
		base = time.Second
	}
	factor := b.Factor
	if factor <= 0 {
		factor = 2
	}
	maxDelay := time.Duration(b.MaxMs) * time.Millisecond
	if maxDelay <= 0 {
		maxDelay = time.Minute
	}
	jitter := b.Jitter
	if jitter < 0 {
		jitter = 0
	}
	if jitter > 1 {
		jitter = 1
	}

	if attempt < 0 {
		attempt = 0
	}
	// 2^40 seconds is already longer than any retry window; the cap keeps the
	// exponent from overflowing float64 into +Inf.
	if attempt > 40 {
		attempt = 40
	}

	d := float64(base) * math.Pow(factor, float64(attempt))
	if d > float64(maxDelay) {
		d = float64(maxDelay)
	}

	if jitter > 0 {
		if rand < 0 {
			rand = 0
		}
		if rand >= 1 {
			rand = 0.999999
		}
		d *= 1 + (rand*2-1)*jitter
	}

	if d < 0 {
		d = 0
	}
	if d > float64(maxDelay) {
		d = float64(maxDelay)
	}
	return time.Duration(d)
}
