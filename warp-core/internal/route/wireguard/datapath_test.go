//go:build !android

package wireguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
)

// The two addresses of the loopback rig: the client's inside address is the one
// WARP hands out, the edge owns a different one so that "through the tunnel" and
// "on the same stack" cannot be confused.
const (
	rigClientAddr = "172.16.0.2"
	rigEdgeAddr   = "10.77.0.1"
	rigTracePath  = "/cdn-cgi/trace"
)

// traceAnswer is what a real cdn-cgi/trace body looks like.
const traceAnswer = "fl=123abc\nh=www.cloudflare.com\nip=203.0.113.7\nts=1750000000.000\n" +
	"visit_scheme=https\nuag=banafsh-warp/1\ncolo=FRA\nsliver=none\nhttp=http/1.1\n" +
	"loc=DE\ntls=TLSv1.3\nsni=plaintext\nwarp=on\ngateway=warp\nrbi=off\nkex=X25519\n"

// rig is a second WireGuard device playing the WARP edge, with a netstack behind
// it that serves the trace endpoint — plus the client side that must reach it.
// No Cloudflare, no network, no flake.
type rig struct {
	port    int
	edgePub string
	client  *identity.Identity
}

func newRig(t *testing.T, body string) *rig {
	t.Helper()

	clientID, err := identity.New()
	if err != nil {
		t.Fatalf("client identity: %v", err)
	}
	edgeID, err := identity.New()
	if err != nil {
		t.Fatalf("edge identity: %v", err)
	}

	edgeTun, edgeNet, err := netstack.CreateNetTUN(
		[]netip.Addr{netip.MustParseAddr(rigEdgeAddr)},
		nil,
		DefaultMTU,
	)
	if err != nil {
		t.Fatalf("edge netstack: %v", err)
	}

	dev := device.NewDevice(edgeTun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, "edge: "))
	t.Cleanup(dev.Close)

	edgePriv, err := KeyHex(edgeID.PrivateKey)
	if err != nil {
		t.Fatalf("edge key: %v", err)
	}
	clientPub, err := KeyHex(clientID.PublicKey)
	if err != nil {
		t.Fatalf("client key: %v", err)
	}

	// The edge accepts exactly the client's inside address from the peer.
	uapi := "replace_peers=true\n" +
		"private_key=" + edgePriv + "\n" +
		"listen_port=0\n" +
		"public_key=" + clientPub + "\n" +
		"allowed_ip=" + rigClientAddr + "/32\n"
	if err := dev.IpcSet(uapi); err != nil {
		t.Fatalf("edge IpcSet: %v", err)
	}
	if err := dev.Up(); err != nil {
		t.Fatalf("edge Up: %v", err)
	}

	listener, err := edgeNet.ListenTCPAddrPort(netip.MustParseAddrPort(rigEdgeAddr + ":80"))
	if err != nil {
		t.Fatalf("edge listener: %v", err)
	}

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != rigTracePath {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, body)
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })

	return &rig{
		port:    deviceListenPort(t, dev),
		edgePub: edgeID.PublicKey,
		client:  clientID,
	}
}

// tracer is the client side of the rig: a netstack data path over loopback UDP.
func (r *rig) tracer() *Tracer {
	return &Tracer{
		Params: Params{
			PrivateKey:    r.client.PrivateKey,
			PeerPublicKey: r.edgePub,
		},
		VerifyURL:        "http://" + rigEdgeAddr + rigTracePath,
		LocalAddrs:       []netip.Addr{netip.MustParseAddr(rigClientAddr)},
		DNSServers:       []netip.Addr{netip.MustParseAddr("1.1.1.1")},
		HandshakeTimeout: 5 * time.Second,
		Timeout:          20 * time.Second,
	}
}

func (r *rig) candidate() endpoints.Candidate {
	return endpoints.Candidate{
		IP:    netip.MustParseAddr("127.0.0.1"),
		Port:  r.port,
		Proto: endpoints.ProtoWireGuard,
	}
}

// TestTraceThroughLocalPeer is the whole data path in one test: handshake, the
// arming datagram, an HTTP request inside the tunnel, and a parsed trace answer.
//
// If the IPC text, the netstack wiring, the tunnel MTU or the dialer were wrong,
// the request would never reach the edge and this fails — offline.
func TestTraceThroughLocalPeer(t *testing.T) {
	r := newRig(t, traceAnswer)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	trace, err := r.tracer().Trace(ctx, r.candidate())
	if err != nil {
		t.Fatalf("Trace: %v", err)
	}

	if trace.Loc != "DE" {
		t.Fatalf("loc = %q, want DE", trace.Loc)
	}
	if trace.Colo != "FRA" {
		t.Fatalf("colo = %q, want FRA", trace.Colo)
	}
	if trace.Warp != "on" {
		t.Fatalf("warp = %q, want on", trace.Warp)
	}
	if trace.IP != "203.0.113.7" {
		t.Fatalf("ip = %q", trace.IP)
	}

	// The same answer must be judged honestly for both the wanted and the
	// unwanted country: that is what keeps the UI from claiming a wrong exit.
	if v := endpoints.Judge("DE", trace); !v.OK() {
		t.Fatalf("a DE answer must verify DE: %+v", v)
	}
	if v := endpoints.Judge("NL", trace); v.Verdict != endpoints.VerdictMismatch {
		t.Fatalf("a DE answer must not verify NL: %+v", v)
	}
}

// TestRunnerConnectsAndVerifies covers the engine seam: a right country is a
// success and hands over an open tunnel, a wrong one is a failure that must not
// leak the data path.
//
// Every case gets its own edge. Sharing one would mean several handshakes from
// the same address within milliseconds, which is not what a reconnect looks like
// and which the reference implementation is entitled to throttle.
func TestRunnerConnectsAndVerifies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Wrong stage names must be refused: the engine would otherwise believe a
	// MASQUE attempt succeeded because a WireGuard tunnel came up. The stage is
	// checked before anything else, so no endpoint and no data path are needed.
	if err := (&Runner{}).Try(ctx, "masque_h3"); err == nil {
		t.Fatal("a foreign stage must not be reported as a success")
	}

	newRunner := func(t *testing.T, r *rig, country string, onRoute func(Route)) *Runner {
		t.Helper()
		base := r.tracer()
		return &Runner{
			Params:           base.Params,
			Pick:             func(context.Context) (endpoints.Candidate, error) { return r.candidate(), nil },
			VerifyURL:        base.VerifyURL,
			Country:          country,
			Opener:           netstackOpener,
			LocalAddrs:       base.LocalAddrs,
			DNSServers:       base.DNSServers,
			HandshakeTimeout: 5 * time.Second,
			OnRoute:          onRoute,
		}
	}

	t.Run("stage check", func(t *testing.T) {
		r := newRig(t, traceAnswer)
		// No consumer: the tunnel is opened, verified and closed again.
		if err := newRunner(t, r, "DE", nil).Try(ctx, "wireguard"); err != nil {
			t.Fatalf("stage check: %v", err)
		}
	})

	t.Run("wrong country fails", func(t *testing.T) {
		r := newRig(t, traceAnswer)
		err := newRunner(t, r, "NL", nil).Try(ctx, "wireguard")
		if err == nil || !strings.Contains(err.Error(), "exit check failed") {
			t.Fatalf("a wrong exit country must fail: %v", err)
		}
	})

	t.Run("handover keeps the tunnel", func(t *testing.T) {
		r := newRig(t, traceAnswer)

		var handed Route
		if err := newRunner(t, r, "DE", func(got Route) { handed = got }).Try(ctx, "wireguard"); err != nil {
			t.Fatalf("handover: %v", err)
		}
		if handed.Session == nil || handed.Tunnel.Dial == nil {
			t.Fatal("the route was not handed over")
		}
		defer func() { _ = handed.Session.Close() }()

		if handed.Verdict.Verdict != endpoints.VerdictVerified {
			t.Fatalf("verdict = %+v", handed.Verdict)
		}

		// The tunnel that was handed over must still carry traffic.
		trace, err := handed.Tunnel.Fetch(ctx, "http://"+rigEdgeAddr+rigTracePath)
		if err != nil {
			t.Fatalf("fetch through the handed-over tunnel: %v", err)
		}
		if trace.Loc != "DE" {
			t.Fatalf("loc = %q after the handover", trace.Loc)
		}
	})
}

// TestTraceFailsFastOnSilentEndpoint: a dead endpoint must cost one handshake
// timeout, not the whole L1 budget.
func TestTraceFailsFastOnSilentEndpoint(t *testing.T) {
	r := newRig(t, traceAnswer)

	// A socket that is open but never answers: the packets are swallowed, which
	// is what a filtered network looks like (a closed port answers with ICMP).
	blackhole, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("blackhole: %v", err)
	}
	defer blackhole.Close()
	deadPort := blackhole.LocalAddr().(*net.UDPAddr).Port

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tracer := r.tracer()
	tracer.HandshakeTimeout = 700 * time.Millisecond

	dead := r.candidate()
	dead.Port = deadPort

	start := time.Now()
	_, err = tracer.Trace(ctx, dead)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("a silent endpoint must fail")
	}
	if !strings.Contains(err.Error(), "no handshake") {
		t.Fatalf("the error must name the missing handshake: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("a silent endpoint took %v; the handshake timeout did not apply", elapsed)
	}
}

// stubDial answers with a canned HTTP response, so parsing and status handling
// can be tested without any data path at all.
func stubDial(status string, body string) DialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_, _ = fmt.Fprintf(server,
				"HTTP/1.1 %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s",
				status, len(body), body)
		}()
		return client, nil
	}
}

func TestFetchParsesTrace(t *testing.T) {
	tunnel := Tunnel{Dial: stubDial("200 OK", traceAnswer)}

	trace, err := tunnel.Fetch(context.Background(), "http://example.invalid/cdn-cgi/trace")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if trace.Loc != "DE" || trace.Colo != "FRA" || trace.Warp != "on" {
		t.Fatalf("parsed %+v", trace)
	}
}

func TestFetchRejectsBadAnswers(t *testing.T) {
	cases := []struct {
		name   string
		status string
		body   string
		want   string
	}{
		{"captive portal", "200 OK", "<html><body>login to the WiFi</body></html>", "trace"},
		{"error status", "503 Service Unavailable", "upstream down", "503"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tunnel := Tunnel{Dial: stubDial(tc.status, tc.body)}
			_, err := tunnel.Fetch(context.Background(), "http://example.invalid/cdn-cgi/trace")
			if err == nil {
				t.Fatalf("%s must not be accepted as a trace answer", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}

	if _, err := (Tunnel{}).Fetch(context.Background(), ""); err == nil {
		t.Fatal("a tunnel without a dialer must fail")
	}
	if _, err := (Tunnel{Dial: stubDial("200 OK", traceAnswer)}).Fetch(context.Background(), "ftp://example.invalid/"); err == nil {
		t.Fatal("a non-HTTP verify url must be rejected")
	}
}
