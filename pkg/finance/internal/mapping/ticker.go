// Package mapping is the one place a stored symbol becomes the ticker a
// provider is asked for, and the one place a later ticker of the same ISIN
// is chosen. The name stored on a bar stays the symbol the caller used.
package mapping

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/ticker"
	"github.com/rs/zerolog/log"
)

// separatedShareClass matches BRK.B, BRK-B, BRK/B and BRK B. The class
// letter is A or B, the US share-class letters. A venue suffix such as L
// or V is not a class. A joined ticker (BRKB) is not a class: the letters
// alone are not split.
var separatedShareClass = regexp.MustCompile(`^([A-Z]{1,5})[.\-/ ]([AB])$`)

func parseSeparated(symbol string) (company, class string, ok bool) {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	m := separatedShareClass.FindStringSubmatch(upper)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// ParseShareClass reads a separated share class. A joined ticker is not one.
func ParseShareClass(symbol string) (company, class string, ok bool) {
	return parseSeparated(symbol)
}

// Stored is the folded form of a separated share class, so BRK.B,
// BRK-B, BRK/B and BRK B are BRKB. A joined ticker such as BRKB is not
// split. Any other symbol, including an exchange suffix, is returned as
// typed. Bars and asset rows use this name. A provider is asked for the
// spelling on the instrument's ticker or provider_symbol window, not
// this folded name.
func Stored(symbol string) string {
	if company, class, ok := parseSeparated(symbol); ok {
		return company + class
	}
	return symbol
}

// YahooFromOpenFIGI turns one OpenFIGI share class into the dash form
// Yahoo is asked for. The root and the class letter are the same rule as
// separatedShareClass, and the separator is only a slash: BRK/B becomes
// BRK-B. A symbol with no slash is returned unchanged. Any other slash
// is refused.
func YahooFromOpenFIGI(symbol string) (string, bool) {
	symbol = strings.TrimSpace(symbol)
	if !strings.Contains(symbol, "/") {
		return symbol, true
	}
	m := separatedShareClass.FindStringSubmatch(symbol)
	if m == nil || symbol != m[1]+"/"+m[2] {
		return symbol, false
	}
	return m[1] + "-" + m[2], true
}

// Yahoo is the ticker Yahoo is asked for. A separated share class uses a
// dash (BRK-B). A joined ticker is not split. Other tickers are upper-cased.
func Yahoo(symbol string) string { return formatYahoo(symbol) }

// FormatYahoo is Yahoo.
func FormatYahoo(symbol string) string { return formatYahoo(symbol) }

func formatYahoo(symbol string) string {
	if company, class, ok := parseSeparated(symbol); ok {
		return company + "-" + class
	}
	return strings.ToUpper(strings.TrimSpace(symbol))
}

// Alpaca is the ticker Alpaca is asked for. A separated share class uses a
// dot (BRK.B). A joined ticker is not split. Other tickers are upper-cased.
func Alpaca(symbol string) string { return formatAlpaca(symbol) }

// FormatAlpaca is Alpaca.
func FormatAlpaca(symbol string) string { return formatAlpaca(symbol) }

func formatAlpaca(symbol string) string {
	if company, class, ok := parseSeparated(symbol); ok {
		return company + "." + class
	}
	return strings.ToUpper(strings.TrimSpace(symbol))
}

// stooqExchangeSuffix maps a suffix Stooq may be asked for. Only US is
// accepted. A non-US suffix used to be downloaded and priced as USD on the
// NYSE calendar; it is refused before any request. A suffix that is not
// here is refused. The keys are the suffixes the refusal lists as supported.
var stooqExchangeSuffix = map[string]string{
	"US": "us",
}

// stooqTicker bounds a suffixed ticker before it is echoed in an error.
var stooqTicker = regexp.MustCompile(`^[A-Z0-9^=_-]{1,32}\.[A-Z]{1,8}$`)

// ErrStooqTicker is a suffixed ticker outside the shape Stooq can be asked
// for. The stooq client replaces it with the sentence a person reads.
var ErrStooqTicker = errors.New("stooq ticker is not valid")

// StooqSuffixError is a suffixed ticker Stooq has no code for. Symbol is the
// upper-case ticker including the suffix. The stooq client writes the sentence.
type StooqSuffixError struct {
	Symbol string
	Suffix string
}

func (e *StooqSuffixError) Error() string { return e.Symbol }

// SupportedStooqSuffixes lists the supported suffixes. Only .US is accepted.
func SupportedStooqSuffixes() string {
	suffixes := make([]string, 0, len(stooqExchangeSuffix))
	for suffix := range stooqExchangeSuffix {
		suffixes = append(suffixes, "."+suffix)
	}
	sort.Strings(suffixes)
	return strings.Join(suffixes, ", ")
}

func stooqSuffixFor(suffix string) (string, bool) {
	if code, ok := stooqExchangeSuffix[strings.ToUpper(suffix)]; ok {
		return code, true
	}
	lower := strings.ToLower(suffix)
	for _, code := range stooqExchangeSuffix {
		if code == lower {
			return code, true
		}
	}
	return "", false
}

// StooqShareClass is Stooq's daily code for a separated share class.
// exchange is Stooq's suffix, so US is brk-b.us. An empty exchange is not
// a code. A joined ticker is not a share class.
func StooqShareClass(symbol, exchange string) (string, bool) {
	return FormatStooqShareClass(symbol, exchange)
}

// FormatStooqShareClass is Stooq's daily code for a separated share class.
func FormatStooqShareClass(symbol, exchange string) (string, bool) {
	company, class, ok := parseSeparated(symbol)
	if !ok || strings.TrimSpace(exchange) == "" {
		return "", false
	}
	return strings.ToLower(company+"-"+class) + "." + exchange, true
}

// Stooq maps a stored symbol to the Stooq code and the canonical ticker,
// after a caller's own symbol file has missed. A listed share class is asked
// for with a dash. A symbol that already names an exchange uses that
// exchange. Anything else uses exchange, which the caller has already
// required. There is no implied market.
func Stooq(symbol, exchange string) (code, canonical string, err error) {
	return FormatStooq(symbol, exchange)
}

// FormatStooq is Stooq. A joined ticker is not split.
func FormatStooq(symbol, exchange string) (code, canonical string, err error) {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return "", "", errors.New("missing symbol")
	}
	if _, _, ok := parseSeparated(symbol); ok {
		if strings.TrimSpace(exchange) == "" {
			return "", "", errors.New("stooq exchange is empty")
		}
		classCode, _ := FormatStooqShareClass(symbol, exchange)
		return classCode, strings.ToUpper(symbol), nil
	}
	if i := strings.LastIndexByte(symbol, '.'); i > 0 {
		return stooqSuffixed(symbol[:i], symbol[i+1:])
	}
	if strings.TrimSpace(exchange) == "" {
		return "", "", errors.New("stooq exchange is empty")
	}
	return strings.ToLower(symbol) + "." + exchange, strings.ToUpper(symbol), nil
}

func stooqSuffixed(name, suffix string) (code, canonical string, err error) {
	upper := strings.ToUpper(name + "." + suffix)
	if !stooqTicker.MatchString(upper) {
		return "", "", ErrStooqTicker
	}
	stooqSuffix, ok := stooqSuffixFor(suffix)
	if !ok {
		return "", "", &StooqSuffixError{Symbol: upper, Suffix: strings.ToUpper(suffix)}
	}
	code = strings.ToLower(name) + "." + stooqSuffix
	if stooqSuffix == "us" {
		return code, strings.ToUpper(name), nil
	}
	return code, upper, nil
}

// ProviderTicker is the ticker provider is asked for. stooqExchange is
// Stooq's suffix and is used only for stooq. An unknown provider is an error.
func ProviderTicker(provider, symbol, stooqExchange string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "yahoo":
		return FormatYahoo(symbol), nil
	case "alpaca":
		return FormatAlpaca(symbol), nil
	case "stooq":
		code, _, err := FormatStooq(symbol, stooqExchange)
		return code, err
	default:
		return "", fmt.Errorf("unknown price provider %q; valid providers: yahoo, stooq, alpaca", provider)
	}
}

// SearchHit is one symbol a provider's search returned for an ISIN.
type SearchHit struct {
	Symbol string
	ISIN   string
}

// LaterCandidates lists the other tickers of isin: the stored aliases first,
// then search hits that carry this exact ISIN. asked is not a candidate.
// A symbol outside the ticker pattern is skipped. hits from a failed search
// are not passed: the caller fails instead of continuing with a partial list.
func LaterCandidates(isin, asked string, aliases []string, hits []SearchHit) []string {
	asked = strings.TrimSpace(asked)
	seen := map[string]struct{}{asked: {}}
	candidates := make([]string, 0)
	for _, symbol := range aliases {
		symbol = strings.TrimSpace(symbol)
		if !candidateSymbol(isin, symbol) {
			continue
		}
		if _, ok := seen[symbol]; ok {
			continue
		}
		seen[symbol] = struct{}{}
		candidates = append(candidates, symbol)
	}
	for _, hit := range hits {
		symbol := strings.TrimSpace(hit.Symbol)
		if !candidateSymbol(isin, symbol) {
			continue
		}
		// Only a hit with this exact ISIN is the same instrument. A hit
		// without an ISIN could be another company.
		if hit.ISIN != isin {
			continue
		}
		if _, ok := seen[symbol]; ok {
			continue
		}
		seen[symbol] = struct{}{}
		candidates = append(candidates, symbol)
	}
	return candidates
}

func candidateSymbol(isin, symbol string) bool {
	if symbol == "" {
		return false
	}
	if ticker.Valid(symbol) {
		return true
	}
	log.Warn().Str("isin", isin).Str("candidate", ticker.Logged(symbol)).Msg("skipping a later ticker outside the symbol pattern")
	return false
}
