package wireguard

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
)

// Session is one live WireGuard device: a tunnel that is up, configured for a
// single endpoint, and waiting for packets to carry.
//
// It is the data path that F3b-1 did not need. The probe opens a device for one
// handshake and throws it away; a session keeps it, because after the handshake
// the same device carries every byte the tunnel sees.
type Session struct {
	dev  *device.Device
	bind *watchBind

	mu     sync.Mutex
	closed bool
}

// newSession configures a device for exactly one endpoint and brings it up.
//
// tunDev is whatever carries plaintext on this platform: a gVisor netstack for
// the host and for CI, a VpnService fd on Android. bind is the socket side; nil
// means the kernel's own UDP sockets (the in-memory bind in the tests is the
// only other user).
func newSession(tunDev tun.Device, params Params, endpoint netip.AddrPort, bind conn.Bind, now func() time.Time) (*Session, error) {
	if tunDev == nil {
		return nil, errors.New("wireguard: the data path has no tun device")
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}

	uapi, err := params.uapi(endpoint)
	if err != nil {
		return nil, err
	}
	if bind == nil {
		bind = conn.NewDefaultBind()
	}

	watched := newWatchBind(bind, now)
	// LogLevelError: a data path that silently drops packets is hard enough to
	// debug as it is; the wireguard-go info log is far too loud for a phone.
	dev := device.NewDevice(tunDev, watched, device.NewLogger(device.LogLevelError, "wg: "))

	if err := dev.IpcSet(uapi); err != nil {
		dev.Close()
		return nil, err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, err
	}

	return &Session{dev: dev, bind: watched}, nil
}

// WaitHandshake blocks until the edge answered our initiation.
//
// A data-path tunnel is only useful after the handshake, and the caller wants
// its own, much shorter, deadline for that part: an endpoint that does not
// answer in two seconds is not going to carry the trace request either.
func (s *Session) WaitHandshake(ctx context.Context) error {
	select {
	case <-s.bind.HandshakeDone():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// HandshakeRTT is how long the handshake took, when it was measured.
func (s *Session) HandshakeRTT() (time.Duration, bool) { return s.bind.RTT() }

// Close tears the device down. It is safe to call twice: the caller may defer it
// and also close after handing the session over.
//
// Device.Close closes the tun device as well, so the netstack (or the fd) is
// released here too — that is why nothing else in this package closes it.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	s.dev.Close()
	return nil
}

// HandshakeWindow is how long a handshake counts as proof that the tunnel is
// alive. WARP rekeys every two minutes, so an older handshake is history: the
// edge stopped answering, and the UI must not claim a live connection.
const HandshakeWindow = 180 * time.Second

// NewSessionOnDevice is the entry point for a platform that already owns a data
// path: the app brings the TUN up in its VpnService, hands over the descriptor,
// and keeps the socket side for itself (it has to protect it, see
// ProtectSockets).
//
// Unlike the dialer's path there is no readiness step here: with a real TUN
// wireguard-go sends its first initiation as soon as a packet shows up, which on
// a phone happens the moment the interface is up. The caller polls Stats.
func NewSessionOnDevice(dev tun.Device, params Params, endpoint netip.AddrPort, bind conn.Bind) (*Session, error) {
	session, err := newSession(dev, params, endpoint, bind, time.Now)
	if err != nil {
		return nil, err
	}
	// A phone changes networks while the tunnel is up: from Wi-Fi to LTE and
	// back, several times an hour. Without this the device holds on to the old
	// source address and the tunnel silently dies on the first handoff.
	session.dev.DisableSomeRoamingForBrokenMobileSemantics()
	return session, nil
}

// Stats is what the UI polls: the bytes wireguard-go moved and when the edge
// last confirmed us. Both come from the device's own uapi dump, so they count
// plaintext inside the tunnel rather than UDP on the wire.
type Stats struct {
	// Up is true while the last handshake is recent enough to trust.
	Up bool
	// HandshakeAt is zero when the edge never answered.
	HandshakeAt time.Time
	// RxBytes and TxBytes are cumulative since the tunnel was configured.
	RxBytes int64
	TxBytes int64
}

// Stats reads the device's uapi snapshot. It never fails: a closed or broken
// device is reported as "not up", which is what the caller should show anyway.
func (s *Session) Stats() Stats {
	if s == nil || s.dev == nil {
		return Stats{}
	}
	uapi, err := s.dev.IpcGet()
	if err != nil {
		return Stats{}
	}
	return parseStats(uapi, time.Now())
}

func parseStats(uapi string, now time.Time) Stats {
	var stats Stats
	var sec, nsec int64

	for _, line := range strings.Split(uapi, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "last_handshake_time_sec":
			sec = parseStat(value)
		case "last_handshake_time_nsec":
			nsec = parseStat(value)
		case "rx_bytes":
			stats.RxBytes += parseStat(value)
		case "tx_bytes":
			stats.TxBytes += parseStat(value)
		}
	}

	if sec > 0 {
		stats.HandshakeAt = time.Unix(sec, nsec)
		stats.Up = now.Sub(stats.HandshakeAt) < HandshakeWindow
	}
	return stats
}

func parseStat(value string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
