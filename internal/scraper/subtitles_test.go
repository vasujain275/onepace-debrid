package scraper

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

func TestSubtitleLangCodes(t *testing.T) {
	want := map[string]string{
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
	if !reflect.DeepEqual(LangCodes, want) {
		t.Fatalf("LangCodes mismatch:\ngot:  %v\nwant: %v", LangCodes, want)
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
			if err := os.WriteFile(filepath.Join(subsDir, f), []byte("ass"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		var converted []string
		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    staticDir,
			RunFFmpeg: func(_ context.Context, inputASS, outputSRT string) error {
				converted = append(converted, filepath.Base(inputASS))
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

	t.Run("unknown language returns error", func(t *testing.T) {
		subsDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(subsDir, "[One Pace] Baratie 01 [1080p] Klingon.ass"), []byte("ass"), 0o644); err != nil {
			t.Fatal(err)
		}

		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    t.TempDir(),
			RunFFmpeg: func(_ context.Context, _, _ string) error {
				t.Fatal("ffmpeg should not be called for unknown language")
				return nil
			},
		}
		_, err := c.ConvertEpisode(context.Background(), "Baratie", 1, "onepace:5:1")
		if err == nil || !strings.Contains(err.Error(), "Klingon") {
			t.Fatalf("expected unknown language error mentioning Klingon, got %v", err)
		}
	})

	t.Run("skips and removes oversized subtitle", func(t *testing.T) {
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

		oversized := strings.Repeat("a", maxSubtitleBytes+1)
		c := &SubtitleConverter{
			SubtitlesDir: subsDir,
			StaticDir:    staticDir,
			RunFFmpeg: func(_ context.Context, inputASS, outputSRT string) error {
				if strings.Contains(inputASS, "Arabic") {
					return os.WriteFile(outputSRT, []byte(oversized), 0o644)
				}
				return os.WriteFile(outputSRT, []byte("ok\n"), 0o644)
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
		if _, err := os.Stat(filepath.Join(staticDir, "EH_4_eng.srt")); err != nil {
			t.Fatalf("expected normal subtitle to remain: %v", err)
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

	t.Run("removes only stale srt files", func(t *testing.T) {
		dir := t.TempDir()
		for _, f := range []string{"keep.srt", "stale1.srt", "stale2.srt", "notes.txt"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		removed, err := CleanStaleSubtitles(dir, map[string]bool{
			"static/keep.srt": true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if removed != 2 {
			t.Fatalf("expected 2 removed, got %d", removed)
		}

		for _, f := range []string{"keep.srt", "notes.txt"} {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				t.Fatalf("expected %s to remain: %v", f, err)
			}
		}
		for _, f := range []string{"stale1.srt", "stale2.srt"} {
			if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be deleted, stat err=%v", f, err)
			}
		}
	})
}
