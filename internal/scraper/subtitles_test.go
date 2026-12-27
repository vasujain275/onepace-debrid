package scraper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

func TestSubtitleLangCodes(t *testing.T) {
	// Original 12 mappings must remain untouched.
	base := map[string]string{
		"Alternate": "eng",
		"Arabic":    "ara",
		"Deutsch":   "ger",
		"English":   "eng",
		"Extended":  "eng",
		"French":    "fre",
		"Italian":   "ita",
		"Japanese":  "jpn",
		"Polish":    "pol",
		"Portugues": "por",
		"Spanish":   "spa",
		"Turkish":   "tur",
	}
	for k, v := range base {
		if got, ok := LangCodes[k]; !ok || got != v {
			t.Fatalf("LangCodes[%q] = (%q, %v), want (%q, true)", k, got, ok, v)
		}
	}

	// Expanded common mappings.
	expanded := map[string]string{
		"Czech":      "cze",
		"Dutch":      "dut",
		"Finnish":    "fin",
		"Hebrew":     "heb",
		"Indonesian": "ind",
		"Vietnamese": "vie",
	}
	for k, v := range expanded {
		if got, ok := LangCodes[k]; !ok || got != v {
			t.Fatalf("expanded LangCodes[%q] = (%q, %v), want (%q, true)", k, got, ok, v)
		}
	}
}

func TestStripASSTags(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text",
			in:   "1\n00:00:01,000 --> 00:00:02,000\nHello world\n",
			want: "1\n00:00:01,000 --> 00:00:02,000\nHello world\n",
		},
		{
			name: "inline and multiline tags",
			in:   "{\\an8}Line 1 {\\i1}italic{\\i0}\n{\\pos(100,200)}Line 2\n{first}{second}Done",
			want: "Line 1 italic\nLine 2\nDone",
		},
		{
			name: "tag spanning newline",
			in:   "Before {tag\nline} After",
			want: "Before  After",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripASSTags(tc.in); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDedupeSRTCues(t *testing.T) {
	t.Run("drops empty cues, exact duplicates, overlapping duplicates, and merges <=50ms consecutive", func(t *testing.T) {
		in := strings.Join([]string{
			"10",
			"00:00:01,000 --> 00:00:02,000",
			"{\\an8}   ",
			"",
			"11",
			"00:00:03,000 --> 00:00:04,000",
			"Hello!",
			"",
			"12",
			"00:00:03,000 --> 00:00:04,000",
			"Hello!",
			"",
			"13",
			"00:00:04,050 --> 00:00:05,000",
			"Hello!",
			"",
			"14",
			"00:00:05,051 --> 00:00:06,000",
			"Hello!",
			"",
			"15",
			"00:00:06,500 --> 00:00:07,500",
			"Overlapping text",
			"",
			"16",
			"00:00:06,500 --> 00:00:07,500",
			"Other speaker",
			"",
			"17",
			"00:00:07,000 --> 00:00:08,000",
			"Overlapping text",
		}, "\n") + "\n"

		want := strings.Join([]string{
			"1",
			"00:00:03,000 --> 00:00:05,000",
			"Hello!",
			"",
			"2",
			"00:00:05,051 --> 00:00:06,000",
			"Hello!",
			"",
			"3",
			"00:00:06,500 --> 00:00:08,000",
			"Overlapping text",
			"",
			"4",
			"00:00:06,500 --> 00:00:07,500",
			"Other speaker",
		}, "\n") + "\n"

		if got := DedupeSRTCues(in); got != want {
			t.Fatalf("DedupeSRTCues mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("all empty cues returns empty string", func(t *testing.T) {
		in := "1\n00:00:01,000 --> 00:00:02,000\n{\\p1}\n\n2\n00:00:03,000 --> 00:00:04,000\n   \n"
		if got := DedupeSRTCues(in); got != "" {
			t.Fatalf("expected empty string, got %q", got)
		}
	})
}

func TestSRTToVTT(t *testing.T) {
	srt := "\uFEFF1\r\n00:00:01,000 --> 00:00:02,500\r\nHello, world! Go --> fast, now.\r\n\r\n2\r\n00:00:03,250 --> 00:00:04,000 align:start\r\n1,234\r\n"
	want := "WEBVTT\n\n1\n00:00:01.000 --> 00:00:02.500\nHello, world! Go --> fast, now.\n\n2\n00:00:03.250 --> 00:00:04.000 align:start\n1,234\n"

	if got := SRTToVTT(srt); got != want {
		t.Fatalf("SRTToVTT mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestSubtitleConvertEpisode(t *testing.T) {
	t.Run("missing subtitles dir returns nil gracefully", func(t *testing.T) {
		c := NewSubtitleConverter(filepath.Join(t.TempDir(), "does-not-exist"), t.TempDir())
		refs, err := c.ConvertEpisode(context.Background(), "Romance Dawn", 1, "onepace:1:1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if refs != nil {
			t.Fatalf("expected nil refs, got %v", refs)
		}
	})

	t.Run("empty subtitles dir config returns nil gracefully", func(t *testing.T) {
		c := NewSubtitleConverter("", t.TempDir())
		refs, err := c.ConvertEpisode(context.Background(), "Romance Dawn", 1, "onepace:1:1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if refs != nil {
			t.Fatalf("expected nil refs, got %v", refs)
		}
	})

	t.Run("filters sorts dedupes strips tags and emits relative paths", func(t *testing.T) {
		subsDir := t.TempDir()
		staticDir := filepath.Join(t.TempDir(), "static")

		files := []string{
			"[One Pace] Romance Dawn 01 [1080p] English.ass",
			"[One Pace] Romance Dawn 01 [1080p] Alternate.ass",
			"[One Pace] Romance Dawn 01 [1080p] English Extended.ass",
			"[One Pace] Romance Dawn 01 [1080p] Spanish.ass",
			"[One Pace] Romance Dawn 01 [1080p].ass", // defaults to English (deduped)
			"[One Pace] Romance Dawn 02 [1080p] French.ass",
			"[One Pace] Romance Dawn 01 [1080p] French.txt",
		}
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(subsDir, f), []byte("[Events]\nComment: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,note\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,Hi\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		var mu sync.Mutex
		var converted []string
		c := &SubtitleConverter{
			SubtitlesDir:    subsDir,
			StaticDir:       staticDir,
			SubtitleWorkers: 1,
			RunFFmpeg: func(_ context.Context, inputASS, outputSRT string) error {
				rawASS, err := os.ReadFile(inputASS)
				if err != nil {
					return err
				}
				if strings.Contains(string(rawASS), "Comment:") {
					return errors.New("expected PreFilterASS to run before ffmpeg")
				}
				mu.Lock()
				converted = append(converted, filepath.Base(inputASS))
				mu.Unlock()
				return os.WriteFile(outputSRT, []byte("1\n00:00:01,000 --> 00:00:02,000\n{\\an8}Hi\n"), 0o644)
			},
		}

		refs, err := c.ConvertEpisode(context.Background(), "Romance Dawn", 1, "onepace:1:1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		wantRefs := []catalog.SubtitleRef{
			{ID: "onepace:1:1_eng", Lang: "eng", Path: "static/onepace:1:1_eng.srt"},
			{ID: "onepace:1:1_spa", Lang: "spa", Path: "static/onepace:1:1_spa.srt"},
		}
		if !reflect.DeepEqual(refs, wantRefs) {
			t.Fatalf("refs mismatch:\ngot:  %+v\nwant: %+v", refs, wantRefs)
		}

		// Sorted order puts Alternate.ass before English Extended.ass, English.ass, and .ass.
		wantConverted := []string{
			"[One Pace] Romance Dawn 01 [1080p] Alternate.ass",
			"[One Pace] Romance Dawn 01 [1080p] Spanish.ass",
		}
		if !reflect.DeepEqual(converted, wantConverted) {
			t.Fatalf("converted order mismatch:\ngot:  %v\nwant: %v", converted, wantConverted)
		}

		data, err := os.ReadFile(filepath.Join(staticDir, "onepace:1:1_eng.srt"))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := string(data), "1\n00:00:01,000 --> 00:00:02,000\nHi\n"; got != want {
			t.Fatalf("stripped srt mismatch:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("defaults to English when regex does not match", func(t *testing.T) {
		subsDir := t.TempDir()
		staticDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(subsDir, "[One Pace] Orange Town 01 [1080p].ass"), []byte("ass"), 0o644); err != nil {
			t.Fatal(err)
		}

		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    staticDir,
			RunFFmpeg: func(_ context.Context, _, outputSRT string) error {
				return os.WriteFile(outputSRT, []byte("ok\n"), 0o644)
			},
		}
		refs, err := c.ConvertEpisode(context.Background(), "Orange Town", 1, "onepace:2:1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []catalog.SubtitleRef{{ID: "onepace:2:1_eng", Lang: "eng", Path: "static/onepace:2:1_eng.srt"}}
		if !reflect.DeepEqual(refs, want) {
			t.Fatalf("got %+v, want %+v", refs, want)
		}
	})

	t.Run("skips unmapped language individually without dropping valid sibling tracks", func(t *testing.T) {
		subsDir := t.TempDir()
		staticDir := t.TempDir()
		for _, f := range []string{
			"[One Pace] Baratie 01 [1080p] Klingon.ass",
			"[One Pace] Baratie 01 [1080p] English.ass",
			"[One Pace] Baratie 01 [1080p] Spanish.ass",
		} {
			if err := os.WriteFile(filepath.Join(subsDir, f), []byte("ass"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		var mu sync.Mutex
		var called []string
		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    staticDir,
			RunFFmpeg: func(_ context.Context, inputASS, outputSRT string) error {
				base := filepath.Base(inputASS)
				if strings.Contains(base, "Klingon") {
					t.Errorf("ffmpeg should not be called for unmapped language %s", base)
				}
				mu.Lock()
				called = append(called, base)
				mu.Unlock()
				return os.WriteFile(outputSRT, []byte("1\n00:00:01,000 --> 00:00:02,000\nHi\n"), 0o644)
			},
		}
		refs, err := c.ConvertEpisode(context.Background(), "Baratie", 1, "onepace:5:1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []catalog.SubtitleRef{
			{ID: "onepace:5:1_eng", Lang: "eng", Path: "static/onepace:5:1_eng.srt"},
			{ID: "onepace:5:1_spa", Lang: "spa", Path: "static/onepace:5:1_spa.srt"},
		}
		if !reflect.DeepEqual(refs, want) {
			t.Fatalf("refs = %+v, want %+v", refs, want)
		}
		if len(called) != 2 {
			t.Fatalf("expected 2 ffmpeg calls, got %d (%v)", len(called), called)
		}
	})

	t.Run("atomic temp cleanup on ffmpeg failure", func(t *testing.T) {
		subsDir := t.TempDir()
		staticDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(subsDir, "[One Pace] Arlong Park 01 [1080p] English.ass"), []byte("ass"), 0o644); err != nil {
			t.Fatal(err)
		}

		var seenTempASS string
		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    staticDir,
			RunFFmpeg: func(_ context.Context, inputASS, outputSRT string) error {
				seenTempASS = inputASS
				_ = os.WriteFile(outputSRT, []byte("partial corrupted output"), 0o644)
				return errors.New("ffmpeg exploded")
			},
		}

		_, err := c.ConvertEpisode(context.Background(), "Arlong Park", 1, "AP_1")
		if err == nil || !strings.Contains(err.Error(), "ffmpeg exploded") {
			t.Fatalf("expected ffmpeg error, got %v", err)
		}

		entries, readErr := os.ReadDir(staticDir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("expected staticDir to have no leftover temp or partial files, found %v", entries)
		}
		if seenTempASS != "" {
			if _, statErr := os.Stat(seenTempASS); !os.IsNotExist(statErr) {
				t.Fatalf("expected temp ASS file %s to be cleaned up, err=%v", seenTempASS, statErr)
			}
		}
	})

	t.Run("bounded parallel worker pool produces deterministic sorted refs", func(t *testing.T) {
		subsDir := t.TempDir()
		staticDir := t.TempDir()
		langs := []string{"Turkish", "Arabic", "Spanish", "French", "English", "Deutsch"}
		for _, l := range langs {
			name := "[One Pace] Alabasta 01 [1080p] " + l + ".ass"
			if err := os.WriteFile(filepath.Join(subsDir, name), []byte("ass"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		var active atomic.Int32
		var maxActive atomic.Int32
		c := &SubtitleConverter{
			SubtitlesDir:    subsDir,
			StaticDir:       staticDir,
			SubtitleWorkers: 2,
			RunFFmpeg: func(_ context.Context, _, outputSRT string) error {
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				active.Add(-1)
				return os.WriteFile(outputSRT, []byte("1\n00:00:01,000 --> 00:00:02,000\nLine\n"), 0o644)
			},
		}

		refs, err := c.ConvertEpisode(context.Background(), "Alabasta", 1, "AL_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(refs) != len(langs) {
			t.Fatalf("got %d refs, want %d", len(refs), len(langs))
		}
		if maxActive.Load() > 2 {
			t.Fatalf("worker pool exceeded bound 2: maxActive=%d", maxActive.Load())
		}
		if maxActive.Load() < 2 {
			t.Fatalf("expected concurrent execution up to 2 workers, got maxActive=%d", maxActive.Load())
		}

		// Verify deterministic sort by (Lang, ID).
		gotLangs := make([]string, len(refs))
		for i, r := range refs {
			gotLangs[i] = r.Lang
		}
		if !slices.IsSorted(gotLangs) {
			t.Fatalf("refs not sorted by Lang: %v", gotLangs)
		}
	})

	t.Run("SubtitleFormat srt, vtt, both, and RTL post-processing wiring", func(t *testing.T) {
		subsDir := t.TempDir()
		for _, f := range []string{
			"[One Pace] Water Seven 01 [1080p] Arabic.ass",
			"[One Pace] Water Seven 01 [1080p] English.ass",
		} {
			if err := os.WriteFile(filepath.Join(subsDir, f), []byte("ass"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		fakeFFmpeg := func(_ context.Context, inputASS, outputSRT string) error {
			if strings.Contains(inputASS, "Arabic") {
				return os.WriteFile(outputSRT, []byte("1\n00:00:01,000 --> 00:00:02,000\n!مرحبا\n\n2\n00:00:02,030 --> 00:00:03,000\n!مرحبا\n"), 0o644)
			}
			return os.WriteFile(outputSRT, []byte("1\n00:00:01,000 --> 00:00:02,000\n{\\an8}Hello, world!\n"), 0o644)
		}

		t.Run("vtt only", func(t *testing.T) {
			staticDir := t.TempDir()
			c := &SubtitleConverter{
				SubtitlesDir:   subsDir,
				StaticDir:      staticDir,
				SubtitleFormat: "vtt",
				RunFFmpeg:      fakeFFmpeg,
			}
			refs, err := c.ConvertEpisode(context.Background(), "Water Seven", 1, "WS_1")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			wantRefs := []catalog.SubtitleRef{
				{ID: "WS_1_ara", Lang: "ara", Path: "static/WS_1_ara.vtt"},
				{ID: "WS_1_eng", Lang: "eng", Path: "static/WS_1_eng.vtt"},
			}
			if !reflect.DeepEqual(refs, wantRefs) {
				t.Fatalf("refs mismatch:\ngot:  %+v\nwant: %+v", refs, wantRefs)
			}
			if _, err := os.Stat(filepath.Join(staticDir, "WS_1_ara.srt")); !os.IsNotExist(err) {
				t.Fatalf("expected no .srt file in vtt-only mode")
			}
			araVTT, err := os.ReadFile(filepath.Join(staticDir, "WS_1_ara.vtt"))
			if err != nil {
				t.Fatal(err)
			}
			wantAraVTT := "WEBVTT\n\n1\n00:00:01.000 --> 00:00:03.000\n\u202Bمرحبا!\u202C\n"
			if string(araVTT) != wantAraVTT {
				t.Fatalf("ara vtt mismatch:\ngot:  %q\nwant: %q", string(araVTT), wantAraVTT)
			}
		})

		t.Run("both srt and vtt", func(t *testing.T) {
			staticDir := t.TempDir()
			c := &SubtitleConverter{
				SubtitlesDir:   subsDir,
				StaticDir:      staticDir,
				SubtitleFormat: "both",
				RunFFmpeg:      fakeFFmpeg,
			}
			refs, err := c.ConvertEpisode(context.Background(), "Water Seven", 1, "WS_1")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			wantRefs := []catalog.SubtitleRef{
				{ID: "WS_1_ara", Lang: "ara", Path: "static/WS_1_ara.srt"},
				{ID: "WS_1_ara_vtt", Lang: "ara", Path: "static/WS_1_ara.vtt"},
				{ID: "WS_1_eng", Lang: "eng", Path: "static/WS_1_eng.srt"},
				{ID: "WS_1_eng_vtt", Lang: "eng", Path: "static/WS_1_eng.vtt"},
			}
			if !reflect.DeepEqual(refs, wantRefs) {
				t.Fatalf("refs mismatch:\ngot:  %+v\nwant: %+v", refs, wantRefs)
			}
			araSRT, err := os.ReadFile(filepath.Join(staticDir, "WS_1_ara.srt"))
			if err != nil {
				t.Fatal(err)
			}
			wantAraSRT := "1\n00:00:01,000 --> 00:00:03,000\n\u202Bمرحبا!\u202C\n"
			if string(araSRT) != wantAraSRT {
				t.Fatalf("ara srt mismatch:\ngot:  %q\nwant: %q", string(araSRT), wantAraSRT)
			}
			engVTT, err := os.ReadFile(filepath.Join(staticDir, "WS_1_eng.vtt"))
			if err != nil {
				t.Fatal(err)
			}
			wantEngVTT := "WEBVTT\n\n1\n00:00:01.000 --> 00:00:02.000\nHello, world!\n"
			if string(engVTT) != wantEngVTT {
				t.Fatalf("eng vtt mismatch:\ngot:  %q\nwant: %q", string(engVTT), wantEngVTT)
			}
		})

		t.Run("invalid SubtitleFormat returns error", func(t *testing.T) {
			c := &SubtitleConverter{
				SubtitlesDir:   subsDir,
				StaticDir:      t.TempDir(),
				SubtitleFormat: "invalid",
			}
			if _, err := c.ConvertEpisode(context.Background(), "Water Seven", 1, "WS_1"); err == nil {
				t.Fatal("expected error for invalid SubtitleFormat")
			}
		})
	})

	t.Run("skips and removes oversized subtitle without leaving temp files", func(t *testing.T) {
		subsDir := t.TempDir()
		staticDir := t.TempDir()
		for _, f := range []string{
			"[One Pace] Enies Lobby 04 [1080p] Arabic.ass",
			"[One Pace] Enies Lobby 04 [1080p] English.ass",
		} {
			if err := os.WriteFile(filepath.Join(subsDir, f), []byte("ass"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		oversizedPath := filepath.Join(staticDir, "EH_4_ara.srt")
		if err := os.WriteFile(oversizedPath, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}

		oversized := "1\n00:00:01,000 --> 00:00:02,000\n" + strings.Repeat("a", maxSubtitleBytes+1) + "\n"
		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    staticDir,
			RunFFmpeg: func(_ context.Context, inputASS, outputSRT string) error {
				if strings.Contains(inputASS, "Arabic") {
					return os.WriteFile(outputSRT, []byte(oversized), 0o644)
				}
				return os.WriteFile(outputSRT, []byte("1\n00:00:01,000 --> 00:00:02,000\nok\n"), 0o644)
			},
		}

		refs, err := c.ConvertEpisode(context.Background(), "Enies Lobby", 4, "EH_4")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		want := []catalog.SubtitleRef{{ID: "EH_4_eng", Lang: "eng", Path: "static/EH_4_eng.srt"}}
		if !reflect.DeepEqual(refs, want) {
			t.Fatalf("refs mismatch:\ngot:  %+v\nwant: %+v", refs, want)
		}
		if _, err := os.Stat(oversizedPath); !os.IsNotExist(err) {
			t.Fatalf("expected oversized subtitle %s to be removed, stat err=%v", oversizedPath, err)
		}
		entries, err := os.ReadDir(staticDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "EH_4_eng.srt" {
			t.Fatalf("expected only EH_4_eng.srt in staticDir, got %v", entries)
		}
	})
}

func TestCleanStaleSubtitles(t *testing.T) {
	t.Run("missing dir ignored", func(t *testing.T) {
		removed, err := CleanStaleSubtitles(filepath.Join(t.TempDir(), "missing"), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if removed != 0 {
			t.Fatalf("expected 0 removed, got %d", removed)
		}
	})

	t.Run("removes stale srt and vtt files", func(t *testing.T) {
		dir := t.TempDir()
		for _, f := range []string{"keep.srt", "keep.vtt", "stale1.srt", "stale2.vtt", "notes.txt"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		removed, err := CleanStaleSubtitles(dir, map[string]bool{
			"static/keep.srt": true,
			"static/keep.vtt": true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if removed != 2 {
			t.Fatalf("expected 2 removed, got %d", removed)
		}

		for _, f := range []string{"keep.srt", "keep.vtt", "notes.txt"} {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				t.Fatalf("expected %s to remain: %v", f, err)
			}
		}
		for _, f := range []string{"stale1.srt", "stale2.vtt"} {
			if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be deleted, stat err=%v", f, err)
			}
		}
	})
}

func TestConvertEpisodePrefersNonCanceledRootError(t *testing.T) {
	subsDir := t.TempDir()
	staticDir := t.TempDir()
	for _, lang := range []string{"Arabic", "English"} {
		name := "[One Pace] Skypiea 01 [1080p] " + lang + ".ass"
		if err := os.WriteFile(filepath.Join(subsDir, name), []byte("ass"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rootErr := errors.New("root ffmpeg failure")
	var arabicStarted sync.WaitGroup
	arabicStarted.Add(1)

	c := &SubtitleConverter{
		SubtitlesDir:    subsDir,
		StaticDir:       staticDir,
		SubtitleWorkers: 2,
		RunFFmpeg: func(ctx context.Context, inputASS, _ string) error {
			if strings.Contains(inputASS, "Arabic") {
				arabicStarted.Done()
				<-ctx.Done()
				return ctx.Err()
			}
			arabicStarted.Wait()
			return rootErr
		},
	}

	_, err := c.ConvertEpisode(context.Background(), "Skypiea", 1, "SK_1")
	if !errors.Is(err, rootErr) {
		t.Fatalf("ConvertEpisode err = %v, want %v (must not be masked by context.Canceled)", err, rootErr)
	}
}

func TestParseTimestampMS(t *testing.T) {
	valid := []struct {
		in   string
		want int64
	}{
		{"00:00:00,000", 0},
		{"00:00:01,250", 1250},
		{"01:02:03.456", 3723456},
		{"12:59:59,999", ((12*60+59)*60+59)*1000 + 999},
	}
	for _, tc := range valid {
		got, ok := parseTimestampMS(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("parseTimestampMS(%q) = (%d, %v), want (%d, true)", tc.in, got, ok, tc.want)
		}
	}

	invalid := []string{
		"",
		"00:00:01",
		"0:00:01,000",
		"00:0:01,000",
		"00:00:1,000",
		"00:00:01,00",
		"00:00:01,0000",
		"+1:00:01,000",
		"+12:00:01,000",
		"00:+1:01,000",
		"00:+12:01,000",
		"00:00:+1,000",
		"00:00:+12,000",
		"00:00:01,+12",
		"00:00:01,+01",
		"-1:00:01,000",
		"00:-1:01,000",
		"00:00:-1,000",
		"00:00:01,-01",
		"00:60:00,000",
		"00:00:60,000",
		"0a:00:01,000",
		"00:00:01,00a",
		"1_2:00:01,000",
	}
	for _, in := range invalid {
		if got, ok := parseTimestampMS(in); ok {
			t.Fatalf("parseTimestampMS(%q) = (%d, true), want (_, false)", in, got)
		}
	}
}
