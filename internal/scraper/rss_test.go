package scraper

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func loadSampleRSS(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/rss_sample.xml")
	if err != nil {
		t.Fatalf("read testdata/rss_sample.xml: %v", err)
	}
	return data
}

func TestRSSParseSample(t *testing.T) {
	idx, err := ParseRSS(loadSampleRSS(t))
	if err != nil {
		t.Fatalf("ParseRSS() unexpected error: %v", err)
	}
	if len(idx.Items) != 6 {
		t.Fatalf("len(idx.Items) = %d, want 6", len(idx.Items))
	}

	// 1. Regular episode with full <dl> metadata.
	reg := idx.Items[0]
	wantDate := time.Date(2026, time.December, 20, 22, 0, 0, 0, time.UTC)
	if !reg.PubDate.Equal(wantDate) {
		t.Errorf("reg.PubDate = %v, want %v", reg.PubDate, wantDate)
	}
	if reg.InfoHash != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("reg.InfoHash = %q, want lowercase hash", reg.InfoHash)
	}
	if reg.CRC32 != "A2AF36C9" {
		t.Errorf("reg.CRC32 = %q, want A2AF36C9", reg.CRC32)
	}
	if reg.Cut != "regular" {
		t.Errorf("reg.Cut = %q, want regular", reg.Cut)
	}
	if reg.FileName != "[One Pace][1097-1098] Egghead 23 [1080p][A2AF36C9].mkv" {
		t.Errorf("reg.FileName = %q", reg.FileName)
	}
	if reg.TorrentURL != "https://onepace.net/torrents/0123456789abcdef0123456789abcdef01234567.torrent" {
		t.Errorf("reg.TorrentURL = %q", reg.TorrentURL)
	}
	if reg.ArcTitle != "Egghead" || reg.EpisodeNumber != 23 || reg.IsBatch {
		t.Errorf("reg arc/ep/batch = (%q, %d, %v), want (Egghead, 23, false)", reg.ArcTitle, reg.EpisodeNumber, reg.IsBatch)
	}
	if reg.MangaChapters != "1097-1098" {
		t.Errorf("reg.MangaChapters = %q, want 1097-1098", reg.MangaChapters)
	}
	if reg.AnimeEpisodes != "1130-1131" {
		t.Errorf("reg.AnimeEpisodes = %q, want 1130-1131", reg.AnimeEpisodes)
	}
	if reg.Resolution != "1080p" {
		t.Errorf("reg.Resolution = %q, want 1080p", reg.Resolution)
	}
	if !reflect.DeepEqual(reg.SubtitleTracks, []string{"de", "en", "fr"}) {
		t.Errorf("reg.SubtitleTracks = %v, want [de en fr]", reg.SubtitleTracks)
	}
	if !reflect.DeepEqual(reg.Dubtitles, []string{"en"}) {
		t.Errorf("reg.Dubtitles = %v, want [en]", reg.Dubtitles)
	}
	if !reflect.DeepEqual(reg.AudioTracks, []string{"en", "ja"}) {
		t.Errorf("reg.AudioTracks = %v, want [en ja]", reg.AudioTracks)
	}
	wantTrackers := []string{
		"udp://tracker.opentrackr.org:1337/announce",
		"http://nyaa.tracker.wf:7777/announce",
	}
	if !reflect.DeepEqual(reg.Trackers, wantTrackers) {
		t.Errorf("reg.Trackers = %v, want %v", reg.Trackers, wantTrackers)
	}

	// 2. Extended cut episode with Changelog <details>.
	ext := idx.Items[1]
	if ext.Cut != "extended" || ext.CRC32 != "8CDE785C" {
		t.Errorf("ext cut/crc = (%q, %q), want (extended, 8CDE785C)", ext.Cut, ext.CRC32)
	}
	if ext.ArcTitle != "Egghead" || ext.EpisodeNumber != 23 || ext.IsBatch {
		t.Errorf("ext arc/ep/batch = (%q, %d, %v), want (Egghead, 23, false)", ext.ArcTitle, ext.EpisodeNumber, ext.IsBatch)
	}
	if ext.AnimeEpisodes != "1130-1132" {
		t.Errorf("ext.AnimeEpisodes = %q, want 1130-1132 (em-dash normalized)", ext.AnimeEpisodes)
	}

	// 3. Older item without <dl> metadata; CRC32 from dn=, filename stripped of .torrent.
	old := idx.Items[2]
	if old.CRC32 != "CAFEBABE" {
		t.Errorf("old.CRC32 = %q, want CAFEBABE (from magnet dn=)", old.CRC32)
	}
	if old.FileName != "[One Pace][1-2] Romance Dawn 01 [720p][deadbeef].mkv" {
		t.Errorf("old.FileName = %q, want .torrent stripped", old.FileName)
	}
	if old.Resolution != "" || len(old.AudioTracks) != 0 {
		t.Errorf("old metadata expected empty, got res=%q audio=%v", old.Resolution, old.AudioTracks)
	}

	// 4. Multi-episode batch pack excluded from ByEpisodeCut.
	batch := idx.Items[3]
	if !batch.IsBatch {
		t.Errorf("batch.IsBatch = false, want true")
	}
	if batch.EpisodeNumber != 0 {
		t.Errorf("batch.EpisodeNumber = %d, want 0", batch.EpisodeNumber)
	}
	for k, v := range idx.ByEpisodeCut {
		if v.InfoHash == batch.InfoHash {
			t.Errorf("batch item unexpectedly indexed in ByEpisodeCut under key %+v", k)
		}
	}

	// 5. Missing <enclosure>, extended cut inferred from title, invalid pubDate -> zero time.
	noEnc := idx.Items[4]
	if noEnc.TorrentURL != "" {
		t.Errorf("noEnc.TorrentURL = %q, want empty", noEnc.TorrentURL)
	}
	if noEnc.Cut != "extended" {
		t.Errorf("noEnc.Cut = %q, want extended", noEnc.Cut)
	}
	if !noEnc.PubDate.IsZero() {
		t.Errorf("noEnc.PubDate = %v, want zero time", noEnc.PubDate)
	}

	// 6. Malformed HTML inside CDATA must not fail parse.
	badHTML := idx.Items[5]
	if !reflect.DeepEqual(badHTML.AudioTracks, []string{"ja", "en"}) {
		t.Errorf("badHTML.AudioTracks = %v, want [ja en]", badHTML.AudioTracks)
	}
	if badHTML.PubDate.IsZero() {
		t.Errorf("badHTML.PubDate unexpectedly zero for RFC822 date")
	}
}

func TestRSSLookups(t *testing.T) {
	idx, err := ParseRSS(loadSampleRSS(t))
	if err != nil {
		t.Fatalf("ParseRSS() unexpected error: %v", err)
	}

	t.Run("LookupByEpisode", func(t *testing.T) {
		tests := []struct {
			name     string
			idx      *RSSIndex
			infoHash string
			crc32    string
			wantOK   bool
			wantCRC  string
		}{
			{
				name:     "match by uppercase infoHash",
				idx:      idx,
				infoHash: "0123456789ABCDEF0123456789ABCDEF01234567",
				crc32:    "8CDE785C", // differs to confirm infoHash takes priority
				wantOK:   true,
				wantCRC:  "A2AF36C9",
			},
			{
				name:    "fallback to lowercase crc32",
				idx:     idx,
				crc32:   "8cde785c",
				wantOK:  true,
				wantCRC: "8CDE785C",
			},
			{
				name:     "no match",
				idx:      idx,
				infoHash: "ffffffffffffffffffffffffffffffffffffffff",
				crc32:    "00000000",
				wantOK:   false,
			},
			{
				name:   "nil index",
				idx:    nil,
				crc32:  "A2AF36C9",
				wantOK: false,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				got, ok := tc.idx.LookupByEpisode(tc.infoHash, tc.crc32)
				if ok != tc.wantOK {
					t.Fatalf("LookupByEpisode() ok = %v, want %v", ok, tc.wantOK)
				}
				if ok && got.CRC32 != tc.wantCRC {
					t.Errorf("LookupByEpisode() CRC32 = %q, want %q", got.CRC32, tc.wantCRC)
				}
			})
		}
	})

	t.Run("LookupExtendedCut", func(t *testing.T) {
		tests := []struct {
			name    string
			idx     *RSSIndex
			arc     string
			episode int
			wantOK  bool
			wantCRC string
		}{
			{
				name:    "normalized arc match",
				idx:     idx,
				arc:     "  EggHead ",
				episode: 23,
				wantOK:  true,
				wantCRC: "8CDE785C",
			},
			{
				name:    "title-inferred extended cut",
				idx:     idx,
				arc:     "Wano",
				episode: 5,
				wantOK:  true,
				wantCRC: "5555BBBB",
			},
			{
				name:    "regular-only episode not returned",
				idx:     idx,
				arc:     "Romance Dawn",
				episode: 1,
				wantOK:  false,
			},
			{
				name:    "batch arc excluded",
				idx:     idx,
				arc:     "Skypiea",
				episode: 1,
				wantOK:  false,
			},
			{
				name:    "nil index",
				idx:     nil,
				arc:     "Egghead",
				episode: 23,
				wantOK:  false,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				got, ok := tc.idx.LookupExtendedCut(tc.arc, tc.episode)
				if ok != tc.wantOK {
					t.Fatalf("LookupExtendedCut() ok = %v, want %v", ok, tc.wantOK)
				}
				if ok && got.CRC32 != tc.wantCRC {
					t.Errorf("LookupExtendedCut() CRC32 = %q, want %q", got.CRC32, tc.wantCRC)
				}
			})
		}
	})
}

func TestRSSClientFetch(t *testing.T) {
	sample := loadSampleRSS(t)

	newTestLogger := func(buf *bytes.Buffer) *slog.Logger {
		return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	}

	t.Run("200 OK parses and indexes", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write(sample)
		}))
		defer srv.Close()

		var logBuf bytes.Buffer
		client := NewRSSClient(srv.URL, newTestLogger(&logBuf))
		idx := client.Fetch(context.Background())

		if idx == nil {
			t.Fatal("Fetch() returned nil")
		}
		if len(idx.Items) != 6 {
			t.Fatalf("len(idx.Items) = %d, want 6", len(idx.Items))
		}
		if logBuf.Len() != 0 {
			t.Errorf("unexpected warning logs: %s", logBuf.String())
		}
	})

	t.Run("HTTP 500 degrades gracefully", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()

		var logBuf bytes.Buffer
		client := NewRSSClient(srv.URL, newTestLogger(&logBuf))
		idx := client.Fetch(context.Background())

		assertEmptyIndexAndWarn(t, idx, logBuf.String())
	})

	t.Run("invalid XML degrades gracefully", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("<rss><channel><item></rss>"))
		}))
		defer srv.Close()

		var logBuf bytes.Buffer
		client := NewRSSClient(srv.URL, newTestLogger(&logBuf))
		idx := client.Fetch(context.Background())

		assertEmptyIndexAndWarn(t, idx, logBuf.String())
	})

	t.Run("unreachable URL degrades gracefully", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := srv.URL
		srv.Close()

		var logBuf bytes.Buffer
		client := NewRSSClient(url, newTestLogger(&logBuf))
		idx := client.Fetch(context.Background())

		assertEmptyIndexAndWarn(t, idx, logBuf.String())
	})
}

func assertEmptyIndexAndWarn(t *testing.T, idx *RSSIndex, logs string) {
	t.Helper()
	if idx == nil {
		t.Fatal("Fetch() returned nil index")
	}
	if len(idx.Items) != 0 || idx.ByInfoHash == nil || idx.ByCRC32 == nil || idx.ByEpisodeCut == nil {
		t.Fatalf("expected non-nil empty index, got %+v", idx)
	}
	if !strings.Contains(logs, "rss enrichment unavailable; continuing without RSS") {
		t.Errorf("expected warning log, got %q", logs)
	}
}

func TestRSSOutdatedDuplicateAndArcBatch(t *testing.T) {
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torrent="http://xmlns.ezrss.it/0.1/">
  <channel>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [1080p][11111111].mkv</title>
      <category>cut/regular</category>
      <torrent:infoHash>aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [1080p][22222222].mkv</title>
      <category>cut/regular</category>
      <torrent:infoHash>bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [720p][33333333].mkv</title>
      <category>Outdated</category>
      <category>cut/regular</category>
      <torrent:infoHash>cccccccccccccccccccccccccccccccccccccccc</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-7] Romance Dawn [1080p]</title>
      <category>cut/regular</category>
      <enclosure type="application/x-bittorrent" url="https://onepace.net/torrents/rd-batch.torrent"/>
      <torrent:infoHash>dddddddddddddddddddddddddddddddddddddddd</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][8-21] Orange Town [1080p]</title>
      <category>outdated</category>
      <torrent:infoHash>eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][22-41] Syrup Village [1080p]</title>
      <category>cut/regular</category>
    </item>
  </channel>
</rss>`

	idx, err := ParseRSS([]byte(feed))
	if err != nil {
		t.Fatalf("ParseRSS() error: %v", err)
	}

	// Outdated item kept in Items with flag, excluded from all indexes.
	if !idx.Items[2].Outdated {
		t.Errorf("expected Items[2].Outdated = true")
	}
	if _, ok := idx.ByInfoHash["cccccccccccccccccccccccccccccccccccccccc"]; ok {
		t.Errorf("outdated infoHash should not be indexed")
	}
	if _, ok := idx.ByCRC32["33333333"]; ok {
		t.Errorf("outdated CRC32 should not be indexed")
	}

	// Duplicate non-outdated (arc, ep, cut) keeps first/newest.
	key := EpisodeCutKey{Arc: "romance dawn", Episode: 1, Cut: "regular"}
	got, ok := idx.ByEpisodeCut[key]
	if !ok {
		t.Fatalf("expected ByEpisodeCut[%+v] present", key)
	}
	if got.CRC32 != "11111111" || got.InfoHash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("expected newest duplicate (11111111), got CRC=%q hash=%q", got.CRC32, got.InfoHash)
	}

	// Arc pack without episode number/CRC32 flagged IsBatch and returned by BatchItems().
	if !idx.Items[3].IsBatch {
		t.Errorf("expected arc pack Items[3].IsBatch = true")
	}
	batches := idx.BatchItems()
	if len(batches) != 1 {
		t.Fatalf("len(BatchItems()) = %d, want 1: %+v", len(batches), batches)
	}
	if batches[0].InfoHash != "dddddddddddddddddddddddddddddddddddddddd" {
		t.Errorf("BatchItems()[0].InfoHash = %q, want rd batch hash", batches[0].InfoHash)
	}
}

func TestRSSExtendedShortAndWanoActBatch(t *testing.T) {
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torrent="http://xmlns.ezrss.it/0.1/">
  <channel>
    <item>
      <title>[One Pace][1051-1052] Wano 62 Extended [1080p][3EC45BF1].mkv</title>
      <torrent:infoHash>1111222233334444555566667777888899990000</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][909-924] Wano Act 1 [720p]</title>
      <category>cut/regular</category>
      <torrent:infoHash>0000999988887777666655554444333322221111</torrent:infoHash>
    </item>
  </channel>
</rss>`

	idx, err := ParseRSS([]byte(feed))
	if err != nil {
		t.Fatalf("ParseRSS() error: %v", err)
	}

	ext, ok := idx.LookupExtendedCut("Wano", 62)
	if !ok {
		t.Fatalf("expected LookupExtendedCut(Wano, 62) to match")
	}
	if ext.CRC32 != "3EC45BF1" || ext.Cut != "extended" || ext.IsBatch || ext.ArcTitle != "Wano" || ext.EpisodeNumber != 62 {
		t.Errorf("unexpected extended item: %+v", ext)
	}

	act := idx.Items[1]
	if !act.IsBatch || act.EpisodeNumber != 0 || act.ArcTitle != "" {
		t.Errorf("expected Wano Act 1 to be batch, got IsBatch=%v arc=%q ep=%d", act.IsBatch, act.ArcTitle, act.EpisodeNumber)
	}
	if _, indexed := idx.ByEpisodeCut[EpisodeCutKey{Arc: "wano act", Episode: 1, Cut: "regular"}]; indexed {
		t.Errorf("Wano Act 1 must not be indexed in ByEpisodeCut")
	}
	batches := idx.BatchItems()
	if len(batches) != 1 || batches[0].InfoHash != "0000999988887777666655554444333322221111" {
		t.Errorf("unexpected BatchItems(): %+v", batches)
	}
}

func TestRSSOutdatedTrackingAndBatchOrdering(t *testing.T) {
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torrent="http://xmlns.ezrss.it/0.1/">
  <channel>
    <item>
      <title>[One Pace][1-7] Romance Dawn [720p]</title>
      <link>https://nyaa.si/view/100</link>
      <pubDate>Mon, 01 Jan 2024 12:00:00 GMT</pubDate>
      <category>outdated</category>
      <enclosure type="application/x-bittorrent" url="https://onepace.net/torrents/old-batch.torrent"/>
      <torrent:infoHash>1111111111111111111111111111111111111111</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [720p][AAAA1111].mkv</title>
      <link>https://nyaa.si/view/101</link>
      <pubDate>Tue, 02 Jan 2024 12:00:00 +0000</pubDate>
      <category>Outdated</category>
      <torrent:infoHash>2222222222222222222222222222222222222222</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-7] Romance Dawn [1080p]</title>
      <link>https://nyaa.si/view/200</link>
      <pubDate>Wed, 10 Dec 2026 12:00:00 GMT</pubDate>
      <category>cut/regular</category>
      <enclosure type="application/x-bittorrent" url="https://onepace.net/torrents/new-batch.torrent"/>
      <torrent:infoHash>3333333333333333333333333333333333333333</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [1080p][BBBB2222].mkv</title>
      <link>https://nyaa.si/view/201</link>
      <pubDate>Thu, 24 Dec 2026 18:00:00 +0000</pubDate>
      <category>cut/regular</category>
      <torrent:infoHash>4444444444444444444444444444444444444444</torrent:infoHash>
    </item>
  </channel>
</rss>`

	idx, err := ParseRSS([]byte(feed))
	if err != nil {
		t.Fatalf("ParseRSS() error: %v", err)
	}
	if !idx.OutdatedTagged {
		t.Fatal("expected OutdatedTagged = true")
	}
	if !idx.IsOutdatedHash("1111111111111111111111111111111111111111") ||
		!idx.IsOutdatedHash("2222222222222222222222222222222222222222") {
		t.Fatalf("expected outdated hashes tracked, got %+v", idx.OutdatedHashes)
	}
	if !idx.IsOutdatedURL("https://nyaa.si/view/100") ||
		!idx.IsOutdatedURL("https://nyaa.si/view/101/") ||
		!idx.IsOutdatedURL("https://onepace.net/torrents/old-batch.torrent") {
		t.Fatalf("expected outdated URLs tracked, got %+v", idx.OutdatedURLs)
	}
	if !idx.IsOutdatedCRC32("aaaa1111") {
		t.Fatalf("expected outdated CRC32 tracked, got %+v", idx.OutdatedCRC32s)
	}
	if idx.IsOutdatedHash("3333333333333333333333333333333333333333") {
		t.Fatal("fresh batch hash unexpectedly marked outdated")
	}

	wantPub := time.Date(2026, time.December, 24, 18, 0, 0, 0, time.UTC)
	if !idx.Items[3].PublishedAt.Equal(wantPub) {
		t.Fatalf("Items[3].PublishedAt = %v, want %v", idx.Items[3].PublishedAt, wantPub)
	}

	// BatchItems still returns only non-outdated batches; AllBatchItems sorts fresh first and sinks outdated.
	freshOnly := idx.BatchItems()
	if len(freshOnly) != 1 || freshOnly[0].InfoHash != "3333333333333333333333333333333333333333" {
		t.Fatalf("BatchItems() = %+v", freshOnly)
	}
	allBatches := idx.AllBatchItems()
	if len(allBatches) != 2 {
		t.Fatalf("len(AllBatchItems()) = %d, want 2: %+v", len(allBatches), allBatches)
	}
	if allBatches[0].Outdated || allBatches[0].InfoHash != "3333333333333333333333333333333333333333" {
		t.Fatalf("expected non-outdated batch first, got %+v", allBatches[0])
	}
	if !allBatches[1].Outdated || allBatches[1].InfoHash != "1111111111111111111111111111111111111111" {
		t.Fatalf("expected outdated batch sunk to end, got %+v", allBatches[1])
	}

	freshReg, ok := idx.LookupRegularCut("Romance Dawn", 1)
	if !ok || freshReg.CRC32 != "BBBB2222" {
		t.Fatalf("LookupRegularCut() = (%+v, %v), want BBBB2222", freshReg, ok)
	}
}
