package openfigi

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// nameMatchMinimum is |A∩B| / min(|A|,|B|) over the normalised token sets.
const nameMatchMinimum = 0.75

// shareClassTails are removed before punctuation becomes spaces, so a
// hyphenated class such as "-CL A" or "-B SHS" is still one tail.
var shareClassTails = []*regexp.Regexp{
	regexp.MustCompile(`\b[\s-]*CL(?:ASS)?\s+[A-Z0-9]\b`),
	regexp.MustCompile(`\b[\s-]*SER(?:IES)?\s+[A-Z0-9]\b`),
	regexp.MustCompile(`\b-[A-Z0-9]\s+SHS\b`),
}

// dropWords are legal and wrapper tokens. They are not part of the name.
var dropWords = map[string]struct{}{
	"INC": {}, "INCORPORATED": {}, "CORP": {}, "CORPORATION": {}, "CO": {},
	"COMPANY": {}, "LTD": {}, "LIMITED": {}, "PLC": {}, "AB": {}, "PUBL": {},
	"AG": {}, "AKTIENGESELLSCHAFT": {}, "SE": {}, "NV": {}, "SA": {}, "ASA": {},
	"AS": {}, "OYJ": {}, "SPA": {}, "HOLDING": {}, "HOLDINGS": {}, "GROUP": {},
	"THE": {}, "LLC": {}, "LP": {}, "KGAA": {}, "SHS": {}, "REG": {}, "ETF": {},
	"TRUST": {}, "FUND": {}, "US": {},
}

// NamesMatch reports whether the two current names are the same instrument
// after the shared normalisation. A ratio under nameMatchMinimum does not match.
func NamesMatch(a, b string) bool {
	return NameOverlap(a, b) >= nameMatchMinimum
}

// NameOverlap is |A∩B| / min(|A|,|B|) after normalisation. An empty set
// scores 0: there is nothing to compare.
func NameOverlap(a, b string) float64 {
	left := nameTokens(a)
	right := nameTokens(b)
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	shared := 0
	for token := range left {
		if _, ok := right[token]; ok {
			shared++
		}
	}
	minCount := len(left)
	if len(right) < minCount {
		minCount = len(right)
	}
	return float64(shared) / float64(minCount)
}

func nameTokens(name string) map[string]struct{} {
	folded := asciiFold(name)
	for i := 0; i < len(shareClassTails); i++ {
		folded = shareClassTails[i].ReplaceAllString(folded, " ")
	}
	fields := strings.Fields(punctToSpace(folded))
	out := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		if _, drop := dropWords[field]; drop {
			continue
		}
		out[field] = struct{}{}
	}
	return out
}

func asciiFold(name string) string {
	chain := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	folded, _, err := transform.String(chain, name)
	if err != nil {
		// A name that cannot be folded cannot be compared. The overlap is 0.
		return ""
	}
	return strings.ToUpper(folded)
}

func punctToSpace(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, name)
}
