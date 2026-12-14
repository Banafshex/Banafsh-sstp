package wireguard

import (
	"context"
	"errors"
	"net/netip"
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
