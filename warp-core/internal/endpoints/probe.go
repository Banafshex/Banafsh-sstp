package endpoints

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	// DefaultProbeConcurrency is how many handshakes run at once. Sixteen UDP
	// datagrams are cheap; more only makes a filtered network look worse.
	DefaultProbeConcurrency = 16

	// DefaultProbeTimeout is one L0 attempt: send an initiation, wait for the
	// response. A WARP edge answers in one RTT, so two seconds over mobile data
	// is already generous.
	DefaultProbeTimeout = 2 * time.Second
)

// Handshaker performs the L0 check: one real WireGuard handshake, no tunnel.
// internal/route/wireguard implements it with the noise handshake; tests use a
// fake, which is why the whole prober is testable without a network.
type Handshaker interface {
	Handshake(ctx context.Context, c Candidate) (time.Duration, error)
}

// Failure is one endpoint that did not survive its probe.
type Failure struct {
	Candidate Candidate
	Err       error
}

// Prober runs L0 probes over a candidate list.
type Prober struct {
	Handshaker  Handshaker
	Concurrency int
	Timeout     time.Duration
	// Now is used for the RTT when the handshaker reports only success. It is
	// injected so tests are not sensitive to scheduling.
	Now func() time.Time
	// OnResult, when set, is called once per probe from the worker goroutine.
	// It must be safe for concurrent use.
	OnResult func(Candidate, error)
}

// ProbeAll probes every candidate and returns the survivors in input order,
// plus the failures. The order is preserved on purpose: the caller already
// ranked the list, and a probe must not reshuffle it.
func (p *Prober) ProbeAll(ctx context.Context, in []Candidate) ([]Candidate, []Failure) {
	if len(in) == 0 {
		return nil, nil
	}
	if p.Handshaker == nil {
		failed := make([]Failure, 0, len(in))
		for _, c := range in {
			failed = append(failed, Failure{Candidate: c, Err: errors.New("endpoints: no handshaker configured")})
		}
		return nil, failed
	}

	conc := p.Concurrency
	if conc <= 0 {
		conc = DefaultProbeConcurrency
	}
	if conc > len(in) {
		conc = len(in)
	}

	type result struct {
		ok  bool
		c   Candidate
		err error
	}
	out := make([]result, len(in))

	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for i := range in {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				out[i] = result{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()

			cand, err := p.ProbeOne(ctx, in[i])
			if err != nil {
				out[i] = result{err: err}
				if p.OnResult != nil {
					p.OnResult(in[i], err)
				}
				return
			}
			out[i] = result{ok: true, c: cand}
			if p.OnResult != nil {
				p.OnResult(cand, nil)
			}
		}(i)
	}
	wg.Wait()

	alive := make([]Candidate, 0, len(in))
	failed := make([]Failure, 0, 4)
	for i := range out {
		if out[i].ok {
			alive = append(alive, out[i].c)
			continue
		}
		failed = append(failed, Failure{Candidate: in[i], Err: out[i].err})
	}
	return alive, failed
}

// ProbeOne runs one L0 check inside its own timeout.
func (p *Prober) ProbeOne(ctx context.Context, c Candidate) (Candidate, error) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = DefaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rtt, err := p.Handshaker.Handshake(pctx, c)
	if err != nil {
		c.Loss = 1
		return c, err
	}
	if rtt < 0 {
		rtt = 0
	}
	c.RTT = rtt
	c.Loss = 0
	c.Score = Score(c, p.now())
	return c, nil
}

func (p *Prober) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
