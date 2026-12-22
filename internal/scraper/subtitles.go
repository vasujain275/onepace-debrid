package scraper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

// maxSubtitleBytes caps converted SRT output under Cloudflare Pages' 25 MiB per-file limit.
const maxSubtitleBytes = 20 * 1024 * 1024

// LangCodes maps One Pace subtitle filename language names to ISO-639-2 codes.
// Matches legacy scripts/subtitles.ts verbatim.
var LangCodes = map[string]string{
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

var (
	subLangRe = regexp.MustCompile(`\] ([^\[\]]+?)(?: Extended)?\.ass$`)
	assTagRe  = regexp.MustCompile(`(?m)\{[^}]*\}`)
)

// FFmpegRunner converts an input ASS subtitle file to an output SRT file.
type FFmpegRunner func(ctx context.Context, inputASS, outputSRT string) error

// SubtitleConverter discovers One Pace ASS subtitle files, converts them to SRT,
// strips ASS override tags, and writes them under StaticDir.
type SubtitleConverter struct {
	SubtitlesDir string
	StaticDir    string
	RunFFmpeg    FFmpegRunner
}

// NewSubtitleConverter returns a SubtitleConverter backed by the system ffmpeg binary.
func NewSubtitleConverter(subtitlesDir, staticDir string) *SubtitleConverter {
	return &SubtitleConverter{
		SubtitlesDir: subtitlesDir,
		StaticDir:    staticDir,
		RunFFmpeg:    runFFmpegDefault,
	}
}

func runFFmpegDefault(ctx context.Context, inputASS, outputSRT string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-i", inputASS, outputSRT)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("ffmpeg failed for %s: %w: %s", filepath.Base(inputASS), err, msg)
		}
		return fmt.Errorf("ffmpeg failed for %s: %w", filepath.Base(inputASS), err)
	}
	return nil
}

// ConvertEpisode converts all matching ASS subtitle files for an episode into
// tag-stripped SRT files in StaticDir and returns references with relative paths.
// If SubtitlesDir is empty or does not exist, it returns nil, nil.
func (c *SubtitleConverter) ConvertEpisode(ctx context.Context, arcTitle string, episodeNum int, videoID string) ([]catalog.SubtitleRef, error) {
	if c.SubtitlesDir == "" {
		return nil, nil
	}

	entries, err := os.ReadDir(c.SubtitlesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read subtitles dir %s: %w", c.SubtitlesDir, err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	runner := c.RunFFmpeg
	if runner == nil {
		runner = runFFmpegDefault
	}

	filter := fmt.Sprintf(" %s %02d ", arcTitle, episodeNum)
	seenLangs := make(map[string]bool)
	var refs []catalog.SubtitleRef

	for _, name := range names {
		if !strings.HasSuffix(name, ".ass") || !strings.Contains(name, filter) {
			continue
		}

		langName := "English"
		if m := subLangRe.FindStringSubmatch(name); m != nil {
			langName = m[1]
		}
		lang, ok := LangCodes[langName]
		if !ok {
			return nil, fmt.Errorf("unknown subtitle language %s for %s", langName, videoID)
		}
		if seenLangs[lang] {
			continue
		}
		seenLangs[lang] = true

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(c.StaticDir, 0o755); err != nil {
			return nil, fmt.Errorf("create static dir %s: %w", c.StaticDir, err)
		}

		id := videoID + "_" + lang
		relPath := "static/" + id + ".srt"
		inputPath := filepath.Join(c.SubtitlesDir, name)
		outputPath := filepath.Join(c.StaticDir, id+".srt")

		if err := runner(ctx, inputPath, outputPath); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(outputPath)
		if err != nil {
			return nil, fmt.Errorf("read converted subtitle %s: %w", outputPath, err)
		}
		stripped := StripASSTags(string(data))
		if len(stripped) > maxSubtitleBytes {
			if err := os.Remove(outputPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("remove oversized subtitle %s: %w", outputPath, err)
			}
			slog.Warn("skipping oversized subtitle", "id", id, "bytes", len(stripped), "limit", maxSubtitleBytes)
			continue
		}
		if err := writeFileAtomic(outputPath, []byte(stripped)); err != nil {
			return nil, fmt.Errorf("write stripped subtitle %s: %w", outputPath, err)
		}

		refs = append(refs, catalog.SubtitleRef{
			ID:   id,
			Lang: lang,
			Path: relPath,
		})
	}

	return refs, nil
}

// StripASSTags removes ASS inline override blocks ({...}) from SRT text.
func StripASSTags(srt string) string {
	return assTagRe.ReplaceAllString(srt, "")
}

// CleanStaleSubtitles removes any *.srt file in staticDir whose "static/" + name
// key is not present in keepPaths. Missing staticDir is ignored.
func CleanStaleSubtitles(staticDir string, keepPaths map[string]bool) (int, error) {
	if staticDir == "" {
		return 0, nil
	}

	entries, err := os.ReadDir(staticDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("read static dir %s: %w", staticDir, err)
	}

	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".srt") {
			continue
		}
		if keepPaths["static/"+name] {
			continue
		}
		if err := os.Remove(filepath.Join(staticDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, fmt.Errorf("remove stale subtitle %s: %w", name, err)
		}
		removed++
	}
	return removed, nil
}
