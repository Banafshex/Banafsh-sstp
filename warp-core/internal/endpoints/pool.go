package endpoints

import (
	"fmt"
	"net/netip"
	"strings"
)

const (
	// MaxCandidates caps one selection round. WARP has a few thousand possible
	// addresses; probing all of them from a phone is a battery story, and the
	// directory already carries what a scan learned.
	MaxCandidates = 512

	// PerPoolCap keeps one /22 seed pool from eating the whole budget.
	PerPoolCap = 32
)

// defaultSeedPools are the ranges Cloudflare documents for WARP ingress, plus
// the two the community has observed. They are the last resort before a tunnel
// exists: no directory, no cache, no reachable mirror — but the addresses
// themselves do not change often.
var defaultSeedPools = []Pool{
	{CIDR: "162.159.193.0/24", Purpose: "wireguard", Source: "cloudflare-one-docs"},
	{CIDR: "162.159.192.0/24", Purpose: "wireguard", Source: "cloudflare-consumer-warp"},
	{CIDR: "188.114.96.0/22", Purpose: "wireguard", Source: "community-observed"},
	{CIDR: "162.159.197.0/24", Purpose: "masque", Source: "cloudflare-one-docs"},
	{CIDR: "162.159.198.0/24", Purpose: "masque", Source: "community-observed"},
}

// DefaultSeedPools returns a copy of the built-in pools, so a caller cannot
// mutate what the next call sees.
func DefaultSeedPools() []Pool { return append([]Pool(nil), defaultSeedPools...) }

// SeedCandidates expands the published CIDR pools into dialable endpoints.
//
// This is the first-run path: no directory yet, no cache, possibly no network
// except the tunnel we are trying to build. Addresses are taken in order from
// the start of each prefix, which is deterministic and therefore testable.
func SeedCandidates(pools []Pool, ports []int, perPool, max int) ([]Candidate, error) {
	if perPool <= 0 {
		perPool = PerPoolCap
	}
	if max <= 0 {
		max = MaxCandidates
	}
	if len(ports) == 0 {
		ports = []int{DefaultPort}
	}
	if err := validatePorts(ports); err != nil {
		return nil, err
	}

	out := make([]Candidate, 0, 64)
	seen := make(map[string]bool, 64)

	for i, p := range pools {
		if len(out) >= max {
			break
		}
		prefix, err := netip.ParsePrefix(strings.TrimSpace(p.CIDR))
		if err != nil {
			return nil, fmt.Errorf("endpoints: seed_pools[%d]: %q is not a CIDR: %w", i, p.CIDR, err)
		}
		prefix = prefix.Masked()

		proto := Proto(strings.ToLower(strings.TrimSpace(p.Purpose)))
		if proto != ProtoMasque {
			proto = ProtoWireGuard
		}

		// perPool counts addresses; every address contributes one candidate per
		// fallback port.
		addresses := 0
		for addr := prefix.Addr(); prefix.Contains(addr) && addresses < perPool && len(out) < max; addr = addr.Next() {
			before := len(out)
			for _, port := range ports {
				if len(out) >= max {
					break
				}
				c := Candidate{IP: addr, Port: port, Proto: proto, Source: "seed_pool"}
				key := c.Key()
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, c)
			}
			if len(out) > before {
				addresses++
			}
		}
	}
	return out, nil
}

// ExpandPorts adds the fallback ports of every candidate. Test I3 depends on
// it: when 2408 is closed and 500 is open, the same edge must still be reached
// without changing the route.
func ExpandPorts(in []Candidate, ports []int, max int) []Candidate {
	if len(ports) == 0 {
		return append([]Candidate(nil), in...)
	}
	if max <= 0 {
		max = MaxCandidates
	}

	out := make([]Candidate, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, c := range in {
		for _, port := range ports {
			if len(out) >= max {
				return out
			}
			v := c.WithPort(port)
			key := v.Key()
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, v)
		}
	}
	return out
}

func validatePorts(ports []int) error {
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return fmt.Errorf("endpoints: port %d is out of range", p)
		}
	}
	return nil
}

// dedupe keeps the richest record per endpoint key, preserving first-seen order
// so that the result of a selection round is stable.
func dedupe(in []Candidate) []Candidate {
	out := make([]Candidate, 0, len(in))
	at := make(map[string]int, len(in))
	for _, c := range in {
		key := c.Key()
		if i, ok := at[key]; ok {
			out[i] = prefer(out[i], c)
			continue
		}
		at[key] = len(out)
		out = append(out, c)
	}
	return out
}
