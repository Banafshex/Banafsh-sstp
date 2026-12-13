package wireguard

import (
	"encoding/binary"
	"net/netip"
	"os"
	"sync"

	"golang.zx2c4.com/wireguard/tun"
)

// probeTUN is a tun.Device with no kernel behind it.
//
// WireGuard only starts a handshake when it has something to send, so the probe
// hands the device exactly one crafted packet and then blocks. Nothing is
// routed, nothing is decrypted: the response we watch for is WireGuard's own
// handshake message, which arrives before any data path exists.
//
// This is also why an L0 probe can run in-process on a phone: no VpnService, no
// root, no fd — a UDP socket and two keys.
type probeTUN struct {
	mtu    int
	start  chan struct{}
	closed chan struct{}
	events chan tun.Event

	startOnce sync.Once
	closeOnce sync.Once
	sent      bool
}

func newProbeTUN(mtu int) *probeTUN {
	if mtu <= 0 {
		mtu = DefaultMTU
	}
	return &probeTUN{
		mtu:    mtu,
		start:  make(chan struct{}),
		closed: make(chan struct{}),
		events: make(chan tun.Event, 1),
	}
}

// Start releases the single packet. It is called after the peer is configured,
// because a packet handed over earlier is dropped with "no known peer".
func (t *probeTUN) Start() {
	t.startOnce.Do(func() { close(t.start) })
}

// File returns nil: there is no kernel interface behind this device.
func (t *probeTUN) File() *os.File { return nil }

func (t *probeTUN) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	if len(bufs) == 0 || len(sizes) == 0 {
		return 0, nil
	}

	select {
	case <-t.closed:
		return 0, os.ErrClosed
	case <-t.start:
	}
	if t.sent {
		// Nothing more to send. Blocking here (instead of returning an error)
		// keeps the device running so the response can still arrive.
		<-t.closed
		return 0, os.ErrClosed
	}
	t.sent = true

	packet := probePacket()
	if len(bufs[0]) < offset+len(packet) {
		return 0, nil
	}
	copy(bufs[0][offset:], packet)
	sizes[0] = len(packet)
	return 1, nil
}

// Write is where decrypted traffic would land; a probe has no use for it.
func (t *probeTUN) Write(bufs [][]byte, offset int) (int, error) { return len(bufs), nil }

func (t *probeTUN) MTU() (int, error) { return t.mtu, nil }

func (t *probeTUN) Name() (string, error) { return "banafsh-probe", nil }

func (t *probeTUN) Events() <-chan tun.Event { return t.events }

func (t *probeTUN) Close() error {
	t.closeOnce.Do(func() {
		close(t.closed)
		close(t.events)
	})
	return nil
}

func (t *probeTUN) BatchSize() int { return 1 }

// probePacket is a minimal, well-formed IPv4/UDP datagram to 1.1.1.1:53.
//
// The destination is what selects the peer (allowed_ip=0.0.0.0/0) and therefore
// triggers the handshake. The checksums are zero because nobody validates them:
// the packet is encrypted, sent, and never looked at again — the edge's reply to
// the handshake initiation is the only thing this probe waits for.
func probePacket() []byte {
	const (
		ipHeaderLen  = 20
		udpHeaderLen = 8
		payloadLen   = 4
		total        = ipHeaderLen + udpHeaderLen + payloadLen
	)

	packet := make([]byte, total)
	packet[0] = 0x45 // IPv4, 20 byte header
	binary.BigEndian.PutUint16(packet[2:4], uint16(total))
	packet[8] = 64 // TTL
	packet[9] = 17 // UDP

	src := netip.MustParseAddr("172.16.0.2").As4()
	dst := netip.MustParseAddr("1.1.1.1").As4()
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])

	binary.BigEndian.PutUint16(packet[20:22], 12345)                  // source port
	binary.BigEndian.PutUint16(packet[22:24], 53)                     // destination port
	binary.BigEndian.PutUint16(packet[24:26], udpHeaderLen+payloadLen) // UDP length
	return packet
}
