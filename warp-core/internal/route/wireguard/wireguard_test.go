package wireguard

import (
	"context"
	"encoding/base64"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
)

func TestKeyHex(t *testing.T) {
	raw := make([]byte, KeyLen)
	for i := range raw {
		raw[i] = byte(i)
	}
	b64 := base64.StdEncoding.EncodeToString(raw)

	got, err := KeyHex(b64)
	if err != nil {
		t.Fatalf("KeyHex: %v", err)
	}
	if len(got) != KeyLen*2 {
		t.Fatalf("hex length = %d, want %d", len(got), KeyLen*2)
	}
	if got[:2] != "00" || got[len(got)-2:] != "1f" {
		t.Fatalf("unexpected hex: %s", got)
	}

	back, err := HexToBase64(got)
	if err != nil || back != b64 {
		t.Fatalf("HexToBase64 round trip: %q / %v", back, err)
	}

	if _, err := KeyHex("not base64!!"); err == nil {
		t.Fatal("garbage must be rejected")
	}
	if _, err := KeyHex(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("a key of the wrong length must be rejected")
	}
	if _, err := HexToBase64("zz"); err == nil {
		t.Fatal("non-hex must be rejected")
	}
}

func TestParamsValidate(t *testing.T) {
	id, err := identity.New()
	if err != nil {
		t.Fatalf("identity.New: %v", err)
	}

	p := Params{PrivateKey: id.PrivateKey, PeerPublicKey: id.PublicKey}
	if err := p.Validate(); err != nil {
		t.Fatalf("valid params rejected: %v", err)
	}

	bad := []Params{
		{PeerPublicKey: id.PublicKey},
		{PrivateKey: id.PrivateKey},
		{PrivateKey: "x", PeerPublicKey: id.PublicKey},
		{PrivateKey: id.PrivateKey, PeerPublicKey: id.PublicKey, MTU: 100},
		{PrivateKey: id.PrivateKey, PeerPublicKey: id.PublicKey, KeepaliveS: -1},
	}
	for i, params := range bad {
		if err := params.Validate(); err == nil {
			t.Fatalf("case %d should have failed: %+v", i, params)
		}
	}
}

func TestUAPI(t *testing.T) {
	id, err := identity.New()
	if err != nil {
		t.Fatalf("identity.New: %v", err)
	}
	p := Params{PrivateKey: id.PrivateKey, PeerPublicKey: id.PublicKey, KeepaliveS: 25}

	text, err := p.uapi(netip.MustParseAddrPort("162.159.193.5:2408"))
	if err != nil {
		t.Fatalf("uapi: %v", err)
	}
	for _, want := range []string{
		"replace_peers=true",
		"private_key=",
		"public_key=",
		"endpoint=162.159.193.5:2408",
		"persistent_keepalive_interval=25",
		"allowed_ip=0.0.0.0/0",
		"allowed_ip=::/0",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "listen_port") {
		t.Fatalf("listen_port must be omitted when it is zero:\n%s", text)
	}
	// A base64 key must never leak into the IPC text: the device would reject
	// it, and a handshake would fail with no explanation.
	if strings.Contains(text, id.PrivateKey) {
		t.Fatal("the base64 key leaked into the IPC text")
	}

	pinned := p
	pinned.ListenPort = 5555
	text, err = pinned.uapi(netip.MustParseAddrPort("[2606:4700:100::1]:2408"))
	if err != nil {
		t.Fatalf("uapi: %v", err)
	}
	if !strings.Contains(text, "listen_port=5555") || !strings.Contains(text, "endpoint=[2606:4700:100::1]:2408") {
		t.Fatalf("listen port or ipv6 endpoint wrong:\n%s", text)
	}

	if _, err := p.uapi(netip.AddrPort{}); err == nil {
		t.Fatal("an invalid endpoint must be rejected")
	}
}

func TestProbePacket(t *testing.T) {
	pkt := probePacket()
	if len(pkt) != 32 {
		t.Fatalf("packet length = %d, want 32", len(pkt))
	}
	if pkt[0] != 0x45 {
		t.Fatalf("version/ihl = %#x", pkt[0])
	}
	if version := int(pkt[0] >> 4); version != 4 {
		t.Fatalf("version = %d, want 4 (the device selects the peer by IP version)", version)
	}
	if proto := pkt[9]; proto != 17 {
		t.Fatalf("protocol = %d, want UDP", proto)
	}
	dst := netip.AddrFrom4([4]byte{pkt[16], pkt[17], pkt[18], pkt[19]})
	if dst.String() != "1.1.1.1" {
		t.Fatalf("destination = %s, want 1.1.1.1", dst)
	}
	if total := int(pkt[2])<<8 | int(pkt[3]); total != len(pkt) {
		t.Fatalf("total length field = %d, want %d", total, len(pkt))
	}
}

func TestProbeTUNReleasesOnePacket(t *testing.T) {
	dev := newProbeTUN(1280)
	defer dev.Close()

	bufs := [][]byte{make([]byte, 1500)}
	sizes := []int{0}

	// Before Start, Read must block: a packet handed over before the peer is
	// configured is silently dropped.
	done := make(chan struct{})
	go func() {
		_, _ = dev.Read(bufs, sizes, 0)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Read returned before Start")
	case <-time.After(50 * time.Millisecond):
	}

	dev.Start()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Read did not return after Start")
	}
	if sizes[0] != 32 {
		t.Fatalf("sizes[0] = %d, want 32", sizes[0])
	}

	// A second Read must block until Close, not fail: the device has to stay
	// alive to receive the handshake response.
	blocked := make(chan error, 1)
	go func() {
		_, err := dev.Read(bufs, sizes, 0)
		blocked <- err
	}()
	select {
	case err := <-blocked:
		t.Fatalf("second Read returned early: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := dev.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-blocked:
		if err == nil {
			t.Fatal("Read after Close must report an error")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock Read")
	}

	if mtu, err := dev.MTU(); err != nil || mtu != 1280 {
		t.Fatalf("MTU = %d / %v", mtu, err)
	}
	if dev.BatchSize() != 1 {
		t.Fatalf("BatchSize = %d", dev.BatchSize())
	}
	if dev.File() != nil {
		t.Fatal("a probe device has no kernel file")
	}
}

type stubEndpoint struct{}

func (stubEndpoint) ClearSrc()           {}
func (stubEndpoint) SrcToString() string { return "" }
func (stubEndpoint) DstToString() string { return "192.0.2.1:2408" }
func (stubEndpoint) DstToBytes() []byte  { return nil }
func (stubEndpoint) DstIP() netip.Addr   { return netip.MustParseAddr("192.0.2.1") }
func (stubEndpoint) SrcIP() netip.Addr   { return netip.Addr{} }

type stubBind struct {
	mu         sync.Mutex
	sent       int
	closed     bool
	closeCalls int
}

func (s *stubBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	// A receive function reports how many packets it filled in; failing to
	// count them is exactly what a wrapper must not silently tolerate.
	return []conn.ReceiveFunc{func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		return len(packets), nil
	}}, 51820, nil
}
func (s *stubBind) Close() error {
	s.mu.Lock()
	s.closed = true
	s.closeCalls++
	s.mu.Unlock()
	return nil
}
func (s *stubBind) SetMark(mark uint32) error { return nil }
func (s *stubBind) Send(bufs [][]byte, ep conn.Endpoint) error {
	s.mu.Lock()
	s.sent += len(bufs)
	s.mu.Unlock()
	return nil
}
func (s *stubBind) ParseEndpoint(str string) (conn.Endpoint, error) { return stubEndpoint{}, nil }
func (s *stubBind) BatchSize() int                                 { return 1 }

// A handshake is only "done" when a *response* arrives; every other packet type
// must be ignored, and the RTT must be measured from the initiation we sent.
func TestWatchBindDetectsHandshake(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	ticks := 0
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		ticks++
		return base.Add(time.Duration(ticks) * 5 * time.Millisecond)
	}

	inner := &stubBind{}
	wb := newWatchBind(inner, clock)

	fns, port, err := wb.Open(0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if port != 51820 || len(fns) != 1 {
		t.Fatalf("Open returned port=%d fns=%d", port, len(fns))
	}

	// Data packets (type 4) mean nothing to a probe.
	data := make([]byte, 64)
	data[0] = 4
	if _, err := fns[0]([][]byte{data}, []int{len(data)}, []conn.Endpoint{stubEndpoint{}}); err != nil {
		t.Fatalf("receive func: %v", err)
	}
	select {
	case <-wb.HandshakeDone():
		t.Fatal("a data packet must not count as a handshake")
	default:
	}

	initiation := make([]byte, 148)
	initiation[0] = messageInitiation
	if err := wb.Send([][]byte{initiation}, stubEndpoint{}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	response := make([]byte, 92)
	response[0] = messageResponse
	if _, err := fns[0]([][]byte{response}, []int{len(response)}, []conn.Endpoint{stubEndpoint{}}); err != nil {
		t.Fatalf("receive func: %v", err)
	}

	select {
	case <-wb.HandshakeDone():
	case <-time.After(time.Second):
		t.Fatal("the handshake response was not detected")
	}
	rtt, ok := wb.RTT()
	if !ok {
		t.Fatal("RTT was not measured")
	}
	if rtt != 5*time.Millisecond {
		t.Fatalf("RTT = %v, want 5ms from the injected clock", rtt)
	}
	if inner.sent != 1 {
		t.Fatalf("inner bind sent %d datagrams, want 1", inner.sent)
	}
	// Every Close must reach the inner bind. wireguard-go closes the bind on
	// each BindUpdate and again on Device.Close, and it waits for the receive
	// routines in between: a memoised Close leaves a socket open and hangs that
	// wait (found by the loopback test, kept here as a one-line regression).
	if err := wb.Close(); err != nil || !inner.closed {
		t.Fatalf("Close did not reach the inner bind: %v", err)
	}
	if err := wb.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if inner.closeCalls != 2 {
		t.Fatalf("inner Close called %d times, want 2", inner.closeCalls)
	}
}

// The end-to-end proof of the probe: a second wireguard-go device on loopback
// plays the role of a WARP edge. If the IPC text, the keys, the crafted packet
// or the handshake detection were wrong, this test fails — no Cloudflare, no
// network, no flakiness.
func TestHandshakeAgainstLocalPeer(t *testing.T) {
	serverID, err := identity.New()
	if err != nil {
		t.Fatalf("server identity: %v", err)
	}
	clientID, err := identity.New()
	if err != nil {
		t.Fatalf("client identity: %v", err)
	}

	serverTUN := newProbeTUN(DefaultMTU) // never started: the server sends nothing
	serverDev := device.NewDevice(serverTUN, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, "server: "))
	defer serverDev.Close()

	serverPriv, err := KeyHex(serverID.PrivateKey)
	if err != nil {
		t.Fatalf("server key: %v", err)
	}
	clientPub, err := KeyHex(clientID.PublicKey)
	if err != nil {
		t.Fatalf("client key: %v", err)
	}

	cfg := "replace_peers=true\n" +
		"private_key=" + serverPriv + "\n" +
		"listen_port=0\n" +
		"public_key=" + clientPub + "\n" +
		"allowed_ip=0.0.0.0/0\n" +
		"allowed_ip=::/0\n"
	if err := serverDev.IpcSet(cfg); err != nil {
		t.Fatalf("server IpcSet: %v", err)
	}
	if err := serverDev.Up(); err != nil {
		t.Fatalf("server Up: %v", err)
	}

	port := deviceListenPort(t, serverDev)
	if port == 0 {
		t.Fatal("the test peer did not bind a port")
	}
	t.Logf("local peer is listening on 127.0.0.1:%d", port)

	prober := &Prober{Params: Params{
		PrivateKey:    clientID.PrivateKey,
		PeerPublicKey: serverID.PublicKey,
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	target := endpoints.Candidate{
		IP:    netip.MustParseAddr("127.0.0.1"),
		Port:  port,
		Proto: endpoints.ProtoWireGuard,
	}
	t.Logf("probing the local peer")
	rtt, err := prober.Handshake(ctx, target)
	if err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	t.Logf("handshake finished in %v", rtt)
	if rtt <= 0 {
		t.Fatalf("RTT = %v, want a positive measurement", rtt)
	}

	// A dead endpoint must time out instead of hanging forever.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel2()
	dead := target
	dead.Port = 1 // nothing listens here
	t.Logf("probing a dead endpoint, expecting a timeout")
	if _, err := prober.Handshake(ctx2, dead); err == nil {
		t.Fatal("a silent endpoint must fail")
	}
	t.Logf("dead endpoint failed as expected")
}

func deviceListenPort(t *testing.T, dev *device.Device) int {
	t.Helper()
	text, err := dev.IpcGet()
	if err != nil {
		t.Fatalf("IpcGet: %v", err)
	}
	for _, line := range strings.Split(text, "\n") {
		value, ok := strings.CutPrefix(line, "listen_port=")
		if !ok {
			continue
		}
		port, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			t.Fatalf("listen_port %q is not a number", value)
		}
		return port
	}
	t.Fatal("IpcGet did not report listen_port")
	return 0
}
