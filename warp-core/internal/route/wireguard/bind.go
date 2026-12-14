package wireguard

import (
	"errors"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
)

// WireGuard message types (wireguard.com/protocol). Only two matter to a probe:
// the initiation we send and the response that proves the edge answered.
const (
	messageInitiation = 1
	messageResponse   = 2
)

// watchBind wraps a conn.Bind and watches the traffic that passes through it.
//
// It is how the probe learns "the handshake finished": the response arrives on
// the same socket the initiation left from, so a wrapper is the cheapest honest
// observation point — no polling of IpcGet, no guessing from timers.
type watchBind struct {
	inner conn.Bind
	now   func() time.Time

	mu       sync.Mutex
	sentAt   time.Time
	recvAt   time.Time
	signaled bool
	done     chan struct{}
}

func newWatchBind(inner conn.Bind, now func() time.Time) *watchBind {
	if now == nil {
		now = time.Now
	}
	return &watchBind{inner: inner, now: now, done: make(chan struct{})}
}

// Open delegates and wraps every receive function.
func (b *watchBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	fns, actual, err := b.inner.Open(port)
	if err != nil {
		return nil, 0, err
	}

	wrapped := make([]conn.ReceiveFunc, len(fns))
	for i := range fns {
		fn := fns[i]
		wrapped[i] = func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
			n, err := fn(packets, sizes, eps)
			for k := 0; k < n && k < len(packets); k++ {
				if sizes[k] > 0 && len(packets[k]) > 0 && packets[k][0] == messageResponse {
					b.signal()
					break
				}
			}
			return n, err
		}
	}
	return wrapped, actual, nil
}

// Close delegates every time, and must not be memoised.
//
// wireguard-go closes the bind whenever it re-opens its sockets: on IpcSet, on
// Up, and finally on Close, waiting for the receive routines to return. A
// "close only once" wrapper swallows the second close, the socket stays open,
// the receive routine stays blocked in ReadBatch, and Device.Close hangs
// forever. The loopback test found exactly that.
func (b *watchBind) Close() error { return b.inner.Close() }

// SetMark delegates.
func (b *watchBind) SetMark(mark uint32) error { return b.inner.SetMark(mark) }

// Send records when the initiation left, then delegates.
func (b *watchBind) Send(bufs [][]byte, ep conn.Endpoint) error {
	for _, buf := range bufs {
		if len(buf) >= 4 && buf[0] == messageInitiation {
			b.markSent()
			break
		}
	}
	return b.inner.Send(bufs, ep)
}

// ParseEndpoint delegates.
func (b *watchBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	return b.inner.ParseEndpoint(s)
}

// BatchSize delegates.
func (b *watchBind) BatchSize() int { return b.inner.BatchSize() }

// errNoPeek is what the fd accessors answer on a bind that keeps its sockets to
// itself. Android's official bind can see them (conn/boundif_android.go), which
// is the only way to hand them to VpnService.protect.
var errNoPeek = errors.New("wireguard: the bind cannot expose its sockets")

// PeekLookAtSocketFd4 forwards to the wrapped bind, so that protectBind-less
// callers (Session.ProtectSockets) can reach the socket wireguard-go opened.
func (b *watchBind) PeekLookAtSocketFd4() (int, error) {
	if peek, ok := b.inner.(conn.PeekLookAtSocketFd); ok {
		return peek.PeekLookAtSocketFd4()
	}
	return -1, errNoPeek
}

// PeekLookAtSocketFd6 forwards like the v4 accessor.
func (b *watchBind) PeekLookAtSocketFd6() (int, error) {
	if peek, ok := b.inner.(conn.PeekLookAtSocketFd); ok {
		return peek.PeekLookAtSocketFd6()
	}
	return -1, errNoPeek
}

// HandshakeDone is closed once a handshake response was seen.
func (b *watchBind) HandshakeDone() <-chan struct{} { return b.done }

// RTT is the time between sending the initiation and receiving the response.
// The second value is false when an initiation was never observed, in which case
// the caller should fall back to its own wall clock.
func (b *watchBind) RTT() (time.Duration, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.signaled || b.sentAt.IsZero() {
		return 0, false
	}
	rtt := b.recvAt.Sub(b.sentAt)
	if rtt < 0 {
		rtt = 0
	}
	return rtt, true
}

func (b *watchBind) markSent() {
	b.mu.Lock()
	if b.sentAt.IsZero() && !b.signaled {
		b.sentAt = b.now()
	}
	b.mu.Unlock()
}

func (b *watchBind) signal() {
	b.mu.Lock()
	if !b.signaled {
		b.signaled = true
		b.recvAt = b.now()
		close(b.done)
	}
	b.mu.Unlock()
}
