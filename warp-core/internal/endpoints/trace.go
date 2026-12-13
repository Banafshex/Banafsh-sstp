package endpoints

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// Trace is a parsed https://www.cloudflare.com/cdn-cgi/trace answer.
//
// The two fields that matter are easy to confuse:
//
//	loc  — the country websites will see (this is what "exit country" means)
//	colo — the datacenter that answered (FRA, AMS, DXB, …), i.e. the edge
//
// warp=on proves the request really left through WARP rather than slipping out
// of a local interface while the tunnel was silently down.
type Trace struct {
	Fields map[string]string
	IP     string
	Loc    string
	Colo   string
	Warp   string
}

// ParseTrace reads the key=value body. Cloudflare answers with one pair per
// line; a captive portal answers with HTML, which must not be mistaken for a
// verified country, hence the field-count and loc checks.
func ParseTrace(data []byte) (Trace, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(data) == 0 {
		return Trace{}, errors.New("endpoints: empty trace response")
	}

	fields := make(map[string]string, 16)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		fields[key] = strings.TrimSpace(value)
	}

	if len(fields) < 3 {
		return Trace{}, fmt.Errorf("endpoints: %d trace fields is not a cdn-cgi/trace answer", len(fields))
	}
	loc := strings.TrimSpace(fields["loc"])
	if loc == "" {
		return Trace{}, errors.New("endpoints: trace has no loc field")
	}
	code := NormalizeCountry(loc)
	if code == "" {
		return Trace{}, fmt.Errorf("endpoints: trace loc %q is not a country code", loc)
	}

	return Trace{
		Fields: fields,
		IP:     strings.TrimSpace(fields["ip"]),
		Loc:    code,
		Colo:   strings.ToUpper(strings.TrimSpace(fields["colo"])),
		Warp:   strings.ToLower(strings.TrimSpace(fields["warp"])),
	}, nil
}

// Field is the raw value of one trace key ("" when absent).
func (t Trace) Field(key string) string { return t.Fields[key] }
