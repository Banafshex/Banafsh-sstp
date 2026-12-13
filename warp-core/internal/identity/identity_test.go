package identity

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// RFC 7748 section 6.1: Alice's private key and the public key that must come
// out of it. If this test fails, the stored keys are not WireGuard keys.
const (
	rfc7748Private = "77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a"
	rfc7748Public  = "8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a"
)

func TestPublicFromPrivateRFC7748(t *testing.T) {
	priv, err := hex.DecodeString(rfc7748Private)
	if err != nil {
		t.Fatal(err)
	}
	want, err := hex.DecodeString(rfc7748Public)
	if err != nil {
		t.Fatal(err)
	}

	got, err := PublicFromPrivate(priv)
	if err != nil {
		t.Fatalf("PublicFromPrivate: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("public key = %x, want %x", got, want)
	}
}

func TestFromSeedClampsLikeWireGuard(t *testing.T) {
	seed, err := hex.DecodeString(rfc7748Private)
	if err != nil {
		t.Fatal(err)
	}
	wantPublic, err := hex.DecodeString(rfc7748Public)
	if err != nil {
		t.Fatal(err)
	}

	id, err := FromSeed(seed)
	if err != nil {
		t.Fatalf("FromSeed: %v", err)
	}

	pub, err := id.PublicBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pub, wantPublic) {
		t.Fatalf("public key = %x, want %x", pub, wantPublic)
	}

	wantPrivate := append([]byte(nil), seed...)
	Clamp(wantPrivate)
	priv, err := id.PrivateBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(priv, wantPrivate) {
		t.Fatalf("stored private key = %x, want the clamped %x", priv, wantPrivate)
	}
}

func TestClamp(t *testing.T) {
	key := bytes.Repeat([]byte{0xFF}, KeyLen)
	Clamp(key)

	if key[0] != 0xF8 {
		t.Errorf("key[0] = %#x, want 0xf8", key[0])
	}
	if key[31] != 0x7F {
		t.Errorf("key[31] = %#x, want 0x7f", key[31])
	}

	// Clamping twice changes nothing.
	again := append([]byte(nil), key...)
	Clamp(again)
	if !bytes.Equal(key, again) {
		t.Error("clamping is not idempotent")
	}
}

func TestFromSeedRejectsWrongLength(t *testing.T) {
	if _, err := FromSeed(make([]byte, KeyLen-1)); err == nil {
		t.Fatal("expected an error for a 31 byte key")
	}
}

func TestNewIsUnique(t *testing.T) {
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	b, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if a.PrivateKey == b.PrivateKey {
		t.Fatal("two identities share a private key")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()

	id, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, id); err != nil {
		t.Fatalf("Save: %v", err)
	}

	path := filepath.Join(dir, FileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permissions = %o, want 600", perm)
	}

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.PrivateKey != id.PrivateKey || loaded.PublicKey != id.PublicKey {
		t.Fatal("loaded identity differs from the saved one")
	}
	if err := loaded.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	// A stale tmp file from an interrupted write must not block the next save.
	if err := os.WriteFile(path+".tmp", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, id); err != nil {
		t.Fatalf("Save over a stale tmp file: %v", err)
	}
}

func TestValidateDetectsMismatch(t *testing.T) {
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	b, err := New()
	if err != nil {
		t.Fatal(err)
	}

	broken := *a
	broken.PublicKey = b.PublicKey
	if err := broken.Validate(); err == nil {
		t.Fatal("expected a mismatch error")
	}
}

func TestLoadRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	id, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, id); err != nil {
		t.Fatal(err)
	}
	if !Exists(dir) {
		t.Fatal("Exists reports false right after Save")
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if Exists(dir) {
		t.Fatal("Exists reports true after Remove")
	}
	// Removing twice is not an error: the file is simply gone.
	if err := Remove(dir); err != nil {
		t.Fatalf("second Remove: %v", err)
	}
}
