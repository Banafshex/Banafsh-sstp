package register

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func testIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.New()
	if err != nil {
		t.Fatalf("identity.New: %v", err)
	}
	return id
}

func TestRegisterSuccess(t *testing.T) {
	var gotPath string
	var gotHeader http.Header
	var gotBody regRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotHeader = r.Header.Clone()
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(readFixture(t, "reg_v0a5641.json"))
	}))
	defer srv.Close()

	client := New(Options{BaseURL: srv.URL, Versions: []string{"v0a5641"}, HTTP: srv.Client()})
	device, err := client.Register(context.Background(), testIdentity(t))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	if gotPath != "/v0a5641/reg" {
		t.Errorf("path = %q, want /v0a5641/reg", gotPath)
	}
	if ua := gotHeader.Get("User-Agent"); ua != "WARP for Android" {
		t.Errorf("user agent = %q, want the WARP client one", ua)
	}
	if v := gotHeader.Get("CF-Client-Version"); v == "" {
		t.Error("CF-Client-Version header is missing")
	}
	if ct := gotHeader.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("content type = %q", ct)
	}

	if gotBody.KeyType != "curve25519" || gotBody.TunnelType != "wireguard" {
		t.Errorf("key/tunnel type = %q/%q", gotBody.KeyType, gotBody.TunnelType)
	}
	if len(gotBody.InstallID) != 22 {
		t.Errorf("install_id = %q (%d chars), want 22", gotBody.InstallID, len(gotBody.InstallID))
	}
	if len(gotBody.SerialNumber) != 16 {
		t.Errorf("serial_number = %q (%d chars), want 16 hex chars", gotBody.SerialNumber, len(gotBody.SerialNumber))
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", gotBody.TOS); err != nil {
		t.Errorf("tos %q is not RFC3339 with milliseconds: %v", gotBody.TOS, err)
	}
	if len(gotBody.Key) != 44 {
		t.Errorf("key %q is %d chars, want the 44 chars of a base64 Curve25519 key", gotBody.Key, len(gotBody.Key))
	}

	if device.ID != "7c3a4e5e-1111-4222-8333-944455556666" {
		t.Errorf("id = %q", device.ID)
	}
	if device.Token == "" {
		t.Error("token is empty")
	}
	if device.Endpoint != "162.159.193.5:2408" {
		t.Errorf("endpoint = %q, want 162.159.193.5:2408 (port 0 becomes 2408)", device.Endpoint)
	}
	if device.EndpointV6 != "[2606:4700:100::a29f:c005]:2408" {
		t.Errorf("endpoint v6 = %q", device.EndpointV6)
	}
	if device.IPv4 != "172.16.0.2" {
		t.Errorf("ipv4 = %q", device.IPv4)
	}
	if device.PeerPublicKey != "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=" {
		t.Errorf("peer public key = %q", device.PeerPublicKey)
	}
	if !device.WarpEnabled {
		t.Error("warp_enabled should be true")
	}
	if device.APIVersion != "v0a5641" {
		t.Errorf("api version = %q", device.APIVersion)
	}
	if want := []byte{0x01, 0x02, 0x03}; string(device.Reserved) != string(want) {
		t.Errorf("reserved = % x, want % x", device.Reserved, want)
	}
	if len(device.Ports) != 4 || device.Ports[0] != 2408 {
		t.Errorf("ports = %v", device.Ports)
	}
}

func TestRegisterNormalizesZeroPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(readFixture(t, "reg_port_zero.json"))
	}))
	defer srv.Close()

	client := New(Options{BaseURL: srv.URL, Versions: []string{"v0a4471"}, HTTP: srv.Client()})
	device, err := client.Register(context.Background(), testIdentity(t))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	if device.Endpoint != "162.159.192.9:2408" {
		t.Errorf("endpoint = %q", device.Endpoint)
	}
	if device.IPv6 != "" {
		t.Errorf("ipv6 = %q, want empty", device.IPv6)
	}
	if want := []byte{0xd5, 0xad, 0x9b}; string(device.Reserved) != string(want) {
		t.Errorf("reserved = % x, want % x", device.Reserved, want)
	}
}

func TestRegisterFallsBackToTheNextAPIVersion(t *testing.T) {
	var paths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if strings.Contains(r.URL.Path, "v0a5641") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write(readFixture(t, "reg_error.json"))
			return
		}
		_, _ = w.Write(readFixture(t, "reg_v0a5641.json"))
	}))
	defer srv.Close()

	client := New(Options{
		BaseURL:  srv.URL,
		Versions: []string{"v0a5641", "v0a4471"},
		HTTP:     srv.Client(),
	})
	device, err := client.Register(context.Background(), testIdentity(t))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	if device.APIVersion != "v0a4471" {
		t.Errorf("api version = %q, want v0a4471", device.APIVersion)
	}
	if len(paths) != 2 {
		t.Fatalf("requested %v, want two attempts", paths)
	}
}

func TestRegisterRateLimitStopsTheWalk(t *testing.T) {
	var calls int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errors":[{"message":"too many requests"}]}`))
	}))
	defer srv.Close()

	client := New(Options{
		BaseURL:  srv.URL,
		Versions: []string{"v0a5641", "v0a4471"},
		HTTP:     srv.Client(),
	})
	_, err := client.Register(context.Background(), testIdentity(t))

	if !IsKind(err, KindRateLimited) {
		t.Fatalf("kind = %v, want rate_limited (%v)", err, err)
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatal("error is not *Error")
	}
	if apiErr.RetryAfter != 7*time.Second {
		t.Errorf("retry after = %s, want 7s", apiErr.RetryAfter)
	}
	if calls != 1 {
		t.Errorf("made %d requests, want 1: another API version cannot fix a rate limit", calls)
	}
}

func TestRegisterAllVersionsFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := New(Options{
		BaseURL:  srv.URL,
		Versions: []string{"v0a5641", "v0a4471", "v0a2158"},
		HTTP:     srv.Client(),
	})
	_, err := client.Register(context.Background(), testIdentity(t))
	if !IsKind(err, KindAllVersions) {
		t.Fatalf("kind = %T %v, want all_versions", err, err)
	}
	if !strings.Contains(err.Error(), "no API version worked") {
		t.Errorf("message = %q", err.Error())
	}
}

func TestRegisterErrorsEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(readFixture(t, "reg_error.json"))
	}))
	defer srv.Close()

	client := New(Options{BaseURL: srv.URL, Versions: []string{"v0a5641"}, HTTP: srv.Client()})
	_, err := client.Register(context.Background(), testIdentity(t))

	if !IsKind(err, KindBadResponse) {
		t.Fatalf("kind = %v (%v), want bad_response", err, err)
	}
	if !strings.Contains(err.Error(), "The public key is invalid") {
		t.Errorf("message = %q, want the API message to be surfaced", err.Error())
	}
}

func TestRegisterRejectsHugeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.CopyN(w, strings.NewReader(strings.Repeat("a", MaxBody+1024)), MaxBody+1024)
	}))
	defer srv.Close()

	client := New(Options{BaseURL: srv.URL, Versions: []string{"v0a5641"}, HTTP: srv.Client()})
	_, err := client.Register(context.Background(), testIdentity(t))
	if !IsKind(err, KindBadResponse) {
		t.Fatalf("kind = %v (%v), want bad_response", err, err)
	}
	if !strings.Contains(err.Error(), "1 MB") {
		t.Errorf("message = %q", err.Error())
	}
}

func TestRegisterWithoutPeer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"x","token":"y","config":{"peers":[]}}`))
	}))
	defer srv.Close()

	client := New(Options{BaseURL: srv.URL, Versions: []string{"v0a5641"}, HTTP: srv.Client()})
	_, err := client.Register(context.Background(), testIdentity(t))
	if !IsKind(err, KindBadResponse) {
		t.Fatalf("kind = %v (%v), want bad_response", err, err)
	}
}

func TestNormalizeEndpoint(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"162.159.193.5:0", "162.159.193.5:2408", false},
		{"162.159.193.5", "162.159.193.5:2408", false},
		{"162.159.193.5:500", "162.159.193.5:500", false},
		{"engage.cloudflareclient.com:2408", "engage.cloudflareclient.com:2408", false},
		{"[2606:4700:100::a29f:c005]:0", "[2606:4700:100::a29f:c005]:2408", false},
		{"[2606:4700:100::a29f:c005]", "[2606:4700:100::a29f:c005]:2408", false},
		{"2606:4700:100::a29f:c005", "[2606:4700:100::a29f:c005]:2408", false},
		{"", "", true},
		{"host:70000", "", true},
		{"host:notaport", "", true},
	}

	for _, tc := range cases {
		got, err := NormalizeEndpoint(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: expected an error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q => %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReservedFromClientID(t *testing.T) {
	if got := ReservedFromClientID("AQID"); string(got) != string([]byte{1, 2, 3}) {
		t.Errorf("reserved = % x", got)
	}
	if got := ReservedFromClientID("AQIDBA=="); string(got) != string([]byte{1, 2, 3}) {
		t.Errorf("reserved from a longer id = % x, want the first three bytes", got)
	}
	if got := ReservedFromClientID("not base64 !!"); got != nil {
		t.Errorf("invalid client_id gave % x, want nil", got)
	}
	if got := ReservedFromClientID(""); got != nil {
		t.Errorf("empty client_id gave % x, want nil", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("7"); got != 7*time.Second {
		t.Errorf("seconds: %s", got)
	}
	if got := parseRetryAfter(""); got != 0 {
		t.Errorf("empty: %s", got)
	}
	if got := parseRetryAfter("soon"); got != 0 {
		t.Errorf("garbage: %s", got)
	}
	future := time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(future); got <= 0 || got > 30*time.Second {
		t.Errorf("http date: %s", got)
	}
}

func TestDeviceStore(t *testing.T) {
	dir := t.TempDir()

	if _, err := LoadDevice(dir); err == nil {
		t.Fatal("expected an error when no device is stored")
	}

	device := &Device{
		ID:            "id-1",
		Token:         "token-1",
		PeerPublicKey: "peer",
		Endpoint:      "162.159.193.5:2408",
		Reserved:      []byte{9, 8, 7},
		CreatedAt:     time.Now().UTC(),
	}
	if err := SaveDevice(dir, device); err != nil {
		t.Fatalf("SaveDevice: %v", err)
	}

	info, err := os.Stat(filepath.Join(dir, DeviceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permissions = %o, want 600", perm)
	}

	loaded, err := LoadDevice(dir)
	if err != nil {
		t.Fatalf("LoadDevice: %v", err)
	}
	if loaded.ID != device.ID || loaded.Token != device.Token {
		t.Fatal("loaded device differs")
	}
	if string(loaded.Reserved) != string(device.Reserved) {
		t.Errorf("reserved = % x, want % x", loaded.Reserved, device.Reserved)
	}

	if err := SaveDevice(dir, &Device{ID: "x"}); err == nil {
		t.Fatal("saving a device without a token must fail")
	}
	if err := RemoveDevice(dir); err != nil {
		t.Fatalf("RemoveDevice: %v", err)
	}
	if DeviceExists(dir) {
		t.Fatal("device still exists after RemoveDevice")
	}
}

func TestRegisterRequiresIdentity(t *testing.T) {
	client := New(Options{})
	if _, err := client.Register(context.Background(), nil); err == nil {
		t.Fatal("expected an error without an identity")
	}
}
