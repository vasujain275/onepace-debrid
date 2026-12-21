package debrid

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestCacheDefaults(t *testing.T) {
	c := NewCache(0, -1, 0)
	if c.cachedTTL != 5*time.Minute {
		t.Fatalf("cachedTTL = %v, want 5m", c.cachedTTL)
	}
	if c.uncachedTTL != time.Minute {
		t.Fatalf("uncachedTTL = %v, want 1m", c.uncachedTTL)
	}
	if c.maxEntries != 4096 {
		t.Fatalf("maxEntries = %d, want 4096", c.maxEntries)
	}
}

func TestCacheGetSetAndNormalization(t *testing.T) {
	c := NewCache(5*time.Minute, time.Minute, 10)

	if _, ok := c.Get("missing"); ok {
		t.Fatal("expected miss for absent hash")
	}

	c.Set("   ", true)
	c.Set("", false)
	if c.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 after empty Set", c.Len())
	}

	c.Set("  ABCDEF1234  ", true)
	got, ok := c.Get("abcdef1234")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if got.InfoHash != "abcdef1234" || !got.Cached {
		t.Fatalf("got = %+v, want {InfoHash:abcdef1234 Cached:true}", got)
	}
	if _, ok := c.Get(""); ok {
		t.Fatal("expected miss for empty hash")
	}
}

func TestCacheSeparateTTLExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := NewCache(5*time.Minute, time.Minute, 10)
	c.Now = func() time.Time { return now }

	c.Set("cached", true)
	c.Set("uncached", false)

	// Just before uncached TTL expiry.
	now = now.Add(59 * time.Second)
	if _, ok := c.Get("uncached"); !ok {
		t.Fatal("expected uncached hit before TTL")
	}
	if _, ok := c.Get("cached"); !ok {
		t.Fatal("expected cached hit before TTL")
	}

	// Exactly at uncached TTL expiry.
	now = now.Add(time.Second)
	if _, ok := c.Get("uncached"); ok {
		t.Fatal("expected uncached miss at TTL")
	}
	if c.Len() != 1 {
		t.Fatalf("Len() = %d, want 1 after expired deletion on read", c.Len())
	}
	if _, ok := c.Get("cached"); !ok {
		t.Fatal("expected cached hit while still within cachedTTL")
	}

	// At cached TTL expiry.
	now = now.Add(4 * time.Minute)
	if _, ok := c.Get("cached"); ok {
		t.Fatal("expected cached miss at TTL")
	}
	if c.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", c.Len())
	}
}

func TestCacheEviction(t *testing.T) {
	t.Run("evicts expired before live", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		c := NewCache(5*time.Minute, time.Minute, 2)
		c.Now = func() time.Time { return now }

		c.Set("short", false)
		c.Set("long", true)

		now = now.Add(2 * time.Minute)
		c.Set("new", true)

		if c.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", c.Len())
		}
		if _, ok := c.Get("short"); ok {
			t.Fatal("expected expired entry to be evicted")
		}
		if _, ok := c.Get("long"); !ok {
			t.Fatal("expected live entry to remain")
		}
		if _, ok := c.Get("new"); !ok {
			t.Fatal("expected new entry to remain")
		}
	})

	t.Run("evicts oldest expiring when none expired", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		c := NewCache(5*time.Minute, time.Minute, 2)
		c.Now = func() time.Time { return now }

		c.Set("first", true)
		now = now.Add(10 * time.Second)
		c.Set("second", true)
		now = now.Add(10 * time.Second)
		c.Set("third", true)

		if c.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", c.Len())
		}
		if _, ok := c.Get("first"); ok {
			t.Fatal("expected oldest-expiring entry to be evicted")
		}
		if _, ok := c.Get("second"); !ok {
			t.Fatal("expected second entry to remain")
		}
		if _, ok := c.Get("third"); !ok {
			t.Fatal("expected third entry to remain")
		}
	})

	t.Run("updating existing key does not evict", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		c := NewCache(5*time.Minute, time.Minute, 2)
		c.Now = func() time.Time { return now }

		c.Set("a", true)
		c.Set("b", true)
		c.Set("a", false)

		if c.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", c.Len())
		}
		got, ok := c.Get("a")
		if !ok || got.Cached {
			t.Fatalf("got a = (%+v, %v), want cached=false", got, ok)
		}
		if _, ok := c.Get("b"); !ok {
			t.Fatal("expected b to remain")
		}
	})
}

func TestCacheGetMany(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := NewCache(5*time.Minute, time.Minute, 10)
	c.Now = func() time.Time { return now }

	c.Set("h1", true)
	c.Set("expired", false)
	now = now.Add(2 * time.Minute)

	hits, misses := c.GetMany([]string{" H1 ", "h2", "H2", "expired", "h3", "EXPIRED", ""})

	if len(hits) != 1 || !hits["h1"].Cached || hits["h1"].InfoHash != "h1" {
		t.Fatalf("hits = %+v, want only h1 cached=true", hits)
	}
	wantMisses := []string{"h2", "expired", "h3"}
	if !slices.Equal(misses, wantMisses) {
		t.Fatalf("misses = %v, want %v", misses, wantMisses)
	}
	if c.Len() != 1 {
		t.Fatalf("Len() = %d, want 1 after expired eviction in GetMany", c.Len())
	}
}

func TestCacheConcurrent(t *testing.T) {
	c := NewCache(5*time.Minute, time.Minute, 128)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				h := fmt.Sprintf("hash-%d-%d", id, i%50)
				c.Set(h, i%2 == 0)
				_, _ = c.Get(h)
				_, _ = c.GetMany([]string{h, "HASH-0-1"})
				_ = c.Len()
			}
		}(g)
	}
	wg.Wait()
}
