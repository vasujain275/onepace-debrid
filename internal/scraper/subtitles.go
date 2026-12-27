package scraper

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

// maxSubtitleBytes caps converted subtitle output under Cloudflare Pages' 25 MiB per-file limit.
const maxSubtitleBytes = 20 * 1024 * 1024

const consecutiveCueMergeGapMS int64 = 50

// LangCodes maps One Pace subtitle filename language names to ISO-639-2 codes.
var LangCodes = map[string]string{
	"Alternate":  "eng",
	"Arabic":     "ara",
	"Chinese":    "chi",
	"Czech":      "cze",
	"Danish":     "dan",
	"Deutsch":    "ger",
	"Dutch":      "dut",
	"English":    "eng",
	"Extended":   "eng",
	"Farsi":      "per",
	"Finnish":    "fin",
	"French":     "fre",
	"German":     "ger",
	"Greek":      "gre",
	"Hebrew":     "heb",
	"Hindi":      "hin",
	"Hungarian":  "hun",
	"Indonesian": "ind",
	"Italian":    "ita",
	"Japanese":   "jpn",
	"Korean":     "kor",
	"Malay":      "may",
	"Norwegian":  "nor",
	"Persian":    "per",
	"Polish":     "pol",
	"Portugues":  "por",
	"Portuguese": "por",
	"Romanian":   "rum",
	"Russian":    "rus",
	"Spanish":    "spa",
	"Swedish":    "swe",
	"Thai":       "tha",
	"Turkish":    "tur",
	"Ukrainian":  "ukr",
	"Urdu":       "urd",
	"Vietnamese": "vie",
}

var (
	subLangRe = regexp.MustCompile(`\] ([^\[\]]+?)(?: Extended)?\.ass$`)
	assTagRe  = regexp.MustCompile(`(?m)\{[^}]*\}`)
)

// FFmpegRunner converts an input ASS subtitle file to an output SRT file.
type FFmpegRunner func(ctx context.Context, inputASS, outputSRT string) error

// SubtitleConverter discovers One Pace ASS subtitle files, pre-filters bloated
// typesetting, converts them to SRT/VTT via ffmpeg, deduplicates cues, fixes
// RTL visual-typing artifacts, and writes them atomically under StaticDir.
type SubtitleConverter struct {
	SubtitlesDir    string
	StaticDir       string
	RunFFmpeg       FFmpegRunner
	SubtitleFormat  string // "srt" (default), "vtt", or "both"
	SubtitleWorkers int    // bounded worker pool size; <= 0 uses min(4, NumCPU), min 1
}

// NewSubtitleConverter returns a SubtitleConverter backed by the system ffmpeg binary.
func NewSubtitleConverter(subtitlesDir, staticDir string) *SubtitleConverter {
	return &SubtitleConverter{
		SubtitlesDir:   subtitlesDir,
		StaticDir:      staticDir,
		RunFFmpeg:      runFFmpegDefault,
		SubtitleFormat: "srt",
	}
}

// ValidateSubtitleFormat normalizes and validates a subtitle output format
// ("srt", "vtt", or "both"). An empty string defaults to "srt".
func ValidateSubtitleFormat(format string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(format))
	switch f {
	case "", "srt":
		return "srt", nil
	case "vtt":
		return "vtt", nil
	case "both":
		return "both", nil
	default:
		return "", fmt.Errorf("unsupported subtitle format %q (expected srt, vtt, or both)", format)
	}
}

func defaultSubtitleWorkers() int {
	return max(1, min(4, runtime.NumCPU()))
}

func runFFmpegDefault(ctx context.Context, inputASS, outputSRT string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-i", inputASS, "-f", "srt", outputSRT)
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

type subtitleJob struct {
	fileName string
	lang     string
	id       string
}

// ConvertEpisode converts all matching ASS subtitle files for an episode into
// post-processed SRT/VTT files in StaticDir and returns references sorted by (Lang, ID).
// If SubtitlesDir is empty or does not exist, it returns nil, nil.
func (c *SubtitleConverter) ConvertEpisode(ctx context.Context, arcTitle string, episodeNum int, videoID string) ([]catalog.SubtitleRef, error) {
	if c.SubtitlesDir == "" {
		return nil, nil
	}

	format, err := ValidateSubtitleFormat(c.SubtitleFormat)
	if err != nil {
		return nil, err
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
	var jobs []subtitleJob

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
			slog.Warn("skipping unmapped subtitle language",
				"file", name, "langName", langName, "videoID", videoID)
			continue
		}
		if seenLangs[lang] {
			continue
		}
		seenLangs[lang] = true

		jobs = append(jobs, subtitleJob{
			fileName: name,
			lang:     lang,
			id:       videoID + "_" + lang,
		})
	}

	if len(jobs) == 0 {
		return nil, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.StaticDir, 0o755); err != nil {
		return nil, fmt.Errorf("create static dir %s: %w", c.StaticDir, err)
	}

	workers := c.SubtitleWorkers
	if workers <= 0 {
		workers = defaultSubtitleWorkers()
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}

	results := make([][]catalog.SubtitleRef, len(jobs))
	errs := make([]error, len(jobs))

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobCh := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobCh {
				if runCtx.Err() != nil {
					errs[idx] = runCtx.Err()
					continue
				}
				refs, convErr := c.convertSingleTrack(runCtx, runner, format, jobs[idx])
				if convErr != nil {
					errs[idx] = convErr
					cancel()
					continue
				}
				results[idx] = refs
			}
		}()
	}

dispatch:
	for i := range jobs {
		select {
		case <-runCtx.Done():
			errs[i] = runCtx.Err()
			break dispatch
		case jobCh <- i:
		}
	}
	close(jobCh)
	wg.Wait()

	var firstErr error
	for _, convErr := range errs {
		if convErr == nil {
			continue
		}
		if !errors.Is(convErr, context.Canceled) {
			return nil, convErr
		}
		if firstErr == nil {
			firstErr = convErr
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}

	var refs []catalog.SubtitleRef
	for _, r := range results {
		refs = append(refs, r...)
	}

	slices.SortFunc(refs, func(a, b catalog.SubtitleRef) int {
		if c := cmp.Compare(a.Lang, b.Lang); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	return refs, nil
}

func (c *SubtitleConverter) convertSingleTrack(ctx context.Context, runner FFmpegRunner, format string, job subtitleJob) ([]catalog.SubtitleRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	inputPath := filepath.Join(c.SubtitlesDir, job.fileName)
	assRaw, err := os.ReadFile(inputPath)
	if err != nil {
		return nil, fmt.Errorf("read subtitle %s: %w", inputPath, err)
	}

	filteredASS, strippedCount := PreFilterASS(string(assRaw))
	if strippedCount > 0 {
		slog.Debug("pre-filtered ASS subtitle", "id", job.id, "strippedLines", strippedCount)
	}

	// Stage the pre-filtered ASS under a temporary directory preserving the
	// original basename so ffmpeg and diagnostic logs retain track context.
	tmpASSDir, err := os.MkdirTemp("", "onepace-ass-*")
	if err != nil {
		return nil, fmt.Errorf("create temp ASS dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpASSDir)
	}()

	tmpASSPath := filepath.Join(tmpASSDir, job.fileName)
	if err := os.WriteFile(tmpASSPath, []byte(filteredASS), 0o600); err != nil {
		return nil, fmt.Errorf("write pre-filtered ASS %s: %w", tmpASSPath, err)
	}

	// Create temporary conversion output inside StaticDir for atomic rename.
	tmpOut, err := os.CreateTemp(c.StaticDir, ".tmp-"+sanitizeTmpPrefix(job.id)+"-*.srt")
	if err != nil {
		return nil, fmt.Errorf("create temp SRT in %s: %w", c.StaticDir, err)
	}
	tmpOutPath := tmpOut.Name()
	if err := tmpOut.Close(); err != nil {
		_ = os.Remove(tmpOutPath)
		return nil, fmt.Errorf("close temp SRT %s: %w", tmpOutPath, err)
	}
	defer func() {
		_ = os.Remove(tmpOutPath)
	}()

	if err := runner(ctx, tmpASSPath, tmpOutPath); err != nil {
		return nil, err
	}

	rawSRT, err := os.ReadFile(tmpOutPath)
	if err != nil {
		return nil, fmt.Errorf("read converted subtitle %s: %w", tmpOutPath, err)
	}

	processed := StripASSTags(string(rawSRT))
	processed = DedupeSRTCues(processed)
	processed = ApplyRTLFix(processed, job.lang)

	srtPath := filepath.Join(c.StaticDir, job.id+".srt")
	vttPath := filepath.Join(c.StaticDir, job.id+".vtt")

	if len(processed) > maxSubtitleBytes {
		if format == "srt" || format == "both" {
			if err := removeIfExists(srtPath); err != nil {
				return nil, fmt.Errorf("remove oversized subtitle %s: %w", srtPath, err)
			}
		}
		if format == "vtt" || format == "both" {
			if err := removeIfExists(vttPath); err != nil {
				return nil, fmt.Errorf("remove oversized subtitle %s: %w", vttPath, err)
			}
		}
		slog.Warn("skipping oversized subtitle", "id", job.id, "bytes", len(processed), "limit", maxSubtitleBytes)
		return nil, nil
	}

	var outRefs []catalog.SubtitleRef

	if format == "srt" || format == "both" {
		if err := os.WriteFile(tmpOutPath, []byte(processed), 0o644); err != nil {
			return nil, fmt.Errorf("write stripped subtitle %s: %w", tmpOutPath, err)
		}
		if err := os.Chmod(tmpOutPath, 0o644); err != nil {
			return nil, fmt.Errorf("chmod stripped subtitle %s: %w", tmpOutPath, err)
		}
		if err := os.Rename(tmpOutPath, srtPath); err != nil {
			return nil, fmt.Errorf("rename stripped subtitle %s: %w", srtPath, err)
		}
		outRefs = append(outRefs, catalog.SubtitleRef{
			ID:   job.id,
			Lang: job.lang,
			Path: "static/" + job.id + ".srt",
		})
	}

	if format == "vtt" || format == "both" {
		vtt := SRTToVTT(processed)
		if len(vtt) > maxSubtitleBytes {
			if err := removeIfExists(vttPath); err != nil {
				return nil, fmt.Errorf("remove oversized vtt subtitle %s: %w", vttPath, err)
			}
			slog.Warn("skipping oversized vtt subtitle", "id", job.id, "bytes", len(vtt), "limit", maxSubtitleBytes)
		} else {
			if err := writeFileAtomic(vttPath, []byte(vtt)); err != nil {
				return nil, fmt.Errorf("write vtt subtitle %s: %w", vttPath, err)
			}
			vttID := job.id
			if format == "both" {
				vttID = job.id + "_vtt"
			}
			outRefs = append(outRefs, catalog.SubtitleRef{
				ID:   vttID,
				Lang: job.lang,
				Path: "static/" + job.id + ".vtt",
			})
		}
	}

	return outRefs, nil
}

func removeIfExists(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func sanitizeTmpPrefix(s string) string {
	return strings.NewReplacer(":", "_", "/", "_", "\\", "_", " ", "_").Replace(s)
}

// StripASSTags removes ASS inline override blocks ({...}) from SRT text.
func StripASSTags(srt string) string {
	return assTagRe.ReplaceAllString(srt, "")
}

type srtCue struct {
	startMS  int64
	endMS    int64
	startRaw string
	endRaw   string
	trailing string
	text     string
}

// DedupeSRTCues parses SRT cues, drops empty cues (after StripASSTags and
// trimming), drops exact or overlapping duplicate cues with identical text,
// merges consecutive identical-text cues separated by <= 50ms into a single
// extended cue, and re-numbers cues sequentially 1..N.
func DedupeSRTCues(srt string) string {
	body := strings.TrimPrefix(srt, utf8BOM)
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	if strings.TrimSpace(normalized) == "" {
		return ""
	}

	blocks := splitSRTBlocks(normalized)
	kept := make([]srtCue, 0, len(blocks))
	lastIdxByText := make(map[string]int, len(blocks))
	sawCue := false

	for _, block := range blocks {
		tsIdx := -1
		for i, line := range block {
			if _, _, _, _, _, ok := parseSRTTimestampLine(line); ok {
				tsIdx = i
				break
			}
		}
		if tsIdx < 0 {
			continue
		}
		sawCue = true

		startMS, endMS, startRaw, endRaw, trailing, _ := parseSRTTimestampLine(block[tsIdx])
		rawText := strings.Join(block[tsIdx+1:], "\n")
		cleanedText := cleanSRTCueText(StripASSTags(rawText))
		if cleanedText == "" {
			continue
		}

		cue := srtCue{
			startMS:  startMS,
			endMS:    endMS,
			startRaw: startRaw,
			endRaw:   endRaw,
			trailing: trailing,
			text:     cleanedText,
		}

		if prevIdx, exists := lastIdxByText[cue.text]; exists {
			prev := &kept[prevIdx]
			overlaps := cue.startMS <= prev.endMS && prev.startMS <= cue.endMS
			consecutiveClose := prevIdx == len(kept)-1 &&
				cue.startMS >= prev.endMS &&
				cue.startMS-prev.endMS <= consecutiveCueMergeGapMS
			if overlaps || consecutiveClose {
				if cue.startMS < prev.startMS {
					prev.startMS = cue.startMS
					prev.startRaw = cue.startRaw
				}
				if cue.endMS > prev.endMS {
					prev.endMS = cue.endMS
					prev.endRaw = cue.endRaw
				}
				continue
			}
		}

		lastIdxByText[cue.text] = len(kept)
		kept = append(kept, cue)
	}

	if !sawCue {
		return StripASSTags(normalized)
	}
	if len(kept) == 0 {
		return ""
	}

	var out strings.Builder
	for i, cue := range kept {
		if i > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(strconv.Itoa(i + 1))
		out.WriteByte('\n')
		out.WriteString(cue.startRaw)
		out.WriteString(" --> ")
		out.WriteString(cue.endRaw)
		if cue.trailing != "" {
			out.WriteString(cue.trailing)
		}
		out.WriteByte('\n')
		out.WriteString(cue.text)
	}
	out.WriteByte('\n')
	return out.String()
}

func splitSRTBlocks(normalized string) [][]string {
	lines := strings.Split(normalized, "\n")
	var blocks [][]string
	var cur []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				blocks = append(blocks, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		blocks = append(blocks, cur)
	}
	return blocks
}

func cleanSRTCueText(s string) string {
	rawLines := strings.Split(s, "\n")
	kept := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		kept = append(kept, trimmed)
	}
	return strings.Join(kept, "\n")
}

func parseSRTTimestampLine(line string) (startMS, endMS int64, startRaw, endRaw, trailing string, ok bool) {
	trimmed := strings.TrimSpace(line)
	arrow := strings.Index(trimmed, "-->")
	if arrow < 0 {
		return 0, 0, "", "", "", false
	}

	left := strings.TrimSpace(trimmed[:arrow])
	rightPart := strings.TrimSpace(trimmed[arrow+3:])
	if left == "" || rightPart == "" {
		return 0, 0, "", "", "", false
	}

	endToken := rightPart
	if wsIdx := strings.IndexAny(rightPart, " \t"); wsIdx >= 0 {
		endToken = rightPart[:wsIdx]
		trailing = rightPart[wsIdx:]
	}

	sMS, sOK := parseTimestampMS(left)
	eMS, eOK := parseTimestampMS(endToken)
	if !sOK || !eOK {
		return 0, 0, "", "", "", false
	}
	return sMS, eMS, left, endToken, trailing, true
}

func isASCIIDigits(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseTimestampMS(ts string) (int64, bool) {
	// Accept HH:MM:SS,mmm (or HH:MM:SS.mmm).
	sep := strings.IndexAny(ts, ",.")
	if sep < 0 {
		return 0, false
	}
	msPart := ts[sep+1:]
	if !isASCIIDigits(msPart, 3) {
		return 0, false
	}
	ms, err := strconv.ParseInt(msPart, 10, 64)
	if err != nil {
		return 0, false
	}

	hms := strings.Split(ts[:sep], ":")
	if len(hms) != 3 {
		return 0, false
	}
	if !isASCIIDigits(hms[0], 2) || !isASCIIDigits(hms[1], 2) || !isASCIIDigits(hms[2], 2) {
		return 0, false
	}
	h, err1 := strconv.ParseInt(hms[0], 10, 64)
	m, err2 := strconv.ParseInt(hms[1], 10, 64)
	s, err3 := strconv.ParseInt(hms[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || m >= 60 || s >= 60 {
		return 0, false
	}

	return ((h*60+m)*60+s)*1000 + ms, true
}

// ApplyRTLFix applies FixRTLVisualTyping strictly to cue text lines of an SRT
// document for RTL languages, never modifying cue numbers, timestamp lines, or
// blank separators. For non-RTL languages, srt is returned unchanged.
func ApplyRTLFix(srt string, lang string) string {
	if !IsRTLLang(lang) || srt == "" {
		return srt
	}

	normalized := strings.ReplaceAll(srt, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	inCueText := false
	sawCue := false

	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			inCueText = false
			continue
		}
		if !inCueText {
			if _, _, _, _, _, ok := parseSRTTimestampLine(line); ok {
				inCueText = true
				sawCue = true
			}
			continue
		}
		lines[i] = FixRTLVisualTyping(line, lang)
	}

	if !sawCue {
		return FixRTLVisualTyping(srt, lang)
	}
	return strings.Join(lines, "\n")
}

// SRTToVTT converts SRT subtitle content into WebVTT format by prepending a
// WEBVTT\n\n header and converting ',' to '.' only within timestamp lines
// containing "-->", leaving cue text untouched.
func SRTToVTT(srt string) string {
	body := strings.TrimPrefix(srt, utf8BOM)
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.TrimLeft(normalized, "\n")
	if strings.TrimSpace(normalized) == "" {
		return "WEBVTT\n\n"
	}

	lines := strings.Split(normalized, "\n")
	for i, line := range lines {
		if _, _, startRaw, endRaw, trailing, ok := parseSRTTimestampLine(line); ok {
			vttStart := strings.Replace(startRaw, ",", ".", 1)
			vttEnd := strings.Replace(endRaw, ",", ".", 1)
			lines[i] = vttStart + " --> " + vttEnd + trailing
		}
	}

	return "WEBVTT\n\n" + strings.Join(lines, "\n")
}

// CleanStaleSubtitles removes any *.srt or *.vtt file in staticDir whose
// "static/" + name key is not present in keepPaths. Missing staticDir is ignored.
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
		if !strings.HasSuffix(name, ".srt") && !strings.HasSuffix(name, ".vtt") {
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
