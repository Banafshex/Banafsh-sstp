// Package register talks to the Cloudflare WARP client API that the official
// apps use. It is not a documented, stable interface: the version segment of
// the path changes from time to time (v0a2158, v0a4471, v0a5641 ...), so the
// client walks a configurable list of versions and treats 400/403/404/405 as
// "this version is gone, try the next one".
package register

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
)

const (
	// DefaultPort is the WARP WireGuard port used when the API answers with 0.
	DefaultPort = 2408

	// MaxBody caps the response. A 10 MB "success" body is an attack, not a
	// configuration.
	MaxBody = 1 << 20

	// ReservedLen is the length of the WireGuard reserved field WARP uses to
	// carry the first bytes of client_id.
	ReservedLen = 3
)

// Kind classifies an API failure so callers can react (back off, re-register,
// switch protocol) without matching on strings.
type Kind string

const (
	KindTransport  Kind = "transport"
	KindVersionGone Kind = "version_gone"
	KindRateLimited Kind = "rate_limited"
	KindAuth       Kind = "auth"
	KindServer     Kind = "server"
	KindBadResponse Kind = "bad_response"
	KindAllVersions Kind = "all_versions"
)

// Error is a classified API error.
type Error struct {
	Kind       Kind
	Version    string
	Status     int
	Message    string
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("register: ")
	if e.Kind != "" {
		b.WriteString(string(e.Kind))
		b.WriteString(": ")
	}
	if e.Version != "" {
		b.WriteString(e.Version)
		b.WriteString(": ")
	}
	if e.Status != 0 {
		b.WriteString("http ")
		b.WriteString(strconv.Itoa(e.Status))
		b.WriteString(": ")
	}
	if e.Message != "" {
		b.WriteString(e.Message)
	} else if e.Err != nil {
		b.WriteString(e.Err.Error())
	}
	return strings.TrimRight(b.String(), ": ")
}

func (e *Error) Unwrap() error { return e.Err }

// IsKind reports whether err (or anything it wraps) is of the given kind.
func IsKind(err error, kind Kind) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind == kind
	}
	return false
}

// Device is the registered WARP device: everything needed to build a WireGuard
// interface, plus the bearer token for later API calls.
type Device struct {
	ID            string    `json:"id"`
	Token         string    `json:"token"`
	ClientID      string    `json:"client_id"`
	PeerPublicKey string    `json:"peer_public_key"`
	Endpoint      string    `json:"endpoint"`            // normalized "host:port"
	EndpointV6    string    `json:"endpoint_v6,omitempty"`
	Ports         []int     `json:"ports,omitempty"`
	IPv4          string    `json:"ipv4"`
	IPv6          string    `json:"ipv6,omitempty"`
	Reserved      []byte    `json:"reserved"`            // 0..3 bytes from client_id
	WarpEnabled   bool      `json:"warp_enabled"`
	CreatedAt     time.Time `json:"created_at"`
	APIVersion    string    `json:"api_version"`
}

// Options configures a Client. Zero values fall back to the defaults of the
// current Android WARP client.
type Options struct {
	BaseURL       string
	Versions      []string
	UserAgent     string
	ClientVersion string
	DeviceModel   string
	Locale        string
	Timeout       time.Duration
	HTTP          *http.Client
	Now           func() time.Time
	Random        io.Reader
}

// Client registers devices.
type Client struct {
	opts Options
	http *http.Client
	now  func() time.Time
	rnd  io.Reader
}

// New builds a client, filling in defaults.
func New(opts Options) *Client {
	if opts.BaseURL == "" {
		opts.BaseURL = "https://api.cloudflareclient.com"
	}
	opts.BaseURL = strings.TrimRight(opts.BaseURL, "/")
	if len(opts.Versions) == 0 {
		opts.Versions = []string{"v0a5641", "v0a4471", "v0a2158"}
	}
	if opts.UserAgent == "" {
		opts.UserAgent = "WARP for Android"
	}
	if opts.ClientVersion == "" {
		opts.ClientVersion = "a-6.38.9-5641"
	}
	if opts.DeviceModel == "" {
		opts.DeviceModel = "PC"
	}
	if opts.Locale == "" {
		opts.Locale = "en_US"
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 20 * time.Second
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.Random == nil {
		opts.Random = rand.New(rand.NewSource(time.Now().UnixNano()))
	}

	httpClient := opts.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: opts.Timeout}
	}

	return &Client{opts: opts, http: httpClient, now: opts.Now, rnd: opts.Random}
}

type regRequest struct {
	Key          string `json:"key"`
	KeyType      string `json:"key_type"`
	TunnelType   string `json:"tunnel_type"`
	InstallID    string `json:"install_id"`
	FCMToken     string `json:"fcm_token"`
	TOS          string `json:"tos"`
	Model        string `json:"model"`
	SerialNumber string `json:"serial_number"`
	Locale       string `json:"locale"`
}

type regResponse struct {
	ID          string `json:"id"`
	Token       string `json:"token"`
	WarpEnabled bool   `json:"warp_enabled"`
	Success     *bool  `json:"success"`
	Errors      []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Config struct {
		ClientID string `json:"client_id"`
		Peers    []struct {
			PublicKey string `json:"public_key"`
			Endpoint  struct {
				V4    string `json:"v4"`
				V6    string `json:"v6"`
				Host  string `json:"host"`
				Ports []int  `json:"ports"`
			} `json:"endpoint"`
		} `json:"peers"`
		Interface struct {
			Addresses struct {
				V4 string `json:"v4"`
				V6 string `json:"v6"`
			} `json:"addresses"`
		} `json:"interface"`
	} `json:"config"`
}

// Register creates a new device for the given identity.
//
// The caller decides whether to reuse an existing device (identity.Reuse) or to
// register a fresh one; this function always creates a new record.
func (c *Client) Register(ctx context.Context, id *identity.Identity) (*Device, error) {
	if id == nil {
		return nil, errors.New("register: identity is required")
	}
	if err := id.Validate(); err != nil {
		return nil, err
	}

	body, err := c.buildRequest(id)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for _, version := range c.opts.Versions {
		device, err := c.registerOnce(ctx, version, body)
		if err == nil {
			return device, nil
		}
		lastErr = err

		switch {
		case IsKind(err, KindRateLimited), IsKind(err, KindAuth),
			IsKind(err, KindTransport), IsKind(err, KindBadResponse):
			// Only "this API version is gone" is worth another attempt. A rate
			// limit, a rejected token, an unreachable host or a response we could
			// not parse will look the same on every version.
			return nil, err
		}
	}

	return nil, &Error{
		Kind:    KindAllVersions,
		Message: fmt.Sprintf("no API version worked (tried %s)", strings.Join(c.opts.Versions, ", ")),
		Err:     lastErr,
	}
}

func (c *Client) registerOnce(ctx context.Context, version string, body []byte) (*Device, error) {
	url := c.opts.BaseURL + "/" + version + "/reg"

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Kind: KindTransport, Version: version, Err: err}
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.opts.UserAgent)
	req.Header.Set("CF-Client-Version", c.opts.ClientVersion)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &Error{Kind: KindTransport, Version: version, Err: err}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, &Error{Kind: KindTransport, Version: version, Err: err}
	}
	if len(data) > MaxBody {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: "response body is larger than 1 MB"}
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		device, err := c.parseDevice(version, data)
		if err != nil {
			return nil, err
		}
		return device, nil

	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed:
		// The API version segment changed; the caller walks to the next one.
		return nil, &Error{
			Kind:    KindVersionGone,
			Version: version,
			Status:  resp.StatusCode,
			Message: apiMessage(data),
		}

	case http.StatusUnauthorized:
		return nil, &Error{Kind: KindAuth, Version: version, Status: resp.StatusCode, Message: apiMessage(data)}

	case http.StatusTooManyRequests:
		return nil, &Error{
			Kind:       KindRateLimited,
			Version:    version,
			Status:     resp.StatusCode,
			Message:    apiMessage(data),
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}

	default:
		return nil, &Error{Kind: KindServer, Version: version, Status: resp.StatusCode, Message: apiMessage(data)}
	}
}

func (c *Client) buildRequest(id *identity.Identity) ([]byte, error) {
	installID, err := randomAlnum(c.rnd, 22)
	if err != nil {
		return nil, err
	}
	serial, err := randomHex(c.rnd, 8)
	if err != nil {
		return nil, err
	}

	wire, err := id.PublicBytes()
	if err != nil {
		return nil, err
	}

	return json.Marshal(regRequest{
		Key:          base64.StdEncoding.EncodeToString(wire),
		KeyType:      "curve25519",
		TunnelType:   "wireguard",
		InstallID:    installID,
		FCMToken:     "",
		TOS:          c.now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Model:        c.opts.DeviceModel,
		SerialNumber: serial,
		Locale:       c.opts.Locale,
	})
}

func (c *Client) parseDevice(version string, data []byte) (*Device, error) {
	var r regResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: "response is not JSON", Err: err}
	}

	if msg := apiMessage(data); msg != "" && (r.ID == "" || r.Token == "") {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: msg}
	}
	if r.ID == "" || r.Token == "" {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: "response carries no id or token"}
	}
	if len(r.Errors) > 0 {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: apiMessage(data)}
	}
	if len(r.Config.Peers) == 0 {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: "response carries no peer"}
	}

	peer := r.Config.Peers[0]
	if peer.PublicKey == "" {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: "peer carries no public key"}
	}

	raw := peer.Endpoint.V4
	if raw == "" {
		raw = peer.Endpoint.Host
	}
	endpoint, err := NormalizeEndpoint(raw)
	if err != nil {
		return nil, &Error{Kind: KindBadResponse, Version: version, Message: err.Error()}
	}

	endpointV6 := ""
	if peer.Endpoint.V6 != "" {
		if v6, err := NormalizeEndpoint(peer.Endpoint.V6); err == nil {
			endpointV6 = v6
		}
	}

	return &Device{
		ID:            r.ID,
		Token:         r.Token,
		ClientID:      r.Config.ClientID,
		PeerPublicKey: peer.PublicKey,
		Endpoint:      endpoint,
		EndpointV6:    endpointV6,
		Ports:         peer.Endpoint.Ports,
		IPv4:          r.Config.Interface.Addresses.V4,
		IPv6:          r.Config.Interface.Addresses.V6,
		Reserved:      ReservedFromClientID(r.Config.ClientID),
		WarpEnabled:   r.WarpEnabled,
		CreatedAt:     c.now(),
		APIVersion:    version,
	}, nil
}

// NormalizeEndpoint accepts "1.2.3.4", "1.2.3.4:0", "1.2.3.4:2408",
// "[2606:4700::1]:0" or "host:port" and returns "host:2408" when the port is
// missing or zero. The official client does the same: the API hands out an
// anycast host and leaves the port to the client.
func NormalizeEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("endpoint is empty")
	}

	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		// No port at all: a bare IP (v4 or bracketed v6) or a hostname.
		host = strings.Trim(raw, "[]")
		port = ""
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "", fmt.Errorf("endpoint %q has no host", raw)
	}

	if port == "" || port == "0" {
		port = strconv.Itoa(DefaultPort)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("endpoint %q has an invalid port", raw)
	}
	return net.JoinHostPort(host, port), nil
}

// ReservedFromClientID returns the first three bytes of the base64 client_id.
// Some WARP deployments use this reserved field to tell clients apart; sending
// it is harmless when it is not needed.
func ReservedFromClientID(clientID string) []byte {
	if clientID == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(clientID)
	if err != nil {
		return nil
	}
	if len(raw) > ReservedLen {
		raw = raw[:ReservedLen]
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	return out
}

// apiMessage extracts a human readable message from either the
// {"errors":[{"message":...}]} envelope or a plain body.
func apiMessage(data []byte) string {
	var envelope struct {
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &envelope); err == nil && len(envelope.Errors) > 0 {
		parts := make([]string, 0, len(envelope.Errors))
		for _, e := range envelope.Errors {
			if e.Message != "" {
				parts = append(parts, e.Message)
			} else if e.Code != "" {
				parts = append(parts, e.Code)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}

	text := strings.TrimSpace(string(data))
	if len(text) > 300 {
		text = text[:300] + "..."
	}
	return text
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		d := time.Until(when)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}

const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func randomAlnum(r io.Reader, n int) (string, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("register: random source: %w", err)
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = alnum[int(b)%len(alnum)]
	}
	return string(out), nil
}

func randomHex(r io.Reader, n int) (string, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("register: random source: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
