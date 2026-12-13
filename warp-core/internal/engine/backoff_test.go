package engine

import (
	"testing"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
)

// U11: the backoff series must grow, respect the cap, and stay inside the
// jitter band.
func TestBackoffSeries(t *testing.T) {
	b := config.Backoff{BaseMs: 1000, Factor: 2, MaxMs: 30000, Jitter: 0.2}

	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second, // capped
		30 * time.Second,
	}
	for i, expected := range want {
		got := BackoffFor(b, i, 0.5) // r = 0.5 disables the spread
		if got != expected {
			t.Fatalf("attempt %d: %v, want %v", i, got, expected)
		}
	}

	// Monotonic over a long series and never above the cap.
	prev := time.Duration(0)
	for i := 0; i < 40; i++ {
		got := BackoffFor(b, i, 0.5)
		if got < prev {
			t.Fatalf("attempt %d went backwards: %v after %v", i, got, prev)
		}
		if got > 30*time.Second {
			t.Fatalf("attempt %d exceeded the cap: %v", i, got)
		}
		prev = got
	}
}

func TestBackoffJitter(t *testing.T) {
	b := config.Backoff{BaseMs: 1000, Factor: 2, MaxMs: 60000, Jitter: 0.2}
	nominal := 4 * time.Second

	low := BackoffFor(b, 2, 0)
	high := BackoffFor(b, 2, 0.999999)
	if low != 3200*time.Millisecond {
		t.Fatalf("low jitter = %v, want 3.2s", low)
	}
	// ±20% of 4s is 4.8s; r never reaches exactly 1, so allow a hair below it
	// (and never above, which is what the cap check below pins).
	if high < 4799*time.Millisecond || high > 4800*time.Millisecond {
		t.Fatalf("high jitter = %v, want just under 4.8s", high)
	}
	if low >= nominal || high <= nominal {
		t.Fatalf("jitter must straddle the nominal delay: low=%v high=%v", low, high)
	}

	// Jitter can never push above the cap.
	capped := BackoffFor(b, 9, 0.999999)
	if capped > 60*time.Second {
		t.Fatalf("jittered value exceeded the cap: %v", capped)
	}

	// Absurd inputs must not produce a negative or overflowing delay.
	if got := BackoffFor(b, 1000, 0.5); got > 60*time.Second || got <= 0 {
		t.Fatalf("huge attempt = %v", got)
	}
	if got := BackoffFor(config.Backoff{}, 0, 0.5); got != time.Second {
		t.Fatalf("zero config = %v, want the 1s default base", got)
	}
}
