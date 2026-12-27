package scraper

import (
	"strconv"
	"strings"
)

const utf8BOM = "\uFEFF"

type assEventColumns struct {
	layerIdx int
	startIdx int
	endIdx   int
	styleIdx int
	textIdx  int
	numCols  int
}

func defaultASSEventColumns() assEventColumns {
	return assEventColumns{
		layerIdx: 0,
		startIdx: 1,
		endIdx:   2,
		styleIdx: 3,
		textIdx:  9,
		numCols:  10,
	}
}

func parseASSEventFormat(line string) (assEventColumns, bool) {
	colon := strings.IndexByte(line, ':')
	if colon < 0 {
		return assEventColumns{}, false
	}
	rawCols := strings.Split(line[colon+1:], ",")
	if len(rawCols) == 0 {
		return assEventColumns{}, false
	}
	cols := assEventColumns{
		layerIdx: -1,
		startIdx: -1,
		endIdx:   -1,
		styleIdx: -1,
		textIdx:  len(rawCols) - 1,
		numCols:  len(rawCols),
	}
	for i, c := range rawCols {
		switch strings.ToLower(strings.TrimSpace(c)) {
		case "layer":
			cols.layerIdx = i
		case "start":
			cols.startIdx = i
		case "end":
			cols.endIdx = i
		case "style":
			cols.styleIdx = i
		case "text":
			cols.textIdx = i
		}
	}
	return cols, true
}

// PreFilterASS removes non-rendering ASS lines and bloated vector-drawing
// typesetting prior to ffmpeg conversion while preserving [Script Info],
// [V4+ Styles], and all readable Dialogue events.
//
// Specifically it:
//   - Drops Comment: lines inside [Events].
//   - Drops Dialogue: lines whose text is pure vector drawing (\p1..\p9) with
//     no readable non-drawing text.
//   - Strips drawing segments (\p[1-9]...\p0) when mixed with readable text on
//     the same Dialogue: line.
//   - Drops consecutive duplicate Dialogue: lines sharing (layer, start, end, style, text).
//   - Preserves UTF-8 BOM and CRLF/LF line endings.
func PreFilterASS(raw string) (filtered string, strippedLines int) {
	hasBOM := strings.HasPrefix(raw, utf8BOM)
	body := raw
	if hasBOM {
		body = strings.TrimPrefix(body, utf8BOM)
	}

	lineSep := "\n"
	if strings.Contains(body, "\r\n") {
		lineSep = "\r\n"
	}

	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	if normalized == "" {
		if hasBOM {
			return utf8BOM, 0
		}
		return "", 0
	}

	trailingNewline := strings.HasSuffix(normalized, "\n")
	if trailingNewline {
		normalized = strings.TrimSuffix(normalized, "\n")
	}

	lines := strings.Split(normalized, "\n")
	kept := make([]string, 0, len(lines))

	inEvents := false
	cols := defaultASSEventColumns()
	hasLastDialogue := false
	var lastKey string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inEvents = strings.EqualFold(trimmed, "[Events]")
			cols = defaultASSEventColumns()
			hasLastDialogue = false
			kept = append(kept, line)
			continue
		}

		if !inEvents {
			kept = append(kept, line)
			continue
		}

		leftTrimmed := strings.TrimLeft(line, " \t")
		lowerLeft := strings.ToLower(leftTrimmed)

		if strings.HasPrefix(lowerLeft, "format:") {
			if parsed, ok := parseASSEventFormat(leftTrimmed); ok {
				cols = parsed
			}
			hasLastDialogue = false
			kept = append(kept, line)
			continue
		}

		if strings.HasPrefix(lowerLeft, "comment:") {
			strippedLines++
			continue
		}

		if strings.HasPrefix(lowerLeft, "dialogue:") {
			colon := strings.IndexByte(line, ':')
			if colon < 0 {
				hasLastDialogue = false
				kept = append(kept, line)
				continue
			}
			head := line[:colon+1]
			rest := line[colon+1:]
			parts := strings.SplitN(rest, ",", cols.numCols)
			if len(parts) < cols.numCols || cols.textIdx >= len(parts) {
				hasLastDialogue = false
				kept = append(kept, line)
				continue
			}

			text := parts[cols.textIdx]
			cleanedText, hadDrawing := stripASSDrawingSegments(text)
			if hadDrawing && !hasReadableASSText(cleanedText) {
				strippedLines++
				continue
			}
			if hadDrawing {
				parts[cols.textIdx] = cleanedText
			}

			key := buildDialogueKey(parts, cols)
			if hasLastDialogue && key == lastKey {
				strippedLines++
				continue
			}
			lastKey = key
			hasLastDialogue = true

			kept = append(kept, head+strings.Join(parts, ","))
			continue
		}

		if trimmed != "" {
			hasLastDialogue = false
		}
		kept = append(kept, line)
	}

	out := strings.Join(kept, lineSep)
	if trailingNewline {
		out += lineSep
	}
	if hasBOM {
		out = utf8BOM + out
	}
	return out, strippedLines
}

func buildDialogueKey(parts []string, cols assEventColumns) string {
	field := func(idx int) string {
		if idx < 0 || idx >= len(parts) {
			return ""
		}
		return strings.TrimSpace(parts[idx])
	}
	return field(cols.layerIdx) + "\x00" +
		field(cols.startIdx) + "\x00" +
		field(cols.endIdx) + "\x00" +
		field(cols.styleIdx) + "\x00" +
		parts[cols.textIdx]
}

// stripASSDrawingSegments walks ASS dialogue text, tracking \p<N> vector drawing
// mode across {...} override blocks. It strips drawing paths and drawing-only
// tags while keeping non-drawing override tags and dialogue text intact.
func stripASSDrawingSegments(text string) (cleaned string, hadDrawing bool) {
	if !strings.Contains(text, `\p`) {
		return text, false
	}

	var out strings.Builder
	drawing := false
	i := 0
	for i < len(text) {
		if text[i] == '{' {
			closeRel := strings.IndexByte(text[i+1:], '}')
			if closeRel < 0 {
				if !drawing {
					out.WriteString(text[i:])
				}
				break
			}
			block := text[i+1 : i+1+closeRel]
			keptBlock := filterOverrideBlock(block, &drawing, &hadDrawing)
			if keptBlock != "" {
				out.WriteByte('{')
				out.WriteString(keptBlock)
				out.WriteByte('}')
			}
			i += 1 + closeRel + 1
			continue
		}

		nextBrace := strings.IndexByte(text[i:], '{')
		var seg string
		if nextBrace < 0 {
			seg = text[i:]
			i = len(text)
		} else {
			seg = text[i : i+nextBrace]
			i += nextBrace
		}
		if !drawing {
			out.WriteString(seg)
		}
	}

	if !hadDrawing {
		return text, false
	}
	return out.String(), true
}

func filterOverrideBlock(block string, drawing, hadDrawing *bool) string {
	var kept strings.Builder
	tokens := splitOverrideTokens(block)
	for _, tok := range tokens {
		if !strings.HasPrefix(tok, `\`) {
			if !*drawing {
				kept.WriteString(tok)
			}
			continue
		}
		if scale, ok := parseASSDrawingModeTag(tok); ok {
			if scale > 0 {
				*hadDrawing = true
				*drawing = true
			} else {
				*drawing = false
			}
			continue
		}
		if !*drawing {
			kept.WriteString(tok)
		}
	}
	return kept.String()
}

// splitOverrideTokens splits the inside of an ASS {...} block into leading
// non-tag text (if any) followed by individual \tag tokens, respecting (...)
// nesting so \t(...) animations remain single tokens.
func splitOverrideTokens(block string) []string {
	var tokens []string
	start := 0
	parenDepth := 0
	for i := 0; i < len(block); i++ {
		switch block[i] {
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '\\':
			if parenDepth == 0 && i > start {
				tokens = append(tokens, block[start:i])
				start = i
			}
		}
	}
	if start < len(block) {
		tokens = append(tokens, block[start:])
	}
	return tokens
}

// parseASSDrawingModeTag checks whether a single \-prefixed ASS tag token is
// a drawing mode switch (\p0, \p1..\p9, etc.), returning its numeric scale.
// Tags like \pos(...) or \pbo10 return ok=false.
func parseASSDrawingModeTag(tok string) (int, bool) {
	if len(tok) < 3 || tok[0] != '\\' || tok[1] != 'p' {
		return 0, false
	}
	endDigits := 2
	for endDigits < len(tok) && tok[endDigits] >= '0' && tok[endDigits] <= '9' {
		endDigits++
	}
	if endDigits == 2 {
		return 0, false
	}
	if strings.TrimSpace(tok[endDigits:]) != "" {
		return 0, false
	}
	scale, err := strconv.Atoi(tok[2:endDigits])
	if err != nil {
		return 0, false
	}
	return scale, true
}

func hasReadableASSText(s string) bool {
	stripped := assTagRe.ReplaceAllString(s, "")
	stripped = strings.NewReplacer(`\N`, " ", `\n`, " ", `\h`, " ").Replace(stripped)
	return strings.TrimSpace(stripped) != ""
}
