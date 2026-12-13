package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDefaults(t *testing.T) {
	c, err := Parse([]byte(`{"version":1}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if c.Country != CountryAuto {
		t.Errorf("country = %q, want %q", c.Country, CountryAuto)
	}
	if c.Mode != "auto" {
		t.Errorf("mode = %q, want auto", c.Mode)
	}
	if c.Warp.WG.MTU != 1280 {
		t.Errorf("wg.mtu = %d, want 1280", c.Warp.WG.MTU)
	}
	if c.Warp.Masque.InitialPacketSize != 1350 {
		t.Errorf("masque.initial_packet_size = %d, want 1350", c.Warp.Masque.InitialPacketSize)
	}
	// 1350 must be enough for the default MTU, otherwise the defaults are wrong.
	if c.Warp.Masque.MTU+QuicOverhead > c.Warp.Masque.InitialPacketSize {
		t.Errorf("defaults drop a full tunnel packet: mtu %d + %d > %d",
			c.Warp.Masque.MTU, QuicOverhead, c.Warp.Masque.InitialPacketSize)
	}
	if c.Warp.WG.HandshakeTimeoutMs != 3000 {
		t.Errorf("handshake_timeout_ms = %d, want 3000", c.Warp.WG.HandshakeTimeoutMs)
	}
	if got := c.Endpoints.Ports; len(got) != 4 || got[0] != 2408 || got[3] != 4500 {
		t.Errorf("endpoints.ports = %v, want [2408 500 1701 4500]", got)
	}
	if c.Engine.Backoff.Factor != 2 {
		t.Errorf("backoff.factor = %v, want 2", c.Engine.Backoff.Factor)
	}
	if c.Log.Level != "info" {
		t.Errorf("log.level = %q, want info", c.Log.Level)
	}
	if c.Fragment.Strategy != "off" {
		t.Errorf("fragment.strategy = %q, want off when fragment is disabled", c.Fragment.Strategy)
	}
	if !c.VerifyEgress() {
		t.Error("verify_egress should default to true: a country is only claimed after trace")
	}
}

// The default chain mentions the Worker route, which is only usable once the
// user deploys one. It must be dropped with a warning, not fail the config.
func TestWorkerDroppedFromDefaultChain(t *testing.T) {
	c, err := Parse([]byte(`{"version":1}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	for _, stage := range c.FallbackChain {
		if stage == StageWorker {
			t.Fatalf("chain still contains %q: %v", StageWorker, c.FallbackChain)
		}
	}
	if len(c.FallbackChain) != 4 {
		t.Errorf("chain = %v, want 4 stages", c.FallbackChain)
	}
	if !hasWarning(c.Warnings, "not configured and was dropped") {
		t.Errorf("no warning about the dropped worker stage: %v", c.Warnings)
	}
}

func TestWorkerKeptWhenConfigured(t *testing.T) {
	c, err := Parse([]byte(`{
		"version": 1,
		"country": "auto",
		"mode": "worker",
		"worker": {
			"enabled": true,
			"instances": [{"url": "wss://example.workers.dev/ws", "uuid": "00000000-0000-0000-0000-000000000000"}]
		}
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	found := false
	for _, stage := range c.FallbackChain {
		if stage == StageWorker {
			found = true
		}
	}
	if !found {
		t.Errorf("chain = %v, want worker to stay", c.FallbackChain)
	}
	if c.Worker.Instances[0].Path != "/ws" {
		t.Errorf("instance path = %q, want /ws", c.Worker.Instances[0].Path)
	}
	if c.Worker.Instances[0].DailyRequests != 90000 {
		t.Errorf("daily_requests = %d, want 90000", c.Worker.Instances[0].DailyRequests)
	}
}

func TestDuplicateChainAndPortsAreReported(t *testing.T) {
	c, err := Parse([]byte(`{
		"version": 1,
		"fallback_chain": ["wireguard", "wireguard", "masque_h2"],
		"endpoints": {"ports": [2408, 2408, 500]}
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if len(c.FallbackChain) != 2 {
		t.Errorf("chain = %v, want two unique stages", c.FallbackChain)
	}
	if len(c.Endpoints.Ports) != 2 {
		t.Errorf("ports = %v, want two unique ports", c.Endpoints.Ports)
	}
	if !hasWarning(c.Warnings, "duplicate stage") {
		t.Errorf("no duplicate-stage warning: %v", c.Warnings)
	}
	if !hasWarning(c.Warnings, "duplicate port") {
		t.Errorf("no duplicate-port warning: %v", c.Warnings)
	}
}

func TestInvalidConfigurations(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"version", `{"version":2}`, "unsupported"},
		{"country lowercase", `{"version":1,"country":"de"}`, "country:"},
		{"country too long", `{"version":1,"country":"DEU"}`, "country:"},
		{"unknown mode", `{"version":1,"mode":"sstp"}`, "mode:"},
		{"unknown stage", `{"version":1,"fallback_chain":["nope"]}`, `unknown stage "nope"`},
		{"worker mode without worker", `{"version":1,"mode":"worker"}`, "worker needs worker.enabled"},
		{"wg mtu", `{"version":1,"warp":{"wg":{"mtu":2000}}}`, "warp.wg.mtu"},
		{"masque mtu", `{"version":1,"warp":{"masque":{"mtu":900}}}`, "warp.masque.mtu"},
		{"datagram too small", `{"version":1,"warp":{"masque":{"mtu":1280,"initial_packet_size":1200}}}`, "initial_packet_size"},
		{"datagram too small for mtu", `{"version":1,"warp":{"masque":{"mtu":1420,"initial_packet_size":1350}}}`, "initial_packet_size"},
		{"connection id", `{"version":1,"warp":{"masque":{"connection_id_length":2}}}`, "connection_id_length"},
		{"transport", `{"version":1,"warp":{"masque":{"transport":["h1"]}}}`, "unknown transport"},
		{"handshake timeout", `{"version":1,"warp":{"wg":{"handshake_timeout_ms":100}}}`, "handshake_timeout_ms"},
		{"port zero", `{"version":1,"endpoints":{"ports":[0]}}`, "not a UDP port"},
		{"probe mode", `{"version":1,"endpoints":{"probe":{"mode":"ping"}}}`, "probe.mode"},
		{"on verify fail", `{"version":1,"endpoints":{"on_verify_fail":"ignore"}}`, "on_verify_fail"},
		{"country without trace", `{"version":1,"country":"DE","endpoints":{"verify_egress":false}}`, "verify_egress"},
		{"fragment enabled but off", `{"version":1,"fragment":{"enabled":true,"strategy":"off"}}`, "enabled but strategy is off"},
		{"awg without enabled", `{"version":1,"fragment":{"strategy":"awg"}}`, "awg needs fragment.enabled"},
		{"awg junk range", `{"version":1,"fragment":{"enabled":true,"awg":{"junk_min":200,"junk_max":100}}}`, "junk_min"},
		{"fragment at_bytes", `{"version":1,"fragment":{"enabled":true,"split":{"at_bytes":4}}}`, "at_bytes"},
		{"api versions", `{"version":1,"warp":{"registration":{"api_versions":["6.10"]}}}`, "api_versions"},
		{"backoff factor", `{"version":1,"engine":{"backoff":{"factor":1}}}`, "backoff.factor"},
		{"backoff max", `{"version":1,"engine":{"backoff":{"base_ms":5000,"max_ms":1000}}}`, "max_ms"},
		{"stage attempts", `{"version":1,"engine":{"stage_attempts":{"wireguard":0}}}`, "at least 1"},
		{"unknown stage budget", `{"version":1,"engine":{"stage_timeout_ms":{"hysteria":1000}}}`, "unknown stage"},
		{"unknown field", `{"version":1,"masque":{}}`, "unknown field"},
		{"trailing data", `{"version":1}{"version":1}`, "trailing data"},
		{"not json", `version: 1`, "config:"},
		{"empty", ``, "empty"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil {
				t.Fatalf("expected an error for %s", tc.doc)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

// Rule 11 in the other direction: with country "auto" trace verification may be
// turned off, because nothing is claimed.
func TestAutoCountryWithoutTraceIsValid(t *testing.T) {
	if _, err := Parse([]byte(`{"version":1,"country":"auto","endpoints":{"verify_egress":false}}`)); err != nil {
		t.Fatalf("Parse: %v", err)
	}
}

func TestDirectoryMirrors(t *testing.T) {
	c, err := Parse([]byte(`{"version":1}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(c.Endpoints.DirectoryURLs) != len(DefaultDirectoryURLs) {
		t.Fatalf("default mirrors = %v, want %d entries", c.Endpoints.DirectoryURLs, len(DefaultDirectoryURLs))
	}
	if !strings.Contains(c.Endpoints.DirectoryURLs[0], "raw.githubusercontent.com") {
		t.Errorf("first mirror = %q, want the repository raw file", c.Endpoints.DirectoryURLs[0])
	}

	single, err := Parse([]byte(`{"version":1,"endpoints":{"directory_url":"https://example.org/warp.json"}}`))
	if err != nil {
		t.Fatalf("Parse single: %v", err)
	}
	if len(single.Endpoints.DirectoryURLs) != 1 || single.Endpoints.DirectoryURLs[0] != "https://example.org/warp.json" {
		t.Errorf("single directory_url became %v", single.Endpoints.DirectoryURLs)
	}

	list, err := Parse([]byte(`{"version":1,"endpoints":{"directory_urls":["https://a.example/w.json","https://a.example/w.json"]}}`))
	if err != nil {
		t.Fatalf("Parse list: %v", err)
	}
	if len(list.Endpoints.DirectoryURLs) != 1 {
		t.Errorf("mirrors = %v, want one after dedupe", list.Endpoints.DirectoryURLs)
	}
	if !hasWarning(list.Warnings, "duplicate") {
		t.Errorf("no duplicate-mirror warning: %v", list.Warnings)
	}

	if _, err := Parse([]byte(`{"version":1,"endpoints":{"directory_urls":["ftp://mirror/w.json"]}}`)); err == nil {
		t.Error("a non-http mirror must be rejected")
	}
}

func TestBOMAndWhitespace(t *testing.T) {
	doc := append([]byte{0xEF, 0xBB, 0xBF}, []byte("\n  {\"version\":1}\n")...)
	if _, err := Parse(doc); err != nil {
		t.Fatalf("Parse with BOM: %v", err)
	}
}

// The example that ships in the documentation must stay valid for the code:
// docs and runtime drifting apart is how a user ends up with a config that
// "looks right" but does not work.
func TestDocumentedExampleParses(t *testing.T) {
	path := filepath.Join("..", "..", "..", "docs", "warp", "warp.config.example.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	c, err := Parse(data)
	if err != nil {
		t.Fatalf("documented example is invalid: %v", err)
	}
	if c.Country != "DE" {
		t.Errorf("country = %q, want DE", c.Country)
	}
	if !c.VerifyEgress() {
		t.Error("the documented example claims a country but verify_egress is off")
	}
	if c.Fragment.Strategy != "split" {
		t.Errorf("fragment.strategy = %q, want split", c.Fragment.Strategy)
	}
}

func TestDefaultsAreStable(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("Default() does not validate: %v", err)
	}
	if c.Version != Version {
		t.Errorf("version = %d, want %d", c.Version, Version)
	}
}

func hasWarning(warnings []string, substr string) bool {
	for _, w := range warnings {
		if strings.Contains(w, substr) {
			return true
		}
	}
	return false
}
