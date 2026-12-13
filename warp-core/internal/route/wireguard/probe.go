package wireguard

import (
	"context"
	"errors"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
)

// Prober is the L0 health check: one real WireGuard handshake against one
// endpoint, and the RTT it took. It implements endpoints.Handshaker, so the
// selection code in internal/endpoints stays free of sockets.
type Prober struct {
	Params Params
	// Now is injected so tests measure nothing real.
	Now func() time.Time
}

var _ endpoints.Handshaker = (*Prober)(nil)

// Handshake brings up a throwaway device, sends one packet, and waits for the
// handshake response. Nothing is routed.
func (p *Prober) Handshake(ctx context.Context, cand endpoints.Candidate) (time.Duration, error) {
	if err := p.Params.Validate(); err != nil {
		return 0, err
	}
	if !cand.Valid() {
		return 0, errors.New("wireguard: endpoint is not dialable")
	}

	tunDev := newProbeTUN(p.Params.mtu())
	bind := newWatchBind(conn.NewDefaultBind(), p.Now)
	dev := device.NewDevice(tunDev, bind, device.NewLogger(device.LogLevelSilent, "wg-probe: "))
	defer dev.Close()

	uapi, err := p.Params.uapi(cand.AddrPort())
	if err != nil {
		return 0, err
	}
	if err := dev.IpcSet(uapi); err != nil {
		return 0, err
	}
	if err := dev.Up(); err != nil {
		return 0, err
	}

	start := p.now()
	tunDev.Start()

	select {
	case <-bind.HandshakeDone():
		if rtt, ok := bind.RTT(); ok {
			return rtt, nil
		}
		return p.now().Sub(start), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (p *Prober) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
