// Package endpoints answers one question honestly: which Cloudflare edge does
// the tunnel talk to, and can we call it "<country>"?
//
// Three layers, each testable on its own:
//
//	directory — the claim  (warp_endpoints.json, mirrored and cached)
//	probe     — liveness   (a real WireGuard handshake, about one RTT)
//	trace     — the truth  (cdn-cgi/trace inside the tunnel: loc / colo / warp)
//
// A claim and a measurement are never mixed: Country comes from the directory,
// Loc/Colo/VerifiedAt come from the tunnel itself. The UI may only show a
// country once Loc has been confirmed by trace; before that the honest label is
// "unknown".
//
// This package never opens a socket. Handshaker and Tracer are interfaces, so
// the whole selection logic is covered by unit tests with no network at all;
// internal/route/* satisfies them on a device.
package endpoints

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Proto is the transport an endpoint speaks.
type Proto string

const (
	// ProtoWireGuard is plain WireGuard over UDP (2408, then 500/1701/4500).
	ProtoWireGuard Proto = "wireguard"
	// ProtoMasque is CONNECT-IP: QUIC/HTTP3 on UDP 443, or HTTP/2 on TCP 443.
	ProtoMasque Proto = "masque"
)

const (
	// DefaultPort is the WARP WireGuard port used when an entry leaves it at 0.
	DefaultPort = 2408
	// DefaultMasquePort is the port Cloudflare's own MASQUE client uses.
	DefaultMasquePort = 443
)

// Candidate is one endpoint we may try, with everything we know about it.
type Candidate struct {
	IP         netip.Addr    `json:"ip"`
	Port       int           `json:"port"`
	Proto      Proto         `json:"proto,omitempty"`
	Country    string        `json:"country,omitempty"`    // directory claim
	Loc        string        `json:"loc,omitempty"`       // cdn-cgi/trace: what sites see
	Colo       string        `json:"colo,omitempty"`      // cdn-cgi/trace: which edge
	RTT        time.Duration `json:"rtt_ns,omitempty"`    // last handshake
	Loss       float64       `json:"loss,omitempty"`      // 0..1
	Score      float64       `json:"score,omitempty"`     // 0..1, see Score
	VerifiedAt time.Time     `json:"verified_at,omitempty"`
	Source     string        `json:"source,omitempty"` // directory | country_index | seed_pool | manual | cache
}

// AddrPort is the socket address to dial.
func (c Candidate) AddrPort() netip.AddrPort {
	return netip.AddrPortFrom(c.IP, uint16(c.Port))
}

// Key identifies the endpoint in caches, cooldowns and logs. The proto is part
// of the key on purpose: 162.159.193.5:443 over QUIC and the same address over
// TCP are two different things to fail against.
func (c Candidate) Key() string {
	proto := c.Proto
	if proto == "" {
		proto = ProtoWireGuard
	}
	return c.AddrPort().String() + "/" + string(proto)
}

// Valid reports whether the endpoint can be dialed at all.
func (c Candidate) Valid() bool {
	return c.IP.IsValid() && c.Port > 0 && c.Port <= 65535
}

// Verified reports whether the exit country was confirmed by trace.
func (c Candidate) Verified() bool {
	return !c.VerifiedAt.IsZero()
}

// ClaimedCountry is the directory's claim. It is not evidence.
func (c Candidate) ClaimedCountry() string { return c.Country }

// ConfirmedCountry is the country trace actually reported, or "" when the
// endpoint has never been verified. Nothing else may be shown as a country.
func (c Candidate) ConfirmedCountry() string {
	if c.Verified() {
		return c.Loc
	}
	return ""
}

// String is for logs: "162.159.193.5:2408/wireguard".
func (c Candidate) String() string { return c.Key() }

// WithPort returns a copy on another port; the claim travels with it, because
// the fallback ports are the same edge.
func (c Candidate) WithPort(port int) Candidate {
	c.Port = port
	return c
}

// DefaultPortFor is the port to assume when a source leaves it at zero.
func DefaultPortFor(proto Proto) int {
	if proto == ProtoMasque {
		return DefaultMasquePort
	}
	return DefaultPort
}

// ParseEndpoint reads "1.2.3.4:2408", "[2606:4700::1]:2408" or a bare IP.
//
// Host names are rejected on purpose: country selection must survive poisoned
// DNS (test plan I6), so an endpoint is always a raw address. A missing port
// falls back to the transport's default, which is what the registration API
// does with "port": 0.
func ParseEndpoint(raw string, proto Proto) (Candidate, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Candidate{}, errors.New("endpoints: empty endpoint")
	}
	if proto == "" {
		proto = ProtoWireGuard
	}
	if proto != ProtoWireGuard && proto != ProtoMasque {
		return Candidate{}, fmt.Errorf("endpoints: unknown proto %q", string(proto))
	}

	c := Candidate{Proto: proto}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		c.IP, c.Port = ap.Addr(), int(ap.Port())
	} else if addr, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		c.IP = addr
	} else {
		return Candidate{}, fmt.Errorf("endpoints: %q is not an IP address; an endpoint must be a raw IP, not a host name", raw)
	}

	c.IP = c.IP.Unmap()
	if !c.IP.IsValid() {
		return Candidate{}, fmt.Errorf("endpoints: %q is not a usable address", raw)
	}
	if c.Port == 0 {
		c.Port = DefaultPortFor(proto)
	}
	if c.Port < 1 || c.Port > 65535 {
		return Candidate{}, fmt.Errorf("endpoints: port %d is out of range", c.Port)
	}
	return c, nil
}

// NormalizeCountry upper-cases an ISO-3166 alpha-2 code and rejects anything
// else, so a typo in a directory cannot become a country label.
func NormalizeCountry(code string) string {
	up := strings.ToUpper(strings.TrimSpace(code))
	if len(up) != 2 {
		return ""
	}
	for i := 0; i < len(up); i++ {
		if up[i] < 'A' || up[i] > 'Z' {
			return ""
		}
	}
	return up
}

func clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}

// prefer returns the better of two records of the same endpoint. Verification
// wins over everything, then measured data over claims; duplicates must never
// throw away a confirmed country.
func prefer(a, b Candidate) Candidate {
	var win, lose Candidate
	switch {
	case b.VerifiedAt.After(a.VerifiedAt):
		win, lose = b, a
	case a.VerifiedAt.After(b.VerifiedAt):
		win, lose = a, b
	default:
		win, lose = a, b
	}
	// Fill in what only one of them knows.
	if win.Loc == "" {
		win.Loc = lose.Loc
	}
	if win.Colo == "" {
		win.Colo = lose.Colo
	}
	if win.Country == "" {
		win.Country = lose.Country
	}
	if win.RTT == 0 {
		win.RTT = lose.RTT
	}
	if win.Source == "" {
		win.Source = lose.Source
	}
	return win
}
