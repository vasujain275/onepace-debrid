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

	if _, ok := c.Get(ProviderTorBox, "missing"); ok {
		t.Fatal("expected miss for absent hash")
	}

	c.Set(ProviderTorBox, "   ", true)
	c.Set(ProviderTorBox, "", false)
	c.Set("", "abcdef", true)
	if c.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 after empty Set", c.Len())
	}

	c.Set(" TorBox ", "  ABCDEF1234  ", true)
	got, ok := c.Get(ProviderTorBox, "abcdef1234")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if got.InfoHash != "abcdef1234" || !got.Cached {
		t.Fatalf("got = %+v, want {InfoHash:abcdef1234 Cached:true}", got)
	}
	if _, ok := c.Get(ProviderTorBox, ""); ok {
		t.Fatal("expected miss for empty hash")
	}
	if _, ok := c.Get("", "abcdef1234"); ok {
		t.Fatal("expected miss for empty provider")
	}
	// Different provider must not collide.
	if _, ok := c.Get(ProviderRealDebrid, "abcdef1234"); ok {
		t.Fatal("expected miss for different provider")
	}
}

func TestCacheProviderIsolationAndSetMany(t *testing.T) {
	c := NewCache(5*time.Minute, time.Minute, 10)

	c.SetMany(ProviderTorBox, map[string]CachedResult{
		"h1": {InfoHash: "H1", Cached: true},
		"h2": {InfoHash: "", Cached: false},
	})
	c.Set(ProviderRealDebrid, "h1", false)

	tb1, ok := c.Get(ProviderTorBox, "h1")
	if !ok || !tb1.Cached {
		t.Fatalf("torbox h1 = (%+v, %v), want cached=true", tb1, ok)
	}
	rd1, ok := c.Get(ProviderRealDebrid, "h1")
	if !ok || rd1.Cached {
		t.Fatalf("realdebrid h1 = (%+v, %v), want cached=false", rd1, ok)
	}
	tb2, ok := c.Get(ProviderTorBox, "h2")
	if !ok || tb2.Cached {
		t.Fatalf("torbox h2 = (%+v, %v), want cached=false", tb2, ok)
	}
}

func TestCacheSeparateTTLExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := NewCache(5*time.Minute, time.Minute, 10)
	c.Now = func() time.Time { return now }

	c.Set(ProviderTorBox, "cached", true)
	c.Set(ProviderTorBox, "uncached", false)

	// Just before uncached TTL expiry.
	now = now.Add(59 * time.Second)
	if _, ok := c.Get(ProviderTorBox, "uncached"); !ok {
		t.Fatal("expected uncached hit before TTL")
	}
	if _, ok := c.Get(ProviderTorBox, "cached"); !ok {
		t.Fatal("expected cached hit before TTL")
	}

	// Exactly at uncached TTL expiry.
	now = now.Add(time.Second)
	if _, ok := c.Get(ProviderTorBox, "uncached"); ok {
		t.Fatal("expected uncached miss at TTL")
	}
	if c.Len() != 1 {
		t.Fatalf("Len() = %d, want 1 after expired deletion on read", c.Len())
	}
	if _, ok := c.Get(ProviderTorBox, "cached"); !ok {
		t.Fatal("expected cached hit while still within cachedTTL")
	}

	// At cached TTL expiry.
	now = now.Add(4 * time.Minute)
	if _, ok := c.Get(ProviderTorBox, "cached"); ok {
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

		c.Set(ProviderTorBox, "short", false)
		c.Set(ProviderTorBox, "long", true)

		now = now.Add(2 * time.Minute)
		c.Set(ProviderTorBox, "new", true)

		if c.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", c.Len())
		}
		if _, ok := c.Get(ProviderTorBox, "short"); ok {
			t.Fatal("expected expired entry to be evicted")
		}
		if _, ok := c.Get(ProviderTorBox, "long"); !ok {
			t.Fatal("expected live entry to remain")
		}
		if _, ok := c.Get(ProviderTorBox, "new"); !ok {
			t.Fatal("expected new entry to remain")
		}
	})

	t.Run("evicts oldest expiring when none expired", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		c := NewCache(5*time.Minute, time.Minute, 2)
		c.Now = func() time.Time { return now }

		c.Set(ProviderTorBox, "first", true)
		now = now.Add(10 * time.Second)
		c.Set(ProviderTorBox, "second", true)
		now = now.Add(10 * time.Second)
		c.Set(ProviderTorBox, "third", true)

		if c.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", c.Len())
		}
		if _, ok := c.Get(ProviderTorBox, "first"); ok {
			t.Fatal("expected oldest-expiring entry to be evicted")
		}
		if _, ok := c.Get(ProviderTorBox, "second"); !ok {
			t.Fatal("expected second entry to remain")
		}
		if _, ok := c.Get(ProviderTorBox, "third"); !ok {
			t.Fatal("expected third entry to remain")
		}
	})

	t.Run("updating existing key does not evict", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		c := NewCache(5*time.Minute, time.Minute, 2)
		c.Now = func() time.Time { return now }

		c.Set(ProviderTorBox, "a", true)
		c.Set(ProviderTorBox, "b", true)
		c.Set(ProviderTorBox, "a", false)

		if c.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", c.Len())
		}
		got, ok := c.Get(ProviderTorBox, "a")
		if !ok || got.Cached {
			t.Fatalf("got a = (%+v, %v), want cached=false", got, ok)
		}
		if _, ok := c.Get(ProviderTorBox, "b"); !ok {
			t.Fatal("expected b to remain")
		}
	})
}

func TestCacheGetMany(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := NewCache(5*time.Minute, time.Minute, 10)
	c.Now = func() time.Time { return now }

	c.Set(ProviderTorBox, "h1", true)
	c.Set(ProviderTorBox, "expired", false)
	c.Set(ProviderRealDebrid, "h2", true)
	now = now.Add(2 * time.Minute)

	hits, misses := c.GetMany(ProviderTorBox, []string{" H1 ", "h2", "H2", "expired", "h3", "EXPIRED", ""})

	if len(hits) != 1 || !hits["h1"].Cached || hits["h1"].InfoHash != "h1" {
		t.Fatalf("hits = %+v, want only h1 cached=true", hits)
	}
	wantMisses := []string{"h2", "expired", "h3"}
	if !slices.Equal(misses, wantMisses) {
		t.Fatalf("misses = %v, want %v", misses, wantMisses)
	}
	if c.Len() != 2 {
		t.Fatalf("Len() = %d, want 2 (torbox h1 + realdebrid h2)", c.Len())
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
				prov := ProviderTorBox
				if id%2 == 1 {
					prov = ProviderRealDebrid
				}
				c.Set(prov, h, i%2 == 0)
				_, _ = c.Get(prov, h)
				_, _ = c.GetMany(prov, []string{h, "HASH-0-1"})
				_ = c.Len()
			}
		}(g)
	}
	wg.Wait()
}
