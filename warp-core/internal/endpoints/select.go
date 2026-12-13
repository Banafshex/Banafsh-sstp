package endpoints

import (
	"fmt"
	"strings"
	"time"
)

// CountryAuto asks for the best endpoint regardless of the directory's claim.
// It must stay equal to config.CountryAuto; TestCountryAutoMatchesConfig guards
// the two constants against drift.
const CountryAuto = "auto"

// Selector turns the directory, the cache and the manual list into an ordered
// set of endpoints for one country.
//
// It is pure: no sockets, no DNS, no clock beyond the injected Now. Everything
// that decides "is this one any good" happens in Probe/Verify afterwards.
type Selector struct {
	Directory *Directory
	Cached    []Candidate
	Manual    []string
	Ports     []int
	Proto     Proto
	// BlockedColos is added to whatever the directory publishes.
	BlockedColos []string
	// Cooldown is usually quota.InCooldown: an endpoint that just burned a
	// daily cap is not a candidate until the cooldown expires.
	Cooldown func(key string) bool
	Max      int
	Now      func() time.Time
}

// Candidates returns the ordered list. A country that is not "auto" must be a
// valid ISO-3166 alpha-2 code; anything else is a configuration error, not an
// empty list, because guessing would hide the typo.
func (s *Selector) Candidates(country string) ([]Candidate, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	max := s.Max
	if max <= 0 {
		max = MaxCandidates
	}

	want := strings.TrimSpace(country)
	if want != "" && want != CountryAuto {
		code := NormalizeCountry(want)
		if code == "" {
			return nil, fmt.Errorf("endpoints: %q is neither %q nor an ISO-3166 alpha-2 code", country, CountryAuto)
		}
		want = code
	}

	pool := make([]Candidate, 0, 64)
	pool = append(pool, s.Cached...)
	if s.Directory != nil {
		pool = append(pool, s.Directory.Candidates()...)
	}
	for _, raw := range s.Manual {
		c, err := ParseEndpoint(raw, s.Proto)
		if err != nil {
			// A typo in the manual list is worth reporting: it is configuration,
			// not something we downloaded.
			return nil, err
		}
		c.Source = "manual"
		pool = append(pool, c)
	}
	pool = dedupe(pool)

	if len(s.Ports) > 0 {
		pool = dedupe(s.expandPorts(pool, max*4))
	}

	blocked := make(map[string]bool, len(s.BlockedColos))
	for _, colo := range s.BlockedColos {
		if c := strings.ToUpper(strings.TrimSpace(colo)); c != "" {
			blocked[c] = true
		}
	}
	if s.Directory != nil {
		for colo := range s.Directory.BlockedSet() {
			blocked[colo] = true
		}
	}

	out := make([]Candidate, 0, len(pool))
	for _, c := range pool {
		if s.Proto != "" && c.Proto != s.Proto {
			continue
		}
		if blocked[strings.ToUpper(c.Colo)] {
			continue
		}
		if s.Cooldown != nil && s.Cooldown(c.Key()) {
			continue
		}
		if want != "" && want != CountryAuto && c.ClaimedCountry() != want && c.ConfirmedCountry() != want {
			continue
		}
		out = append(out, c)
	}

	Rank(out, now())
	if len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// expandPorts adds the fallback ports of every WireGuard candidate. MASQUE
// endpoints keep the port that was registered for them: 443 on UDP, and 443 on
// TCP, are different transports, not fallbacks of each other.
func (s *Selector) expandPorts(pool []Candidate, max int) []Candidate {
	out := make([]Candidate, 0, len(pool))
	for _, c := range pool {
		if c.Proto == ProtoMasque {
			out = append(out, c)
			continue
		}
		for _, port := range s.Ports {
			if port < 1 || port > 65535 {
				continue
			}
			out = append(out, c.WithPort(port))
			if max > 0 && len(out) >= max {
				return out
			}
		}
	}
	return out
}
