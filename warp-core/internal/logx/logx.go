// Package logx writes the local, structured log of the tunnel.
//
// Nothing in this package ever sends data anywhere: the log is a JSONL file in
// the app's own directory, rotated at a fixed size, and read back by the UI as a
// tail. Secrets are redacted twice: known sensitive field names are replaced,
// and any value registered with RegisterSecret is scrubbed from messages, which
// covers the case where a library puts a token into an error string.
package logx

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Levels, from most to least severe.
const (
	LevelError = "error"
	LevelWarn  = "warn"
	LevelInfo  = "info"
	LevelDebug = "debug"
	LevelTrace = "trace"
)

// DefaultFileName is the log inside the data directory.
const DefaultFileName = "warp.log"

var levelRank = map[string]int{
	LevelError: 0,
	LevelWarn:  1,
	LevelInfo:  2,
	LevelDebug: 3,
	LevelTrace: 4,
}

// sensitiveKeys are field names whose value must never reach the file.
var sensitiveKeys = map[string]bool{
	"token":         true,
	"access_token":  true,
	"fcm_token":     true,
	"private_key":   true,
	"privatekey":    true,
	"password":      true,
	"uuid":          true,
	"secret":        true,
	"authorization": true,
	"cookie":        true,
}

// Field is one structured key/value pair.
type Field struct {
	Key   string
	Value any
}

// Options configures a Logger.
type Options struct {
	Dir          string
	FileName     string
	MaxSizeBytes int64
	MaxFiles     int
	Level        string
	Redact       *bool
	Console      io.Writer // nil keeps the log out of stdout
	Now          func() time.Time
}

// Logger is safe for concurrent use.
type Logger struct {
	mu       sync.Mutex
	path     string
	maxSize  int64
	maxFiles int
	minRank  int
	redact   bool
	now      func() time.Time
	console  io.Writer
	file     *os.File
	size     int64
	secrets  []string
}

// New opens (or creates) the log file.
func New(opts Options) (*Logger, error) {
	if opts.Dir == "" {
		return nil, errors.New("logx: a directory is required")
	}
	if opts.FileName == "" {
		opts.FileName = DefaultFileName
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = 5
	}
	if opts.MaxSizeBytes <= 0 {
		opts.MaxSizeBytes = 1 << 20
	}
	if opts.Level == "" {
		opts.Level = LevelInfo
	}
	rank, ok := levelRank[opts.Level]
	if !ok {
		return nil, fmt.Errorf("logx: unknown level %q", opts.Level)
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}

	redact := true
	if opts.Redact != nil {
		redact = *opts.Redact
	}

	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("logx: %w", err)
	}

	l := &Logger{
		path:     filepath.Join(opts.Dir, opts.FileName),
		maxSize:  opts.MaxSizeBytes,
		maxFiles: opts.MaxFiles,
		minRank:  rank,
		redact:   redact,
		now:      opts.Now,
		console:  opts.Console,
	}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Logger) open() error {
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("logx: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("logx: %w", err)
	}
	l.file = f
	l.size = info.Size()
	return nil
}

// Close flushes and closes the file.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// Path is the file the logger writes to.
func (l *Logger) Path() string { return l.path }

// RegisterSecret makes sure value never appears in a log line. Use it for the
// device token, the private key and the Worker UUID/password.
func (l *Logger) RegisterSecret(value string) {
	if l == nil || len(value) < 8 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.secrets = append(l.secrets, value)
}

// Log writes one event.
func (l *Logger) Log(level, name string, fields ...Field) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if rank, ok := levelRank[level]; !ok || rank > l.minRank {
		return
	}

	rec := make(map[string]any, 3+len(fields))
	rec["ts"] = l.now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
	rec["lvl"] = level
	rec["ev"] = name
	for _, f := range fields {
		if f.Key == "" {
			continue
		}
		if l.redact && sensitiveKeys[strings.ToLower(f.Key)] {
			rec[f.Key] = "***"
			continue
		}
		rec[f.Key] = l.scrubValue(f.Value)
	}

	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line := append(data, '\n')

	if l.size+int64(len(line)) > l.maxSize {
		if err := l.rotate(); err != nil {
			// Keep logging even if the rotation failed; losing rotation is not a
			// reason to lose the connection state.
			_ = err
		}
	}

	if l.file != nil {
		if n, err := l.file.Write(line); err == nil {
			l.size += int64(n)
		}
	}
	if l.console != nil {
		fmt.Fprintln(l.console, strings.TrimRight(string(line), "\n"))
	}
}

func (l *Logger) Info(name string, fields ...Field)  { l.Log(LevelInfo, name, fields...) }
func (l *Logger) Warn(name string, fields ...Field)  { l.Log(LevelWarn, name, fields...) }
func (l *Logger) Error(name string, fields ...Field) { l.Log(LevelError, name, fields...) }
func (l *Logger) Debug(name string, fields ...Field) { l.Log(LevelDebug, name, fields...) }
func (l *Logger) Trace(name string, fields ...Field) { l.Log(LevelTrace, name, fields...) }

// rotate shifts warp.log -> warp.log.1 -> warp.log.2 ... and drops the oldest.
func (l *Logger) rotate() error {
	if l.file != nil {
		if err := l.file.Close(); err != nil {
			return fmt.Errorf("logx: %w", err)
		}
		l.file = nil
	}

	for i := l.maxFiles - 1; i >= 1; i-- {
		from := l.path + "." + strconv.Itoa(i)
		if i == l.maxFiles-1 {
			// The oldest generation is dropped; the file is kept at maxFiles-1.
			_ = os.Remove(from)
			continue
		}
		to := l.path + "." + strconv.Itoa(i+1)
		_ = os.Rename(from, to)
	}
	_ = os.Rename(l.path, l.path+".1")

	return l.open()
}

// Tail returns the last n lines of the log. The UI asks for this instead of
// reading the whole file on every frame.
func (l *Logger) Tail(n int) ([]string, error) {
	if l == nil || n <= 0 {
		return nil, nil
	}

	l.mu.Lock()
	path := l.path
	if l.file != nil {
		_ = l.file.Sync()
	}
	l.mu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("logx: %w", err)
	}
	defer f.Close()

	ring := make([]string, 0, n)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		if len(ring) < n {
			ring = append(ring, scanner.Text())
			continue
		}
		copy(ring, ring[1:])
		ring[len(ring)-1] = scanner.Text()
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("logx: %w", err)
	}
	return ring, nil
}

// scrubValue strips registered secrets from strings and errors.
func (l *Logger) scrubValue(v any) any {
	switch value := v.(type) {
	case string:
		return l.scrub(value)
	case error:
		return l.scrub(value.Error())
	default:
		return v
	}
}

func (l *Logger) scrub(s string) string {
	if !l.redact || s == "" {
		return s
	}
	for _, secret := range l.secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(s, secret) {
			s = strings.ReplaceAll(s, secret, "***")
		}
	}
	return s
}

// ParseLevel validates a level name.
func ParseLevel(s string) (string, bool) {
	if _, ok := levelRank[s]; ok {
		return s, true
	}
	return "", false
}
