package scraper

import (
	"slices"
	"strings"
)

const (
	bidiRLE = "\u202B"
	bidiPDF = "\u202C"
)

// IsRTLLang reports whether lang is an RTL language code (Arabic, Hebrew,
// Persian/Farsi, or Urdu, including ISO-639-1, ISO-639-2, and locale tags).
func IsRTLLang(lang string) bool {
	code := strings.ToLower(strings.TrimSpace(lang))
	if code == "" {
		return false
	}
	if idx := strings.IndexAny(code, "-_"); idx > 0 {
		code = code[:idx]
	}
	switch code {
	case "ara", "ar", "arb",
		"heb", "he", "iw",
		"fas", "per", "fa",
		"urd", "ur":
		return true
	default:
		return false
	}
}

// FixRTLVisualTyping normalizes visual-LTR typing artifacts on RTL subtitle text
// and wraps lines containing Arabic or Hebrew script runes in RLE...PDF
// (\u202B...\u202C) so web, mobile, and desktop renderers display punctuation,
// quotes, and mixed Latin/number tokens cleanly.
//
// For non-RTL languages, text is returned unchanged immediately.
// SRT/VTT timestamp lines, numeric cue IDs, and blank lines contain no RTL
// script runes and are left untouched.
func FixRTLVisualTyping(text string, lang string) string {
	if !IsRTLLang(lang) || text == "" {
		return text
	}

	cleaned := stripBiDiControls(text)
	if cleaned == "" {
		return ""
	}

	lineSep := "\n"
	if strings.Contains(cleaned, "\r\n") {
		lineSep = "\r\n"
	}
	normalized := strings.ReplaceAll(cleaned, "\r\n", "\n")

	lines := strings.Split(normalized, "\n")
	for i, line := range lines {
		if !containsRTLScript(line) {
			continue
		}
		lines[i] = fixRTLLine(line)
	}
	return strings.Join(lines, lineSep)
}

// stripBiDiControls removes stale or conflicting explicit Unicode BiDi control
// characters: LRM (\u200E), RLM (\u200F), embeddings/overrides (\u202A-\u202E),
// and isolates (\u2066-\u2069).
func stripBiDiControls(s string) string {
	if !strings.ContainsAny(s, "\u200E\u200F\u202A\u202B\u202C\u202D\u202E\u2066\u2067\u2068\u2069") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isBiDiControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isBiDiControl(r rune) bool {
	return r == '\u200E' ||
		r == '\u200F' ||
		(r >= '\u202A' && r <= '\u202E') ||
		(r >= '\u2066' && r <= '\u2069')
}

// containsRTLScript reports whether s contains at least one rune from the
// Hebrew or Arabic Unicode blocks.
func containsRTLScript(s string) bool {
	for _, r := range s {
		if isRTLScriptRune(r) {
			return true
		}
	}
	return false
}

func isRTLScriptRune(r rune) bool {
	return (r >= 0x0590 && r <= 0x05FF) || // Hebrew
		(r >= 0x0600 && r <= 0x06FF) || // Arabic
		(r >= 0x0750 && r <= 0x077F) || // Arabic Supplement
		(r >= 0x08A0 && r <= 0x08FF) || // Arabic Extended-A
		(r >= 0xFB1D && r <= 0xFB4F) || // Hebrew Presentation Forms
		(r >= 0xFB50 && r <= 0xFDFF) || // Arabic Presentation Forms-A
		(r >= 0xFE70 && r <= 0xFEFF) // Arabic Presentation Forms-B
}

func fixRTLLine(line string) string {
	trimmedLeft := strings.TrimLeft(line, " \t")
	leadWS := line[:len(line)-len(trimmedLeft)]
	core := strings.TrimRight(trimmedLeft, " \t")
	trailWS := trimmedLeft[len(core):]

	if core == "" {
		return line
	}

	// Preserve outer simple SRT/VTT HTML formatting tag wrappers (e.g. <i>...</i>)
	// outside the RLE...PDF embedding so punctuation inside is fixed cleanly.
	openTag, inner, closeTag, hasHTMLWrap := unwrapOuterHTMLTag(core)
	if hasHTMLWrap && containsRTLScript(inner) {
		fixedInner := fixRTLClause(inner)
		return leadWS + openTag + bidiRLE + fixedInner + bidiPDF + closeTag + trailWS
	}

	fixed := fixRTLClause(core)
	return leadWS + bidiRLE + fixed + bidiPDF + trailWS
}

func unwrapOuterHTMLTag(s string) (openTag, inner, closeTag string, ok bool) {
	for _, tag := range []string{"i", "b", "u"} {
		open := "<" + tag + ">"
		close := "</" + tag + ">"
		if strings.HasPrefix(s, open) && strings.HasSuffix(s, close) && len(s) > len(open)+len(close) {
			mid := s[len(open) : len(s)-len(close)]
			if !strings.Contains(mid, close) {
				return open, mid, close, true
			}
		}
	}
	return "", "", "", false
}

func fixRTLClause(s string) string {
	// Keep dialogue speaker prefix "- " intact and fix the spoken text after it.
	if strings.HasPrefix(s, "- ") && containsRTLScript(s[2:]) {
		return "- " + fixRTLCore(s[2:])
	}
	return fixRTLCore(s)
}

func fixRTLCore(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return s
	}

	// 1. Move leading misplaced terminal punctuation (visual-LTR artifact) to
	// the logical end if the line does not already end with terminal punctuation.
	leadEnd := 0
	for leadEnd < len(runes) && isTerminalPunct(runes[leadEnd]) {
		leadEnd++
	}
	if leadEnd > 0 && leadEnd < len(runes) {
		rest := string(runes[leadEnd:])
		if containsRTLScript(rest) && !endsWithTerminalPunct(rest) {
			fixedRest := fixRTLCore(rest)
			return fixedRest + string(runes[:leadEnd])
		}
	}

	// 2. Flip inverted outer enclosures (e.g. ")مرحبا(" -> "(مرحبا)") or fix
	// inner punctuation inside valid outer enclosures (e.g. "\"!مرحبا\"" -> "\"مرحبا!\"").
	if len(runes) >= 2 {
		first, last := runes[0], runes[len(runes)-1]
		innerRunes := runes[1 : len(runes)-1]
		inner := string(innerRunes)

		if openChar, closeChar, inverted := invertedEnclosurePair(first, last); inverted {
			if isBalancedEnclosureInner(innerRunes, first, last) && containsRTLScript(inner) {
				return string(openChar) + fixRTLCore(inner) + string(closeChar)
			}
		} else if isNormalOuterEnclosure(first, last, innerRunes) && containsRTLScript(inner) {
			return string(first) + fixRTLCore(inner) + string(last)
		}
	}

	return s
}

func isTerminalPunct(r rune) bool {
	switch r {
	case '!', '؟', '?', '.', ',', '،', '؛', ':':
		return true
	default:
		return false
	}
}

func endsWithTerminalPunct(s string) bool {
	var last rune
	for _, r := range s {
		last = r
	}
	return isTerminalPunct(last)
}

func invertedEnclosurePair(first, last rune) (openChar, closeChar rune, ok bool) {
	switch {
	case first == ')' && last == '(':
		return '(', ')', true
	case first == ']' && last == '[':
		return '[', ']', true
	case first == '}' && last == '{':
		return '{', '}', true
	case first == '»' && last == '«':
		return '«', '»', true
	default:
		return 0, 0, false
	}
}

func isNormalOuterEnclosure(first, last rune, inner []rune) bool {
	switch {
	case first == '"' && last == '"', first == '\'' && last == '\'':
		return !slices.Contains(inner, first)
	case (first == '(' && last == ')') ||
		(first == '[' && last == ']') ||
		(first == '{' && last == '}') ||
		(first == '«' && last == '»'):
		return isBalancedEnclosureInner(inner, first, last)
	default:
		return false
	}
}

// isBalancedEnclosureInner ensures the opening/closing delimiters at the ends
// truly enclose the whole string rather than belonging to two separate spans
// like "(A) و (B)" or ")A( و )B(".
func isBalancedEnclosureInner(inner []rune, openLike, closeLike rune) bool {
	depth := 1
	for _, r := range inner {
		if r == openLike {
			depth++
		} else if r == closeLike {
			depth--
			if depth <= 0 {
				return false
			}
		}
	}
	return depth == 1
}
