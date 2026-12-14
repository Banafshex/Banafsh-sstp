package wireguard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
)

const (
	// DefaultVerifyURL is Cloudflare's own "who do you think I am" endpoint. The
	// configuration carries the same value; it lives here so that a Tracer built
	// without a configuration still checks something real.
	DefaultVerifyURL = "https://www.cloudflare.com/cdn-cgi/trace"
	// DefaultLocalAddr is the address WARP hands out inside the tunnel, and the
	// source every packet we send from the netstack carries.
	DefaultLocalAddr = "172.16.0.2"
	// DefaultDNS is the resolver used inside the tunnel. It is only reached for
	// the default verify URL, which is a name; the address itself never leaks.
	DefaultDNS = "1.1.1.1"
	// maxTraceBody caps the response body. A real trace answer is about 200
	// bytes and a captive portal answers with HTML: neither may stream megabytes
	// into a phone on a metered connection.
	maxTraceBody = 16 << 10
	// traceUserAgent identifies us politely; Cloudflare does not require it.
	traceUserAgent = "banafsh-warp/1 (+https://github.com/Banafshex/Banafsh-sstp)"
)

// DialFunc opens a connection inside the tunnel. It is netstack's DialContext
// for the host and an adapter over the VpnService socket on Android.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Tunnel is the local half of a data path: the device wireguard-go writes
// plaintext into, and a dialer that reads plaintext out of it.
//
// There is no Close here on purpose. The device is handed to the Session, and
// Device.Close releases it — the tun included. Closing the tun twice is not
// harmless: netstack closes its channels in Close, so a second call panics, and
// that panic would happen while a connection is being torn down.
type Tunnel struct {
	Device tun.Device
	Dial   DialFunc
}

// TunnelOpener builds a Tunnel around the inside addresses it is given.
//
// The netstack implementation is the only one in this build (it is what the
// host and CI use); Android supplies its own opener on top of the VpnService
// file descriptor, which is why this is a function and not a struct.
type TunnelOpener func(localAddrs []netip.Addr, dnsServers []netip.Addr, mtu int) (Tunnel, error)

// Fetch reads the verification URL through this tunnel and parses the answer.
//
// This is L1, and it is the only measurement allowed to turn an endpoint into a
// country claim. It deliberately speaks plain HTTP semantics whatever the
// transport: TLS is the tunnel's business, not the parser's.
func (t Tunnel) Fetch(ctx context.Context, rawURL string) (endpoints.Trace, error) {
	if t.Dial == nil {
		return endpoints.Trace{}, errors.New("wireguard: the tunnel has no dialer")
	}
	if rawURL == "" {
		rawURL = DefaultVerifyURL
	}

	target, err := url.Parse(rawURL)
	if err != nil {
		return endpoints.Trace{}, fmt.Errorf("wireguard: verify url %q: %w", rawURL, err)
	}
	if target.Scheme != "https" && target.Scheme != "http" {
		return endpoints.Trace{}, fmt.Errorf("wireguard: verify url %q must be http or https", rawURL)
	}

	transport := &http.Transport{
		// No proxy: the proxy variables of the host would send this request
		// around the tunnel, which is exactly the mistake the trace is meant to
		// catch (warp=off while the app believes it is connected).
		Proxy:               nil,
		DialContext:         t.Dial,
		DisableKeepAlives:   true,
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return endpoints.Trace{}, err
	}
	req.Header.Set("User-Agent", traceUserAgent)
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return endpoints.Trace{}, fmt.Errorf("wireguard: trace request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return endpoints.Trace{}, fmt.Errorf("wireguard: trace answered %s", resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTraceBody))
	if err != nil {
		return endpoints.Trace{}, fmt.Errorf("wireguard: reading the trace answer: %w", err)
	}
	return endpoints.ParseTrace(body)
}

// dialer is everything Tracer and Runner need to open one tunnel: the keys, the
// local half of the data path, and the socket underneath it.
type dialer struct {
	Params    Params
	Open      TunnelOpener
	Bind      conn.Bind
	Local     []netip.Addr
	DNS       []netip.Addr
	Now       func() time.Time
	Handshake time.Duration
}

// dial brings a tunnel up to one endpoint and waits for its handshake.
//
// The handshake is triggered by the data path itself, not by a separate probe:
// the caller writes its first packet (or the L1 poke below does), and the device
// starts the handshake because the peer's allowed_ip covers the destination.
func (d dialer) dial(ctx context.Context, cand endpoints.Candidate) (Tunnel, *Session, error) {
	if err := d.Params.Validate(); err != nil {
		return Tunnel{}, nil, err
	}
	if !cand.Valid() {
		return Tunnel{}, nil, errors.New("wireguard: endpoint is not dialable")
	}

	opener := d.Open
	if opener == nil {
		opener = netstackOpener
	}
	local := d.Local
	if len(local) == 0 {
		local = []netip.Addr{netip.MustParseAddr(DefaultLocalAddr)}
	}
	dns := d.DNS
	if len(dns) == 0 {
		dns = []netip.Addr{netip.MustParseAddr(DefaultDNS)}
	}

	tunnel, err := opener(local, dns, d.Params.mtu())
	if err != nil {
		return Tunnel{}, nil, err
	}

	session, err := newSession(tunnel.Device, d.Params, cand.AddrPort(), d.Bind, d.Now)
	if err != nil {
		// newSession closes the device it created, and that close releases the
		// tun as well. Closing it again here would panic in netstack, so the
		// error path stops at the device.
		return Tunnel{}, nil, err
	}

	return tunnel, session, nil
}

// handshakeTimeout is how long the dialer waits for the edge to answer.
func (d dialer) handshakeTimeout() time.Duration {
	if d.Handshake > 0 {
		return d.Handshake
	}
	return DefaultHandshakeTimeout
}
