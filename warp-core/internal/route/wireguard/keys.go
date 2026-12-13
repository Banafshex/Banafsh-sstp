// Package wireguard is the WireGuard route: it turns a registered WARP device
// and a chosen endpoint into an encrypted tunnel.
//
// F3b-1 (this file set) implements the cheap half: a single real handshake with
// no TUN and no data path, which is what "is this endpoint alive?" and "how far
// is it?" need. That is the L0 probe from docs/warp/04-pseudocode.md §۳, and it
// is enough to score endpoints and to prove the registration produced usable
// keys before any packet is routed.
//
// The data path (netstack on the host, the VpnService fd on Android) and the
// trace verification (L1) build on the same Session type in F3b-2.
package wireguard

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// KeyLen is the length of a Curve25519 key.
const KeyLen = 32

// KeyHex converts a base64 WireGuard key (what identity.json and the
// registration API use) into the hex form the device's IPC protocol wants.
//
// Both are 32 raw bytes; the two encodings simply come from different parts of
// the ecosystem, and silently mis-encoding a key produces a handshake that never
// answers — with no error anywhere. Hence the strict length check.
func KeyHex(key string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(key))
	if err != nil {
		return "", fmt.Errorf("wireguard: key is not standard base64: %w", err)
	}
	if len(raw) != KeyLen {
		return "", fmt.Errorf("wireguard: key must be %d bytes, got %d", KeyLen, len(raw))
	}
	return hex.EncodeToString(raw), nil
}

// HexToBase64 is the inverse, used when a hex key has to be published back.
func HexToBase64(key string) (string, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(key))
	if err != nil {
		return "", fmt.Errorf("wireguard: key is not hex: %w", err)
	}
	if len(raw) != KeyLen {
		return "", fmt.Errorf("wireguard: key must be %d bytes, got %d", KeyLen, len(raw))
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}
