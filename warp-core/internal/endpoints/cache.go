package endpoints

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// CacheVersion is the on-disk format version.
	CacheVersion = 1
	// CacheFileName is the file inside the app's data directory.
	CacheFileName = "endpoints.cache.json"
	// DefaultCacheTTL is how long a downloaded directory is trusted before a
	// refresh is attempted. endpoints.cache_ttl_minutes defaults to 360.
	DefaultCacheTTL = 6 * time.Hour
)

type cacheDoc struct {
	Version int         `json:"version"`
	SavedAt time.Time   `json:"saved_at"`
	Entries []Candidate `json:"entries"`
}

// Cache is the last known endpoint list plus whatever was learned by probing.
//
// It exists because the first thing a filtered network breaks is the download:
// the app must be able to connect with yesterday's endpoints and a fresh
// registration, without a successful directory fetch.
type Cache struct {
	path string
	ttl  time.Duration
	now  func() time.Time
	doc  cacheDoc
}

// NewCache builds a cache for a file path. An empty path keeps it in memory
// only (Save then fails loudly instead of writing nowhere).
func NewCache(path string, ttl time.Duration) *Cache {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &Cache{
		path: path,
		ttl:  ttl,
		now:  func() time.Time { return time.Now().UTC() },
		doc:  cacheDoc{Version: CacheVersion},
	}
}

// SetClock replaces the clock (tests only).
func (c *Cache) SetClock(now func() time.Time) {
	if now != nil {
		c.now = now
	}
}

// Load fills the cache from disk. A missing file is not an error — it is the
// first run. A corrupt file is reported and then discarded, so that one bad
// write cannot brick the picker.
func (c *Cache) Load() error {
	if c.path == "" {
		return nil
	}
	data, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("endpoints: cache: %w", err)
	}

	var doc cacheDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		c.doc = cacheDoc{Version: CacheVersion}
		return fmt.Errorf("endpoints: cache is corrupt and was discarded: %w", err)
	}
	if doc.Version > CacheVersion {
		c.doc = cacheDoc{Version: CacheVersion}
		return fmt.Errorf("endpoints: cache version %d is newer than this build (%d)", doc.Version, CacheVersion)
	}
	if doc.Version == 0 {
		doc.Version = CacheVersion
	}
	c.doc = doc
	c.Prune()
	return nil
}

// Save writes the cache atomically (temp file + rename), so a process killed
// mid-write cannot leave a half file behind.
func (c *Cache) Save() error {
	if c.path == "" {
		return errors.New("endpoints: cache path is empty")
	}
	if dir := filepath.Dir(c.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("endpoints: cache: %w", err)
		}
	}

	c.doc.Version = CacheVersion
	c.doc.SavedAt = c.now()
	data, err := json.MarshalIndent(c.doc, "", "  ")
	if err != nil {
		return fmt.Errorf("endpoints: cache: %w", err)
	}
	data = append(data, '\n')

	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("endpoints: cache: %w", err)
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return fmt.Errorf("endpoints: cache: %w", err)
	}
	return nil
}

// Fresh reports whether the saved list is young enough to skip a download.
func (c *Cache) Fresh() bool {
	if c.doc.SavedAt.IsZero() {
		return false
	}
	return c.now().Sub(c.doc.SavedAt) < c.ttl
}

// SavedAt is when the cache was last written.
func (c *Cache) SavedAt() time.Time { return c.doc.SavedAt }

// TTL is the freshness window.
func (c *Cache) TTL() time.Duration { return c.ttl }

// Len is the number of cached endpoints.
func (c *Cache) Len() int { return len(c.doc.Entries) }

// Entries returns a copy of the cached endpoints.
func (c *Cache) Entries() []Candidate {
	return append([]Candidate(nil), c.doc.Entries...)
}

// Merge folds a downloaded or probed list into the cache. Duplicates keep the
// richer record (a confirmed country beats an unverified claim), and the
// counters say what actually changed so the caller can decide whether a save is
// worth the flash write.
func (c *Cache) Merge(in []Candidate) (added, updated int) {
	at := make(map[string]int, len(c.doc.Entries)+len(in))
	for i, e := range c.doc.Entries {
		at[e.Key()] = i
	}
	for _, cand := range in {
		key := cand.Key()
		i, ok := at[key]
		if !ok {
			at[key] = len(c.doc.Entries)
			c.doc.Entries = append(c.doc.Entries, cand)
			added++
			continue
		}
		merged := prefer(c.doc.Entries[i], cand)
		if !sameCandidate(merged, c.doc.Entries[i]) {
			c.doc.Entries[i] = merged
			updated++
		}
	}
	return added, updated
}

// Update stores one endpoint's new measurement.
func (c *Cache) Update(cand Candidate) bool {
	at := -1
	for i, e := range c.doc.Entries {
		if e.Key() == cand.Key() {
			at = i
			break
		}
	}
	if at < 0 {
		c.doc.Entries = append(c.doc.Entries, cand)
		return true
	}
	merged := prefer(c.doc.Entries[at], cand)
	if sameCandidate(merged, c.doc.Entries[at]) {
		return false
	}
	c.doc.Entries[at] = merged
	return true
}

// Prune drops undialable entries and enforces the size cap, keeping the best
// scoring ones. It returns how many entries were removed.
func (c *Cache) Prune() int {
	before := len(c.doc.Entries)
	kept := make([]Candidate, 0, before)
	for _, e := range c.doc.Entries {
		if e.Valid() {
			kept = append(kept, e)
		}
	}
	if len(kept) > MaxEntries {
		Rank(kept, c.now())
		kept = kept[:MaxEntries]
	}
	c.doc.Entries = kept
	return before - len(kept)
}

func sameCandidate(a, b Candidate) bool {
	return a.IP == b.IP &&
		a.Port == b.Port &&
		a.Proto == b.Proto &&
		a.Country == b.Country &&
		a.Loc == b.Loc &&
		a.Colo == b.Colo &&
		a.RTT == b.RTT &&
		a.Loss == b.Loss &&
		a.VerifiedAt.Equal(b.VerifiedAt)
}
