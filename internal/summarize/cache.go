package summarize

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// CacheTTL: entries for sessions not seen for this long are pruned.
const CacheTTL = 7 * 24 * time.Hour

// CacheEntry is one cached summary, keyed by sessionId.
type CacheEntry struct {
	Title     string    `json:"title"`
	Summary   string    `json:"summary"`
	Hash      string    `json:"hash"`
	At        time.Time `json:"at"`
	Seen      time.Time `json:"seen"`
	NoSummary bool      `json:"no_summary,omitempty"`
}

// Cache is the summaries.json disk cache. Not safe for concurrent use.
type Cache struct {
	path    string
	entries map[string]CacheEntry
	dirty   bool
}

// LoadCache reads path; a missing or corrupt file yields an empty cache.
func LoadCache(path string) *Cache {
	c := &Cache{path: path, entries: map[string]CacheEntry{}}
	if m, err := readCacheFile(path); err == nil {
		c.entries = m
	}
	return c
}

func readCacheFile(path string) (map[string]CacheEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m := map[string]CacheEntry{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// Get returns the entry for sessionID.
func (c *Cache) Get(sessionID string) (CacheEntry, bool) {
	e, ok := c.entries[sessionID]
	return e, ok
}

// Put stores an entry.
func (c *Cache) Put(sessionID string, e CacheEntry) {
	c.entries[sessionID] = e
	c.dirty = true
}

// Touch marks sessions as seen now (so they aren't pruned).
func (c *Cache) Touch(ids []string, now time.Time) {
	for _, id := range ids {
		if e, ok := c.entries[id]; ok && now.Sub(e.Seen) > time.Hour {
			e.Seen = now
			c.entries[id] = e
			c.dirty = true
		}
	}
}

// Dirty reports unsaved changes.
func (c *Cache) Dirty() bool { return c.dirty }

// Save merges with the copy on disk (another tam instance may have written
// it), prunes stale entries and writes atomically with mode 0600.
func (c *Cache) Save(now time.Time) error {
	if c.path == "" {
		return nil
	}
	if disk, err := readCacheFile(c.path); err == nil {
		for id, d := range disk {
			mine, ok := c.entries[id]
			switch {
			case !ok:
				c.entries[id] = d
			case d.At.After(mine.At):
				if mine.Seen.After(d.Seen) {
					d.Seen = mine.Seen
				}
				c.entries[id] = d
			case d.Seen.After(mine.Seen):
				mine.Seen = d.Seen
				c.entries[id] = mine
			}
		}
	}
	for id, e := range c.entries {
		last := e.Seen
		if e.At.After(last) {
			last = e.At
		}
		if now.Sub(last) > CacheTTL {
			delete(c.entries, id)
		}
	}
	data, err := json.MarshalIndent(c.entries, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".summaries-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, c.path); err != nil {
		return err
	}
	c.dirty = false
	return nil
}
