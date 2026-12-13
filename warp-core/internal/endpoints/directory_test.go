package endpoints

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The example file in the docs is the contract with whoever generates the real
// directory (banafsh-warp scan). Parsing it here keeps doc and code in step.
func TestParseExampleDirectory(t *testing.T) {
	path := filepath.Join("..", "..", "..", "docs", "warp", "warp-endpoints.example.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	d, err := ParseDirectory(data)
	if err != nil {
		t.Fatalf("ParseDirectory: %v", err)
	}
	if d.Version != DirectoryVersion {
		t.Fatalf("version = %d, want %d", d.Version, DirectoryVersion)
	}
	cands := d.Candidates()
	if len(cands) != 3 {
		t.Fatalf("candidates = %d, want 3 (entries and country_index describe the same three)", len(cands))
	}
	if rejected := d.Rejected(); len(rejected) != 0 {
		t.Fatalf("the published example must be clean, got %v", rejected)
	}

	want := map[string]bool{"DE": false, "NL": false, "AE": false}
	for _, c := range cands {
		if !c.Valid() {
			t.Fatalf("invalid candidate from the example: %+v", c)
		}
		if _, ok := want[c.ClaimedCountry()]; ok {
			want[c.ClaimedCountry()] = true
		}
	}
	for code, seen := range want {
		if !seen {
			t.Fatalf("country %s missing from the example directory", code)
		}
	}

	blocked := d.BlockedSet()
	for _, colo := range []string{"DME", "LED", "KJA"} {
		if !blocked[colo] {
			t.Fatalf("blocked colo %s was not read", colo)
		}
	}
	if got := d.PortsFor(ProtoWireGuard); len(got) < 2 || got[0] != 2408 {
		t.Fatalf("wireguard ports = %v", got)
	}
	if got := d.PortsFor(ProtoMasque); len(got) == 0 || got[0] != 443 {
		t.Fatalf("masque ports = %v", got)
	}
	if len(d.SeedPools) == 0 {
		t.Fatal("seed pools were not read")
	}
}

func TestDirectoryRejectsNewerVersion(t *testing.T) {
	_, err := ParseDirectory([]byte(`{"version": 99, "entries": []}`))
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("expected a version error, got %v", err)
	}

	// Version 0 is an older or hand-written file: treat it as current.
	if _, err := ParseDirectory([]byte(`{"entries": [{"ip": "162.159.193.5"}]}`)); err != nil {
		t.Fatalf("version-less directory should be accepted: %v", err)
	}
}

func TestDirectorySkipsBadEntries(t *testing.T) {
	body := `{
		"version": 1,
		"something_new": {"added_by_a_later_generator": true},
		"entries": [
			{"ip": "not-an-ip"},
			{"ip": "162.159.193.5", "port": 70000},
			{"ip": "162.159.193.6", "proto": "sstp"},
			{"ip": "162.159.193.7", "port": 2408, "country": "de", "unknown_entry_field": 1}
		]
	}`
	d, err := ParseDirectory([]byte(body))
	if err != nil {
		t.Fatalf("a file with some bad entries must still load: %v", err)
	}
	cands := d.Candidates()
	if len(cands) != 1 {
		t.Fatalf("candidates = %d, want 1: %+v", len(cands), cands)
	}
	if cands[0].ClaimedCountry() != "DE" {
		t.Fatalf("country was not normalized: %+v", cands[0])
	}
	if got := len(d.Rejected()); got != 3 {
		t.Fatalf("rejected = %d (%v), want 3", got, d.Rejected())
	}
}

func TestDirectoryCountryIndexOnly(t *testing.T) {
	body := `{
		"version": 1,
		"country_index": {
			"DE": ["162.159.193.5:2408", "162.159.193.6:500"],
			"NL": ["162.159.193.5:2408"]
		},
		"entries": [{"ip": "162.159.193.5", "port": 2408, "country": "DE"}]
	}`
	d, err := ParseDirectory([]byte(body))
	if err != nil {
		t.Fatalf("ParseDirectory: %v", err)
	}
	// Two unique addresses. 162.159.193.5:2408 is named by both the entry and
	// the DE index, and the NL index names the same address again: the index is
	// a claim about an address, not a second transport, so it cannot create a
	// duplicate — otherwise every entry would be counted twice.
	if got := len(d.Candidates()); got != 2 {
		t.Fatalf("candidates = %d, want 2: %+v", got, d.Candidates())
	}
	for _, c := range d.Candidates() {
		if c.ClaimedCountry() == "" {
			t.Fatalf("candidate without a country: %+v", c)
		}
	}
}

func TestDirectoryCountries(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	body := `{
		"version": 1,
		"generated_at": "2026-12-01T00:00:00Z",
		"entries": [
			{"ip": "162.159.193.5", "port": 2408, "country": "DE", "colo": "FRA", "rtt_ms": 42,
			 "verified_at": "2026-12-01T00:00:00Z", "verified_by": "trace"},
			{"ip": "162.159.193.6", "port": 500, "country": "DE", "rtt_ms": 90},
			{"ip": "162.159.198.7", "port": 443, "proto": "masque", "country": "NL"}
		]
	}`
	d, err := ParseDirectory([]byte(body))
	if err != nil {
		t.Fatalf("ParseDirectory: %v", err)
	}

	if age := d.Age(now); age != 0 {
		t.Fatalf("age = %v, want 0 for a file generated now", age)
	}

	rows := d.Countries()
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	de := rows[0]
	if de.Code != "DE" || de.Endpoints != 2 || de.Verified != 1 || de.Measured != 2 {
		t.Fatalf("DE row wrong: %+v", de)
	}
	if de.BestRTT != 42*time.Millisecond || de.Colo != "FRA" {
		t.Fatalf("DE best rtt/colo wrong: %+v", de)
	}
	if de.State() != VerdictVerified {
		t.Fatalf("DE should be verified, got %s", de.State())
	}

	nl := rows[1]
	if nl.Code != "NL" || nl.Masque != 1 || nl.Measured != 0 {
		t.Fatalf("NL row wrong: %+v", nl)
	}
	if nl.State() != VerdictUnknown {
		t.Fatalf("NL was never measured, so it must stay unknown, got %s", nl.State())
	}
}
