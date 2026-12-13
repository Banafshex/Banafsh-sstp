package logx

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestLogger(t *testing.T, opts Options) *Logger {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	l, err := New(opts)
	if err != nil {
		t.Fatalf("logx.New: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	return string(data)
}

func TestRedactsSensitiveKeys(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelInfo})
	secret := "eyJhbGciOiJIUzI1NiJ9.super-secret-token"

	l.Info("device.registered",
		Field{Key: "token", Value: secret},
		Field{Key: "private_key", Value: "cHJpdmF0ZS1rZXktZm9yLXRlc3Rz"},
		Field{Key: "device", Value: "id-1"},
	)

	content := readLog(t, l.Path())
	if strings.Contains(content, secret) {
		t.Fatalf("token leaked into the log: %s", content)
	}
	if strings.Contains(content, "cHJpdmF0ZS1rZXktZm9yLXRlc3Rz") {
		t.Fatalf("private key leaked into the log: %s", content)
	}
	if !strings.Contains(content, "id-1") {
		t.Fatalf("non-sensitive fields must survive: %s", content)
	}
	if !strings.Contains(content, `"token":"***"`) {
		t.Fatalf("token field is not marked: %s", content)
	}
}

func TestScrubsRegisteredSecrets(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelInfo})
	const secret = "abcdefghijklmnop"
	l.RegisterSecret(secret)

	// A library that formats a token into an error must not defeat redaction.
	l.Warn("masque.connect", Field{Key: "err", Value: "access denied for bearer " + secret})
	l.Warn("masque.connect", Field{Key: "msg", Value: "token " + secret + " rejected"})

	content := readLog(t, l.Path())
	if strings.Contains(content, secret) {
		t.Fatalf("registered secret leaked: %s", content)
	}
	if !strings.Contains(content, "***") {
		t.Fatalf("scrubbed value is not marked: %s", content)
	}
}

func TestRedactionCanBeTurnedOff(t *testing.T) {
	off := false
	l := newTestLogger(t, Options{Level: LevelInfo, Redact: &off})
	l.Info("x", Field{Key: "token", Value: "visible-token-value"})

	if !strings.Contains(readLog(t, l.Path()), "visible-token-value") {
		t.Fatal("redact=false must keep the value, otherwise debugging is impossible")
	}
}

func TestLevelFilter(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelWarn})
	l.Info("info.event")
	l.Warn("warn.event")

	content := readLog(t, l.Path())
	if strings.Contains(content, "info.event") {
		t.Fatalf("info event written at warn level: %s", content)
	}
	if !strings.Contains(content, "warn.event") {
		t.Fatalf("warn event missing: %s", content)
	}
}

func TestRotation(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelInfo, MaxSizeBytes: 300, MaxFiles: 3})
	for i := 0; i < 30; i++ {
		l.Info("route.attempt", Field{Key: "n", Value: i}, Field{Key: "stage", Value: "wireguard"})
	}

	dir := filepath.Dir(l.Path())
	base := filepath.Base(l.Path())

	if _, err := os.Stat(filepath.Join(dir, base+".1")); err != nil {
		t.Errorf("first generation missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, base+".2")); err != nil {
		t.Errorf("second generation missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, base+".3")); err == nil {
		t.Error("a third generation exists: MaxFiles=3 means current + 2")
	}

	// The current file stays valid JSONL after rotations.
	for _, line := range strings.Split(strings.TrimSpace(readLog(t, l.Path())), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %q is not JSON: %v", line, err)
		}
	}
}

func TestTail(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelInfo})
	for _, name := range []string{"e0", "e1", "e2", "e3", "e4"} {
		l.Info(name)
	}

	lines, err := l.Tail(2)
	if err != nil {
		t.Fatalf("Tail: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("Tail(2) returned %d lines", len(lines))
	}

	var last map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &last); err != nil {
		t.Fatalf("last line is not JSON: %v", err)
	}
	if last["ev"] != "e4" {
		t.Errorf("last event = %v, want e4", last["ev"])
	}

	if got, err := l.Tail(0); err != nil || got != nil {
		t.Errorf("Tail(0) = %v, %v", got, err)
	}
	if got, err := l.Tail(100); err != nil || len(got) != 5 {
		t.Errorf("Tail(100) returned %d lines (%v)", len(got), err)
	}
}

func TestTailOnMissingFile(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelInfo})
	lines, err := l.Tail(5)
	if err != nil {
		t.Fatalf("a fresh log must not fail Tail: %v", err)
	}
	if len(lines) != 0 {
		t.Fatalf("fresh log has %d lines", len(lines))
	}
}

func TestConsoleMirror(t *testing.T) {
	var buf bytes.Buffer
	l := newTestLogger(t, Options{Level: LevelInfo, Console: &buf})
	l.Info("connected")

	if !strings.Contains(buf.String(), "connected") {
		t.Fatalf("console mirror is empty: %q", buf.String())
	}
}

func TestNilLoggerIsSafe(t *testing.T) {
	var l *Logger
	l.Info("x")
	l.RegisterSecret("abcdefghijkl")
	if got, err := l.Tail(3); got != nil || err != nil {
		t.Errorf("nil logger Tail = %v, %v", got, err)
	}
	if err := l.Close(); err != nil {
		t.Errorf("nil logger Close = %v", err)
	}
}

func TestNewRejectsUnknownLevel(t *testing.T) {
	if _, err := New(Options{Dir: t.TempDir(), Level: "verbose"}); err == nil {
		t.Fatal("expected an error for an unknown level")
	}
}

func TestParseLevel(t *testing.T) {
	if _, ok := ParseLevel(LevelDebug); !ok {
		t.Error("debug should be a valid level")
	}
	if _, ok := ParseLevel("chatty"); ok {
		t.Error("chatty should not be a valid level")
	}
}

func TestFilePermissions(t *testing.T) {
	l := newTestLogger(t, Options{Level: LevelInfo})
	l.Info("x")

	info, err := os.Stat(l.Path())
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("log permissions = %o, want 600", perm)
	}
}
