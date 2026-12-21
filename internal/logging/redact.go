package logging

import (
	"regexp"
	"strings"
)

var (
	reConfigTokenPath = regexp.MustCompile(`(/c/)[^/]+`)
	reBearerAuth      = regexp.MustCompile(`(?i)\b(bearer)\s+[^\s,;)"']+`)
	reTokenParam      = regexp.MustCompile(`(?i)\b(token)=[^\s&,;)"']+`)
)

// RedactURL strips query strings and fragments and masks any /c/<token> path segment.
func RedactURL(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return reConfigTokenPath.ReplaceAllString(raw, "${1}[REDACTED]")
}

// RedactAuth masks Bearer credentials and token= values in log or error strings.
func RedactAuth(s string) string {
	s = reBearerAuth.ReplaceAllString(s, "${1} [REDACTED]")
	return reTokenParam.ReplaceAllString(s, "${1}=[REDACTED]")
}
