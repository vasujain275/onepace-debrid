package addon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/debrid"
)

func TestCreateSingleflightPanicSafety(t *testing.T) {
	var g createSingleflight
	started := make(chan struct{})
	release := make(chan struct{})

	var wg sync.WaitGroup
	errs := make(chan error, 3)

	// Leader panics after a waiter joins.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := g.Do(context.Background(), "k1", func() (*debrid.TorrentInfo, error) {
			close(started)
			<-release
			panic("boom")
		})
		errs <- err
	}()

	<-started
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := g.Do(context.Background(), "k1", func() (*debrid.TorrentInfo, error) {
			return &debrid.TorrentInfo{ID: "unexpected"}, nil
		})
		errs <- err
	}()

	// Give waiter goroutine a brief moment to attach to call.done before panicking.
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err == nil || !strings.Contains(err.Error(), "panic") {
			t.Fatalf("expected panic error, got %v", err)
		}
	}

	g.mu.Lock()
	remaining := len(g.calls)
	g.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected g.calls cleaned up after panic, got %d entries", remaining)
	}

	// Subsequent call on the same key works normally.
	got, err := g.Do(context.Background(), "k1", func() (*debrid.TorrentInfo, error) {
		return &debrid.TorrentInfo{ID: "OK"}, nil
	})
	if err != nil || got == nil || got.ID != "OK" {
		t.Fatalf("subsequent Do = (%+v, %v), want ID=OK", got, err)
	}
}

func TestTorrentListCacheBoundedEviction(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := torrentListCache{maxEntries: 2}

	c.Set("expired", []debrid.TorrentInfo{{ID: "1"}}, now.Add(5*time.Second), now)
	c.Set("live-old", []debrid.TorrentInfo{{ID: "2"}}, now.Add(20*time.Second), now)

	// Expired entry is evicted first when inserting a third key.
	now = now.Add(10 * time.Second)
	c.Set("live-new", []debrid.TorrentInfo{{ID: "3"}}, now.Add(30*time.Second), now)

	if _, ok := c.Get("expired", now); ok {
		t.Fatal("expected expired entry to be evicted")
	}
	if _, ok := c.Get("live-old", now); !ok {
		t.Fatal("expected live-old to remain")
	}
	if _, ok := c.Get("live-new", now); !ok {
		t.Fatal("expected live-new to remain")
	}

	// When no entries are expired, oldest expiresAt is evicted.
	c.Set("live-newest", []debrid.TorrentInfo{{ID: "4"}}, now.Add(40*time.Second), now)
	if _, ok := c.Get("live-old", now); ok {
		t.Fatal("expected oldest-expiring entry live-old to be evicted")
	}
	if _, ok := c.Get("live-new", now); !ok {
		t.Fatal("expected live-new to remain")
	}
	if _, ok := c.Get("live-newest", now); !ok {
		t.Fatal("expected live-newest to remain")
	}
}
