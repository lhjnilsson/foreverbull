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

// expansions are OpenFIGI's short legal words and the word they stand for.
// The long form is compared. A long form that is also a drop word is
// removed after the expansion, so CORP and CORPORATION both drop, and
// COS becomes COMPANIES, which is kept.
var expansions = map[string]string{
	"INTL":  "INTERNATIONAL",
	"CORP":  "CORPORATION",
	"COS":   "COMPANIES",
	"INC":   "INCORPORATED",
	"CO":    "COMPANY",
	"HLDGS": "HOLDINGS",
	"PLC":   "PLC",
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
	left := applyCompounds(nameSequence(a), nameSequence(b))
	right := applyCompounds(nameSequence(b), nameSequence(a))
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	leftSet := tokenSet(left)
	rightSet := tokenSet(right)
	shared := 0
	for token := range leftSet {
		if _, ok := rightSet[token]; ok {
			shared++
		}
	}
	minCount := len(leftSet)
	if len(rightSet) < minCount {
		minCount = len(rightSet)
	}
	return float64(shared) / float64(minCount)
}

// applyCompounds splits a glued token when the other name has those two
// words in order. EXXONMOBIL and EXXON MOBIL are the same words.
func applyCompounds(tokens, other []string) []string {
	if len(tokens) == 0 || len(other) < 2 {
		return tokens
	}
	glued := make(map[string][2]string, len(other))
	for i := 0; i+1 < len(other); i++ {
		glued[other[i]+other[i+1]] = [2]string{other[i], other[i+1]}
	}
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		parts, ok := glued[token]
		if !ok {
			out = append(out, token)
			continue
		}
		out = append(out, parts[0], parts[1])
	}
	return out
}

func tokenSet(tokens []string) map[string]struct{} {
	out := make(map[string]struct{}, len(tokens))
	for _, token := range tokens {
		out[token] = struct{}{}
	}
	return out
}

func nameSequence(name string) []string {
	folded := asciiFold(stripOldLine(name))
	for i := 0; i < len(shareClassTails); i++ {
		folded = shareClassTails[i].ReplaceAllString(folded, " ")
	}
	fields := strings.Fields(punctToSpace(folded))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if long, ok := expansions[field]; ok {
			field = long
		}
		if _, drop := dropWords[field]; drop {
			continue
		}
		out = append(out, field)
	}
	return out
}

// stripOldLine removes OpenFIGI's "/OLD" marker for a replaced line.
// "LINDE PLC/OLD" is the same words as "LINDE PLC".
func stripOldLine(name string) string {
	if strings.HasSuffix(strings.ToUpper(name), "/OLD") {
		return name[:len(name)-len("/OLD")]
	}
	return name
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

// linkDrop are the only tokens the link comparison removes. CO, CORP, and
// INC stay, so GM CO is not GM CORP and AT&T INC is not AT&T CORP.
// TRUST, FUND, ETF, US, GROUP, FINANCE, CAPITAL, and CREDIT stay too.
var linkDrop = map[string]struct{}{
	"LTD": {}, "LIMITED": {}, "PLC": {}, "LLC": {}, "LP": {}, "AG": {},
	"SA": {}, "NV": {}, "AB": {}, "ASA": {}, "AS": {}, "OYJ": {}, "SPA": {},
	"SE": {}, "KGAA": {}, "SHS": {}, "REG": {}, "HOLDING": {}, "HOLDINGS": {},
	"THE": {}, "PUBL": {}, "AKTIENGESELLSCHAFT": {},
}

// linkKeepExpansions lengthen a short token without turning CO, CORP, or
// INC into a word the comparison then deletes.
var linkKeepExpansions = map[string]string{
	"INTL":  "INTERNATIONAL",
	"COS":   "COMPANIES",
	"HLDGS": "HOLDINGS",
}

// NamesLink is true when the two names are the same word set. The general
// name check stays NamesMatch. A link does not use that overlap.
func NamesLink(leftName, rightName string) bool {
	left := linkSequence(leftName)
	right := linkSequence(rightName)
	left = applyCompounds(left, right)
	right = applyCompounds(right, left)
	leftSet := tokenSet(left)
	rightSet := tokenSet(right)
	if len(leftSet) == 0 || len(rightSet) == 0 || len(leftSet) != len(rightSet) {
		return false
	}
	for token := range leftSet {
		if _, ok := rightSet[token]; !ok {
			return false
		}
	}
	return true
}

func linkSequence(name string) []string {
	folded := asciiFold(stripOldLine(name))
	folded = strings.ReplaceAll(folded, "/THE", " ")
	folded = strings.ReplaceAll(folded, "/OLD", " ")
	fields := strings.Fields(linkPunct(folded))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if long, ok := linkKeepExpansions[field]; ok {
			field = long
		}
		// CORPORATION is the same word as CORP. CO, CORP, and INC stay
		// in the set, so this does not make GM CO match GM CORP.
		if field == "CORPORATION" {
			field = "CORP"
		}
		if _, drop := linkDrop[field]; drop {
			continue
		}
		out = append(out, field)
	}
	return out
}

func linkPunct(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '&' {
			return r
		}
		return ' '
	}, name)
}
