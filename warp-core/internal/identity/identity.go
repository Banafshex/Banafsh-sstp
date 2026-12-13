// Package identity owns the WireGuard key pair of this installation and the
// on-disk record that keeps it stable across restarts.
//
// One device per installation matters: every registration the API accepts
// creates a new WARP device, and re-registering on each start would slowly fill
// an account with orphans. Keys are stored base64 (the format the Cloudflare
// API speaks) in a 0600 file, and the private key never leaves this package in
// any log line.
package identity

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// KeyLen is the length of a Curve25519 key in bytes.
	KeyLen = 32
	// FileName is the record inside the data directory.
	FileName = "identity.json"

	keyPerm = 0o600
	dirPerm = 0o700
)

// Identity is the stored record. Both keys are standard base64, the same
// encoding the registration API expects in "key" and returns in the peer.
type Identity struct {
	PrivateKey string    `json:"private_key"`
	PublicKey  string    `json:"public_key"`
	CreatedAt  time.Time `json:"created_at"`
}

// New generates a fresh key pair.
func New() (*Identity, error) {
	seed := make([]byte, KeyLen)
	if _, err := rand.Read(seed); err != nil {
		return nil, fmt.Errorf("identity: random source: %w", err)
	}
	return FromSeed(seed)
}

// FromSeed builds an identity from 32 random bytes. The bytes are clamped the
// WireGuard way, so the stored key is byte-identical in style to "wg genkey".
func FromSeed(seed []byte) (*Identity, error) {
	if len(seed) != KeyLen {
		return nil, fmt.Errorf("identity: key must be %d bytes, got %d", KeyLen, len(seed))
	}

	priv := make([]byte, KeyLen)
	copy(priv, seed)
	Clamp(priv)

	pub, err := PublicFromPrivate(priv)
	if err != nil {
		return nil, err
	}

	return &Identity{
		PrivateKey: base64.StdEncoding.EncodeToString(priv),
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
		CreatedAt:  time.Now().UTC(),
	}, nil
}

// Clamp performs the Curve25519 clamping WireGuard applies to private keys.
func Clamp(key []byte) {
	if len(key) != KeyLen {
		return
	}
	key[0] &= 248
	key[31] &= 127
	key[31] |= 64
}

// PublicFromPrivate derives the Curve25519 public key. It uses crypto/ecdh, so
// this package needs no third-party dependency.
func PublicFromPrivate(priv []byte) ([]byte, error) {
	if len(priv) != KeyLen {
		return nil, fmt.Errorf("identity: private key must be %d bytes, got %d", KeyLen, len(priv))
	}
	key, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	return key.PublicKey().Bytes(), nil
}

// PrivateBytes decodes the stored private key.
func (i *Identity) PrivateBytes() ([]byte, error) { return decodeKey(i.PrivateKey) }

// PublicBytes decodes the stored public key.
func (i *Identity) PublicBytes() ([]byte, error) { return decodeKey(i.PublicKey) }

// Validate checks the record is self-consistent: the stored public key must be
// the one that belongs to the stored private key. A mismatch (hand-edited file,
// half-written record) would produce a silent 403 at the server instead.
func (i *Identity) Validate() error {
	priv, err := i.PrivateBytes()
	if err != nil {
		return err
	}
	pub, err := i.PublicBytes()
	if err != nil {
		return err
	}
	derived, err := PublicFromPrivate(priv)
	if err != nil {
		return err
	}
	if !equal(derived, pub) {
		return errors.New("identity: stored public key does not match the private key")
	}
	return nil
}

// Exists reports whether a record is present in dir.
func Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, FileName))
	return err == nil
}

// Load reads the record from dir.
func Load(dir string) (*Identity, error) {
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}

	var i Identity
	if err := json.Unmarshal(data, &i); err != nil {
		return nil, fmt.Errorf("identity: %s: %w", path, err)
	}
	if err := i.Validate(); err != nil {
		return nil, err
	}
	return &i, nil
}

// Save writes the record atomically with 0600 permissions.
func Save(dir string, i *Identity) error {
	if err := i.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("identity: %w", err)
	}

	data, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	data = append(data, '\n')

	path := filepath.Join(dir, FileName)
	tmp := path + ".tmp"

	// Remove a stale temporary file from a previous crash before creating it:
	// OpenFile with O_EXCL would otherwise fail forever.
	_ = os.Remove(tmp)

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, keyPerm)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("identity: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("identity: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("identity: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("identity: %w", err)
	}
	return nil
}

// Remove deletes the record, for example when the user asks for a new device.
func Remove(dir string) error {
	err := os.Remove(filepath.Join(dir, FileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("identity: %w", err)
	}
	return nil
}

func decodeKey(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("identity: empty key")
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("identity: key is not base64: %w", err)
	}
	if len(b) != KeyLen {
		return nil, fmt.Errorf("identity: key must be %d bytes, got %d", KeyLen, len(b))
	}
	return b, nil
}

func equal(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
