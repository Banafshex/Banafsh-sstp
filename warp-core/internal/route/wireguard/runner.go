package wireguard

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.zx2c4.com/wireguard/conn"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
)

// Route is what a successful stage produced: the live tunnel, the endpoint it
// talks to, and — when verification was on — what trace said about the exit.
type Route struct {
	Cand    endpoints.Candidate
	Tunnel  Tunnel
	Session *Session
	Trace   endpoints.Trace
	Verdict endpoints.Verification
}

// Runner is the real implementation of engine.Runner for the WireGuard stage.
//
// The engine owns the order and the retries; this type owns one attempt: pick an
// endpoint, bring the data path up, optionally prove with trace that the traffic
// really leaves through WARP, and hand the open tunnel to whoever asked for it.
type Runner struct {
	Params Params
	// Pick chooses the endpoint for this attempt (the endpoints.Selector in the
	// app, a fixed address in the tests).
	Pick func(ctx context.Context) (endpoints.Candidate, error)
	// VerifyURL turns verification on; empty means "connect only".
	VerifyURL string
	// Country is the country the user asked for ("auto" or "" accepts any).
	Country string
	// HandshakeTimeout bounds the handshake; 0 means DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration

	Opener     TunnelOpener
	Bind       conn.Bind
	LocalAddrs []netip.Addr
	DNSServers []netip.Addr
	Now        func() time.Time

	// OnRoute receives the open tunnel. When it is nil the tunnel is closed
	// before Try returns, which turns the attempt into a pure stage check.
	OnRoute func(Route)
}

// Try implements engine.Runner.
//
// A wrong country is a failure, not a warning: the whole point of the selector
// is that the user asked for DE and got DE. The engine then moves to the next
// attempt (or the next stage) with its backoff, and the UI never shows a
// country that was not confirmed.
func (r *Runner) Try(ctx context.Context, stage string) error {
	if stage != config.StageWireGuard {
		return fmt.Errorf("wireguard: stage %q is not implemented by this runner", stage)
	}
	if r.Pick == nil {
		return errors.New("wireguard: the runner has no endpoint picker")
	}

	cand, err := r.Pick(ctx)
	if err != nil {
		return err
	}

	d := dialer{
		Params:    r.Params,
		Open:      r.Opener,
		Bind:      r.Bind,
		Local:     r.LocalAddrs,
		DNS:       r.DNSServers,
		Now:       r.Now,
		Handshake: r.HandshakeTimeout,
	}

	tunnel, session, err := d.dial(ctx, cand)
	if err != nil {
		return err
	}

	// From here on any failure must release the data path: an endpoint that
	// answers the handshake but not the request would otherwise leak a netstack
	// (and, on Android, a TUN) on every retry.
	closeAll := func() { _ = session.Close() }

	if err := warm(ctx, tunnel.Dial, r.pokeAddr()); err != nil {
		closeAll()
		return err
	}

	hsCtx, cancelHS := context.WithTimeout(ctx, d.handshakeTimeout())
	defer cancelHS()
	if err := session.WaitHandshake(hsCtx); err != nil {
		closeAll()
		return fmt.Errorf("wireguard: no handshake from %s: %w", cand.AddrPort(), err)
	}

	route := Route{Cand: cand, Tunnel: tunnel, Session: session}

	if r.VerifyURL != "" {
		trace, err := tunnel.Fetch(ctx, r.VerifyURL)
		if err != nil {
			closeAll()
			return err
		}
		verdict := endpoints.Judge(r.Country, trace)
		route.Trace = trace
		route.Verdict = verdict
		if !verdict.OK() {
			closeAll()
			return fmt.Errorf("wireguard: exit check failed for %s: %s", cand.AddrPort(), verdict.Reason)
		}
	}

	if r.OnRoute == nil {
		// Nobody asked for the tunnel: this was a stage check.
		closeAll()
		return nil
	}
	r.OnRoute(route)
	return nil
}

// pokeAddr mirrors Tracer.pokeAddr for the runner's own arming datagram.
func (r *Runner) pokeAddr() string {
	server := netip.MustParseAddr(DefaultDNS)
	if len(r.DNSServers) > 0 {
		server = r.DNSServers[0]
	}
	return netip.AddrPortFrom(server, 53).String()
}
