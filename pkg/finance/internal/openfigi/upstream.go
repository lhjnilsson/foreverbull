package openfigi

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// upstreamLimit is how much of an OpenFIGI error or warning is kept.
// The rest is dropped so a huge or multi-line body cannot fill a log
// line or a sentence.
const upstreamLimit = 160

// clipUpstream keeps one line of upstream text. Control characters are
// removed, and a message past upstreamLimit is cut. An empty result
// after that is "unreadable", not the raw body.
func clipUpstream(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	if cleaned == "" {
		return "unreadable"
	}
	if utf8.RuneCountInString(cleaned) <= upstreamLimit {
		return cleaned
	}
	return string([]rune(cleaned)[:upstreamLimit]) + "..."
}
