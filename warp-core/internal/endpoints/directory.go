package endpoints

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DirectoryVersion is the highest warp_endpoints.json version this build
// understands. A newer file is a hard error: silently ignoring half of a schema
// we do not know is how a picker starts lying about countries.
const DirectoryVersion = 1

// MaxEntries bounds how much of the network's file we keep. A directory with
// more endpoints than this is either broken or not ours.
const MaxEntries = 2048

// Directory is the mirrored endpoint list (docs/warp/warp-endpoints.example.json).
//
// Decoding is deliberately lenient about unknown fields — the file is published
// by us but fetched from the network, and a newer generator adding a field must
// not break every installed client. Values are still validated one by one.
type Directory struct {
	Version      int               `json:"version"`
	Sample       bool              `json:"sample,omitempty"`
	GeneratedAt  time.Time         `json:"generated_at,omitempty"`
	Generator    string            `json:"generator,omitempty"`
	Note         string            `json:"note,omitempty"`
	SeedPools    []Pool            `json:"seed_pools,omitempty"`
	Ports        DirectoryPorts    `json:"ports,omitempty"`
	Entries      []Entry           `json:"entries,omitempty"`
	CountryIndex map[string][]string `json:"country_index,omitempty"`
	BlockedColos []string          `json:"blocked_colos,omitempty"`
	Notes        map[string]string `json:"notes,omitempty"`

	cands    []Candidate
	rejected []string
}

// Pool is a CIDR worth scanning when the directory is unreachable.
type Pool struct {
	CIDR    string `json:"cidr"`
	Purpose string `json:"purpose,omitempty"` // wireguard | masque
	Source  string `json:"source,omitempty"`
}

// DirectoryPorts is the per-transport port list the generator recommends. The
// configuration's endpoints.ports stays authoritative (it is the fallback
// order); this is only used when the config is silent.
type DirectoryPorts struct {
	WireGuard []int `json:"wireguard,omitempty"`
	Masque    []int `json:"masque,omitempty"`
}

// Entry is one published endpoint. VerifiedAt is null until a scan verified it.
type Entry struct {
	IP         string     `json:"ip"`
	Port       int        `json:"port,omitempty"`
	Proto      string     `json:"proto,omitempty"`
	Country    string     `json:"country,omitempty"`
	Colo       string     `json:"colo,omitempty"`
	Loc        string     `json:"loc,omitempty"`
	RTTMs      int        `json:"rtt_ms,omitempty"`
	LossPct    float64    `json:"loss_pct,omitempty"`
	Score      float64    `json:"score,omitempty"`
	VerifiedAt *time.Time `json:"verified_at"`
	VerifiedBy string     `json:"verified_by,omitempty"`
	Sample     bool       `json:"sample,omitempty"`
}

// CountryStat is one row of the country screen: how many endpoints we have,
// how good they look, and — the only part that may be shown as a country —
// whether trace confirmed the exit.
type CountryStat struct {
	Code      string        `json:"code"`
	Endpoints int           `json:"endpoints"`
	Masque    int           `json:"masque,omitempty"`
	Verified  int           `json:"verified,omitempty"`
	Measured  int           `json:"measured,omitempty"`
	BestRTT   time.Duration `json:"best_rtt_ns,omitempty"`
	Colo      string        `json:"colo,omitempty"`
}

// State maps the counters to the three labels the UI is allowed to draw.
func (s CountryStat) State() Verdict {
	switch {
	case s.Verified > 0:
		return VerdictVerified
	case s.Measured > 0:
		return VerdictMismatch
	default:
		return VerdictUnknown
	}
}

// ParseDirectory decodes and prepares a directory document.
func ParseDirectory(data []byte) (*Directory, error) {
	// A BOM and a trailing newline are normal for a file that came through
	// jsDelivr or a text editor.
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(data) == 0 {
		return nil, errors.New("endpoints: empty directory")
	}

	var d Directory
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("endpoints: %w", err)
	}
	if err := d.Prepare(); err != nil {
		return nil, err
	}
	return &d, nil
}

// Prepare validates the document and builds the candidate list. Bad entries are
// skipped and reported through Rejected instead of failing the whole file: one
// malformed line published today must not black out the picker tonight.
func (d *Directory) Prepare() error {
	if d.Version == 0 {
		d.Version = DirectoryVersion
	}
	if d.Version > DirectoryVersion {
		return fmt.Errorf("endpoints: directory version %d is newer than this build (%d); update the app", d.Version, DirectoryVersion)
	}

	d.cands = d.cands[:0]
	d.rejected = d.rejected[:0]
	seen := make(map[string]bool, len(d.Entries)+len(d.CountryIndex))
	// seenAddr is only consulted for country_index: the index names addresses,
	// not transports, so it must not invent a second candidate for an address
	// the entries already describe (e.g. a MASQUE endpoint on 443).
	seenAddr := make(map[string]bool, len(d.Entries))

	add := func(c Candidate, where string) {
		if !c.Valid() {
			d.rejected = append(d.rejected, where+": address is not dialable")
			return
		}
		key := c.Key()
		if seen[key] {
			return
		}
		if len(d.cands) >= MaxEntries {
			d.rejected = append(d.rejected, where+": over the "+strconv.Itoa(MaxEntries)+" entry cap")
			return
		}
		seen[key] = true
		d.cands = append(d.cands, c)
	}

	for i, e := range d.Entries {
		c, err := e.candidate()
		if err != nil {
			d.rejected = append(d.rejected, fmt.Sprintf("entries[%d]: %v", i, err))
			continue
		}
		add(c, fmt.Sprintf("entries[%d]", i))
		seenAddr[c.AddrPort().String()] = true
	}

	// country_index fills the gaps in a compact file that only carries the
	// index. Sorted traversal keeps the candidate order deterministic.
	codes := make([]string, 0, len(d.CountryIndex))
	for code := range d.CountryIndex {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		for _, raw := range d.CountryIndex[code] {
			c, err := ParseEndpoint(raw, ProtoWireGuard)
			if err != nil {
				d.rejected = append(d.rejected, fmt.Sprintf("country_index[%s]: %v", code, err))
				continue
			}
			c.Country = NormalizeCountry(code)
			c.Source = "country_index"
			if seenAddr[c.AddrPort().String()] {
				continue
			}
			seenAddr[c.AddrPort().String()] = true
			add(c, "country_index["+code+"]")
		}
	}

	return nil
}

func (e Entry) candidate() (Candidate, error) {
	proto := Proto(strings.ToLower(strings.TrimSpace(e.Proto)))
	if proto == "" {
		proto = ProtoWireGuard
	}
	if proto != ProtoWireGuard && proto != ProtoMasque {
		return Candidate{}, fmt.Errorf("unknown proto %q", e.Proto)
	}

	c, err := ParseEndpoint(e.IP, proto)
	if err != nil {
		return Candidate{}, err
	}
	if e.Port != 0 {
		if e.Port < 1 || e.Port > 65535 {
			return Candidate{}, fmt.Errorf("port %d is out of range", e.Port)
		}
		c.Port = e.Port
	}

	c.Country = NormalizeCountry(e.Country)
	c.Loc = NormalizeCountry(e.Loc)
	c.Colo = strings.ToUpper(strings.TrimSpace(e.Colo))
	if e.RTTMs > 0 {
		c.RTT = time.Duration(e.RTTMs) * time.Millisecond
	}
	if e.LossPct > 0 {
		c.Loss = clamp01(e.LossPct / 100)
	}
	c.Score = e.Score
	if e.VerifiedAt != nil && !e.VerifiedAt.IsZero() {
		c.VerifiedAt = *e.VerifiedAt
	}
	c.Source = "directory"
	return c, nil
}

// Candidates is the prepared endpoint list. Call Prepare (ParseDirectory does)
// first; an unprepared Directory yields nothing rather than guesses.
func (d *Directory) Candidates() []Candidate {
	return append([]Candidate(nil), d.cands...)
}

// Rejected lists what Prepare refused and why — logged, never shown as a
// country.
func (d *Directory) Rejected() []string {
	return append([]string(nil), d.rejected...)
}

// BlockedSet is the set of edge codes to avoid (DPI-filtered colos such as
// DME/LED/KJA). Keys are upper-case.
func (d *Directory) BlockedSet() map[string]bool {
	out := make(map[string]bool, len(d.BlockedColos))
	for _, colo := range d.BlockedColos {
		c := strings.ToUpper(strings.TrimSpace(colo))
		if c != "" {
			out[c] = true
		}
	}
	return out
}

// PortsFor is the port fallback order for one transport, as published.
func (d *Directory) PortsFor(proto Proto) []int {
	if proto == ProtoMasque {
		return append([]int(nil), d.Ports.Masque...)
	}
	return append([]int(nil), d.Ports.WireGuard...)
}

// Age is how long ago the file was generated; zero GeneratedAt means unknown.
func (d *Directory) Age(now time.Time) time.Duration {
	if d.GeneratedAt.IsZero() {
		return 0
	}
	return now.Sub(d.GeneratedAt)
}

// Countries builds the rows for the country screen, sorted by code.
func (d *Directory) Countries() []CountryStat {
	idx := make(map[string]*CountryStat, 16)
	for _, c := range d.cands {
		code := c.ClaimedCountry()
		if code == "" {
			// A verified endpoint without a claim still belongs somewhere.
			code = c.ConfirmedCountry()
		}
		if code == "" {
			continue
		}
		st := idx[code]
		if st == nil {
			st = &CountryStat{Code: code}
			idx[code] = st
		}
		st.Endpoints++
		if c.Proto == ProtoMasque {
			st.Masque++
		}
		if c.Verified() {
			st.Verified++
			if st.Colo == "" {
				st.Colo = c.Colo
			}
		}
		if c.RTT > 0 {
			st.Measured++
			if st.BestRTT == 0 || c.RTT < st.BestRTT {
				st.BestRTT = c.RTT
			}
		}
	}

	out := make([]CountryStat, 0, len(idx))
	for _, st := range idx {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}
