package addon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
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

func TestFormatStreamTitleRicherMetadata(t *testing.T) {
	ep := catalog.EpisodeEntry{
		ID:            "RO_1",
		Title:         "Romance Dawn 01",
		MangaChapters: "1-2",
	}

	t.Run("full tech and track summary", func(t *testing.T) {
		v := catalog.StreamVariant{
			Variant:        "regular",
			Source:         "onepace",
			FileName:       "[One Pace][1-2] Romance Dawn 01 [1080p][HEVC][10bit][HDR10][CAFEBABE].mkv",
			FileSize:       512 * 1024 * 1024,
			DurationSec:    1440,
			Codec:          "H.265",
			BitDepth:       "10bit",
			HDR:            "HDR10",
			AudioTracks:    []string{"en", "ja"},
			SubtitleTracks: []string{"ar", "de", "en", "es", "fr", "it", "ja", "ko", "pt", "ru", "tr", "zh"},
		}
		got := formatStreamTitle(ep, v)
		wantParts := []string{
			"Romance Dawn 01",
			"Dual Audio",
			"Ch. 1-2 • 24m • 512.0 MB",
			"H.265 10bit HDR10 • EN/JA Audio • 12 Subs",
			v.FileName,
		}
		for _, want := range wantParts {
			if !strings.Contains(got, want) {
				t.Fatalf("formatStreamTitle() missing %q in:\n%s", want, got)
			}
		}
	})

	t.Run("few subtitle languages listed concisely", func(t *testing.T) {
		v := catalog.StreamVariant{
			Codec:          "H.264",
			BitDepth:       "8bit",
			AudioTracks:    []string{"ja"},
			SubtitleTracks: []string{"de", "en", "fr"},
		}
		got := formatStreamTitle(ep, v)
		if !strings.Contains(got, "H.264 8bit • JA Audio • 3 Subs (DE/EN/FR)") {
			t.Fatalf("unexpected formatStreamTitle():\n%s", got)
		}
	})

	t.Run("empty tech fields cleanly omitted", func(t *testing.T) {
		v := catalog.StreamVariant{
			FileSize: 100 * 1024 * 1024,
			FileName: "ep.mkv",
		}
		got := formatStreamTitle(ep, v)
		want := "Romance Dawn 01\nCh. 1-2 • 100.0 MB\nep.mkv"
		if got != want {
			t.Fatalf("formatStreamTitle() =\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("empty extraBadges filtered out", func(t *testing.T) {
		v := catalog.StreamVariant{
			Variant:  "extended",
			FileName: "ep.mkv",
		}
		got := formatStreamTitle(ep, v, "", "   ", "Direct HTTPS (Pixeldrain)")
		want := "Romance Dawn 01\nExtended Cut | Direct HTTPS (Pixeldrain)\nCh. 1-2\nep.mkv"
		if got != want {
			t.Fatalf("formatStreamTitle() =\n%q\nwant:\n%q", got, want)
		}
	})
}
