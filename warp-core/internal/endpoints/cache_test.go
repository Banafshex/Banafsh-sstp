package endpoints

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func cand(ip string, port int) Candidate {
	return Candidate{IP: netip.MustParseAddr(ip), Port: port, Proto: ProtoWireGuard}
}

func TestCacheRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), CacheFileName)
	c := NewCache(path, time.Hour)

	added, updated := c.Merge([]Candidate{
		cand("162.159.193.5", 2408),
		cand("162.159.193.6", 500),
	})
	if added != 2 || updated != 0 {
		t.Fatalf("merge = %d added / %d updated, want 2/0", added, updated)
	}
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded := NewCache(path, time.Hour)
	if err := loaded.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Len() != 2 {
		t.Fatalf("entries = %d, want 2", loaded.Len())
	}
	if !loaded.Fresh() {
		t.Fatal("a cache written now must be fresh")
	}
	keys := map[string]bool{}
	for _, e := range loaded.Entries() {
		keys[e.Key()] = true
	}
	if !keys["162.159.193.5:2408/wireguard"] || !keys["162.159.193.6:500/wireguard"] {
		t.Fatalf("round trip lost an endpoint: %v", keys)
	}
}

func TestCacheTTL(t *testing.T) {
	path := filepath.Join(t.TempDir(), CacheFileName)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	c := NewCache(path, time.Hour)
	c.SetClock(clock)
	c.Merge([]Candidate{cand("162.159.193.5", 2408)})
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !c.Fresh() {
		t.Fatal("fresh immediately after save")
	}

	now = now.Add(2 * time.Hour)
	if c.Fresh() {
		t.Fatal("a two hour old cache with a one hour TTL must be stale")
	}

	loaded := NewCache(path, time.Hour)
	loaded.SetClock(clock)
	if err := loaded.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Fresh() {
		t.Fatal("staleness must survive a reload")
	}
}

func TestCacheCorruptFileIsDiscarded(t *testing.T) {
	path := filepath.Join(t.TempDir(), CacheFileName)
	if err := os.WriteFile(path, []byte("{ this is not json"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	c := NewCache(path, time.Hour)
	if err := c.Load(); err == nil {
		t.Fatal("a corrupt cache must be reported")
	}
	if c.Len() != 0 {
		t.Fatal("a corrupt cache must not be trusted")
	}
	// And it must be recoverable: the next save overwrites the damage.
	c.Merge([]Candidate{cand("162.159.193.5", 2408)})
	if err := c.Save(); err != nil {
		t.Fatalf("Save after corruption: %v", err)
	}
	again := NewCache(path, time.Hour)
	if err := again.Load(); err != nil || again.Len() != 1 {
		t.Fatalf("recovered cache: len=%d err=%v", again.Len(), err)
	}
}

func TestCacheMergeKeepsVerified(t *testing.T) {
	c := NewCache(filepath.Join(t.TempDir(), CacheFileName), time.Hour)
	base := cand("162.159.193.5", 2408)
	base.Country = "DE"
	c.Merge([]Candidate{base})

	verified := base
	verified.Loc = "DE"
	verified.Colo = "FRA"
	verified.VerifiedAt = time.Unix(1700000000, 0)
	added, updated := c.Merge([]Candidate{verified})
	if added != 0 || updated != 1 {
		t.Fatalf("merge = %d/%d, want 0/1", added, updated)
	}

	got := c.Entries()[0]
	if !got.Verified() || got.Colo != "FRA" {
		t.Fatalf("the verified record was lost: %+v", got)
	}

	// Re-merging the same data is a no-op: no needless flash writes.
	if added, updated := c.Merge([]Candidate{verified}); added != 0 || updated != 0 {
		t.Fatalf("idempotent merge changed something: %d/%d", added, updated)
	}
}

func TestCacheUpdateAndPrune(t *testing.T) {
	c := NewCache(filepath.Join(t.TempDir(), CacheFileName), time.Hour)

	if !c.Update(cand("162.159.193.5", 2408)) {
		t.Fatal("updating a new endpoint must report a change")
	}
	if c.Update(cand("162.159.193.5", 2408)) {
		t.Fatal("an identical update is not a change")
	}

	broken := cand("162.159.193.9", 2408)
	broken.Port = 0
	c.doc.Entries = append(c.doc.Entries, broken)
	if removed := c.Prune(); removed != 1 {
		t.Fatalf("prune removed %d, want 1", removed)
	}
	if c.Len() != 1 {
		t.Fatalf("entries after prune = %d", c.Len())
	}
}

func TestCacheEmptyPath(t *testing.T) {
	c := NewCache("", time.Hour)
	if err := c.Load(); err != nil {
		t.Fatalf("an in-memory cache must load as empty: %v", err)
	}
	if err := c.Save(); err == nil {
		t.Fatal("saving without a path must fail loudly")
	}
}
