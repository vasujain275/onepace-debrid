package scraper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

type fakeSheets struct {
	episodes []SheetEpisode
	err      error
}

func (f *fakeSheets) FetchEpisodes(context.Context) ([]SheetEpisode, error) {
	return f.episodes, f.err
}

type fakeNyaa struct {
	resolved map[string]struct{ id, hash string }
	byHash   map[string]string
	err      error
}

func (f *fakeNyaa) ResolveURL(_ context.Context, rawURL string) (string, string, error) {
	if f.err != nil {
		return "", "", f.err
	}
	res, ok := f.resolved[rawURL]
	if !ok {
		return "", "", errors.New("unexpected nyaa url: " + rawURL)
	}
	return res.id, res.hash, nil
}

func (f *fakeNyaa) LookupIDByHash(_ context.Context, infoHash string) (string, error) {
	if id, ok := f.byHash[strings.ToLower(infoHash)]; ok {
		return id, nil
	}
	return "", errors.New("hash not found: " + infoHash)
}

func (f *fakeNyaa) DownloadURL(nyaaID string) string {
	return "https://nyaa.example/download/" + nyaaID + ".torrent"
}

type fakeTorrents struct {
	byHash      map[string]*TorrentInfo
	errByHash   map[string]error
	seenURLs    map[string][]string
	failFirstOf map[string]string
}

func (f *fakeTorrents) Fetch(_ context.Context, infoHash string, downloadURLs ...string) (*TorrentInfo, error) {
	h := strings.ToLower(infoHash)
	if f.seenURLs != nil {
		f.seenURLs[h] = append(f.seenURLs[h], downloadURLs...)
	}
	if f.failFirstOf != nil {
		for _, u := range downloadURLs {
			if u == f.failFirstOf[h] {
				return nil, errors.New("simulated primary download failure")
			}
		}
	}
	if err, ok := f.errByHash[h]; ok {
		return nil, err
	}
	info, ok := f.byHash[h]
	if !ok {
		return nil, errors.New("torrent not found: " + h)
	}
	return info, nil
}

type fakeRSS struct {
	idx *RSSIndex
}

func (f *fakeRSS) Fetch(context.Context) *RSSIndex {
	return f.idx
}

type fakeWatch struct {
	idx   *WatchIndex
	pdIDs map[string]string
}

func (f *fakeWatch) FetchIndex(context.Context) *WatchIndex {
	return f.idx
}

func (f *fakeWatch) ResolvePixeldrainID(_ context.Context, entry WatchEntry) string {
	return f.pdIDs[entry.CRC32]
}

type fakeThumbnails struct {
	byEp map[int]string
}

func (f *fakeThumbnails) FetchThumbnails(context.Context) map[int]string {
	return f.byEp
}

type fakeSubtitles struct {
	byID map[string][]catalog.SubtitleRef
	err  error
}

func (f *fakeSubtitles) ConvertEpisode(_ context.Context, _ string, _ int, videoID string) ([]catalog.SubtitleRef, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.byID[videoID], nil
}

func writeTestConfigs(t *testing.T, dir string, kai KaiDataset) (arcsPath, kaiPath string) {
	t.Helper()
	arcsPath = filepath.Join(dir, "arcs.json")
	arcsJSON := "{\n  \"Romance Dawn\": \"RO\",\n  \"Orange Town\": \"OR\"\n}\n"
	if err := os.WriteFile(arcsPath, []byte(arcsJSON), 0o644); err != nil {
		t.Fatalf("write arcs.json: %v", err)
	}
	kaiPath = filepath.Join(dir, "kai.json")
	kb, err := json.Marshal(kai)
	if err != nil {
		t.Fatalf("marshal kai.json: %v", err)
	}
	if err := os.WriteFile(kaiPath, kb, 0o644); err != nil {
		t.Fatalf("write kai.json: %v", err)
	}
	return arcsPath, kaiPath
}

func TestRunFullScrape(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "out")
	staticDir := filepath.Join(dataDir, "static")
	if err := os.MkdirAll(staticDir, 0o755); err != nil {
		t.Fatalf("mkdir static: %v", err)
	}
	// Seed one active subtitle file and one stale subtitle file.
	if err := os.WriteFile(filepath.Join(staticDir, "RO_1_eng.srt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("seed active srt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "OLD_99_eng.srt"), []byte("stale"), 0o644); err != nil {
		t.Fatalf("seed stale srt: %v", err)
	}

	const (
		hashRO1    = "1111111111111111111111111111111111111111"
		hashRO1Ext = "2222222222222222222222222222222222222222"
		hashRO2    = "3333333333333333333333333333333333333333"
		hashOR1    = "4444444444444444444444444444444444444444"
		kaiHash    = "58a1e3423c46b9f49c167918602a118739ef1941"
	)

	kai := KaiDataset{
		InfoHash: kaiHash,
		Episodes: []KaiEpisode{
			{Arc: "Romance Dawn", Title: "Already Covered", AnimeEpisodes: "1-2"},
			{Arc: "Romance Dawn", Title: "Natural Born King"}, // placeholder with empty anime_episodes
			{Arc: "Orange Town", Title: "Buggy the Clown", Thumbnail: "https://img.crunchyroll.example/buggy.jpg", AnimeEpisodes: "5-6", Released: "1999-12-29T00:00:00.000Z"},
			{Arc: "Orange Town", Title: "Chouchou", AnimeEpisodes: "7-8", Released: "2000-01-05T00:00:00.000Z"},
		},
	}
	arcsPath, kaiPath := writeTestConfigs(t, tmp, kai)

	rssIdx := NewRSSIndex()
	ro1RSS := RSSItem{
		InfoHash:       hashRO1,
		CRC32:          "AAAAAAAA",
		TorrentURL:     "https://rss.example/ro1.torrent",
		Resolution:     "1080p",
		AudioTracks:    []string{"Japanese", "English"},
		SubtitleTracks: []string{"English"},
		Dubtitles:      []string{"English"},
		MangaChapters:  "1",
		AnimeEpisodes:  "1-2",
		Trackers:       []string{"udp://tracker-rss:80", "udp://tracker-shared:80"},
		ArcTitle:       "Romance Dawn",
		EpisodeNumber:  1,
		Cut:            "regular",
	}
	ro1Ext := RSSItem{
		InfoHash:       hashRO1Ext,
		CRC32:          "BBBBBBBB",
		TorrentURL:     "https://rss.example/ro1-ext.torrent",
		Resolution:     "1080p",
		AudioTracks:    []string{"Japanese"},
		SubtitleTracks: []string{"English"},
		Trackers:       []string{"udp://tracker-ext:80"},
		ArcTitle:       "Romance Dawn",
		EpisodeNumber:  1,
		Cut:            "extended",
	}
	rssIdx.ByInfoHash[hashRO1] = ro1RSS
	rssIdx.ByCRC32["AAAAAAAA"] = ro1RSS
	rssIdx.ByEpisodeCut[EpisodeCutKey{Arc: "romance dawn", Episode: 1, Cut: "extended"}] = ro1Ext

	watchIdx := NewWatchIndex()
	watchIdx.ByCRC32["AAAAAAAA"] = WatchEntry{
		Slug:           "romance-dawn-01",
		CRC32:          "AAAAAAAA",
		ThumbnailURL:   "https://onepace.net/_next/static/media/ro1.jpg",
		PixeldrainHref: "/go/romance-dawn-01?crc32=AAAAAAAA",
	}
	watchIdx.ByCRC32["BBBBBBBB"] = WatchEntry{
		Slug:           "romance-dawn-01-ext",
		CRC32:          "BBBBBBBB",
		PixeldrainHref: "/go/romance-dawn-01-ext?crc32=BBBBBBBB",
	}

	seenURLs := make(map[string][]string)
	fixedNow := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer

	summary, err := Run(context.Background(), ScrapeOptions{
		DataDir:    dataDir,
		ArcsPath:   arcsPath,
		KaiPath:    kaiPath,
		RSSEnabled: true,
		Logger:     slog.New(slog.NewJSONHandler(&logBuf, nil)),
		Now:        func() time.Time { return fixedNow },
		Sheets: &fakeSheets{
			episodes: []SheetEpisode{
				// Deliberately emit Orange Town first to assert sorting.
				{
					Arc:           "Orange Town",
					Number:        1,
					Title:         "Unmatched Episode",
					AnimeEpisodes: "5-6",
					Download:      SheetDownload{CRC32: "DEADDEAD", NyaaURL: "https://nyaa.example/view/4"},
				},
				{
					Arc:           "Romance Dawn",
					Number:        2,
					Title:         "Morgan",
					Overview:      "No RSS entry",
					AnimeEpisodes: "3-4",
					ReleaseDate:   time.Date(2020, 2, 1, 0, 0, 0, 0, time.UTC),
					Download:      SheetDownload{CRC32: "CCCCCCCC", NyaaURL: "https://nyaa.example/view/3"},
				},
				{
					Arc:           "Romance Dawn",
					Number:        1,
					Title:         "Romance Dawn",
					Overview:      "First episode",
					AnimeEpisodes: "1-2",
					ReleaseDate:   time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Download:      SheetDownload{CRC32: "aaaaaaaa", NyaaURL: "https://nyaa.example/view/1"},
				},
			},
		},
		Nyaa: &fakeNyaa{
			resolved: map[string]struct{ id, hash string }{
				"https://nyaa.example/view/1": {id: "1", hash: hashRO1},
				"https://nyaa.example/view/3": {id: "3", hash: hashRO2},
				"https://nyaa.example/view/4": {id: "4", hash: hashOR1},
			},
		},
		Torrents: &fakeTorrents{
			seenURLs: seenURLs,
			byHash: map[string]*TorrentInfo{
				hashRO1: {
					InfoHash: hashRO1,
					Files:    []TorrentFile{{Index: 0, Name: "[One Pace][1] Romance Dawn 01 [AAAAAAAA].mkv", Size: 100}},
					Trackers: []string{"udp://tracker-shared:80", "udp://tracker-torrent:80"},
				},
				hashRO1Ext: {
					InfoHash: hashRO1Ext,
					Files:    []TorrentFile{{Index: 0, Name: "[One Pace][1] Romance Dawn 01 - Extended Cut [BBBBBBBB].mkv", Size: 150}},
					Trackers: []string{"udp://tracker-ext:80"},
				},
				hashRO2: {
					InfoHash: hashRO2,
					Files: []TorrentFile{
						{Index: 0, Name: "README.txt", Size: 10},
						{Index: 1, Name: "[One Pace][3-4] Romance Dawn 02 [CCCCCCCC].mkv", Size: 200},
					},
					Trackers: []string{"udp://tracker-ro2:80"},
				},
				hashOR1: {
					InfoHash: hashOR1,
					Files:    []TorrentFile{{Index: 0, Name: "[One Pace][5-6] Orange Town 01 [FFFFFFFF].mkv", Size: 300}},
				},
			},
		},
		RSS: &fakeRSS{idx: rssIdx},
		Watch: &fakeWatch{
			idx: watchIdx,
			pdIDs: map[string]string{
				"AAAAAAAA": "PDreg123",
				"BBBBBBBB": "PDext456",
			},
		},
		Thumbnails: &fakeThumbnails{
			byEp: map[int]string{
				1: "https://static.tvmaze.com/uploads/images/original_untouched/ep1.jpg",
				5: "https://static.tvmaze.com/uploads/images/original_untouched/ep5.jpg",
				7: "https://static.tvmaze.com/uploads/images/original_untouched/ep7.jpg",
			},
		},
		Subtitles: &fakeSubtitles{
			byID: map[string][]catalog.SubtitleRef{
				"RO_1": {{ID: "RO_1_eng", Lang: "eng", Path: "static/RO_1_eng.srt"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	if summary.OnePaceEpisodes != 2 {
		t.Fatalf("OnePaceEpisodes = %d, want 2", summary.OnePaceEpisodes)
	}
	if summary.KaiEpisodes != 2 {
		t.Fatalf("KaiEpisodes = %d, want 2", summary.KaiEpisodes)
	}
	if summary.Episodes != 4 {
		t.Fatalf("Episodes = %d, want 4", summary.Episodes)
	}
	if summary.ExtendedVariants != 1 {
		t.Fatalf("ExtendedVariants = %d, want 1", summary.ExtendedVariants)
	}
	if summary.RSSEnriched != 1 {
		t.Fatalf("RSSEnriched = %d, want 1", summary.RSSEnriched)
	}
	if summary.ThumbnailsAttached != 3 {
		t.Fatalf("ThumbnailsAttached = %d, want 3", summary.ThumbnailsAttached)
	}
	if summary.PixeldrainLinked != 2 {
		t.Fatalf("PixeldrainLinked = %d, want 2", summary.PixeldrainLinked)
	}
	if summary.RemovedSubtitles != 1 {
		t.Fatalf("RemovedSubtitles = %d, want 1", summary.RemovedSubtitles)
	}
	if summary.GeneratedAt != "2026-12-21T10:00:00Z" {
		t.Fatalf("GeneratedAt = %q, want 2026-12-21T10:00:00Z", summary.GeneratedAt)
	}

	// Verify RSS torrent URL preferred first.
	if got := seenURLs[hashRO1]; len(got) != 2 || got[0] != "https://rss.example/ro1.torrent" {
		t.Fatalf("RO_1 downloadURLs = %v, want RSS URL first", got)
	}

	// Verify stale subtitle removed and active kept.
	if _, err := os.Stat(filepath.Join(staticDir, "OLD_99_eng.srt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected OLD_99_eng.srt to be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(staticDir, "RO_1_eng.srt")); err != nil {
		t.Fatalf("expected RO_1_eng.srt to remain, err=%v", err)
	}

	// Round-trip data/index.json.
	indexRaw, err := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var idx catalog.Index
	if err := json.Unmarshal(indexRaw, &idx); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	if idx.SchemaVersion != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", idx.SchemaVersion)
	}
	if len(idx.Episodes) != 4 {
		t.Fatalf("len(Episodes) = %d, want 4", len(idx.Episodes))
	}

	ro1 := idx.Episodes["RO_1"]
	if len(ro1.Variants) != 2 {
		t.Fatalf("RO_1 variants = %d, want 2", len(ro1.Variants))
	}
	if ro1.Variants[0].Variant != "regular" || ro1.Variants[0].Resolution != "1080p" {
		t.Fatalf("unexpected RO_1 regular variant: %+v", ro1.Variants[0])
	}
	if len(ro1.Variants[0].Trackers) != 3 {
		t.Fatalf("RO_1 regular trackers = %v, want 3 deduped trackers", ro1.Variants[0].Trackers)
	}
	if len(ro1.Variants[0].Subtitles) != 1 || ro1.Variants[0].Subtitles[0].Path != "static/RO_1_eng.srt" {
		t.Fatalf("unexpected RO_1 subtitles: %+v", ro1.Variants[0].Subtitles)
	}
	if ro1.Variants[1].Variant != "extended" || ro1.Variants[1].InfoHash != hashRO1Ext {
		t.Fatalf("unexpected RO_1 extended variant: %+v", ro1.Variants[1])
	}
	if ro1.Variants[0].PixeldrainID != "PDreg123" {
		t.Fatalf("RO_1 regular PixeldrainID = %q, want PDreg123", ro1.Variants[0].PixeldrainID)
	}
	if len(ro1.Variants[1].Subtitles) != 1 {
		t.Fatalf("expected extended variant to reuse regular subtitles, got %+v", ro1.Variants[1].Subtitles)
	}
	if ro1.Variants[1].PixeldrainID != "PDext456" {
		t.Fatalf("RO_1 extended PixeldrainID = %q, want PDext456", ro1.Variants[1].PixeldrainID)
	}

	or1 := idx.Episodes["OR_1"]
	if len(or1.Variants) != 1 || or1.Variants[0].Source != "kai" {
		t.Fatalf("expected Kai to fill OR_1 gap, got %+v", or1)
	}
	// Crucial: Kai index 2 preserved despite placeholder at index 1!
	if or1.Variants[0].FileIdx == nil || *or1.Variants[0].FileIdx != 2 {
		t.Fatalf("Kai fileIdx = %v, want 2 (placeholder index preserved)", or1.Variants[0].FileIdx)
	}

	// Round-trip meta/series/onepace.json and check ordering.
	metaRaw, err := os.ReadFile(filepath.Join(dataDir, "meta", "series", "onepace.json"))
	if err != nil {
		t.Fatalf("read meta/series/onepace.json: %v", err)
	}
	var meta catalog.MetaResponse
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	if meta.Meta.ID != "onepace" || meta.Meta.Name != "One Pace" {
		t.Fatalf("unexpected series meta: %+v", meta.Meta)
	}
	if meta.Meta.Logo != "https://onepace-data.191227.xyz/assets/one-pace-logo.svg" {
		t.Fatalf("meta.Logo = %q, want https://onepace-data.191227.xyz/assets/one-pace-logo.svg", meta.Meta.Logo)
	}
	wantIDs := []string{"RO_1", "RO_2", "OR_1", "OR_2"}
	if len(meta.Meta.Videos) != len(wantIDs) {
		t.Fatalf("len(Videos) = %d, want %d", len(meta.Meta.Videos), len(wantIDs))
	}
	for i, want := range wantIDs {
		if meta.Meta.Videos[i].ID != want {
			t.Fatalf("Videos[%d].ID = %q, want %q", i, meta.Meta.Videos[i].ID, want)
		}
	}
	if meta.Meta.Videos[0].Season != 1 || meta.Meta.Videos[2].Season != 2 {
		t.Fatalf("unexpected season ordering: %+v", meta.Meta.Videos)
	}
	if meta.Meta.Videos[0].Thumbnail != "https://static.tvmaze.com/uploads/images/original_untouched/ep1.jpg" {
		t.Fatalf("RO_1 Thumbnail = %q, want TVMaze episode 1 URL (not onepace.net)", meta.Meta.Videos[0].Thumbnail)
	}
	if meta.Meta.Videos[1].Thumbnail != "" {
		t.Fatalf("RO_2 Thumbnail = %q, want empty when TVMaze has no entry", meta.Meta.Videos[1].Thumbnail)
	}
	if meta.Meta.Videos[2].Thumbnail != "https://img.crunchyroll.example/buggy.jpg" {
		t.Fatalf("OR_1 Kai Thumbnail = %q, want kai.json thumbnail", meta.Meta.Videos[2].Thumbnail)
	}
	if meta.Meta.Videos[3].Thumbnail != "https://static.tvmaze.com/uploads/images/original_untouched/ep7.jpg" {
		t.Fatalf("OR_2 Kai Thumbnail = %q, want TVMaze fallback URL", meta.Meta.Videos[3].Thumbnail)
	}

	assertVersionManifest(t, dataDir, len(idx.Episodes), true)
}

func TestRunErrorsAndGracefulDegradation(t *testing.T) {
	t.Run("unknown arc fails", func(t *testing.T) {
		tmp := t.TempDir()
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})
		_, err := Run(context.Background(), ScrapeOptions{
			DataDir:  filepath.Join(tmp, "out"),
			ArcsPath: arcsPath,
			KaiPath:  kaiPath,
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{{Arc: "Unknown Arc", Number: 1}},
			},
			Nyaa:      &fakeNyaa{},
			Torrents:  &fakeTorrents{},
			Subtitles: &fakeSubtitles{},
		})
		if err == nil || !strings.Contains(err.Error(), "unknown arc") {
			t.Fatalf("expected unknown arc error, got %v", err)
		}
	})

	t.Run("duplicate episode id fails", func(t *testing.T) {
		tmp := t.TempDir()
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})
		const h = "1111111111111111111111111111111111111111"
		_, err := Run(context.Background(), ScrapeOptions{
			DataDir:  filepath.Join(tmp, "out"),
			ArcsPath: arcsPath,
			KaiPath:  kaiPath,
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{Arc: "Romance Dawn", Number: 1, Download: SheetDownload{CRC32: "AAAAAAAA", NyaaURL: "https://nyaa.example/view/1"}},
					{Arc: "Romance Dawn", Number: 1, Download: SheetDownload{CRC32: "AAAAAAAA", NyaaURL: "https://nyaa.example/view/1"}},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/1": {id: "1", hash: h},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					h: {InfoHash: h, Files: []TorrentFile{{Index: 0, Name: "ep [AAAAAAAA].mkv", Size: 10}}},
				},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err == nil || !strings.Contains(err.Error(), "duplicate episode id") {
			t.Fatalf("expected duplicate episode id error, got %v", err)
		}
	})

	t.Run("empty RSS index degrades gracefully", func(t *testing.T) {
		tmp := t.TempDir()
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})
		const h = "1111111111111111111111111111111111111111"
		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:    filepath.Join(tmp, "out"),
			ArcsPath:   arcsPath,
			KaiPath:    kaiPath,
			RSSEnabled: true,
			RSS:        &fakeRSS{idx: NewRSSIndex()},
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{Arc: "Romance Dawn", Number: 1, Title: "Ep 1", Download: SheetDownload{CRC32: "AAAAAAAA", NyaaURL: "https://nyaa.example/view/1"}},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/1": {id: "1", hash: h},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					h: {InfoHash: h, Files: []TorrentFile{{Index: 0, Name: "ep [AAAAAAAA].mkv", Size: 10}}},
				},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if summary.OnePaceEpisodes != 1 || summary.RSSEnriched != 0 || summary.ExtendedVariants != 0 {
			t.Fatalf("unexpected summary: %+v", summary)
		}
	})

	t.Run("extended cut fetch failure warns and preserves regular episode", func(t *testing.T) {
		tmp := t.TempDir()
		dataDir := filepath.Join(tmp, "out")
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})
		const (
			hReg = "1111111111111111111111111111111111111111"
			hExt = "2222222222222222222222222222222222222222"
		)
		rssIdx := NewRSSIndex()
		rssIdx.ByEpisodeCut[EpisodeCutKey{Arc: "romance dawn", Episode: 1, Cut: "extended"}] = RSSItem{
			InfoHash:      hExt,
			CRC32:         "BBBBBBBB",
			TorrentURL:    "https://rss.example/ext.torrent",
			ArcTitle:      "Romance Dawn",
			EpisodeNumber: 1,
			Cut:           "extended",
		}
		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:    dataDir,
			ArcsPath:   arcsPath,
			KaiPath:    kaiPath,
			RSSEnabled: true,
			RSS:        &fakeRSS{idx: rssIdx},
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{Arc: "Romance Dawn", Number: 1, Title: "Ep 1", Download: SheetDownload{CRC32: "AAAAAAAA", NyaaURL: "https://nyaa.example/view/1"}},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/1": {id: "1", hash: hReg},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					hReg: {InfoHash: hReg, Files: []TorrentFile{{Index: 0, Name: "ep [AAAAAAAA].mkv", Size: 10}}},
				},
				errByHash: map[string]error{
					hExt: errors.New("ext torrent unavailable"),
				},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if summary.OnePaceEpisodes != 1 || summary.ExtendedVariants != 0 {
			t.Fatalf("unexpected summary: %+v", summary)
		}
		if len(summary.Warnings) == 0 {
			t.Fatal("expected warning for failed extended cut fetch")
		}
		raw, err := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
		if err != nil {
			t.Fatalf("read index.json: %v", err)
		}
		var idx catalog.Index
		if err := json.Unmarshal(raw, &idx); err != nil {
			t.Fatalf("unmarshal index.json: %v", err)
		}
		if len(idx.Episodes["RO_1"].Variants) != 1 {
			t.Fatalf("expected only regular variant, got %+v", idx.Episodes["RO_1"].Variants)
		}
	})
}

func TestRunLiveFormatCRC32BatchAndArcAlias(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "out")
	arcsPath := filepath.Join(tmp, "arcs.json")
	arcsJSON := "{\n  \"Romance Dawn\": \"RO\",\n  \"Arabasta\": \"AL\"\n}\n"
	if err := os.WriteFile(arcsPath, []byte(arcsJSON), 0o644); err != nil {
		t.Fatalf("write arcs.json: %v", err)
	}
	kaiPath := filepath.Join(tmp, "kai.json")
	if err := os.WriteFile(kaiPath, []byte(`{"infoHash":"","episodes":[]}`), 0o644); err != nil {
		t.Fatalf("write kai.json: %v", err)
	}

	const (
		hashSingle = "1111111111111111111111111111111111111111"
		hashBatch  = "2222222222222222222222222222222222222222"
	)

	rssIdx := NewRSSIndex()
	singleItem := RSSItem{
		Title:          "[One Pace][1-2] Romance Dawn 01 [1080p][AAAA1111].mkv",
		InfoHash:       hashSingle,
		CRC32:          "AAAA1111",
		TorrentURL:     "https://rss.example/ro1.torrent",
		Resolution:     "1080p",
		AudioTracks:    []string{"ja"},
		SubtitleTracks: []string{"en"},
		Trackers:       []string{"udp://tracker-single:80"},
		Cut:            "regular",
		ArcTitle:       "Romance Dawn",
		EpisodeNumber:  1,
	}
	batchItem := RSSItem{
		Title:          "[One Pace][155-217] Arabasta [1080p]",
		InfoHash:       hashBatch,
		TorrentURL:     "https://rss.example/al-batch.torrent",
		Resolution:     "1080p",
		AudioTracks:    []string{"ja", "en"},
		SubtitleTracks: []string{"en"},
		Trackers:       []string{"udp://tracker-batch:80"},
		Cut:            "regular",
		IsBatch:        true,
	}
	rssIdx.Items = []RSSItem{singleItem, batchItem}
	rssIdx.ByInfoHash[hashSingle] = singleItem
	rssIdx.ByCRC32["AAAA1111"] = singleItem
	rssIdx.ByInfoHash[hashBatch] = batchItem

	fetchCounts := make(map[string]int)
	torrents := &countingFakeTorrents{
		counts: fetchCounts,
		byHash: map[string]*TorrentInfo{
			hashSingle: {
				InfoHash: hashSingle,
				Files:    []TorrentFile{{Index: 0, Name: "[One Pace][1-2] Romance Dawn 01 [AAAA1111].mkv", Size: 100}},
				Trackers: []string{"udp://tracker-t1:80"},
			},
			hashBatch: {
				InfoHash: hashBatch,
				Files: []TorrentFile{
					{Index: 0, Name: "[One Pace][155-156] Arabasta 01 [BBBB1111].mkv", Size: 200},
					{Index: 1, Name: "[One Pace][157-158] Arabasta 02 [BBBB2222].mkv", Size: 250},
				},
				Trackers: []string{"udp://tracker-tb:80"},
			},
		},
	}

	summary, err := Run(context.Background(), ScrapeOptions{
		DataDir:    dataDir,
		ArcsPath:   arcsPath,
		KaiPath:    kaiPath,
		RSSEnabled: true,
		RSS:        &fakeRSS{idx: rssIdx},
		Sheets: &fakeSheets{
			episodes: []SheetEpisode{
				{Arc: "Romance Dawn", Number: 1, Title: "RD 1", Download: SheetDownload{CRC32: "aaaa1111"}},
				{Arc: "Alabasta", Number: 1, Title: "AL 1", Download: SheetDownload{CRC32: "BBBB1111"}},
				{Arc: "Alabasta", Number: 2, Title: "AL 2", Download: SheetDownload{CRC32: "bbbb2222"}},
				{Arc: "Alabasta", Number: 3, Title: "AL 3 Unmatched", Download: SheetDownload{CRC32: "99999999"}},
			},
		},
		Nyaa:      &fakeNyaa{},
		Torrents:  torrents,
		Subtitles: &fakeSubtitles{},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if summary.OnePaceEpisodes != 3 {
		t.Fatalf("OnePaceEpisodes = %d, want 3 (unmatched skipped)", summary.OnePaceEpisodes)
	}
	if fetchCounts[hashBatch] != 1 {
		t.Fatalf("batch torrent fetched %d times, want 1", fetchCounts[hashBatch])
	}
	if len(summary.Warnings) == 0 {
		t.Fatalf("expected warning for unmatched AL_3")
	}

	raw, err := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var idx catalog.Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	if _, ok := idx.Episodes["RO_1"]; !ok {
		t.Fatalf("expected RO_1 resolved via single RSS item")
	}
	al1, ok := idx.Episodes["AL_1"]
	if !ok || al1.Season != 2 || al1.Arc != "Arabasta" {
		t.Fatalf("expected AL_1 mapped to Arabasta season 2, got ok=%v entry=%+v", ok, al1)
	}
	if al1.Variants[0].InfoHash != hashBatch || al1.Variants[0].FileIdx == nil || *al1.Variants[0].FileIdx != 0 {
		t.Fatalf("unexpected AL_1 variant: %+v", al1.Variants[0])
	}
	al2, ok := idx.Episodes["AL_2"]
	if !ok || al2.Variants[0].FileIdx == nil || *al2.Variants[0].FileIdx != 1 {
		t.Fatalf("unexpected AL_2 entry: ok=%v entry=%+v", ok, al2)
	}
	if len(al2.Variants[0].Trackers) != 2 {
		t.Fatalf("expected merged batch trackers on AL_2, got %v", al2.Variants[0].Trackers)
	}
}

func TestRunVersionManifestIncludesSeriesCatalog(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "out")
	catalogPath := filepath.Join(dataDir, filepath.FromSlash(catalogRelPath))
	if err := os.MkdirAll(filepath.Dir(catalogPath), 0o755); err != nil {
		t.Fatalf("mkdir catalog dir: %v", err)
	}
	if err := os.WriteFile(catalogPath, []byte(`{"metas":[{"id":"onepace","type":"series"}]}`+"\n"), 0o644); err != nil {
		t.Fatalf("write seriesCatalog.json: %v", err)
	}

	arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})
	const h = "1111111111111111111111111111111111111111"
	_, err := Run(context.Background(), ScrapeOptions{
		DataDir:  dataDir,
		ArcsPath: arcsPath,
		KaiPath:  kaiPath,
		Sheets: &fakeSheets{
			episodes: []SheetEpisode{
				{Arc: "Romance Dawn", Number: 1, Title: "Ep 1", Download: SheetDownload{CRC32: "AAAAAAAA", NyaaURL: "https://nyaa.example/view/1"}},
			},
		},
		Nyaa: &fakeNyaa{
			resolved: map[string]struct{ id, hash string }{
				"https://nyaa.example/view/1": {id: "1", hash: h},
			},
		},
		Torrents: &fakeTorrents{
			byHash: map[string]*TorrentInfo{
				h: {InfoHash: h, Files: []TorrentFile{{Index: 0, Name: "ep [AAAAAAAA].mkv", Size: 10}}},
			},
		},
		Subtitles: &fakeSubtitles{},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	assertVersionManifest(t, dataDir, 1, true)
}

func assertVersionManifest(t *testing.T, dataDir string, wantEpisodes int, wantCatalog bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, "version.json"))
	if err != nil {
		t.Fatalf("read version.json: %v", err)
	}
	var manifest DataVersionManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("unmarshal version.json: %v", err)
	}
	if manifest.SchemaVersion != 1 {
		t.Fatalf("version.json schemaVersion = %d, want 1", manifest.SchemaVersion)
	}
	if manifest.GeneratedAt == "" {
		t.Fatal("version.json generatedAt is empty")
	}
	if manifest.Episodes != wantEpisodes {
		t.Fatalf("version.json episodes = %d, want %d", manifest.Episodes, wantEpisodes)
	}

	wantPaths := []string{indexRelPath, metaRelPath}
	if wantCatalog {
		wantPaths = append(wantPaths, catalogRelPath)
	} else if _, ok := manifest.Files[catalogRelPath]; ok {
		t.Fatalf("unexpected %s entry when file is absent", catalogRelPath)
	}
	if len(manifest.Files) != len(wantPaths) {
		t.Fatalf("len(version.json files) = %d, want %d (%v)", len(manifest.Files), len(wantPaths), manifest.Files)
	}
	for _, rel := range wantPaths {
		entry, ok := manifest.Files[rel]
		if !ok {
			t.Fatalf("missing %s in version.json files", rel)
		}
		if entry.Path != rel {
			t.Fatalf("entry.Path = %q, want %q", entry.Path, rel)
		}
		disk, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		sum := sha256.Sum256(disk)
		wantHash := hex.EncodeToString(sum[:])
		if entry.SHA256 != wantHash {
			t.Fatalf("%s sha256 = %q, want %q", rel, entry.SHA256, wantHash)
		}
		if entry.Size != int64(len(disk)) {
			t.Fatalf("%s size = %d, want %d", rel, entry.Size, len(disk))
		}
	}
}

type countingFakeTorrents struct {
	byHash map[string]*TorrentInfo
	counts map[string]int
}

func (c *countingFakeTorrents) Fetch(_ context.Context, infoHash string, _ ...string) (*TorrentInfo, error) {
	h := strings.ToLower(infoHash)
	c.counts[h]++
	info, ok := c.byHash[h]
	if !ok {
		return nil, errors.New("torrent not found: " + h)
	}
	return info, nil
}

func TestRunMultiEditSpecialsCoverStoriesAndKaiAlias(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "out")

	arcsPath := filepath.Join(tmp, "arcs.json")
	arcsJSON := `{
  "Romance Dawn": "RO",
  "Arabasta": "AL",
  "The Adventures of Buggy's Crew": "BUGGYS_CREW",
  "Specials": "SP"
}
`
	if err := os.WriteFile(arcsPath, []byte(arcsJSON), 0o644); err != nil {
		t.Fatalf("write arcs.json: %v", err)
	}

	const (
		hashRO1    = "1111111111111111111111111111111111111111"
		hashBuggy1 = "2222222222222222222222222222222222222222"
		hashSP1    = "3333333333333333333333333333333333333333"
		hashMuhn1  = "4444444444444444444444444444444444444444"
		kaiHash    = "58a1e3423c46b9f49c167918602a118739ef1941"
	)

	kaiPath := filepath.Join(tmp, "kai.json")
	kaiPayload, _ := json.Marshal(KaiDataset{
		InfoHash: kaiHash,
		Episodes: []KaiEpisode{
			// Uses "Alabasta" alias instead of canonical "Arabasta".
			{Arc: "Alabasta", Title: "Arabasta Kai 1", AnimeEpisodes: "92-95"},
		},
	})
	if err := os.WriteFile(kaiPath, kaiPayload, 0o644); err != nil {
		t.Fatalf("write kai.json: %v", err)
	}

	editsPath := filepath.Join(tmp, "edits.json")
	editsPayload, _ := json.Marshal(EditsConfig{
		Edits: []EditDefinition{
			defaultOnePaceEditDefinition(),
			{
				ID:          "muhnpace",
				Name:        "Muhn Pace",
				Genre:       "Alternative Edits",
				Description: "English dub pacing cut",
				IDPrefix:    "MUHN",
				Genres:      []string{"Alternative Edits", "Action"},
				Enabled:     true,
				Optional:    true,
				InputFile:   "edits/muhnpace.json",
			},
			{
				ID:        "onigashima",
				Name:      "Onigashima Paced",
				Genre:     "Alternative Edits",
				IDPrefix:  "ONIG",
				Enabled:   true,
				Optional:  true,
				InputFile: "edits/onigashima.json", // deliberately absent -> graceful skip
			},
		},
	})
	if err := os.WriteFile(editsPath, editsPayload, 0o644); err != nil {
		t.Fatalf("write edits.json: %v", err)
	}

	specialsPath := filepath.Join(tmp, "specials.json")
	specialsPayload, _ := json.Marshal(SpecialsConfig{
		Specials: []SpecialEntry{
			{ID: "SPEC_1", Episode: 1, MatchArc: "Specials", MatchEpisode: 1, Overview: "Special overview"},
		},
		CoverStories: []CoverStoryEntry{
			{ID: "COV_BUGGY", MatchArc: "The Adventures of Buggy's Crew", MatchEpisode: 1, Overview: "Buggy cover story"},
		},
	})
	if err := os.WriteFile(specialsPath, specialsPayload, 0o644); err != nil {
		t.Fatalf("write specials.json: %v", err)
	}

	// Stage optional edit input file under fresh dataDir/edits/muhnpace.json.
	muhnInput := filepath.Join(dataDir, "edits", "muhnpace.json")
	if err := os.MkdirAll(filepath.Dir(muhnInput), 0o755); err != nil {
		t.Fatalf("mkdir edits dir: %v", err)
	}
	if err := os.WriteFile(muhnInput, []byte(`{
  "episodes": [
    {
      "id": "MUHN_1",
      "season": 1,
      "episode": 1,
      "arc": "Romance Dawn",
      "title": "Muhn Romance Dawn 01",
      "variants": [
        {
          "variant": "regular",
          "infoHash": "`+hashMuhn1+`",
          "fileIdx": 0,
          "fileName": "[Muhn Pace] 01.mkv",
          "resolution": "1080p"
        }
      ]
    }
  ]
}`), 0o644); err != nil {
		t.Fatalf("write muhnpace input: %v", err)
	}

	summary, err := Run(context.Background(), ScrapeOptions{
		DataDir:      dataDir,
		ArcsPath:     arcsPath,
		KaiPath:      kaiPath,
		EditsPath:    editsPath,
		SpecialsPath: specialsPath,
		Sheets: &fakeSheets{
			episodes: []SheetEpisode{
				{Arc: "Romance Dawn", Number: 1, Title: "Romance Dawn 01", AnimeEpisodes: "1-2", Download: SheetDownload{CRC32: "AAAA1111", NyaaURL: "https://nyaa.example/view/1"}},
				{Arc: "The Adventures of Buggy's Crew", Number: 1, Title: "Buggy's Crew", AnimeEpisodes: "46-47", Download: SheetDownload{CRC32: "BBBB2222", NyaaURL: "https://nyaa.example/view/2"}},
				{Arc: "Specials", Number: 1, Title: "Episode 0", Download: SheetDownload{CRC32: "CCCC3333", NyaaURL: "https://nyaa.example/view/3"}},
			},
		},
		Nyaa: &fakeNyaa{
			resolved: map[string]struct{ id, hash string }{
				"https://nyaa.example/view/1": {id: "1", hash: hashRO1},
				"https://nyaa.example/view/2": {id: "2", hash: hashBuggy1},
				"https://nyaa.example/view/3": {id: "3", hash: hashSP1},
			},
		},
		Torrents: &fakeTorrents{
			byHash: map[string]*TorrentInfo{
				hashRO1:    {InfoHash: hashRO1, Files: []TorrentFile{{Index: 0, Name: "RO1 [AAAA1111].mkv", Size: 10}}},
				hashBuggy1: {InfoHash: hashBuggy1, Files: []TorrentFile{{Index: 0, Name: "BG1 [BBBB2222].mkv", Size: 10}}},
				hashSP1:    {InfoHash: hashSP1, Files: []TorrentFile{{Index: 0, Name: "SP1 [CCCC3333].mkv", Size: 10}}},
			},
		},
		Subtitles: &fakeSubtitles{},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if summary.OnePaceEpisodes != 3 || summary.KaiEpisodes != 1 || summary.AdditionalSeries != 1 || summary.Episodes != 5 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	// Verify index.json contains One Pace, Kai alias (AL_1 -> Arabasta), and Muhn Pace (SeriesID=muhnpace).
	idxRaw, err := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var idx catalog.Index
	if err := json.Unmarshal(idxRaw, &idx); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	if al1, ok := idx.Episodes["AL_1"]; !ok || al1.Arc != "Arabasta" || al1.Season != 2 {
		t.Fatalf("Kai alias episode AL_1 = (%+v, %v)", al1, ok)
	}
	if muhn1, ok := idx.Episodes["MUHN_1"]; !ok || muhn1.SeriesID != "muhnpace" {
		t.Fatalf("MUHN_1 = (%+v, %v)", muhn1, ok)
	}

	// Verify onepace.json has Season 0 special and [Cover Story] tag.
	opRaw, err := os.ReadFile(filepath.Join(dataDir, "meta", "series", "onepace.json"))
	if err != nil {
		t.Fatalf("read onepace.json: %v", err)
	}
	var opMeta catalog.MetaResponse
	_ = json.Unmarshal(opRaw, &opMeta)
	if len(opMeta.Meta.Videos) != 4 {
		t.Fatalf("expected 4 videos in onepace.json, got %d: %+v", len(opMeta.Meta.Videos), opMeta.Meta.Videos)
	}
	if !opMeta.Meta.Videos[0].IsSpecial || opMeta.Meta.Videos[0].Season != 0 || opMeta.Meta.Videos[0].ID != "SP_1" {
		t.Fatalf("expected SP_1 moved to Season 0 special, got %+v", opMeta.Meta.Videos[0])
	}
	if !opMeta.Meta.Videos[3].IsCoverStory || opMeta.Meta.Videos[3].Title != "[Cover Story] Buggy's Crew" {
		t.Fatalf("expected BUGGYS_CREW_1 tagged as cover story, got %+v", opMeta.Meta.Videos[3])
	}

	// Verify generated seriesCatalog.json includes onepace & muhnpace, excludes missing onigashima.
	catRaw, err := os.ReadFile(filepath.Join(dataDir, "catalog", "series", "seriesCatalog.json"))
	if err != nil {
		t.Fatalf("read seriesCatalog.json: %v", err)
	}
	var cat catalog.CatalogResponse
	_ = json.Unmarshal(catRaw, &cat)
	if len(cat.Metas) != 2 || cat.Metas[0].ID != "onepace" || cat.Metas[1].ID != "muhnpace" {
		t.Fatalf("generated seriesCatalog.json = %+v", cat.Metas)
	}

	// Verify version.json includes all 5 files (index, catalog, onepace.json, muhnpace.json).
	vRaw, err := os.ReadFile(filepath.Join(dataDir, "version.json"))
	if err != nil {
		t.Fatalf("read version.json: %v", err)
	}
	var manifest DataVersionManifest
	_ = json.Unmarshal(vRaw, &manifest)
	for _, rel := range []string{indexRelPath, catalogRelPath, metaRelPath, "meta/series/muhnpace.json"} {
		entry, ok := manifest.Files[rel]
		if !ok {
			t.Fatalf("missing %s in version.json", rel)
		}
		disk, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		sum := sha256.Sum256(disk)
		if entry.SHA256 != hex.EncodeToString(sum[:]) || entry.Size != int64(len(disk)) {
			t.Fatalf("digest/size mismatch for %s in version.json", rel)
		}
	}
}

func TestRunDuplicateEpisodeIDAcrossEditsFails(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "out")
	arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})

	editsPath := filepath.Join(tmp, "edits.json")
	editsPayload, _ := json.Marshal(EditsConfig{
		Edits: []EditDefinition{
			defaultOnePaceEditDefinition(),
			{ID: "dup", Name: "Dup Edit", Enabled: true, Optional: true, InputFile: "edits/dup.json"},
		},
	})
	if err := os.WriteFile(editsPath, editsPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	dupInput := filepath.Join(dataDir, "edits", "dup.json")
	if err := os.MkdirAll(filepath.Dir(dupInput), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dupInput, []byte(`{
  "episodes": [
    {"id": "RO_1", "season": 1, "episode": 1, "title": "Colliding ID", "variants": [{"infoHash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	const h = "1111111111111111111111111111111111111111"
	_, err := Run(context.Background(), ScrapeOptions{
		DataDir:   dataDir,
		ArcsPath:  arcsPath,
		KaiPath:   kaiPath,
		EditsPath: editsPath,
		Sheets: &fakeSheets{
			episodes: []SheetEpisode{
				{Arc: "Romance Dawn", Number: 1, Title: "Ep 1", Download: SheetDownload{CRC32: "AAAAAAAA", NyaaURL: "https://nyaa.example/view/1"}},
			},
		},
		Nyaa: &fakeNyaa{
			resolved: map[string]struct{ id, hash string }{
				"https://nyaa.example/view/1": {id: "1", hash: h},
			},
		},
		Torrents: &fakeTorrents{
			byHash: map[string]*TorrentInfo{
				h: {InfoHash: h, Files: []TorrentFile{{Index: 0, Name: "ep [AAAAAAAA].mkv", Size: 10}}},
			},
		},
		Subtitles: &fakeSubtitles{},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicate episode id") {
		t.Fatalf("expected duplicate episode id error across edits, got %v", err)
	}
}

func TestRunPhase3SmartScraperAndMetadata(t *testing.T) {
	t.Run("fresh RSS replaces outdated sheet row and outdated batches sink after fresh batches", func(t *testing.T) {
		tmp := t.TempDir()
		dataDir := filepath.Join(tmp, "out")
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})

		const (
			hashOldRO1   = "1111111111111111111111111111111111111111"
			hashFreshRO1 = "2222222222222222222222222222222222222222"
			hashOldBatch = "3333333333333333333333333333333333333333"
			hashNewBatch = "4444444444444444444444444444444444444444"
		)

		rssXML := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torrent="http://xmlns.ezrss.it/0.1/">
  <channel>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [720p][DEAD1111].mkv</title>
      <link>https://nyaa.example/view/old1</link>
      <pubDate>Mon, 01 Jan 2024 12:00:00 GMT</pubDate>
      <category>outdated</category>
      <torrent:infoHash>` + hashOldRO1 + `</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][1-2] Romance Dawn 01 [1080p][H.265][10bit][HDR10][BEEF1111].mkv</title>
      <link>https://onepace.example/watch/ro1</link>
      <pubDate>Sun, 20 Dec 2026 12:00:00 GMT</pubDate>
      <category>cut/regular</category>
      <enclosure type="application/x-bittorrent" url="https://rss.example/fresh-ro1.torrent"/>
      <torrent:infoHash>` + hashFreshRO1 + `</torrent:infoHash>
      <description><![CDATA[<dl><dt>Audio tracks</dt><dd>en, ja</dd><dt>Subtitle tracks</dt><dd>en, fr</dd></dl>]]></description>
    </item>
    <item>
      <title>[One Pace][5-8] Orange Town [720p]</title>
      <category>outdated</category>
      <enclosure type="application/x-bittorrent" url="https://rss.example/old-batch.torrent"/>
      <torrent:infoHash>` + hashOldBatch + `</torrent:infoHash>
    </item>
    <item>
      <title>[One Pace][5-8] Orange Town [1080p]</title>
      <category>cut/regular</category>
      <enclosure type="application/x-bittorrent" url="https://rss.example/new-batch.torrent"/>
      <torrent:infoHash>` + hashNewBatch + `</torrent:infoHash>
    </item>
  </channel>
</rss>`
		rssIdx, err := ParseRSS([]byte(rssXML))
		if err != nil {
			t.Fatalf("ParseRSS: %v", err)
		}

		fixedNow := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:    dataDir,
			ArcsPath:   arcsPath,
			KaiPath:    kaiPath,
			RSSEnabled: true,
			Now:        func() time.Time { return fixedNow },
			RSS:        &fakeRSS{idx: rssIdx},
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					// Points to outdated Nyaa URL & outdated CRC32 -> must prefer fresh RSS item!
					{
						Arc:           "Romance Dawn",
						Number:        1,
						Title:         "Romance Dawn 01",
						AnimeEpisodes: "1-2",
						Download:      SheetDownload{CRC32: "DEAD1111", NyaaURL: "https://nyaa.example/view/old1"},
					},
					// Exists in BOTH old and new batch -> must resolve from non-outdated batch first!
					{
						Arc:           "Orange Town",
						Number:        1,
						Title:         "Orange Town 01",
						AnimeEpisodes: "5",
						Download:      SheetDownload{CRC32: "BBBB5555"},
					},
					// Legacy CRC32 only inside outdated batch -> still resolves because outdated batch is sunk, not deleted!
					{
						Arc:           "Orange Town",
						Number:        2,
						Title:         "Orange Town 02 Legacy",
						AnimeEpisodes: "6",
						Download:      SheetDownload{CRC32: "CAFE6666"},
					},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/old1": {id: "old1", hash: hashOldRO1},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					hashFreshRO1: {
						InfoHash: hashFreshRO1,
						Files:    []TorrentFile{{Index: 0, Name: "[One Pace][1-2] Romance Dawn 01 [1080p][H.265][10bit][HDR10][BEEF1111].mkv", Size: 222}},
					},
					hashNewBatch: {
						InfoHash: hashNewBatch,
						Files:    []TorrentFile{{Index: 0, Name: "[One Pace][5] Orange Town 01 [1080p][BBBB5555].mkv", Size: 333}},
					},
					hashOldBatch: {
						InfoHash: hashOldBatch,
						Files: []TorrentFile{
							{Index: 0, Name: "[One Pace][5] Orange Town 01 [720p][BBBB5555].mkv", Size: 111},
							{Index: 1, Name: "[One Pace][6] Orange Town 02 [720p][CAFE6666].mkv", Size: 122},
						},
					},
				},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if summary.OnePaceEpisodes != 3 {
			t.Fatalf("OnePaceEpisodes = %d, want 3", summary.OnePaceEpisodes)
		}

		raw, err := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
		if err != nil {
			t.Fatal(err)
		}
		var idx catalog.Index
		if err := json.Unmarshal(raw, &idx); err != nil {
			t.Fatal(err)
		}

		ro1 := idx.Episodes["RO_1"].Variants[0]
		if ro1.InfoHash != hashFreshRO1 || ro1.CRC32 != "BEEF1111" {
			t.Fatalf("RO_1 expected fresh RSS hash %s, got %+v", hashFreshRO1, ro1)
		}
		if ro1.Codec != "H.265" || ro1.BitDepth != "10bit" || ro1.HDR != "HDR10" || ro1.Resolution != "1080p" {
			t.Fatalf("RO_1 expected parsed release tags, got %+v", ro1)
		}

		or1 := idx.Episodes["OR_1"].Variants[0]
		if or1.InfoHash != hashNewBatch {
			t.Fatalf("OR_1 expected non-outdated batch %s, got %s", hashNewBatch, or1.InfoHash)
		}
		or2 := idx.Episodes["OR_2"].Variants[0]
		if or2.InfoHash != hashOldBatch {
			t.Fatalf("OR_2 legacy hash expected outdated batch %s, got %s", hashOldBatch, or2.InfoHash)
		}
	})

	t.Run("release-feed-ahead-of-sheet within window, outside window, and replacing older sheet", func(t *testing.T) {
		tmp := t.TempDir()
		dataDir := filepath.Join(tmp, "out")
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{
			InfoHash: "9999999999999999999999999999999999999999",
			Episodes: []KaiEpisode{
				// Covered by ahead-of-sheet RO_3 -> Kai must NOT emit duplicate!
				{Arc: "Romance Dawn", Title: "Kai Covered By RSS", AnimeEpisodes: "5-6"},
			},
		})

		const (
			hashOldRO1 = "1111111111111111111111111111111111111111"
			hashNewRO1 = "2222222222222222222222222222222222222222"
			hashRO3    = "3333333333333333333333333333333333333333"
			hashTooOld = "4444444444444444444444444444444444444444"
		)

		fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		rssIdx := NewRSSIndex()
		rssIdx.Items = []RSSItem{
			{
				Title:          "[One Pace][1-2] Romance Dawn 01 [1080p][H.265][10bit][BEEF2222].mkv",
				PubDate:        fixedNow.Add(-24 * time.Hour),
				PublishedAt:    fixedNow.Add(-24 * time.Hour),
				InfoHash:       hashNewRO1,
				TorrentURL:     "https://rss.example/ro1-v2.torrent",
				CRC32:          "BEEF2222",
				Cut:            "regular",
				ArcTitle:       "Romance Dawn",
				EpisodeNumber:  1,
				AnimeEpisodes:  "1-2",
				MangaChapters:  "1-2",
				AudioTracks:    []string{"en", "ja"},
				SubtitleTracks: []string{"en"},
			},
			{
				Title:          "[One Pace][5-6] Romance Dawn 03 [1080p][AV1][CA333333].mkv",
				PubDate:        fixedNow.Add(-48 * time.Hour),
				PublishedAt:    fixedNow.Add(-48 * time.Hour),
				InfoHash:       hashRO3,
				TorrentURL:     "https://rss.example/ro3.torrent",
				CRC32:          "CA333333",
				Cut:            "regular",
				ArcTitle:       "Romance Dawn",
				EpisodeNumber:  3,
				AnimeEpisodes:  "5-6",
				MangaChapters:  "5-7",
				AudioTracks:    []string{"ja"},
				SubtitleTracks: []string{"en", "fr"},
			},
			{
				Title:         "[One Pace][7-8] Romance Dawn 04 [1080p][01D44444].mkv",
				PubDate:       fixedNow.Add(-10 * 24 * time.Hour), // outside 7-day window!
				PublishedAt:   fixedNow.Add(-10 * 24 * time.Hour),
				InfoHash:      hashTooOld,
				TorrentURL:    "https://rss.example/ro4.torrent",
				CRC32:         "01D44444",
				Cut:           "regular",
				ArcTitle:      "Romance Dawn",
				EpisodeNumber: 4,
				AnimeEpisodes: "7-8",
			},
		}

		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:           dataDir,
			ArcsPath:          arcsPath,
			KaiPath:           kaiPath,
			RSSEnabled:        true,
			ReleaseWindowDays: 7,
			Now:               func() time.Time { return fixedNow },
			RSS:               &fakeRSS{idx: rssIdx},
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{
						Arc:           "Romance Dawn",
						Number:        1,
						Title:         "Romance Dawn 01",
						AnimeEpisodes: "1-2",
						ReleaseDate:   fixedNow.Add(-30 * 24 * time.Hour),
						Download:      SheetDownload{CRC32: "01D11111", NyaaURL: "https://nyaa.example/view/1"},
					},
					// Forward stub for RO_3 that must be auto-replaced by RSS release-ahead!
					{
						Arc:           "Romance Dawn",
						Number:        3,
						Title:         "Forward",
						AnimeEpisodes: "5-6",
						MangaChapters: "5-7",
						Unreleased:    true,
					},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/1": {id: "1", hash: hashOldRO1},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					hashOldRO1: {InfoHash: hashOldRO1, Files: []TorrentFile{{Index: 0, Name: "ro1-old [01D11111].mkv", Size: 100}}},
					hashNewRO1: {InfoHash: hashNewRO1, Files: []TorrentFile{{Index: 0, Name: "[One Pace][1-2] Romance Dawn 01 [1080p][H.265][10bit][BEEF2222].mkv", Size: 200}}},
					hashRO3:    {InfoHash: hashRO3, Files: []TorrentFile{{Index: 0, Name: "[One Pace][5-6] Romance Dawn 03 [1080p][AV1][CA333333].mkv", Size: 300}}},
				},
			},
			Watch: &fakeWatch{
				idx: &WatchIndex{
					ByCRC32: map[string]WatchEntry{
						"CA333333": {CRC32: "CA333333", PixeldrainHref: "/go/ro3"},
					},
				},
				pdIDs: map[string]string{"CA333333": "pdRO3"},
			},
			Thumbnails: &fakeThumbnails{
				byEp: map[int]string{5: "https://img.example/ep5.jpg"},
			},
			Subtitles: &fakeSubtitles{
				byID: map[string][]catalog.SubtitleRef{
					"RO_3": {{ID: "RO_3_eng", Lang: "eng", Path: "static/RO_3_eng.srt"}},
				},
			},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if summary.OnePaceEpisodes != 2 || summary.KaiEpisodes != 0 {
			t.Fatalf("OnePaceEpisodes=%d KaiEpisodes=%d, want 2 and 0", summary.OnePaceEpisodes, summary.KaiEpisodes)
		}

		idxRaw, _ := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
		var idx catalog.Index
		_ = json.Unmarshal(idxRaw, &idx)
		if idx.Episodes["RO_1"].Variants[0].InfoHash != hashNewRO1 {
			t.Fatalf("expected RO_1 replaced by fresh RSS release, got %+v", idx.Episodes["RO_1"])
		}
		ro3, ok := idx.Episodes["RO_3"]
		if !ok || ro3.Variants[0].InfoHash != hashRO3 || ro3.Variants[0].PixeldrainID != "pdRO3" || ro3.Variants[0].Codec != "AV1" {
			t.Fatalf("unexpected RSS ahead-of-sheet RO_3: ok=%v entry=%+v", ok, ro3)
		}
		if _, exists := idx.Episodes["RO_4"]; exists {
			t.Fatalf("RO_4 outside ReleaseWindowDays must not be ingested ahead of sheet")
		}

		metaRaw, _ := os.ReadFile(filepath.Join(dataDir, "meta", "series", "onepace.json"))
		var meta catalog.MetaResponse
		_ = json.Unmarshal(metaRaw, &meta)
		if len(meta.Meta.Videos) != 2 {
			t.Fatalf("expected 2 videos (Forward RO_3 replaced), got %+v", meta.Meta.Videos)
		}
		if meta.Meta.Videos[1].ID != "RO_3" || meta.Meta.Videos[1].Unreleased || meta.Meta.Videos[1].Thumbnail != "https://img.example/ep5.jpg" {
			t.Fatalf("unexpected RO_3 video after replacing Forward stub: %+v", meta.Meta.Videos[1])
		}
	})

	t.Run("unreleased guidance stubs, auto-omit on Kai fill, Nyaa non-fatal fallback, seasons/ratings, and semantic diff", func(t *testing.T) {
		tmp := t.TempDir()
		dataDir := filepath.Join(tmp, "out")
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{
			InfoHash: "9999999999999999999999999999999999999999",
			Episodes: []KaiEpisode{
				// Covers OR_2 Forward stub (anime 7-8) -> OR_2 Forward stub must be omitted!
				{Arc: "Orange Town", Title: "Kai Covers Forward", AnimeEpisodes: "7-8"},
			},
		})

		seasonsPath := filepath.Join(tmp, "seasons.json")
		if err := os.WriteFile(seasonsPath, []byte(`{
  "1": {"arc": "Romance Dawn", "overview": "Luffy begins his journey.", "poster": "https://img.example/s1.jpg"}
}`), 0o644); err != nil {
			t.Fatal(err)
		}
		ratingsPath := filepath.Join(tmp, "ratings.json")
		if err := os.WriteFile(ratingsPath, []byte(`{
  "RO_1": 9.1,
  "5": 8.4
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		// Seed previous data/index.json to test ComputeDiff across runs:
		// - RO_1 exists with different hash -> Replaced
		// - STALE_99 does not exist in curr -> Removed
		// - OR_1 is newly added -> Added
		prevIndexPath := filepath.Join(dataDir, "data", "index.json")
		if err := os.MkdirAll(filepath.Dir(prevIndexPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prevIndexPath, []byte(`{
  "schemaVersion": 1,
  "episodes": {
    "RO_1": {"id":"RO_1","season":1,"episode":1,"variants":[{"variant":"regular","infoHash":"0000000000000000000000000000000000000000"}]},
    "STALE_99": {"id":"STALE_99","season":1,"episode":99,"variants":[{"variant":"regular","infoHash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}
  }
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		const hashRO1 = "1111111111111111111111111111111111111111"
		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:     dataDir,
			ArcsPath:    arcsPath,
			KaiPath:     kaiPath,
			SeasonsPath: seasonsPath,
			RatingsPath: ratingsPath,
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{
						Arc:           "Romance Dawn",
						Number:        1,
						Title:         "Romance Dawn 01",
						AnimeEpisodes: "1-2",
						Download:      SheetDownload{CRC32: "AAAA1111", NyaaURL: "https://nyaa.example/view/1"},
					},
					// Nyaa fails for RO_2 -> must warn and skip instead of aborting scrape!
					{
						Arc:           "Romance Dawn",
						Number:        2,
						Title:         "Nyaa Broken",
						AnimeEpisodes: "3-4",
						Download:      SheetDownload{CRC32: "BBBB2222", NyaaURL: "https://nyaa.example/view/broken"},
					},
					// Unreleased stub with manga + anime -> kept!
					{
						Arc:           "Romance Dawn",
						Number:        3,
						Title:         "Forward",
						MangaChapters: "8-11",
						AnimeEpisodes: "5-6",
						Unreleased:    true,
					},
					// Unreleased stub covered by Kai (7-8) -> omitted!
					{
						Arc:           "Orange Town",
						Number:        2,
						Title:         "TBA",
						MangaChapters: "12-15",
						AnimeEpisodes: "7-8",
						Unreleased:    true,
					},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/1": {id: "1", hash: hashRO1},
					// "broken" intentionally omitted -> returns error
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					hashRO1: {InfoHash: hashRO1, Files: []TorrentFile{{Index: 0, Name: "ro1 [AAAA1111].mkv", Size: 100}}},
				},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err != nil {
			t.Fatalf("expected non-fatal Nyaa error to skip episode instead of aborting: %v", err)
		}
		if len(summary.Warnings) == 0 {
			t.Fatal("expected warning for failed Nyaa URL")
		}
		if summary.OnePaceEpisodes != 1 || summary.KaiEpisodes != 1 || summary.Episodes != 2 {
			t.Fatalf("unexpected counts: %+v", summary)
		}
		if summary.Diff.Added != 1 || summary.Diff.Replaced != 1 || summary.Diff.Removed != 1 || summary.Diff.Unreleased != 1 || summary.Diff.KaiCount != 1 {
			t.Fatalf("unexpected Diff: %+v (%s)", summary.Diff, summary.Diff.String())
		}

		// Verify index.json does NOT contain an empty-variant entry for unreleased RO_3.
		idxRaw, _ := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
		var idx catalog.Index
		_ = json.Unmarshal(idxRaw, &idx)
		if _, exists := idx.Episodes["RO_3"]; exists {
			t.Fatalf("unreleased RO_3 must not have an index.json entry")
		}

		// Verify meta videos: RO_1 (S1E1 with season overview/poster & rating 9.1),
		// RO_3 (S1E3 unreleased guidance & rating 8.4 from anime ep 5), OR_1 (Kai S2E1).
		metaRaw, _ := os.ReadFile(filepath.Join(dataDir, "meta", "series", "onepace.json"))
		var meta catalog.MetaResponse
		_ = json.Unmarshal(metaRaw, &meta)
		if len(meta.Meta.Videos) != 3 {
			t.Fatalf("len(Videos) = %d, want 3: %+v", len(meta.Meta.Videos), meta.Meta.Videos)
		}
		v0 := meta.Meta.Videos[0]
		if v0.SeasonOverview != "Luffy begins his journey." || v0.SeasonPoster != "https://img.example/s1.jpg" || v0.Rating != 9.1 {
			t.Fatalf("unexpected season metadata/rating on first episode: %+v", v0)
		}
		v1 := meta.Meta.Videos[1]
		wantOv := "Not released yet. Continue with manga chapters 8-11 or original anime episodes 5-6."
		if !v1.Unreleased || v1.Overview != wantOv || v1.Rating != 8.4 || v1.SeasonOverview != "" {
			t.Fatalf("unexpected unreleased video stub: %+v", v1)
		}
	})
}

func TestComputeDiff(t *testing.T) {
	prev := map[string]catalog.EpisodeEntry{
		"RO_1": {ID: "RO_1", Variants: []catalog.StreamVariant{{Variant: "regular", InfoHash: "aaa"}}},
		"RO_2": {ID: "RO_2", Variants: []catalog.StreamVariant{{Variant: "regular", InfoHash: "bbb"}}},
		"RO_3": {ID: "RO_3", Variants: []catalog.StreamVariant{{Variant: "regular", InfoHash: "ccc"}}},
	}
	curr := map[string]catalog.EpisodeEntry{
		"RO_1": {ID: "RO_1", Variants: []catalog.StreamVariant{
			{Variant: "regular", InfoHash: "aaa", PixeldrainID: "pd1", Subtitles: []catalog.SubtitleRef{{Path: "static/ro1.srt"}}},
			{Variant: "extended", InfoHash: "aaa-ext"},
		}},
		"RO_2": {ID: "RO_2", Variants: []catalog.StreamVariant{{Variant: "regular", InfoHash: "bbb-new"}}},
		"OR_1": {ID: "OR_1", Variants: []catalog.StreamVariant{{Variant: "regular", Source: "kai", InfoHash: "kai1"}}},
	}
	videos := []catalog.Video{
		{ID: "RO_1"},
		{ID: "RO_4", Unreleased: true},
	}

	diff := ComputeDiff(prev, curr, videos, DiffExtra{})
	if diff.Added != 1 || diff.Replaced != 1 || diff.Removed != 1 || diff.ExtendedAdded != 1 ||
		diff.Unreleased != 1 || diff.KaiCount != 1 || diff.PixeldrainCovered != 1 || diff.SubtitlesCount != 1 {
		t.Fatalf("unexpected ComputeDiff result: %+v", diff)
	}
	if !strings.Contains(diff.String(), "added=1 replaced=1 removed=1 extendedAdded=1 unreleased=1 kai=1 pixeldrain=1 subtitles=1") {
		t.Fatalf("unexpected diff.String(): %q", diff.String())
	}
}

func TestRunPhase3ReviewRegressions(t *testing.T) {
	t.Run("ExtendedAdded is 0 when prev index already had extended variant", func(t *testing.T) {
		tmp := t.TempDir()
		dataDir := filepath.Join(tmp, "out")
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{})

		const (
			hashReg = "1111111111111111111111111111111111111111"
			hashExt = "2222222222222222222222222222222222222222"
		)

		prevIndexPath := filepath.Join(dataDir, "data", "index.json")
		if err := os.MkdirAll(filepath.Dir(prevIndexPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prevIndexPath, []byte(`{
  "schemaVersion": 1,
  "episodes": {
    "RO_1": {
      "id": "RO_1",
      "season": 1,
      "episode": 1,
      "variants": [
        {"variant": "regular", "infoHash": "`+hashReg+`"},
        {"variant": "extended", "infoHash": "`+hashExt+`"}
      ]
    }
  }
}`), 0o644); err != nil {
			t.Fatal(err)
		}

		rssIdx := NewRSSIndex()
		rssIdx.ByEpisodeCut[EpisodeCutKey{Arc: "romance dawn", Episode: 1, Cut: "extended"}] = RSSItem{
			Title:         "[One Pace][1-2] Romance Dawn 01 Extended Cut [1080p][EEEE2222].mkv",
			InfoHash:      hashExt,
			TorrentURL:    "https://rss.example/ro1-ext.torrent",
			CRC32:         "EEEE2222",
			Cut:           "extended",
			ArcTitle:      "Romance Dawn",
			EpisodeNumber: 1,
		}

		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:    dataDir,
			ArcsPath:   arcsPath,
			KaiPath:    kaiPath,
			RSSEnabled: true,
			RSS:        &fakeRSS{idx: rssIdx},
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{
						Arc:           "Romance Dawn",
						Number:        1,
						Title:         "Romance Dawn 01",
						AnimeEpisodes: "1-2",
						Download:      SheetDownload{CRC32: "AAAA1111", NyaaURL: "https://nyaa.example/view/1"},
					},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/1": {id: "1", hash: hashReg},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					hashReg: {InfoHash: hashReg, Files: []TorrentFile{{Index: 0, Name: "ro1 [AAAA1111].mkv", Size: 100}}},
					hashExt: {InfoHash: hashExt, Files: []TorrentFile{{Index: 0, Name: "ro1-ext [EEEE2222].mkv", Size: 150}}},
				},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if summary.ExtendedVariants != 1 {
			t.Fatalf("ExtendedVariants = %d, want 1", summary.ExtendedVariants)
		}
		if summary.Diff.ExtendedAdded != 0 {
			t.Fatalf("Diff.ExtendedAdded = %d, want 0 when extended variant already existed", summary.Diff.ExtendedAdded)
		}
	})

	t.Run("stub fallback on RSS lacking anime nums, same-day date-only sheet protection, and PixeldrainLinked decrement", func(t *testing.T) {
		tmp := t.TempDir()
		dataDir := filepath.Join(tmp, "out")
		arcsPath, kaiPath := writeTestConfigs(t, tmp, KaiDataset{
			InfoHash: "9999999999999999999999999999999999999999",
			Episodes: []KaiEpisode{
				// Covered by RO_2 stub fallback (anime 3-4) -> Kai must NOT emit duplicate!
				{Arc: "Romance Dawn", Title: "Kai Covered By Stub Fallback", AnimeEpisodes: "3-4"},
			},
		})

		const (
			hashRO1Sheet = "1111111111111111111111111111111111111111"
			hashRO1RSS   = "2222222222222222222222222222222222222222"
			hashRO2RSS   = "3333333333333333333333333333333333333333"
			hashOR1Old   = "4444444444444444444444444444444444444444"
			hashOR1New   = "5555555555555555555555555555555555555555"
		)

		fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		// Same calendar day as date-only sheet date 2026-12-26 00:00:00Z -> must NOT overwrite RO_1!
		sameDayPub := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
		newerPub := time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC)

		rssIdx := NewRSSIndex()
		rssIdx.Items = []RSSItem{
			// Same-day RSS for RO_1 -> must NOT overwrite date-only 2026-12-26 sheet row.
			{
				Title:         "[One Pace][1-2] Romance Dawn 01 [1080p][BBBB1111].mkv",
				PubDate:       sameDayPub,
				PublishedAt:   sameDayPub,
				InfoHash:      hashRO1RSS,
				TorrentURL:    "https://rss.example/ro1-sameday.torrent",
				CRC32:         "BBBB1111",
				Cut:           "regular",
				ArcTitle:      "Romance Dawn",
				EpisodeNumber: 1,
			},
			// Release-ahead RO_2 WITHOUT AnimeEpisodes/MangaChapters -> must inherit from Forward stub RO_2!
			{
				Title:         "[One Pace] Romance Dawn 02 [1080p][CCCC2222].mkv",
				PubDate:       newerPub,
				PublishedAt:   newerPub,
				InfoHash:      hashRO2RSS,
				TorrentURL:    "https://rss.example/ro2.torrent",
				CRC32:         "CCCC2222",
				Cut:           "regular",
				ArcTitle:      "Romance Dawn",
				EpisodeNumber: 2,
			},
			// Newer RSS for OR_1 WITHOUT Pixeldrain -> replaces Pixeldrain-linked sheet row and decrements PixeldrainLinked!
			{
				Title:         "[One Pace][5] Orange Town 01 [1080p][DDDD4444].mkv",
				PubDate:       newerPub,
				PublishedAt:   newerPub,
				InfoHash:      hashOR1New,
				TorrentURL:    "https://rss.example/or1-new.torrent",
				CRC32:         "DDDD4444",
				Cut:           "regular",
				ArcTitle:      "Orange Town",
				EpisodeNumber: 1,
			},
		}

		summary, err := Run(context.Background(), ScrapeOptions{
			DataDir:           dataDir,
			ArcsPath:          arcsPath,
			KaiPath:           kaiPath,
			RSSEnabled:        true,
			ReleaseWindowDays: 7,
			Now:               func() time.Time { return fixedNow },
			RSS:               &fakeRSS{idx: rssIdx},
			Sheets: &fakeSheets{
				episodes: []SheetEpisode{
					{
						Arc:           "Romance Dawn",
						Number:        1,
						Title:         "Romance Dawn 01",
						AnimeEpisodes: "1-2",
						ReleaseDate:   time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC),
						Download:      SheetDownload{CRC32: "AAAA1111", NyaaURL: "https://nyaa.example/view/ro1"},
					},
					{
						Arc:           "Romance Dawn",
						Number:        2,
						Title:         "Forward",
						AnimeEpisodes: "3-4",
						MangaChapters: "3-4",
						Unreleased:    true,
					},
					{
						Arc:           "Orange Town",
						Number:        1,
						Title:         "Orange Town 01",
						AnimeEpisodes: "5",
						ReleaseDate:   time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
						Download:      SheetDownload{CRC32: "EEEE3333", NyaaURL: "https://nyaa.example/view/or1"},
					},
				},
			},
			Nyaa: &fakeNyaa{
				resolved: map[string]struct{ id, hash string }{
					"https://nyaa.example/view/ro1": {id: "ro1", hash: hashRO1Sheet},
					"https://nyaa.example/view/or1": {id: "or1", hash: hashOR1Old},
				},
			},
			Torrents: &fakeTorrents{
				byHash: map[string]*TorrentInfo{
					hashRO1Sheet: {InfoHash: hashRO1Sheet, Files: []TorrentFile{{Index: 0, Name: "ro1-sheet [AAAA1111].mkv", Size: 100}}},
					hashRO1RSS:   {InfoHash: hashRO1RSS, Files: []TorrentFile{{Index: 0, Name: "ro1-rss [BBBB1111].mkv", Size: 101}}},
					hashRO2RSS:   {InfoHash: hashRO2RSS, Files: []TorrentFile{{Index: 0, Name: "ro2-rss [CCCC2222].mkv", Size: 200}}},
					hashOR1Old:   {InfoHash: hashOR1Old, Files: []TorrentFile{{Index: 0, Name: "or1-old [EEEE3333].mkv", Size: 300}}},
					hashOR1New:   {InfoHash: hashOR1New, Files: []TorrentFile{{Index: 0, Name: "or1-new [DDDD4444].mkv", Size: 301}}},
				},
			},
			Watch: &fakeWatch{
				idx: &WatchIndex{
					ByCRC32: map[string]WatchEntry{
						"EEEE3333": {CRC32: "EEEE3333", PixeldrainHref: "/go/or1-old"},
					},
				},
				pdIDs: map[string]string{"EEEE3333": "pdOldOR1"},
			},
			Thumbnails: &fakeThumbnails{
				byEp: map[int]string{3: "https://img.example/ep3.jpg"},
			},
			Subtitles: &fakeSubtitles{},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if summary.KaiEpisodes != 0 {
			t.Fatalf("KaiEpisodes = %d, want 0 (stub fallback should mark anime 3-4 covered)", summary.KaiEpisodes)
		}
		if summary.PixeldrainLinked != 0 || summary.Diff.PixeldrainCovered != 0 {
			t.Fatalf("PixeldrainLinked=%d PixeldrainCovered=%d, want both 0 after replacing Pixeldrain-linked variant",
				summary.PixeldrainLinked, summary.Diff.PixeldrainCovered)
		}

		idxRaw, _ := os.ReadFile(filepath.Join(dataDir, "data", "index.json"))
		var idx catalog.Index
		_ = json.Unmarshal(idxRaw, &idx)
		if idx.Episodes["RO_1"].Variants[0].InfoHash != hashRO1Sheet {
			t.Fatalf("same-day RSS entry must not overwrite date-only sheet row; got %s", idx.Episodes["RO_1"].Variants[0].InfoHash)
		}
		ro2 := idx.Episodes["RO_2"]
		if ro2.AnimeEpisodes != "3-4" || ro2.MangaChapters != "3-4" {
			t.Fatalf("expected RO_2 to inherit stub AnimeEpisodes/MangaChapters, got %+v", ro2)
		}

		metaRaw, _ := os.ReadFile(filepath.Join(dataDir, "meta", "series", "onepace.json"))
		var meta catalog.MetaResponse
		_ = json.Unmarshal(metaRaw, &meta)
		var foundRO2Thumb string
		for _, v := range meta.Meta.Videos {
			if v.ID == "RO_2" {
				foundRO2Thumb = v.Thumbnail
			}
		}
		if foundRO2Thumb != "https://img.example/ep3.jpg" {
			t.Fatalf("expected RO_2 thumbnail from stub animeNums fallback, got %q", foundRO2Thumb)
		}
	})
}
