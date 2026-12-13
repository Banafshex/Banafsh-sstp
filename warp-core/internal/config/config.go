// Package config loads, defaults and validates the WARP configuration.
//
// The canonical format is JSON and it is validated strictly: unknown fields are
// an error, because a silent typo in a proxy configuration is impossible to
// debug later. The JSON schema in docs/warp/warp.config.schema.json documents
// the same rules for editors and CI; this package is the runtime authority.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Route stages, in the order the engine knows them.
const (
	StageWarpInWarp = "warpinwarp"
	StageWireGuard  = "wireguard"
	StageMasqueH3   = "masque_h3"
	StageMasqueH2   = "masque_h2"
	StageWorker     = "worker"
)

// Version is the only configuration version this build understands.
const Version = 1

// CountryAuto asks for the closest healthy endpoint instead of a specific one.
const CountryAuto = "auto"

// DefaultDirectoryURLs are the mirrors the Android app already uses for its
// server lists: one blocked host must not break the picker.
var DefaultDirectoryURLs = []string{
	"https://raw.githubusercontent.com/Banafshex/Banafsh-sstp/main/warp_endpoints.json",
	"https://cdn.jsdelivr.net/gh/Banafshex/Banafsh-sstp@main/warp_endpoints.json",
	"https://testingcf.jsdelivr.net/gh/Banafshex/Banafsh-sstp@main/warp_endpoints.json",
	"https://api.github.com/repos/Banafshex/Banafsh-sstp/contents/warp_endpoints.json",
}

// QuicOverhead is the room a CONNECT-IP capsule needs around one tunnel packet
// inside a QUIC datagram: a 20 byte connection ID (WARP edges need long IDs),
// up to 4 bytes of packet number, the 16 byte AEAD tag and ~5 bytes of capsule
// framing. 1350 with a 1280 MTU therefore fits exactly what Cloudflare's own
// client sends, and a smaller initial packet silently drops TLS hellos.
const QuicOverhead = 45

var countryPattern = regexp.MustCompile(`^[A-Z]{2}$`)
var apiVersionPattern = regexp.MustCompile(`^v0[ai][0-9]{4,}$`)

// File is the top-level document.
type File struct {
	Version       int       `json:"version"`
	Country       string    `json:"country,omitempty"`
	Mode          string    `json:"mode,omitempty"`
	FallbackChain []string  `json:"fallback_chain,omitempty"`
	Fragment      Fragment  `json:"fragment,omitempty"`
	Identity      Identity  `json:"identity,omitempty"`
	Warp          Warp      `json:"warp,omitempty"`
	Endpoints     Endpoints `json:"endpoints,omitempty"`
	Engine        Engine    `json:"engine,omitempty"`
	Worker        Worker    `json:"worker,omitempty"`
	Quota         Quota     `json:"quota,omitempty"`
	DNS           DNS       `json:"dns,omitempty"`
	Routing       Routing   `json:"routing,omitempty"`
	Log           Log       `json:"log,omitempty"`

	// Warnings is filled by Normalize (ignored when reading JSON).
	Warnings []string `json:"-"`
}

type Fragment struct {
	Enabled          bool   `json:"enabled,omitempty"`
	Strategy         string `json:"strategy,omitempty"`
	Split            Split  `json:"split,omitempty"`
	AWG              AWG    `json:"awg,omitempty"`
	TLSSplitForWorker *bool `json:"tls_split_for_worker,omitempty"`
}

type Split struct {
	AtBytes          int  `json:"at_bytes,omitempty"`
	DelayMs          int  `json:"delay_ms,omitempty"`
	OnlyHandshake    *bool `json:"only_handshake,omitempty"`
	AutoDisableAfter int  `json:"auto_disable_after,omitempty"`
}

type AWG struct {
	JunkPackets int `json:"junk_packets,omitempty"`
	JunkMin     int `json:"junk_min,omitempty"`
	JunkMax     int `json:"junk_max,omitempty"`
}

type Identity struct {
	DataDir              string `json:"data_dir,omitempty"`
	AutoReregisterOn401  *bool  `json:"auto_reregister_on_401,omitempty"`
	Reuse                *bool  `json:"reuse,omitempty"`
}

type Warp struct {
	Registration Registration `json:"registration,omitempty"`
	WG           WG           `json:"wg,omitempty"`
	Masque       Masque       `json:"masque,omitempty"`
}

type Registration struct {
	APIBase        string   `json:"api_base,omitempty"`
	APIVersions    []string `json:"api_versions,omitempty"`
	UserAgent      string   `json:"user_agent,omitempty"`
	ClientVersion  string   `json:"client_version,omitempty"`
	DeviceModel    string   `json:"device_model,omitempty"`
	Locale         string   `json:"locale,omitempty"`
	TimeoutMs      int      `json:"timeout_ms,omitempty"`
	RegisterBackoff Backoff `json:"register_backoff,omitempty"`
}

type WG struct {
	MTU                int   `json:"mtu,omitempty"`
	KeepaliveS         int   `json:"keepalive_s,omitempty"`
	HandshakeTimeoutMs int   `json:"handshake_timeout_ms,omitempty"`
	UseIPv6Endpoint    bool  `json:"use_ipv6_endpoint,omitempty"`
	Reserved           []int `json:"reserved,omitempty"`
}

type Masque struct {
	SNI                string   `json:"sni,omitempty"`
	ConnectURI         string   `json:"connect_uri,omitempty"`
	Transport          []string `json:"transport,omitempty"`
	MTU                int      `json:"mtu,omitempty"`
	InitialPacketSize  int      `json:"initial_packet_size,omitempty"`
	ConnectionIDLength int      `json:"connection_id_length,omitempty"`
	PinEndpointKey     *bool    `json:"pin_endpoint_key,omitempty"`
	IdleTimeoutS       int      `json:"idle_timeout_s,omitempty"`
	AllowAnycastScan   bool     `json:"allow_anycast_scan,omitempty"`
}

type Endpoints struct {
	Source            string   `json:"source,omitempty"`
	// DirectoryURL is the single-host form kept for older configs. DirectoryURLs
	// is the one that matters in Iran: raw.githubusercontent.com is a usual
	// casualty of filtering while jsDelivr mirrors of the same file still open.
	DirectoryURL      string   `json:"directory_url,omitempty"`
	DirectoryURLs     []string `json:"directory_urls,omitempty"`
	DirectoryTTLHours int      `json:"directory_ttl_hours,omitempty"`
	Manual            []string `json:"manual,omitempty"`
	Ports             []int    `json:"ports,omitempty"`
	Probe             Probe    `json:"probe,omitempty"`
	VerifyEgress      *bool    `json:"verify_egress,omitempty"`
	VerifyURL         string   `json:"verify_url,omitempty"`
	OnVerifyFail      string   `json:"on_verify_fail,omitempty"`
	CacheTTLMinutes   int      `json:"cache_ttl_minutes,omitempty"`
}

type Probe struct {
	Mode        string `json:"mode,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	TimeoutMs   int    `json:"timeout_ms,omitempty"`
}

type Engine struct {
	StageTimeoutMs          map[string]int `json:"stage_timeout_ms,omitempty"`
	StageAttempts           map[string]int `json:"stage_attempts,omitempty"`
	Backoff                 Backoff        `json:"backoff,omitempty"`
	MaxConsecutiveFailures  int            `json:"max_consecutive_failures,omitempty"`
	Degraded                Degraded       `json:"degraded,omitempty"`
}

type Backoff struct {
	BaseMs int     `json:"base_ms,omitempty"`
	Factor float64 `json:"factor,omitempty"`
	MaxMs  int     `json:"max_ms,omitempty"`
	Jitter float64 `json:"jitter,omitempty"`
}

type Degraded struct {
	LossPct     int `json:"loss_pct,omitempty"`
	WindowS     int `json:"window_s,omitempty"`
	MinDownKbps int `json:"min_down_kbps,omitempty"`
	HoldS       int `json:"hold_s,omitempty"`
}

type Worker struct {
	Enabled   bool     `json:"enabled,omitempty"`
	Instances []WorkerInstance `json:"instances,omitempty"`
}

type WorkerInstance struct {
	URL           string `json:"url"`
	Protocol      string `json:"protocol,omitempty"`
	UUID          string `json:"uuid,omitempty"`
	Password      string `json:"password,omitempty"`
	Path          string `json:"path,omitempty"`
	SNI           string `json:"sni,omitempty"`
	DailyRequests int    `json:"daily_requests,omitempty"`
}

type Quota struct {
	Enabled             *bool    `json:"enabled,omitempty"`
	DailyBytes          int64    `json:"daily_bytes,omitempty"`
	RotateAfterFailures int      `json:"rotate_after_failures,omitempty"`
	CooldownMinutes     int      `json:"cooldown_minutes,omitempty"`
	Signals             []string `json:"signals,omitempty"`
}

type DNS struct {
	Mode      string   `json:"mode,omitempty"`
	Servers   []string `json:"servers,omitempty"`
	Bootstrap []string `json:"bootstrap,omitempty"`
}

type Routing struct {
	BypassIran        *bool    `json:"bypass_iran,omitempty"`
	BypassPrivate     *bool    `json:"bypass_private,omitempty"`
	BypassEndpointIPs *bool    `json:"bypass_endpoint_ips,omitempty"`
	ExcludedApps      []string `json:"excluded_apps,omitempty"`
}

type Log struct {
	Level     string `json:"level,omitempty"`
	File      string `json:"file,omitempty"`
	MaxFiles  int    `json:"max_files,omitempty"`
	MaxSizeMB int    `json:"max_size_mb,omitempty"`
	Redact    *bool  `json:"redact,omitempty"`
	Console   bool   `json:"console,omitempty"`
}

// Problems is a list of validation failures; it implements error.
type Problems []string

func (p Problems) Error() string { return strings.Join(p, "; ") }

// Parse decodes, defaults, normalizes and validates a JSON document.
func Parse(data []byte) (*File, error) {
	// A BOM and a trailing newline are common when the file came from Android
	// SharedPreferences or from a text editor.
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(data) == 0 {
		return nil, fmt.Errorf("config: empty document")
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var c File
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: trailing data after the JSON document")
	}

	if err := c.Finish(); err != nil {
		return nil, err
	}
	return &c, nil
}

// LoadFile reads a JSON file and parses it.
func LoadFile(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(data)
}

// Default returns a fully defaulted configuration.
func Default() *File {
	c := &File{Version: Version}
	_ = c.Finish()
	return c
}

// Finish applies defaults, normalizes the fallback chain and validates.
func (c *File) Finish() error {
	c.applyDefaults()
	c.Normalize()
	return c.Validate()
}

func (c *File) applyDefaults() {
	if c.Version == 0 {
		c.Version = Version
	}
	if c.Country == "" {
		c.Country = CountryAuto
	}
	if c.Mode == "" {
		c.Mode = "auto"
	}
	if len(c.FallbackChain) == 0 {
		c.FallbackChain = []string{StageWarpInWarp, StageWireGuard, StageMasqueH3, StageMasqueH2, StageWorker}
	}

	f := &c.Fragment
	if f.Strategy == "" {
		// "split" only makes sense when fragmentation is on; with fragment
		// disabled the honest value is "off" (no silent no-op strategy).
		if f.Enabled {
			f.Strategy = "split"
		} else {
			f.Strategy = "off"
		}
	}
	if f.Split.AtBytes == 0 {
		f.Split.AtBytes = 40
	}
	if f.Split.DelayMs == 0 {
		f.Split.DelayMs = 2
	}
	if f.Split.OnlyHandshake == nil {
		f.Split.OnlyHandshake = boolPtr(true)
	}
	if f.Split.AutoDisableAfter == 0 {
		f.Split.AutoDisableAfter = 2
	}
	if f.AWG.JunkPackets == 0 {
		f.AWG.JunkPackets = 3
	}
	if f.AWG.JunkMin == 0 {
		f.AWG.JunkMin = 40
	}
	if f.AWG.JunkMax == 0 {
		f.AWG.JunkMax = 120
	}
	if f.TLSSplitForWorker == nil {
		f.TLSSplitForWorker = boolPtr(true)
	}

	if c.Identity.AutoReregisterOn401 == nil {
		c.Identity.AutoReregisterOn401 = boolPtr(true)
	}
	if c.Identity.Reuse == nil {
		c.Identity.Reuse = boolPtr(true)
	}

	r := &c.Warp.Registration
	if r.APIBase == "" {
		r.APIBase = "https://api.cloudflareclient.com"
	}
	if len(r.APIVersions) == 0 {
		r.APIVersions = []string{"v0a5641", "v0a4471", "v0a2158"}
	}
	if r.UserAgent == "" {
		r.UserAgent = "WARP for Android"
	}
	if r.ClientVersion == "" {
		r.ClientVersion = "a-6.38.9-5641"
	}
	if r.DeviceModel == "" {
		r.DeviceModel = "PC"
	}
	if r.Locale == "" {
		r.Locale = "en_US"
	}
	if r.TimeoutMs == 0 {
		r.TimeoutMs = 20000
	}
	r.RegisterBackoff.applyDefaults(2000)

	w := &c.Warp.WG
	if w.MTU == 0 {
		w.MTU = 1280
	}
	if w.KeepaliveS == 0 {
		w.KeepaliveS = 25
	}
	if w.HandshakeTimeoutMs == 0 {
		w.HandshakeTimeoutMs = 3000
	}

	m := &c.Warp.Masque
	if m.SNI == "" {
		m.SNI = "consumer-masque.cloudflareclient.com"
	}
	if m.ConnectURI == "" {
		m.ConnectURI = "https://cloudflareaccess.com"
	}
	if len(m.Transport) == 0 {
		m.Transport = []string{"h3", "h2"}
	}
	if m.MTU == 0 {
		m.MTU = 1280
	}
	if m.InitialPacketSize == 0 {
		m.InitialPacketSize = 1350
	}
	if m.ConnectionIDLength == 0 {
		m.ConnectionIDLength = 20
	}
	if m.PinEndpointKey == nil {
		m.PinEndpointKey = boolPtr(true)
	}
	if m.IdleTimeoutS == 0 {
		m.IdleTimeoutS = 60
	}

	e := &c.Endpoints
	if e.Source == "" {
		e.Source = "auto"
	}
	if len(e.DirectoryURLs) == 0 && e.DirectoryURL == "" {
		e.DirectoryURLs = append([]string(nil), DefaultDirectoryURLs...)
	}
	if e.DirectoryTTLHours == 0 {
		e.DirectoryTTLHours = 24
	}
	if len(e.Ports) == 0 {
		e.Ports = []int{2408, 500, 1701, 4500}
	}
	if e.Probe.Mode == "" {
		e.Probe.Mode = "handshake"
	}
	if e.Probe.Concurrency == 0 {
		e.Probe.Concurrency = 16
	}
	if e.Probe.TimeoutMs == 0 {
		e.Probe.TimeoutMs = 2000
	}
	if e.VerifyEgress == nil {
		e.VerifyEgress = boolPtr(true)
	}
	if e.VerifyURL == "" {
		e.VerifyURL = "https://www.cloudflare.com/cdn-cgi/trace"
	}
	if e.OnVerifyFail == "" {
		e.OnVerifyFail = "fallback_auto"
	}
	if e.CacheTTLMinutes == 0 {
		e.CacheTTLMinutes = 360
	}

	en := &c.Engine
	if en.StageTimeoutMs == nil {
		en.StageTimeoutMs = map[string]int{}
	}
	for stage, ms := range map[string]int{
		StageWarpInWarp: 8000, StageWireGuard: 5000, StageMasqueH3: 6000, StageMasqueH2: 8000, StageWorker: 8000,
	} {
		if _, ok := en.StageTimeoutMs[stage]; !ok {
			en.StageTimeoutMs[stage] = ms
		}
	}
	if en.StageAttempts == nil {
		en.StageAttempts = map[string]int{}
	}
	for stage, n := range map[string]int{
		StageWarpInWarp: 1, StageWireGuard: 2, StageMasqueH3: 1, StageMasqueH2: 1, StageWorker: 2,
	} {
		if _, ok := en.StageAttempts[stage]; !ok {
			en.StageAttempts[stage] = n
		}
	}
	en.Backoff.applyDefaults(1000)
	if en.MaxConsecutiveFailures == 0 {
		en.MaxConsecutiveFailures = 8
	}
	if en.Degraded.LossPct == 0 {
		en.Degraded.LossPct = 20
	}
	if en.Degraded.WindowS == 0 {
		en.Degraded.WindowS = 30
	}
	if en.Degraded.MinDownKbps == 0 {
		en.Degraded.MinDownKbps = 64
	}
	if en.Degraded.HoldS == 0 {
		en.Degraded.HoldS = 60
	}

	for i := range c.Worker.Instances {
		inst := &c.Worker.Instances[i]
		if inst.Protocol == "" {
			inst.Protocol = "vless"
		}
		if inst.Path == "" {
			inst.Path = "/ws"
		}
		if inst.DailyRequests == 0 {
			inst.DailyRequests = 90000
		}
	}

	if c.Quota.Enabled == nil {
		c.Quota.Enabled = boolPtr(true)
	}
	if c.Quota.RotateAfterFailures == 0 {
		c.Quota.RotateAfterFailures = 3
	}
	if c.Quota.CooldownMinutes == 0 {
		c.Quota.CooldownMinutes = 30
	}
	if len(c.Quota.Signals) == 0 {
		c.Quota.Signals = []string{"http_429", "ws_close_1015", "throughput_floor", "trace_verify_fail"}
	}

	if c.DNS.Mode == "" {
		c.DNS.Mode = "through_tunnel"
	}
	if len(c.DNS.Servers) == 0 {
		c.DNS.Servers = []string{"1.1.1.1", "1.0.0.1"}
	}
	if len(c.DNS.Bootstrap) == 0 {
		c.DNS.Bootstrap = []string{"1.1.1.1", "9.9.9.9"}
	}

	if c.Routing.BypassIran == nil {
		c.Routing.BypassIran = boolPtr(true)
	}
	if c.Routing.BypassPrivate == nil {
		c.Routing.BypassPrivate = boolPtr(true)
	}
	if c.Routing.BypassEndpointIPs == nil {
		c.Routing.BypassEndpointIPs = boolPtr(true)
	}

	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.Log.MaxFiles == 0 {
		c.Log.MaxFiles = 5
	}
	if c.Log.MaxSizeMB == 0 {
		c.Log.MaxSizeMB = 1
	}
	if c.Log.Redact == nil {
		c.Log.Redact = boolPtr(true)
	}
}

func (b *Backoff) applyDefaults(baseMs int) {
	if b.BaseMs == 0 {
		b.BaseMs = baseMs
	}
	if b.Factor == 0 {
		b.Factor = 2
	}
	if b.MaxMs == 0 {
		b.MaxMs = 60000
	}
	if b.Jitter == 0 {
		b.Jitter = 0.2
	}
}

// Normalize dedupes the fallback chain, drops stages that are not available in
// this configuration and turns fragment off when it is disabled. It records
// what it changed in Warnings instead of failing: a chain that mentions an
// unavailable fallback is a normal, expected situation.
func (c *File) Normalize() {
	c.Warnings = nil

	if !c.Fragment.Enabled && c.Fragment.Strategy != "off" {
		c.Warnings = append(c.Warnings, fmt.Sprintf("fragment: strategy %q is ignored because fragment.enabled is false", c.Fragment.Strategy))
	}

	seen := make(map[string]bool, len(c.FallbackChain))
	chain := make([]string, 0, len(c.FallbackChain))
	for _, stage := range c.FallbackChain {
		if !validStage(stage) {
			// Keep it so Validate can report the typo.
			chain = append(chain, stage)
			continue
		}
		if seen[stage] {
			c.Warnings = append(c.Warnings, fmt.Sprintf("fallback_chain: duplicate stage %q ignored", stage))
			continue
		}
		if !c.stageAvailable(stage) {
			c.Warnings = append(c.Warnings, fmt.Sprintf("fallback_chain: stage %q is not configured and was dropped", stage))
			continue
		}
		seen[stage] = true
		chain = append(chain, stage)
	}
	c.FallbackChain = chain

	// Dedupe ports, keeping the configured order: it is a fallback order.
	ports := make([]int, 0, len(c.Endpoints.Ports))
	seenPort := make(map[int]bool, len(c.Endpoints.Ports))
	for _, p := range c.Endpoints.Ports {
		if seenPort[p] {
			c.Warnings = append(c.Warnings, fmt.Sprintf("endpoints.ports: duplicate port %d ignored", p))
			continue
		}
		seenPort[p] = true
		ports = append(ports, p)
	}
	c.Endpoints.Ports = ports

	// One list is authoritative; the single URL stays supported as shorthand.
	urls := make([]string, 0, len(c.Endpoints.DirectoryURLs)+1)
	seenURL := make(map[string]bool, len(c.Endpoints.DirectoryURLs)+1)
	if c.Endpoints.DirectoryURL != "" {
		urls = append(urls, c.Endpoints.DirectoryURL)
		seenURL[c.Endpoints.DirectoryURL] = true
	}
	for _, u := range c.Endpoints.DirectoryURLs {
		if seenURL[u] {
			c.Warnings = append(c.Warnings, fmt.Sprintf("endpoints.directory_urls: duplicate %q ignored", u))
			continue
		}
		seenURL[u] = true
		urls = append(urls, u)
	}
	if len(urls) == 0 {
		urls = append(urls, DefaultDirectoryURLs...)
	}
	c.Endpoints.DirectoryURLs = urls

	if c.Mode == StageWorker && !c.WorkerReady() {
		c.Warnings = append(c.Warnings, "worker: enabled mode but no instance is configured")
	}
}

// WorkerReady reports whether the Worker route can be used at all.
func (c *File) WorkerReady() bool {
	if !c.Worker.Enabled {
		return false
	}
	for _, inst := range c.Worker.Instances {
		if inst.URL != "" {
			return true
		}
	}
	return false
}

func (c *File) stageAvailable(stage string) bool {
	switch stage {
	case StageWarpInWarp, StageWireGuard, StageMasqueH3, StageMasqueH2:
		return true
	case StageWorker:
		return c.WorkerReady()
	default:
		return false
	}
}

// Validate reports every problem it finds instead of stopping at the first one.
func (c *File) Validate() error {
	var p Problems

	// 1. version
	if c.Version != Version {
		p = append(p, fmt.Sprintf("version: unsupported %d (expected %d)", c.Version, Version))
	}

	// 2. country
	if c.Country != CountryAuto && !countryPattern.MatchString(c.Country) {
		p = append(p, fmt.Sprintf("country: %q is neither %q nor an uppercase ISO-3166 alpha-2 code", c.Country, CountryAuto))
	}

	// 3. mode
	if !validMode(c.Mode) {
		p = append(p, fmt.Sprintf("mode: %q is not one of auto, wireguard, masque, warpinwarp, worker", c.Mode))
	}
	if c.Mode == StageWorker && !c.WorkerReady() {
		p = append(p, "mode: worker needs worker.enabled with at least one instance")
	}
	if c.Mode == "masque" && len(c.Warp.Masque.Transport) == 0 {
		p = append(p, "mode: masque needs warp.masque.transport")
	}
	if c.Mode == StageWarpInWarp && c.Warp.WG.MTU < 1140 {
		p = append(p, "mode: warpinwarp needs warp.wg.mtu >= 1140 so the inner tunnel fits")
	}

	// 4. fallback chain
	if len(c.FallbackChain) == 0 {
		p = append(p, "fallback_chain: no usable stage left")
	}
	for _, stage := range c.FallbackChain {
		if !validStage(stage) {
			p = append(p, fmt.Sprintf("fallback_chain: unknown stage %q", stage))
		}
	}

	// 5. MTUs
	if c.Warp.WG.MTU < 1080 || c.Warp.WG.MTU > 1420 {
		p = append(p, fmt.Sprintf("warp.wg.mtu: %d is outside 1080..1420", c.Warp.WG.MTU))
	}
	if c.Warp.Masque.MTU < 1080 || c.Warp.Masque.MTU > 1420 {
		p = append(p, fmt.Sprintf("warp.masque.mtu: %d is outside 1080..1420", c.Warp.Masque.MTU))
	}
	if c.Warp.Masque.IdleTimeoutS < 10 || c.Warp.Masque.IdleTimeoutS > 600 {
		p = append(p, fmt.Sprintf("warp.masque.idle_timeout_s: %d is outside 10..600", c.Warp.Masque.IdleTimeoutS))
	}
	if c.Warp.WG.HandshakeTimeoutMs < 500 || c.Warp.WG.HandshakeTimeoutMs > 15000 {
		p = append(p, fmt.Sprintf("warp.wg.handshake_timeout_ms: %d is outside 500..15000", c.Warp.WG.HandshakeTimeoutMs))
	}

	// 6. QUIC datagram must be able to carry a full tunnel packet
	if room := c.Warp.Masque.MTU + QuicOverhead; c.Warp.Masque.InitialPacketSize < room {
		p = append(p, fmt.Sprintf("warp.masque.initial_packet_size: %d is smaller than mtu+%d (%d); a full tunnel packet would not fit in one QUIC datagram",
			c.Warp.Masque.InitialPacketSize, QuicOverhead, room))
	}
	if c.Warp.Masque.ConnectionIDLength < 4 || c.Warp.Masque.ConnectionIDLength > 20 {
		p = append(p, fmt.Sprintf("warp.masque.connection_id_length: %d is outside 4..20", c.Warp.Masque.ConnectionIDLength))
	}
	for _, t := range c.Warp.Masque.Transport {
		if t != "h3" && t != "h2" {
			p = append(p, fmt.Sprintf("warp.masque.transport: unknown transport %q (want h3 or h2)", t))
		}
	}

	// 7. endpoint ports
	if len(c.Endpoints.Ports) == 0 {
		p = append(p, "endpoints.ports: at least one port is required")
	}
	if len(c.Endpoints.Ports) > 16 {
		p = append(p, fmt.Sprintf("endpoints.ports: %d ports is more than 16", len(c.Endpoints.Ports)))
	}
	for _, port := range c.Endpoints.Ports {
		if port < 1 || port > 65535 {
			p = append(p, fmt.Sprintf("endpoints.ports: %d is not a UDP port", port))
		}
	}
	if c.Endpoints.Probe.Mode != "handshake" && c.Endpoints.Probe.Mode != "trace" {
		p = append(p, fmt.Sprintf("endpoints.probe.mode: %q is not handshake or trace", c.Endpoints.Probe.Mode))
	}
	if len(c.Endpoints.DirectoryURLs) > 8 {
		p = append(p, fmt.Sprintf("endpoints.directory_urls: %d mirrors is more than 8", len(c.Endpoints.DirectoryURLs)))
	}
	for _, u := range c.Endpoints.DirectoryURLs {
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			p = append(p, fmt.Sprintf("endpoints.directory_urls: %q is not an http(s) URL", u))
		}
	}
	if c.Endpoints.OnVerifyFail != "fallback_auto" && c.Endpoints.OnVerifyFail != "fail" {
		p = append(p, fmt.Sprintf("endpoints.on_verify_fail: %q is not fallback_auto or fail", c.Endpoints.OnVerifyFail))
	}

	// 8. fragment
	switch c.Fragment.Strategy {
	case "off", "split":
	case "awg":
		if !c.Fragment.Enabled {
			p = append(p, "fragment: strategy awg needs fragment.enabled")
		}
		if !AWGBuilt {
			p = append(p, "fragment: strategy awg needs a build with -tags awg")
		}
	default:
		p = append(p, fmt.Sprintf("fragment.strategy: %q is not off, split or awg", c.Fragment.Strategy))
	}
	if c.Fragment.Enabled && c.Fragment.Strategy == "off" {
		p = append(p, "fragment: enabled but strategy is off")
	}
	if c.Fragment.Split.AtBytes < 16 || c.Fragment.Split.AtBytes > 120 {
		p = append(p, fmt.Sprintf("fragment.split.at_bytes: %d is outside 16..120", c.Fragment.Split.AtBytes))
	}
	if c.Fragment.AWG.JunkMin > c.Fragment.AWG.JunkMax {
		p = append(p, "fragment.awg: junk_min is larger than junk_max")
	}

	// 9. registration values
	for _, v := range c.Warp.Registration.APIVersions {
		if !apiVersionPattern.MatchString(v) {
			p = append(p, fmt.Sprintf("warp.registration.api_versions: %q does not look like v0a1234", v))
		}
	}
	if c.Warp.Registration.TimeoutMs < 1000 {
		p = append(p, "warp.registration.timeout_ms: must be at least 1000")
	}

	// 10. engine
	for stage, ms := range c.Engine.StageTimeoutMs {
		if !validStage(stage) {
			p = append(p, fmt.Sprintf("engine.stage_timeout_ms: unknown stage %q", stage))
		}
		if ms < 0 {
			p = append(p, fmt.Sprintf("engine.stage_timeout_ms.%s: must not be negative", stage))
		}
	}
	for stage, n := range c.Engine.StageAttempts {
		if !validStage(stage) {
			p = append(p, fmt.Sprintf("engine.stage_attempts: unknown stage %q", stage))
		}
		if n < 1 {
			p = append(p, fmt.Sprintf("engine.stage_attempts.%s: must be at least 1", stage))
		}
	}
	if c.Engine.Backoff.Factor < 1.1 {
		p = append(p, "engine.backoff.factor: must be at least 1.1")
	}
	if c.Engine.Backoff.MaxMs < c.Engine.Backoff.BaseMs {
		p = append(p, "engine.backoff.max_ms: must not be smaller than base_ms")
	}
	if c.Engine.Backoff.Jitter < 0 || c.Engine.Backoff.Jitter > 1 {
		p = append(p, "engine.backoff.jitter: must be between 0 and 1")
	}

	// 11. a country label is only claimed with trace verification
	if c.Country != CountryAuto && !c.VerifyEgress() {
		p = append(p, "endpoints.verify_egress: must be true when country is not auto (the UI only claims a country after cdn-cgi/trace confirms it)")
	}

	if len(p) > 0 {
		return p
	}
	return nil
}

// VerifyEgress reports whether the resolved country is confirmed through trace.
func (c *File) VerifyEgress() bool {
	return c.Endpoints.VerifyEgress == nil || *c.Endpoints.VerifyEgress
}

// LogConsole reports whether log lines also go to stdout (devtool only).
func (c *File) LogConsole() bool { return c.Log.Console }

func validStage(stage string) bool {
	switch stage {
	case StageWarpInWarp, StageWireGuard, StageMasqueH3, StageMasqueH2, StageWorker:
		return true
	}
	return false
}

func validMode(mode string) bool {
	switch mode {
	case "auto", StageWireGuard, "masque", StageWarpInWarp, StageWorker:
		return true
	}
	return false
}

func boolPtr(v bool) *bool { return &v }
