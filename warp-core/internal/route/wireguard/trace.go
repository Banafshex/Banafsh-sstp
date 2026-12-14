package wireguard

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.zx2c4.com/wireguard/conn"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
)

const (
	// DefaultL1Timeout bounds one whole trace check: handshake, request, answer.
	// It is deliberately larger than the stage timeout the engine applies, so
	// that the engine's deadline is the one that decides.
	DefaultL1Timeout = 8 * time.Second
	// DefaultHandshakeTimeout bounds just the handshake part of it: an endpoint
	// that has not answered by then will not carry the request either.
	DefaultHandshakeTimeout = 4 * time.Second
)

// Tracer is endpoints.Tracer over a real tunnel: it brings the data path up to
// one endpoint, waits for the handshake, and reads cdn-cgi/trace from inside it.
//
// This is L1. L0 (Prober) says "somebody answered"; only L1 may say "traffic
// left through WARP and sites will see this country".
type Tracer struct {
	Params Params
	// VerifyURL defaults to DefaultVerifyURL.
	VerifyURL string
	// Timeout bounds the whole check; 0 means DefaultL1Timeout.
	Timeout time.Duration
	// HandshakeTimeout bounds only the handshake; 0 means DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration
	// LocalAddrs/DNSServers configure the inside of the tunnel; nil uses the
	// WARP address and 1.1.1.1.
	LocalAddrs []netip.Addr
	DNSServers []netip.Addr
	// Opener builds the local data path; nil means the gVisor netstack.
	Opener TunnelOpener
	// Bind is the socket side; nil means the kernel's UDP sockets.
	Bind conn.Bind
	// Now is injected so tests measure nothing real.
	Now func() time.Time
}

var _ endpoints.Tracer = (*Tracer)(nil)

// Trace implements endpoints.Tracer.
func (t *Tracer) Trace(ctx context.Context, cand endpoints.Candidate) (endpoints.Trace, error) {
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = DefaultL1Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	d := dialer{
		Params:    t.Params,
		Open:      t.Opener,
		Bind:      t.Bind,
		Local:     t.LocalAddrs,
		DNS:       t.DNSServers,
		Now:       t.Now,
		Handshake: t.HandshakeTimeout,
	}

	tunnel, session, err := d.dial(ctx, cand)
	if err != nil {
		return endpoints.Trace{}, err
	}
	// The session owns the data path: closing it closes the tun as well.
	defer func() { _ = session.Close() }()

	if err := warm(ctx, tunnel.Dial, t.pokeAddr()); err != nil {
		return endpoints.Trace{}, err
	}

	hsCtx, cancelHS := context.WithTimeout(ctx, d.handshakeTimeout())
	defer cancelHS()
	if err := session.WaitHandshake(hsCtx); err != nil {
		return endpoints.Trace{}, fmt.Errorf("wireguard: no handshake from %s: %w", cand.AddrPort(), err)
	}

	return tunnel.Fetch(ctx, t.VerifyURL)
}

// pokeAddr is the address of the throwaway datagram that starts the handshake.
func (t *Tracer) pokeAddr() string {
	server := netip.MustParseAddr(DefaultDNS)
	if len(t.DNSServers) > 0 {
		server = t.DNSServers[0]
	}
	return netip.AddrPortFrom(server, 53).String()
}

// warm sends one UDP datagram into the tunnel so the device has something to
// encrypt, which is what starts the handshake.
//
// Without it the first thing we send is a TCP SYN; WireGuard drops it because
// the session does not exist yet, and TCP only retries a second later — a dead
// endpoint would then cost the whole L1 timeout instead of the handshake one.
// The answer to this datagram is never read: any endpoint that receives it
// either ignores it or answers, and both prove the tunnel carries traffic.
func warm(ctx context.Context, dial DialFunc, address string) error {
	if dial == nil {
		return errors.New("wireguard: the tunnel has no dialer")
	}
	poke, err := dial(ctx, "udp", address)
	if err != nil {
		return fmt.Errorf("wireguard: arming the handshake: %w", err)
	}
	defer poke.Close()

	// A failed write is not fatal: the request that follows arms the handshake
	// just as well, only a TCP retransmission later.
	_, _ = poke.Write([]byte{0x42, 0x00, 0x00, 0x00})
	return nil
}
