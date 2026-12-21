package debrid

import (
	"strings"
	"sync"
	"time"
)

const (
	defaultCachedTTL   = 5 * time.Minute
	defaultUncachedTTL = time.Minute
	defaultMaxEntries  = 4096
)

type cacheEntry struct {
	cached    bool
	expiresAt time.Time
}

// Cache stores torrent cacheability results keyed solely by normalized info hash.
type Cache struct {
	Now func() time.Time

	mu          sync.Mutex
	entries     map[string]cacheEntry
	cachedTTL   time.Duration
	uncachedTTL time.Duration
	maxEntries  int
}

func NewCache(cachedTTL, uncachedTTL time.Duration, maxEntries int) *Cache {
	if cachedTTL <= 0 {
		cachedTTL = defaultCachedTTL
	}
	if uncachedTTL <= 0 {
		uncachedTTL = defaultUncachedTTL
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}
	return &Cache{
		Now:         time.Now,
		entries:     make(map[string]cacheEntry),
		cachedTTL:   cachedTTL,
		uncachedTTL: uncachedTTL,
		maxEntries:  maxEntries,
	}
}

func (c *Cache) Get(infoHash string) (CachedResult, bool) {
	key := normalizeHash(infoHash)
	if key == "" {
		return CachedResult{}, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		return CachedResult{}, false
	}
	if !c.now().Before(entry.expiresAt) {
		delete(c.entries, key)
		return CachedResult{}, false
	}
	return CachedResult{InfoHash: key, Cached: entry.cached}, true
}

func (c *Cache) Set(infoHash string, cached bool) {
	key := normalizeHash(infoHash)
	if key == "" {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		c.evictLocked(now)
	}

	ttl := c.uncachedTTL
	if cached {
		ttl = c.cachedTTL
	}
	c.entries[key] = cacheEntry{
		cached:    cached,
		expiresAt: now.Add(ttl),
	}
}

func (c *Cache) GetMany(hashes []string) (hits map[string]CachedResult, misses []string) {
	hits = make(map[string]CachedResult)
	seenMisses := make(map[string]struct{})

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	for _, h := range hashes {
		key := normalizeHash(h)
		if key == "" {
			continue
		}
		if entry, ok := c.entries[key]; ok {
			if now.Before(entry.expiresAt) {
				hits[key] = CachedResult{InfoHash: key, Cached: entry.cached}
				continue
			}
			delete(c.entries, key)
		}
		if _, dup := seenMisses[key]; !dup {
			seenMisses[key] = struct{}{}
			misses = append(misses, key)
		}
	}
	return hits, misses
}

func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *Cache) evictLocked(now time.Time) {
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < c.maxEntries {
		return
	}

	var (
		oldestKey string
		oldestExp time.Time
		found     bool
	)
	for k, e := range c.entries {
		if !found || e.expiresAt.Before(oldestExp) || (e.expiresAt.Equal(oldestExp) && k < oldestKey) {
			oldestKey = k
			oldestExp = e.expiresAt
			found = true
		}
	}
	if found {
		delete(c.entries, oldestKey)
	}
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func normalizeHash(h string) string {
	return strings.ToLower(strings.TrimSpace(h))
}
