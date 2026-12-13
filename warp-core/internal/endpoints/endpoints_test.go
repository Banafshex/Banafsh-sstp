package endpoints

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func mustAddr(t *testing.T, s string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatalf("bad test address %q: %v", s, err)
	}
	return a
}

func TestParseEndpoint(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		proto   Proto
		wantIP  string
		wantPtr int
		wantErr bool
	}{
		{name: "ip and port", raw: "162.159.193.5:2408", wantIP: "162.159.193.5", wantPtr: 2408},
		{name: "bare ipv4", raw: "162.159.193.5", wantIP: "162.159.193.5", wantPtr: DefaultPort},
		{name: "ipv6 with port", raw: "[2606:4700:100::a29f:c005]:2408", wantIP: "2606:4700:100::a29f:c005", wantPtr: 2408},
		{name: "bare ipv6", raw: "2606:4700:100::1", wantIP: "2606:4700:100::1", wantPtr: DefaultPort},
		{name: "masque default port", raw: "162.159.198.7", proto: ProtoMasque, wantIP: "162.159.198.7", wantPtr: DefaultMasquePort},
		{name: "v4 mapped in v6", raw: "[::ffff:162.159.193.5]:2408", wantIP: "162.159.193.5", wantPtr: 2408},
		{name: "hostname is refused", raw: "engage.cloudflareclient.com:2408", wantErr: true},
		{name: "empty", raw: "  ", wantErr: true},
		{name: "unknown proto", raw: "162.159.193.5:2408", proto: Proto("sstp"), wantErr: true},
		{name: "port out of range", raw: "162.159.193.5:70000", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseEndpoint(tc.raw, tc.proto)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", c)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := c.IP.String(); got != tc.wantIP {
				t.Fatalf("ip = %s, want %s", got, tc.wantIP)
			}
			if c.Port != tc.wantPtr {
				t.Fatalf("port = %d, want %d", c.Port, tc.wantPtr)
			}
			if !c.Valid() {
				t.Fatalf("candidate should be valid: %+v", c)
			}
		})
	}
}

func TestCandidateKeyAndCountry(t *testing.T) {
	c := Candidate{IP: mustAddr(t, "162.159.193.5"), Port: 2408, Proto: ProtoWireGuard}
	if got, want := c.Key(), "162.159.193.5:2408/wireguard"; got != want {
		t.Fatalf("key = %q, want %q", got, want)
	}

	// The same address over another transport is a different endpoint.
	q := c.WithPort(443)
	q.Proto = ProtoMasque
	if c.Key() == q.Key() {
		t.Fatal("proto must be part of the key")
	}

	// A claim is not a confirmation.
	c.Country = "DE"
	if got := c.ConfirmedCountry(); got != "" {
		t.Fatalf("unverified candidate must not confirm a country, got %q", got)
	}
	c.Loc = "NL"
	c.VerifiedAt = time.Unix(1700000000, 0)
	if got := c.ConfirmedCountry(); got != "NL" {
		t.Fatalf("confirmed country = %q, want NL", got)
	}
	if got := c.ClaimedCountry(); got != "DE" {
		t.Fatalf("claim = %q, want DE", got)
	}
}

func TestNormalizeCountry(t *testing.T) {
	cases := map[string]string{
		"de": "DE", " DE ": "DE", "USA": "", "": "", "1A": "", "د": "",
	}
	for in, want := range cases {
		if got := NormalizeCountry(in); got != want {
			t.Fatalf("NormalizeCountry(%q) = %q, want %q", in, got, want)
		}
	}
}

const traceBody = `fl=123abc
h=www.cloudflare.com
ip=203.0.113.9
ts=1700000000.123
visit_scheme=https
uag=Mozilla/5.0 (Android 14)
colo=FRA
sliver=010-tier1
http=http/2
loc=DE
tls=TLSv1.3
sni=plaintext
warp=on
gateway=off
rbi=off
kex=X25519
`

func TestParseTrace(t *testing.T) {
	tr, err := ParseTrace([]byte("\xEF\xBB\xBF" + traceBody + "\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tr.Loc != "DE" || tr.Colo != "FRA" || tr.Warp != "on" || tr.IP != "203.0.113.9" {
		t.Fatalf("unexpected trace: %+v", tr)
	}
	if got := tr.Field("http"); got != "http/2" {
		t.Fatalf("Field(http) = %q", got)
	}
}

func TestParseTraceRejectsGarbage(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"html portal":   "<html><body>login required</body></html>",
		"no loc":        "ip=1.2.3.4\ncolo=FRA\nwarp=on\n",
		"loc not a cc":  "ip=1.2.3.4\ncolo=FRA\nloc=Germany\nwarp=on\n",
		"too few lines": "ip=1.2.3.4\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if tr, err := ParseTrace([]byte(body)); err == nil {
				t.Fatalf("expected an error, got %+v", tr)
			}
		})
	}
}

func TestJudge(t *testing.T) {
	on := Trace{Loc: "DE", Colo: "FRA", Warp: "on"}

	if v := Judge("DE", on); !v.OK() || v.Verdict != VerdictVerified {
		t.Fatalf("matching country should verify: %+v", v)
	}
	if v := Judge(CountryAuto, on); !v.OK() {
		t.Fatalf("auto should accept any loc: %+v", v)
	}
	if v := Judge("", on); !v.OK() {
		t.Fatalf("empty want should behave like auto: %+v", v)
	}

	v := Judge("NL", on)
	if v.Verdict != VerdictMismatch || v.Got != "DE" || !strings.Contains(v.Reason, "NL") {
		t.Fatalf("mismatch not reported honestly: %+v", v)
	}

	off := Trace{Loc: "DE", Colo: "FRA", Warp: "off"}
	if v := Judge(CountryAuto, off); v.Verdict	!= VerdictWarpOff {
		t.Fatalf("warp=off must fail even for auto: %+v", v)
	}
	if v := Judge(CountryAuto, Trace{Loc: "DE", Warp: ""}); v.Verdict != VerdictWarpOff {
		t.Fatalf("a missing warp field must not count as on: %+v", v)
	}

	xx := Trace{Loc: "XX", Warp: "on"}
	if v := Judge("DE", xx); v.Verdict != VerdictMismatch {
		t.Fatalf("loc=XX must be a mismatch, not a country: %+v", v)
	}
	if v := Judge("not-a-code", on); v.Verdict != VerdictUnknown {
		t.Fatalf("a bad want must not verify: %+v", v)
	}
}

type fakeTracer struct {
	body string
	err  error
}

func (f fakeTracer) Trace(ctx context.Context, c Candidate) (Trace, error) {
	if f.err != nil {
		return Trace{}, f.err
	}
	return ParseTrace([]byte(f.body))
}

func TestVerify(t *testing.T) {
	now := time.Unix(1700000000, 0)
	c := Candidate{IP: mustAddr(t, "162.159.193.5"), Port: 2408, Proto: ProtoWireGuard, Country: "DE"}

	got, v, err := Verify(context.Background(), fakeTracer{body: traceBody}, c.WithPort(2408), "DE", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.OK() || got.Loc != "DE" || got.Colo != "FRA" || !got.VerifiedAt.Equal(now) {
		t.Fatalf("verified candidate looks wrong: %+v / %+v", got, v)
	}

	// A mismatch keeps the facts (loc/colo) but never claims a country.
	got, v, err = Verify(context.Background(), fakeTracer{body: traceBody}, c, "NL", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.OK() || !got.VerifiedAt.IsZero() || got.Loc != "DE" {
		t.Fatalf("mismatch must not verify: %+v / %+v", got, v)
	}

	// A transport failure leaves the candidate unknown, not "failed".
	boom := errors.New("handshake timeout")
	got, v, err = Verify(context.Background(), fakeTracer{err: boom}, c, "DE", now)
	if !errors.Is(err, boom) || v.Verdict != VerdictUnknown || !got.VerifiedAt.IsZero() {
		t.Fatalf("error path wrong: %+v / %+v / %v", got, v, err)
	}
}

func TestScoreAndRank(t *testing.T) {
	now := time.Unix(1700000000, 0)
	fresh := Candidate{IP: mustAddr(t, "162.159.193.1"), Port: 2408, Proto: ProtoWireGuard, RTT: 40 * time.Millisecond, VerifiedAt: now.Add(-time.Minute)}
	stale := Candidate{IP: mustAddr(t, "162.159.193.2"), Port: 2408, Proto: ProtoWireGuard, RTT: 40 * time.Millisecond, VerifiedAt: now.Add(-72 * time.Hour)}
	slow := Candidate{IP: mustAddr(t, "162.159.193.3"), Port: 2408, Proto: ProtoWireGuard, RTT: 900 * time.Millisecond}
	unknown := Candidate{IP: mustAddr(t, "162.159.193.4"), Port: 2408, Proto: ProtoWireGuard}

	list := []Candidate{slow, unknown, stale, fresh}
	Rank(list, now)

	if got := list[0].Key(); got != fresh.Key() {
		t.Fatalf("fresh verified endpoint should rank first, got %s", got)
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Score < list[i].Score {
			t.Fatalf("ranking is not sorted: %+v", list)
		}
	}
	for _, c := range list {
		if c.Score < 0 || c.Score > 1 {
			t.Fatalf("score out of range: %v", c.Score)
		}
	}

	// Deterministic: same input, same order.
	again := []Candidate{slow, unknown, stale, fresh}
	Rank(again, now)
	for i := range list {
		if list[i].Key() != again[i].Key() {
			t.Fatalf("ranking is not deterministic at %d", i)
		}
	}
}

func TestPreferKeepsVerification(t *testing.T) {
	now := time.Unix(1700000000, 0)
	claim := Candidate{IP: mustAddr(t, "162.159.193.5"), Port: 2408, Proto: ProtoWireGuard, Country: "DE", Source: "directory"}
	verified := Candidate{IP: mustAddr(t, "162.159.193.5"), Port: 2408, Proto: ProtoWireGuard, Country: "DE", Loc: "DE", Colo: "FRA", RTT: 50 * time.Millisecond, VerifiedAt: now}

	got := prefer(claim, verified)
	if !got.Verified() || got.Colo != "FRA" || got.RTT != 50*time.Millisecond {
		t.Fatalf("verification must win: %+v", got)
	}

	// The other direction must not lose it either.
	got = prefer(verified, claim)
	if !got.Verified() || got.Colo != "FRA" {
		t.Fatalf("prefer is not symmetric in what it keeps: %+v", got)
	}
}

func TestCountryAutoMatchesConfig(t *testing.T) {
	// endpoints cannot import config without dragging it into every build, so
	// the constant is duplicated. This test is the anti-drift alarm.
	if CountryAuto != "auto" {
		t.Fatalf("CountryAuto = %q", CountryAuto)
	}
}
