package scraper

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func bStr(s string) string {
	return fmt.Sprintf("%d:%s", len(s), s)
}

func bInt(n int64) string {
	return fmt.Sprintf("i%de", n)
}

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func makeSingleFileTorrent(name string, length int64, announce string) (raw []byte, infoHash string) {
	info := "d" +
		bStr("length") + bInt(length) +
		bStr("name") + bStr(name) +
		bStr("piece length") + bInt(16384) +
		bStr("pieces") + bStr(strings.Repeat("x", 20)) +
		"e"
	// Deliberately place "info" before "announce" (unsorted keys) to verify raw byte caching.
	root := "d" +
		bStr("info") + info +
		bStr("announce") + bStr(announce) +
		"e"
	return []byte(root), sha1Hex(info)
}

func makeMultiFileTorrent() (raw []byte, infoHash string) {
	file1 := "d" + bStr("length") + bInt(1000) +
		bStr("path") + "l" + bStr("Arc") + bStr("Ep 01 [ABCD1234].mkv") + "ee"
	file2 := "d" + bStr("length") + bInt(2500) +
		bStr("path") + "l" + bStr("Arc") + bStr("Ep 02 [deadBEEF].mkv") + "ee"
	info := "d" +
		bStr("files") + "l" + file1 + file2 + "e" +
		bStr("name") + bStr("[One Pace] Arc") +
		bStr("piece length") + bInt(32768) +
		bStr("pieces") + bStr(strings.Repeat("y", 20)) +
		"e"
	annList := "l" +
		"l" + bStr("udp://tracker.one:1337") + bStr("  udp://tracker.two:6969  ") + "e" +
		"l" + bStr("") + bStr("udp://tracker.one:1337") + bStr("https://tracker.three/announce") + "e" +
		"e"
	root := "d" +
		bStr("announce") + bStr("udp://tracker.one:1337") +
		bStr("announce-list") + annList +
		bStr("info") + info +
		"e"
	return []byte(root), sha1Hex(info)
}

func TestParseTorrentSingleAndMultiFile(t *testing.T) {
	t.Run("single file torrent and nil FileIdx", func(t *testing.T) {
		raw, wantHash := makeSingleFileTorrent("[One Pace] Ep 01 [A1B2C3D4].mkv", 4242, "udp://tracker.example:6969")
		info, err := ParseTorrent(raw)
		if err != nil {
			t.Fatalf("ParseTorrent failed: %v", err)
		}
		if info.InfoHash != wantHash {
			t.Fatalf("InfoHash = %q, want %q", info.InfoHash, wantHash)
		}
		if len(info.Files) != 1 || info.Files[0].Size != 4242 || info.Files[0].Index != 0 {
			t.Fatalf("unexpected files: %+v", info.Files)
		}
		idx, name, size, ok := MatchCRC32(info, "a1b2c3d4")
		if !ok || idx != nil || name != info.Files[0].Name || size != 4242 {
			t.Fatalf("MatchCRC32 got (%v, %q, %d, %v)", idx, name, size, ok)
		}
		if _, _, _, ok := MatchCRC32(info, "FFFFFFFF"); ok {
			t.Fatal("expected missing CRC32 to return ok=false")
		}
	})

	t.Run("multi file torrent path join, tracker dedupe, and case-insensitive CRC32", func(t *testing.T) {
		raw, wantHash := makeMultiFileTorrent()
		info, err := ParseTorrent(raw)
		if err != nil {
			t.Fatalf("ParseTorrent failed: %v", err)
		}
		if info.InfoHash != wantHash {
			t.Fatalf("InfoHash = %q, want %q", info.InfoHash, wantHash)
		}
		wantFiles := []TorrentFile{
			{Index: 0, Name: "Arc/Ep 01 [ABCD1234].mkv", Size: 1000},
			{Index: 1, Name: "Arc/Ep 02 [deadBEEF].mkv", Size: 2500},
		}
		if !reflect.DeepEqual(info.Files, wantFiles) {
			t.Fatalf("Files = %+v, want %+v", info.Files, wantFiles)
		}
		wantTrackers := []string{
			"udp://tracker.one:1337",
			"udp://tracker.two:6969",
			"https://tracker.three/announce",
		}
		if !reflect.DeepEqual(info.Trackers, wantTrackers) {
			t.Fatalf("Trackers = %+v, want %+v", info.Trackers, wantTrackers)
		}
		idx, name, size, ok := MatchCRC32(info, "DEADBEEF")
		if !ok || idx == nil || *idx != 1 || name != "Arc/Ep 02 [deadBEEF].mkv" || size != 2500 {
			t.Fatalf("MatchCRC32 got (%v, %q, %d, %v)", idx, name, size, ok)
		}
		if _, _, _, ok := MatchCRC32(info, "00000000"); ok {
			t.Fatal("expected missing CRC32 to return ok=false")
		}
	})
}

func TestParseTorrentMalformed(t *testing.T) {
	deeplyNested := strings.Repeat("l", maxBencodeDepth+5) + strings.Repeat("e", maxBencodeDepth+5)
	cases := []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"not a dict", "l1:ae"},
		{"trailing garbage", "d4:infod4:name1:a6:lengthi1eeeX"},
		{"negative zero int", "d4:infod4:name1:a6:lengthi-0eee"},
		{"leading zero int", "d4:infod4:name1:a6:lengthi01eee"},
		{"unterminated int", "d4:infod4:name1:a6:lengthi1"},
		{"leading zero string", "d04:infodee"},
		{"string out of bounds", "d4:info99:abce"},
		{"missing info", "d8:announce3:abce"},
		{"info not dict", "d4:info3:abce"},
		{"missing length and files", "d4:infod4:name1:aee"},
		{"depth exceeded", "d1:x" + deeplyNested + "e"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseTorrent([]byte(tc.data)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestTorrentFetcherCacheAndValidation(t *testing.T) {
	raw, wantHash := makeSingleFileTorrent("One Pace [1234ABCD].mkv", 555, "udp://t:1")
	otherRaw, _ := makeSingleFileTorrent("Other [99999999].mkv", 777, "udp://t:2")

	var directHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/direct.torrent":
			directHits.Add(1)
			_, _ = w.Write(raw)
		case "/wrong.torrent":
			_, _ = w.Write(otherRaw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Run("direct URL override caches raw bytes verbatim and subsequent fetch hits cache", func(t *testing.T) {
		directHits.Store(0)
		cacheDir := t.TempDir()
		fetcher := NewTorrentFetcher(cacheDir)
		fetcher.MinInterval = 0

		info, err := fetcher.Fetch(context.Background(), strings.ToUpper(wantHash), srv.URL+"/direct.torrent", srv.URL+"/fallback.torrent")
		if err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		if info.InfoHash != wantHash {
			t.Fatalf("InfoHash = %q, want %q", info.InfoHash, wantHash)
		}
		if directHits.Load() != 1 {
			t.Fatalf("expected 1 HTTP hit, got %d", directHits.Load())
		}

		cachedBytes, err := os.ReadFile(filepath.Join(cacheDir, wantHash+".torrent"))
		if err != nil {
			t.Fatalf("read cached torrent: %v", err)
		}
		if !bytes.Equal(cachedBytes, raw) {
			t.Fatalf("cached bytes differ from raw downloaded bytes")
		}

		// Cached hit skips HTTP entirely.
		info2, err := fetcher.Fetch(context.Background(), wantHash, srv.URL+"/direct.torrent")
		if err != nil || info2.InfoHash != wantHash {
			t.Fatalf("cached Fetch got (%v, %v)", info2, err)
		}
		if directHits.Load() != 1 {
			t.Fatalf("expected cache hit with no extra HTTP call, got %d", directHits.Load())
		}
	})

	t.Run("wrong infoHash rejected and not cached", func(t *testing.T) {
		cacheDir := t.TempDir()
		fetcher := NewTorrentFetcher(cacheDir)
		fetcher.MinInterval = 0

		if _, err := fetcher.Fetch(context.Background(), wantHash, srv.URL+"/wrong.torrent"); err == nil {
			t.Fatal("expected error on infoHash mismatch")
		}
		if _, err := os.Stat(filepath.Join(cacheDir, wantHash+".torrent")); !os.IsNotExist(err) {
			t.Fatalf("expected wrong torrent not to be cached, stat err=%v", err)
		}
	})

	t.Run("invalid or traversal infoHash rejected before cache or HTTP", func(t *testing.T) {
		directHits.Store(0)
		fetcher := NewTorrentFetcher(t.TempDir())
		fetcher.MinInterval = 0

		for _, bad := range []string{"../evil", strings.Repeat("g", 40), "abcd1234"} {
			if _, err := fetcher.Fetch(context.Background(), bad, srv.URL+"/direct.torrent"); err == nil {
				t.Fatalf("expected error for invalid infoHash %q", bad)
			}
		}
		if directHits.Load() != 0 {
			t.Fatalf("expected 0 HTTP hits for invalid infoHash, got %d", directHits.Load())
		}
	})
}
