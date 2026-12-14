package mapping

import "strings"

// classID is one share class the evidence list can spell.
type classID struct {
	company string
	class   string
}

// knownFoldedClass is the folded stored names whose provider spelling is
// known without a separated identifier. The evidence is the separated
// form of these four classes. A name outside the list is not guessed.
var knownFoldedClass = map[string]classID{
	"BRKA": {"BRK", "A"},
	"BRKB": {"BRK", "B"},
	"BFA":  {"BF", "A"},
	"BFB":  {"BF", "B"},
}

// Spell is the symbol provider is asked for.
//
// hints are the instrument's ticker identifiers and provider_symbol
// values. A hint is used only when its folded form is the requested
// ticker's folded form. A separated value is formatted for provider.
// Otherwise a folded name in the evidence list is formatted (BRKB is
// BRK-B on Yahoo). A joined name outside that list, and a plain ticker,
// go out as stored. mic is the listing MIC; an empty MIC is the US
// composite. A non-US MIC is applied, so VOD on XLON is asked as VOD.L.
func Spell(provider, symbol, mic string, hints []string) (string, error) {
	return spell(provider, symbol, mic, hints, knownFoldedClass)
}

func spell(provider, symbol, mic string, hints []string, classes map[string]classID) (string, error) {
	plain := strings.TrimSpace(symbol)
	want := Stored(plain)
	if _, _, ok := parseSeparated(plain); ok {
		return FormatProvider(provider, strings.ToUpper(plain), mic)
	}
	for _, hint := range hints {
		hint = strings.TrimSpace(hint)
		if hint == "" || want == "" || !strings.EqualFold(Stored(hint), want) {
			continue
		}
		upper := strings.ToUpper(hint)
		if _, _, ok := parseSeparated(upper); ok {
			return FormatProvider(provider, upper, mic)
		}
	}
	base := strings.ToUpper(plain)
	if classes != nil {
		if c, ok := classes[base]; ok {
			return FormatProvider(provider, c.company+"-"+c.class, mic)
		}
	}
	if _, _, ok := parseSeparated(base); ok {
		return FormatProvider(provider, base, mic)
	}
	if plain == "" {
		return FormatProvider(provider, plain, mic)
	}
	// A joined name outside the evidence list is asked as stored. A
	// non-US listing still takes its suffix, so VOD on XLON is VOD.L.
	// An empty or US MIC leaves a plain ticker unchanged: the provider
	// client adds an exchange suffix such as .us.
	if strings.TrimSpace(mic) != "" && !usMIC(mic) {
		return FormatProvider(provider, plain, mic)
	}
	return plain, nil
}
