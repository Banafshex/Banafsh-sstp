package endpoints

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func dirFromJSON(t *testing.T, body string) *Directory {
	t.Helper()
	d, err := ParseDirectory([]byte(body))
	if err != nil {
		t.Fatalf("ParseDirectory: %v", err)
	}
	return d
}

const threeCountries = `{
	"version": 1,
	"blocked_colos": ["DME"],
	"entries": [
		{"ip": "162.159.193.5", "port": 2408, "country": "DE", "colo": "FRA", "rtt_ms": 40},
		{"ip": "162.159.193.6", "port": 2408, "country": "DE", "colo": "DME", "rtt_ms": 10},
		{"ip": "162.159.193.7", "port": 2408, "country": "NL", "colo": "AMS", "rtt_ms": 60},
		{"ip": "162.159.198.7", "port": 443, "proto": "masque", "country": "AE", "colo": "DXB"}
	]
}`

func TestSelectorFiltersByCountry(t *testing.T) {
	d := dirFromJSON(t, threeCountries)
	s := &Selector{Directory: d}

	all, err := s.Candidates(CountryAuto)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// The DME endpoint is blocked by the directory itself.
	if len(all) != 3 {
		t.Fatalf("auto = %d endpoints, want 3: %+v", len(all), all)
	}

	de, err := s.Candidates("de") // lower case in, upper case out
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(de) != 1 || de[0].Key() != "162.159.193.5:2408/wireguard" {
		t.Fatalf("DE selection wrong: %+v", de)
	}

	if _, err := s.Candidates("Germany"); err == nil {
		t.Fatal("a non-country must be a configuration error, not an empty list")
	}
	if got, err := s.Candidates("TR"); err != nil || len(got) != 0 {
		t.Fatalf("an unknown country is an empty list (and the auto row stays), got %+v / %v", got, err)
	}
}

func TestSelectorBlockedColoAndCooldown(t *testing.T) {
	d := dirFromJSON(t, `{
		"version": 1,
		"entries": [
			{"ip": "162.159.193.5", "port": 2408, "country": "DE", "colo": "FRA"},
			{"ip": "162.159.193.6", "port": 2408, "country": "DE", "colo": "LED"},
			{"ip": "162.159.193.7", "port": 2408, "country": "DE", "colo": "AMS"}
		]
	}`)

	s := &Selector{
		Directory:    d,
		BlockedColos: []string{"led"},
		Cooldown: func(key string) bool {
			return strings.HasPrefix(key, "162.159.193.7:")
		},
	}
	got, err := s.Candidates("DE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].AddrPort().String() != "162.159.193.5:2408" {
		t.Fatalf("blocked colo / cooldown were not applied: %+v", got)
	}
}

func TestSelectorManualAndFallbackPorts(t *testing.T) {
	d := dirFromJSON(t, `{
		"version": 1,
		"entries": [{"ip": "162.159.193.5", "port": 2408, "country": "DE"}]
	}`)
	s := &Selector{
		Directory: d,
		Manual:    []string{"162.159.193.5", "188.114.96.9:1701"},
		Ports:     []int{2408, 500, 1701, 4500},
	}

	got, err := s.Candidates(CountryAuto)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 162.159.193.5 exists in both the directory and the manual list; the four
	// ports must be one entry each, not four duplicates of two sources.
	seen := map[string]bool{}
	for _, c := range got {
		if seen[c.Key()] {
			t.Fatalf("duplicate endpoint after merging: %s", c.Key())
		}
		seen[c.Key()] = true
	}
	if len(got) != 8 {
		t.Fatalf("endpoints = %d, want 8 (2 addresses x 4 ports): %+v", len(got), got)
	}
	for _, c := range got {
		if c.Proto != ProtoWireGuard {
			t.Fatalf("manual endpoints default to WireGuard: %+v", c)
		}
	}

	if _, err := s.CandidatesWithManual(); err == nil {
		t.Fatal("a host name in the manual list must fail loudly")
	}
}

// CandidatesWithManual is a test hook: it runs the same selection with a manual
// list that cannot be parsed, to prove the error surfaces instead of vanishing.
func (s *Selector) CandidatesWithManual() ([]Candidate, error) {
	bad := *s
	bad.Manual = []string{"engage.cloudflareclient.com:2408"}
	return bad.Candidates(CountryAuto)
}

func TestSelectorMasqueKeepsItsPort(t *testing.T) {
	d := dirFromJSON(t, `{
		"version": 1,
		"entries": [{"ip": "162.159.198.7", "port": 443, "proto": "masque", "country": "AE"}]
	}`)
	s := &Selector{Directory: d, Ports: []int{2408, 500}, Proto: ProtoMasque}

	got, err := s.Candidates("AE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].Port != 443 {
		t.Fatalf("a MASQUE endpoint must not be moved to the WireGuard ports: %+v", got)
	}
}

func TestSelectorCapAndOrder(t *testing.T) {
	body := `{"version": 1, "entries": [`
	for i := 0; i < 10; i++ {
		if i > 0 {
			body += ","
		}
		body += `{"ip": "162.159.193.` + itoa(10+i) + `", "port": 2408, "country": "DE", "rtt_ms": ` + itoa(100-i*5) + `}`
	}
	body += `]}`
	d := dirFromJSON(t, body)

	s := &Selector{Directory: d, Max: 3}
	got, err := s.Candidates("DE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("cap not applied: %d", len(got))
	}
	// Fastest first (rtt_ms grows down the list, so the last one is fastest).
	if got[0].RTT != 55*time.Millisecond {
		t.Fatalf("order wrong: first RTT = %v, want 55ms", got[0].RTT)
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Score < got[i].Score {
			t.Fatalf("not sorted by score: %+v", got)
		}
	}
}

func TestSeedCandidates(t *testing.T) {
	pools := []Pool{
		{CIDR: "162.159.193.0/30", Purpose: "wireguard"},
		{CIDR: "162.159.197.0/30", Purpose: "masque"},
	}
	got, err := SeedCandidates(pools, []int{2408, 500}, 2, 100)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 8 {
		t.Fatalf("candidates = %d, want 8 (2 pools x 2 addresses x 2 ports): %+v", len(got), got)
	}
	for _, c := range got {
		if c.Source != "seed_pool" || !c.Valid() {
			t.Fatalf("bad seed candidate: %+v", c)
		}
		if strings.HasPrefix(c.IP.String(), "162.159.197.") && c.Proto != ProtoMasque {
			t.Fatalf("masque pool must stay masque: %+v", c)
		}
	}

	if _, err := SeedCandidates([]Pool{{CIDR: "nonsense"}}, nil, 0, 0); err == nil {
		t.Fatal("a bad CIDR must be an error")
	}
	if _, err := SeedCandidates(pools, []int{0}, 1, 1); err == nil {
		t.Fatal("port 0 must be rejected")
	}

	capped, err := SeedCandidates(pools, []int{2408, 500}, 2, 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(capped) != 3 {
		t.Fatalf("cap not applied: %d", len(capped))
	}
}

func TestDefaultSeedPoolsAreUsable(t *testing.T) {
	pools := DefaultSeedPools()
	if len(pools) != 5 {
		t.Fatalf("pools = %d, want 5", len(pools))
	}
	// Every published CIDR must parse; one typo here breaks the first run of a
	// fresh install on a filtered network.
	got, err := SeedCandidates(pools, []int{2408}, 4, 64)
	if err != nil {
		t.Fatalf("SeedCandidates: %v", err)
	}
	if len(got) != 5*4 {
		t.Fatalf("candidates = %d, want 20 (5 pools x 4 addresses)", len(got))
	}

	// The returned slice must be a copy.
	pools[0].CIDR = "10.0.0.0/8"
	if DefaultSeedPools()[0].CIDR == "10.0.0.0/8" {
		t.Fatal("DefaultSeedPools handed out its own backing array")
	}
}

func TestExpandPorts(t *testing.T) {
	c := Candidate{IP: netip.MustParseAddr("162.159.193.5"), Port: 2408, Proto: ProtoWireGuard, Country: "DE"}
	got := ExpandPorts([]Candidate{c}, []int{2408, 500, 4500}, 10)
	if len(got) != 3 {
		t.Fatalf("expanded = %d, want 3", len(got))
	}
	for _, v := range got {
		if v.Country != "DE" || v.IP != c.IP {
			t.Fatalf("the claim must travel with the port: %+v", v)
		}
	}
	if n := len(ExpandPorts([]Candidate{c}, []int{2408, 500, 4500}, 2)); n != 2 {
		t.Fatalf("cap not applied: %d", n)
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var digits []byte
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}
