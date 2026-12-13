package endpoints

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type fakeHandshaker struct {
	mu        sync.Mutex
	calls     int
	active    int
	maxActive int
	rtt       func(Candidate) (time.Duration, error)
}

func (f *fakeHandshaker) Handshake(ctx context.Context, c Candidate) (time.Duration, error) {
	f.mu.Lock()
	f.calls++
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()

	// Hold the slot for a moment so overlap is observable.
	time.Sleep(5 * time.Millisecond)

	f.mu.Lock()
	f.active--
	f.mu.Unlock()

	if f.rtt == nil {
		return 30 * time.Millisecond, nil
	}
	return f.rtt(c)
}

func probeList(n int) []Candidate {
	out := make([]Candidate, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, Candidate{
			IP:    netip.AddrFrom4([4]byte{162, 159, 193, byte(i + 1)}),
			Port:  2408,
			Proto: ProtoWireGuard,
		})
	}
	return out
}

func TestProbeAllMixedResults(t *testing.T) {
	cands := probeList(8)
	fake := &fakeHandshaker{rtt: func(c Candidate) (time.Duration, error) {
		if c.IP.Is4() && c.IP.As4()[3]%2 == 0 {
			return 0, errors.New("no handshake response")
		}
		return 25 * time.Millisecond, nil
	}}

	p := &Prober{Handshaker: fake, Concurrency: 2, Timeout: time.Second}
	alive, failed := p.ProbeAll(context.Background(), cands)

	if fake.calls != 8 {
		t.Fatalf("handshakes = %d, want 8", fake.calls)
	}
	if fake.maxActive > 2 {
		t.Fatalf("concurrency cap not respected: %d workers active", fake.maxActive)
	}
	if len(alive) != 4 || len(failed) != 4 {
		t.Fatalf("alive=%d failed=%d, want 4/4", len(alive), len(failed))
	}

	// Surviving endpoints keep the input order (the caller ranked them).
	for i := 1; i < len(alive); i++ {
		if alive[i-1].Key() >= alive[i].Key() {
			t.Fatalf("probe reordered the ranked list: %v", alive)
		}
	}
	for _, c := range alive {
		if c.RTT != 25*time.Millisecond || c.Score <= 0 || c.Loss != 0 {
			t.Fatalf("probed candidate not filled in: %+v", c)
		}
	}
	for _, f := range failed {
		if f.Err == nil || f.Candidate.Key() == "" {
			t.Fatalf("failure is missing its cause: %+v", f)
		}
	}
}

func TestProbeOneTimeout(t *testing.T) {
	blocker := &blockingHandshaker{}
	p := &Prober{Handshaker: blocker, Timeout: 20 * time.Millisecond}

	c, err := p.ProbeOne(context.Background(), probeList(1)[0])
	if err == nil {
		t.Fatal("a handshake that never answers must time out")
	}
	if c.Loss != 1 {
		t.Fatalf("a dead endpoint should carry loss=1, got %v", c.Loss)
	}
}

type blockingHandshaker struct{}

func (blockingHandshaker) Handshake(ctx context.Context, c Candidate) (time.Duration, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestProbeAllWithoutHandshaker(t *testing.T) {
	p := &Prober{}
	alive, failed := p.ProbeAll(context.Background(), probeList(3))
	if len(alive) != 0 || len(failed) != 3 {
		t.Fatalf("alive=%d failed=%d, want 0/3", len(alive), len(failed))
	}
}

func TestProbeAllEmpty(t *testing.T) {
	p := &Prober{Handshaker: &fakeHandshaker{}}
	alive, failed := p.ProbeAll(context.Background(), nil)
	if len(alive) != 0 || len(failed) != 0 {
		t.Fatal("an empty list must probe nothing")
	}
}
