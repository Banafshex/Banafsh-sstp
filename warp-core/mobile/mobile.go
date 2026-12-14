// Package mobile is the gomobile surface of warp-core: the only package the
// Android app links against.
//
// Everything here follows gomobile's rules — exported methods with primitive
// arguments, results as JSON strings, no interfaces except the ones the Kotlin
// side implements. Keeping the surface this small is deliberate: it is the part
// that must stay stable while the internals change, and it is the part that
// cannot be unit-tested on a phone.
//
// The split between this package and the Kotlin side is the same split the
// roadmap describes:
//
//	register, rank endpoints, judge trace   → here (pure Go, testable on the host)
//	TUN device, VpnService, routing, DNS    → Kotlin (only Android can do it)
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/route/wireguard"
)

// Version is the binding version. The app logs it, so a stale AAR inside an APK
// is visible in one line instead of a mysterious behaviour difference.
func Version() string { return "1" }

// Controller owns the identity, the configuration and the endpoint ranking of
// one device. One instance per process is enough; the methods are safe to call
// from different threads (gomobile calls arrive on their own goroutines).
type Controller struct {
	mu      sync.Mutex
	dataDir string
	country string
	verify  bool
	cfg     *config.File
}

// New prepares a controller over dataDir, where identity.json and device.json
// live. It never touches the network.
func New(dataDir string) (*Controller, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("warp: a data directory is required")
	}

	cfg := config.Default()
	if err := cfg.Finish(); err != nil {
		return nil, fmt.Errorf("warp: default configuration is invalid: %w", err)
	}

	return &Controller{
		dataDir: dataDir,
		country: endpoints.CountryAuto,
		verify:  true,
		cfg:     cfg,
	}, nil
}

// Registered reports whether a device is stored already.
func (c *Controller) Registered() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return register.DeviceExists(c.dataDir) && identity.Exists(c.dataDir)
}

// Register asks the API for a device and stores it. With force it replaces an
// existing one, which is the "register again" button of the UI.
//
// The returned JSON is the same shape as Status(), so the caller always has the
// current state without a second call.
func (c *Controller) Register(force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := os.MkdirAll(c.dataDir, 0o700); err != nil {
		return "", fmt.Errorf("warp: creating the data directory: %w", err)
	}
	if !force && c.registeredLocked() {
		return c.statusLocked()
	}

	if force {
		_ = register.RemoveDevice(c.dataDir)
		_ = identity.Remove(c.dataDir)
	}

	id, err := c.identityLocked()
	if err != nil {
		return "", err
	}

	client := register.New(register.Options{
		BaseURL:       c.cfg.Warp.Registration.APIBase,
		Versions:      c.cfg.Warp.Registration.APIVersions,
		UserAgent:     c.cfg.Warp.Registration.UserAgent,
		ClientVersion: c.cfg.Warp.Registration.ClientVersion,
		DeviceModel:   c.cfg.Warp.Registration.DeviceModel,
		Locale:        c.cfg.Warp.Registration.Locale,
		Timeout:       time.Duration(c.cfg.Warp.Registration.TimeoutMs) * time.Millisecond,
	})

	timeout := time.Duration(c.cfg.Warp.Registration.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	device, err := client.Register(ctx, id)
	if err != nil {
		return "", err
	}
	if err := identity.Save(c.dataDir, id); err != nil {
		return "", err
	}
	if err := register.SaveDevice(c.dataDir, device); err != nil {
		return "", err
	}

	return c.statusLocked()
}

// SetCountry stores the wanted exit country ("auto" accepts any).
func (c *Controller) SetCountry(code string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || code == "AUTO" {
		c.country = endpoints.CountryAuto
		return
	}
	if normalized := endpoints.NormalizeCountry(code); normalized != "" {
		c.country = normalized
	}
}

// Country is the wanted exit country currently stored.
func (c *Controller) Country() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.country
}

// SetVerify switches the trace check on or off. It is on by default: without it
// the app must not show a country.
func (c *Controller) SetVerify(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.verify = on
}

// Status is the JSON summary the UI polls: registration state, keys, the wanted
// country and whether a tunnel is open.
func (c *Controller) Status() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	out, err := c.statusLocked()
	if err != nil {
		return `{"error":` + quote(err.Error()) + `}`
	}
	return out
}

// PublicKey is our Curve25519 key in base64, or "" before registration.
func (c *Controller) PublicKey() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	id, err := identity.Load(c.dataDir)
	if err != nil {
		return ""
	}
	return id.PublicKey
}

// ProbeDirectory ranks the endpoints of a warp_endpoints.json the app downloaded
// (the app owns the mirrors; the core only parses and measures).
//
// limit <= 0 means "the configuration default".
func (c *Controller) ProbeDirectory(directoryJSON []byte, limit int) (string, error) {
	if len(directoryJSON) == 0 {
		return "", errors.New("warp: no endpoint directory")
	}
	dir, err := endpoints.ParseDirectory(directoryJSON)
	if err != nil {
		return "", err
	}

	c.mu.Lock()
	picker := &endpoints.Selector{
		Directory: dir,
		Ports:     c.cfg.Endpoints.Ports,
		Max:       c.limitLocked(limit),
		Manual:    c.cfg.Endpoints.Manual,
	}
	country := c.country
	c.mu.Unlock()

	return c.probe(picker, country)
}

// ProbeSeed ranks the built-in seed pools. It exists so that the first run of a
// device that could not download a directory still finds an edge.
func (c *Controller) ProbeSeed(limit int) (string, error) {
	c.mu.Lock()
	ports := c.cfg.Endpoints.Ports
	max := c.limitLocked(limit)
	manual := c.cfg.Endpoints.Manual
	country := c.country
	c.mu.Unlock()

	seed, err := endpoints.SeedCandidates(endpoints.DefaultSeedPools(), ports, 8, max)
	if err != nil {
		return "", err
	}

	return c.probe(&endpoints.Selector{Cached: seed, Ports: ports, Max: max, Manual: manual}, country)
}

// CheckEndpoint runs the L1 check on one endpoint: a real tunnel, then
// cdn-cgi/trace inside it. The JSON answer carries the trace fields and the
// verdict, which is exactly what the UI needs to show (or refuse to show) a flag.
//
// This is the host path. On Android the tunnel is the VpnService's TUN, so the
// app fetches the trace itself and calls JudgeTrace instead.
func (c *Controller) CheckEndpoint(endpoint string) (string, error) {
	c.mu.Lock()
	if !c.verify {
		c.mu.Unlock()
		return "", errors.New("warp: verification is switched off")
	}
	params, err := c.paramsLocked()
	verifyURL := c.cfg.Endpoints.VerifyURL
	country := c.country
	c.mu.Unlock()
	if err != nil {
		return "", err
	}

	cand, err := parseEndpoint(endpoint)
	if err != nil {
		return "", err
	}

	tracer := &wireguard.Tracer{Params: params, VerifyURL: verifyURL}
	ctx, cancel := context.WithTimeout(context.Background(), wireguard.DefaultL1Timeout)
	defer cancel()

	trace, err := tracer.Trace(ctx, cand)
	if err != nil {
		return "", err
	}

	out := struct {
		OK      bool                    `json:"ok"`
		Loc     string                  `json:"loc,omitempty"`
		Colo    string                  `json:"colo,omitempty"`
		Warp    string                  `json:"warp,omitempty"`
		IP      string                  `json:"ip,omitempty"`
		Verdict endpoints.Verification `json:"verdict"`
	}{
		Loc:     trace.Loc,
		Colo:    trace.Colo,
		Warp:    trace.Warp,
		IP:      trace.IP,
		Verdict: endpoints.Judge(country, trace),
	}
	out.OK = out.Verdict.OK()

	return marshal(out)
}

// Protector is the VpnService half of socket protection, implemented by the
// Kotlin side as VpnService.protect(fd).
//
// It exists because the tunnel must stay out of itself: the VpnService routes
// 0.0.0.0/0 into the TUN, so the WireGuard socket has to be exempt or every
// handshake packet would be encapsulated inside the tunnel it is opening.
type Protector interface {
	// Protect reports whether the descriptor is now exempt from the VPN.
	Protect(fd int32) bool
}

// Session is one tunnel that is up over a TUN descriptor the app established.
//
// The app owns the Android side of it (VpnService, routes, DNS, the foreground
// notification); this owns the wireguard-go device, which is the part that has
// to be Go.
type Session struct {
	session  *wireguard.Session
	endpoint string
	started  time.Time
	stop     chan struct{}

	mu     sync.Mutex
	closed bool
}

// Connect attaches a wireguard-go device to an established TUN descriptor and
// points it at one WARP endpoint.
//
// fd is a detached Android TUN descriptor: ownership passes to Go here, and the
// device closes it when the session is closed. endpoint is "ip:port" chosen for
// the wanted country; protect may be nil, in which case the caller has excluded
// the app from its own VPN instead.
//
// It returns as soon as the device is up: the handshake starts with the first
// packet and is reported by Status, because an edge that does not answer after
// connecting is still a connection the user can see and stop.
func (c *Controller) Connect(fd int32, endpoint string, protect Protector) (*Session, error) {
	c.mu.Lock()
	params, err := c.paramsLocked()
	c.mu.Unlock()
	if err != nil {
		// The descriptor was detached before this call, so nobody else can
		// close it: a leaked tun keeps the interface alive after the app stops.
		if file := os.NewFile(uintptr(fd), "warp-tun"); file != nil {
			_ = file.Close()
		}
		return nil, err
	}

	cand, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}

	dev, err := wireguard.OpenTunnelDevice(int(fd))
	if err != nil {
		return nil, err
	}

	// A nil bind means the kernel's own UDP sockets, wrapped by the same
	// handshake watcher the probes use.
	live, err := wireguard.NewSessionOnDevice(dev, params, cand.AddrPort(), nil)
	if err != nil {
		// newSession closes the device on its error paths, and that close owns
		// the tun as well: closing it here would close the descriptor twice.
		return nil, err
	}

	s := &Session{
		session:  live,
		endpoint: cand.AddrPort().String(),
		started:  time.Now(),
		stop:     make(chan struct{}),
	}
	if protect != nil {
		go s.keepProtected(protect)
	}
	return s, nil
}

// Status is the JSON the app polls: whether the edge confirmed the tunnel, for
// how long, and how much crossed it.
func (s *Session) Status() string {
	now := time.Now()
	stats := s.session.Stats()

	var handshakeAge int64
	if !stats.HandshakeAt.IsZero() {
		handshakeAge = now.Sub(stats.HandshakeAt).Milliseconds()
		if handshakeAge < 0 {
			handshakeAge = 0
		}
	}

	out := struct {
		Connected      bool   `json:"connected"`
		Endpoint       string `json:"endpoint,omitempty"`
		UptimeMs       int64  `json:"uptime_ms"`
		HandshakeAgeMs int64  `json:"handshake_age_ms,omitempty"`
		RxBytes        int64  `json:"rx_bytes"`
		TxBytes        int64  `json:"tx_bytes"`
	}{
		Connected:      stats.Up,
		Endpoint:       s.endpoint,
		UptimeMs:       now.Sub(s.started).Milliseconds(),
		HandshakeAgeMs: handshakeAge,
		RxBytes:        stats.RxBytes,
		TxBytes:        stats.TxBytes,
	}

	encoded, err := marshal(out)
	if err != nil {
		return `{"connected":false}`
	}
	return encoded
}

// Close takes the tunnel down. The TUN descriptor goes with it, so the app must
// have detached it and closed its own VpnService interface afterwards.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.stop)
	s.mu.Unlock()

	return s.session.Close()
}

// keepProtected re-applies socket protection while the tunnel lives.
//
// The first sockets appear during device.Up, so the first second is polled
// quickly; afterwards only a roaming event opens new ones. A missed socket is
// not fatal — the tunnel keeps retrying — but until it is exempt its packets
// loop back into the TUN, so the sooner the better.
func (s *Session) keepProtected(protect Protector) {
	delay := 50 * time.Millisecond
	for {
		s.session.ProtectSockets(func(fd int32) bool { return protect.Protect(fd) })

		select {
		case <-s.stop:
			return
		case <-time.After(delay):
		}
		if delay < 5*time.Second {
			delay *= 2
		}
	}
}

// ProbeEndpoint runs one real WireGuard handshake against "ip:port" and answers
// {ok, rtt_ms, error}.
//
// The server list needs this for WARP: those endpoints only speak UDP WireGuard,
// so a TCP connect to the same port always fails and would report every edge as
// dead. One handshake is exactly the question the user is asking ("will this
// edge answer me?"), and the answer is also the first thing to look at when
// nothing connects at all.
func (c *Controller) ProbeEndpoint(endpoint string) string {
	c.mu.Lock()
	params, err := c.paramsLocked()
	timeoutMs := c.cfg.Endpoints.Probe.TimeoutMs
	c.mu.Unlock()

	out := struct {
		OK    bool   `json:"ok"`
		RTTms int64  `json:"rtt_ms,omitempty"`
		Error string `json:"error,omitempty"`
	}{}
	render := func() string {
		encoded, merr := marshal(out)
		if merr != nil {
			return `{"ok":false}`
		}
		return encoded
	}

	if err != nil {
		out.Error = err.Error()
		return render()
	}

	cand, err := parseEndpoint(endpoint)
	if err != nil {
		out.Error = err.Error()
		return render()
	}

	if timeoutMs <= 0 {
		timeoutMs = 2000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	rtt, err := (&wireguard.Prober{Params: params}).Handshake(ctx, cand)
	if err != nil {
		out.Error = err.Error()
		return render()
	}

	out.OK = true
	out.RTTms = rtt.Milliseconds()
	if out.RTTms == 0 {
		out.RTTms = 1
	}
	return render()
}

// JudgeTrace parses a cdn-cgi/trace body the app fetched through the VPN and
// compares it with the wanted country. It is the Android way of answering "may
// I show this flag?" without a second tunnel.
func JudgeTrace(body string, want string) string {
	trace, err := endpoints.ParseTrace([]byte(body))
	if err != nil {
		verdict := endpoints.Verification{Verdict: endpoints.VerdictUnknown, Want: want, Reason: err.Error()}
		out, _ := marshal(struct {
			Loc     string                 `json:"loc,omitempty"`
			Colo    string                 `json:"colo,omitempty"`
			Warp    string                 `json:"warp,omitempty"`
			IP      string                 `json:"ip,omitempty"`
			Verdict endpoints.Verification `json:"verdict"`
		}{Verdict: verdict})
		return out
	}

	out, _ := marshal(struct {
		Loc     string                 `json:"loc,omitempty"`
		Colo    string                 `json:"colo,omitempty"`
		Warp    string                 `json:"warp,omitempty"`
		IP      string                 `json:"ip,omitempty"`
		Verdict endpoints.Verification `json:"verdict"`
	}{
		Loc:     trace.Loc,
		Colo:    trace.Colo,
		Warp:    trace.Warp,
		IP:      trace.IP,
		Verdict: endpoints.Judge(want, trace),
	})
	return out
}

// ---- internals -------------------------------------------------------------------------------------

func (c *Controller) probe(picker *endpoints.Selector, country string) (string, error) {
	params, err := c.paramsLocked()
	if err != nil {
		return "", err
	}

	cands, err := picker.Candidates(country)
	if err != nil {
		return "", err
	}
	if len(cands) == 0 {
		return "", errors.New("warp: no endpoint to probe")
	}

	c.mu.Lock()
	concurrency := c.cfg.Endpoints.Probe.Concurrency
	timeoutMs := c.cfg.Endpoints.Probe.TimeoutMs
	c.mu.Unlock()

	prober := &endpoints.Prober{
		Handshaker:  &wireguard.Prober{Params: params},
		Concurrency: concurrency,
		Timeout:     time.Duration(timeoutMs) * time.Millisecond,
	}

	alive, _ := prober.ProbeAll(context.Background(), cands)
	sort.SliceStable(alive, func(i, j int) bool { return alive[i].RTT < alive[j].RTT })

	type row struct {
		Key     string `json:"key"`
		IP      string `json:"ip"`
		Port    int    `json:"port"`
		Country string `json:"country,omitempty"`
		Loc     string `json:"loc,omitempty"`
		Colo    string `json:"colo,omitempty"`
		RTTms   int64  `json:"rtt_ms"`
		Score   float64 `json:"score,omitempty"`
	}

	rows := make([]row, 0, len(alive))
	for _, cand := range alive {
		rows = append(rows, row{
			Key:     cand.Key(),
			IP:      cand.IP.String(),
			Port:    cand.Port,
			Country: cand.ClaimedCountry(),
			Loc:     cand.Loc,
			Colo:    cand.Colo,
			RTTms:   cand.RTT.Milliseconds(),
			Score:   cand.Score,
		})
	}

	return marshal(struct {
		Probed int   `json:"probed"`
		Alive  []row `json:"alive"`
	}{Probed: len(cands), Alive: rows})
}

func (c *Controller) registeredLocked() bool {
	return register.DeviceExists(c.dataDir) && identity.Exists(c.dataDir)
}

func (c *Controller) identityLocked() (*identity.Identity, error) {
	if identity.Exists(c.dataDir) {
		return identity.Load(c.dataDir)
	}
	return identity.New()
}

func (c *Controller) limitLocked(limit int) int {
	if limit > 0 {
		return limit
	}
	if c.cfg.Endpoints.Probe.Concurrency > 0 {
		return c.cfg.Endpoints.Probe.Concurrency * 4
	}
	return 32
}

// paramsLocked builds the tunnel keys from the stored identity and device.
//
// Without a registration it falls back to Cloudflare's public edge key: the WARP
// mesh answers any client key pair, so a filtered network that cannot reach the
// registration API still gets working tunnels. The identity is created and saved
// here in that case, because a connection must not depend on Register()
// succeeding first.
func (c *Controller) paramsLocked() (wireguard.Params, error) {
	id, err := c.identityLocked()
	if err != nil {
		return wireguard.Params{}, fmt.Errorf("warp: creating an identity: %w", err)
	}
	if !identity.Exists(c.dataDir) {
		if err := identity.Save(c.dataDir, id); err != nil {
			return wireguard.Params{}, fmt.Errorf("warp: storing the identity: %w", err)
		}
	}

	peerKey := wireguard.DefaultPeerPublicKey
	if device, err := register.LoadDevice(c.dataDir); err == nil && device.PeerPublicKey != "" {
		peerKey = device.PeerPublicKey
	}

	return wireguard.Params{
		PrivateKey:    id.PrivateKey,
		PeerPublicKey: peerKey,
		MTU:           c.cfg.Warp.WG.MTU,
		KeepaliveS:    c.cfg.Warp.WG.KeepaliveS,
	}, nil
}

// statusLocked renders the summary. It never fails on missing files: an
// unregistered device is a state, not an error.
func (c *Controller) statusLocked() (string, error) {
	type status struct {
		Binding    string `json:"binding"`
		Registered bool   `json:"registered"`
		PublicKey  string `json:"public_key,omitempty"`
		DeviceID   string `json:"device_id,omitempty"`
		Endpoint   string `json:"endpoint,omitempty"`
		Country    string `json:"country"`
		Verify     bool   `json:"verify"`
	}
	s := status{Binding: Version(), Registered: c.registeredLocked(), Country: c.country, Verify: c.verify}

	if id, err := identity.Load(c.dataDir); err == nil {
		s.PublicKey = id.PublicKey
	}
	if device, err := register.LoadDevice(c.dataDir); err == nil {
		s.DeviceID = device.ID
		s.Endpoint = device.Endpoint
	}

	return marshal(s)
}

func parseEndpoint(raw string) (endpoints.Candidate, error) {
	raw = strings.TrimSpace(raw)
	addrPort, err := netip.ParseAddrPort(raw)
	if err != nil {
		host, portText, ok := strings.Cut(raw, ":")
		if !ok {
			return endpoints.Candidate{}, fmt.Errorf("warp: %q is not ip:port", raw)
		}
		port, perr := strconv.Atoi(portText)
		if perr != nil {
			return endpoints.Candidate{}, fmt.Errorf("warp: %q has no valid port", raw)
		}
		addr, aerr := netip.ParseAddr(host)
		if aerr != nil {
			return endpoints.Candidate{}, fmt.Errorf("warp: %q is not an IP address", raw)
		}
		addrPort = netip.AddrPortFrom(addr, uint16(port))
	}

	return endpoints.Candidate{
		IP:    addrPort.Addr(),
		Port:  int(addrPort.Port()),
		Proto: endpoints.ProtoWireGuard,
	}, nil
}

func marshal(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("warp: encoding the answer: %w", err)
	}
	return string(data), nil
}

func quote(s string) string {
	data, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(data)
}
