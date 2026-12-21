package mapping

import (
	"errors"
	"fmt"
	"strings"
)

// FormatProvider turns one stored ticker and the listing MIC into the
// symbol a provider is asked for. The stored ticker is the dash form of a
// share class (BRK-B) or a plain ticker (AAPL). An empty MIC is the US
// composite. A joined ticker such as BRKB is not split: the letters alone
// are not a share class.
func FormatProvider(provider, ticker, mic string) (string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	stored := strings.TrimSpace(ticker)
	if stored == "" {
		return "", errors.New("provider symbol: ticker is empty")
	}
	mic = strings.ToUpper(strings.TrimSpace(mic))
	upper := strings.ToUpper(stored)
	company, class, share := parseSeparated(upper)
	switch provider {
	case "yahoo":
		return yahooProvider(upper, company, class, share, mic)
	case "stooq":
		return stooqProvider(upper, company, class, share, mic)
	case "alpaca":
		return alpacaProvider(upper, company, class, share, mic)
	case "openfigi":
		return openFIGIProvider(upper, company, class, share, mic)
	default:
		return "", fmt.Errorf("unknown provider %q; valid providers: yahoo, stooq, alpaca, openfigi", provider)
	}
}

// CanonicalTicker is the one stored spelling. A separated share class is
// the dash form (BRK.B, BRK/B, and BRK B are BRK-B). Anything else is the
// upper-case ticker, including a joined form and an exchange suffix.
func CanonicalTicker(ticker string) string {
	upper := strings.ToUpper(strings.TrimSpace(ticker))
	company, class, ok := parseSeparated(upper)
	if !ok {
		return upper
	}
	return company + "-" + class
}

func usMIC(mic string) bool {
	switch mic {
	case "", "US", "XNYS", "XNAS", "XNGS", "XNMS", "XNCM", "ARCX", "XASE":
		return true
	default:
		return false
	}
}

// listingSuffix is the exchange suffix a MIC spells. Stockholm is .ST.
// Xetra is .DE and Frankfurt is .F. London is .L. A MIC that is not here
// is not a suffix this process names.
func listingSuffix(mic string) (string, bool) {
	switch mic {
	case "XLON":
		return "L", true
	case "XETR":
		return "DE", true
	case "XFRA":
		return "F", true
	case "XSTO":
		return "ST", true
	default:
		return "", false
	}
}

// NonUSSuffixError is a listing MIC that spells a suffix outside the US.
// Symbol includes the suffix. Stooq and Alpaca do not download it. The
// caller uses the non-US refusal, not this text.
type NonUSSuffixError struct {
	Symbol string
	Suffix string
}

func (e *NonUSSuffixError) Error() string {
	if e == nil {
		return "listing is outside the US"
	}
	return e.Symbol + " ." + e.Suffix
}

func suffixed(base, suffix string) string {
	base = strings.ToUpper(strings.TrimSpace(base))
	dot := "." + suffix
	if strings.HasSuffix(base, dot) {
		return base
	}
	return base + dot
}

func nonUSSuffix(base, mic string) (NonUSSuffixError, bool) {
	suffix, ok := listingSuffix(mic)
	if !ok {
		return NonUSSuffixError{}, false
	}
	return NonUSSuffixError{Symbol: suffixed(base, suffix), Suffix: suffix}, true
}

func yahooProvider(upper, company, class string, share bool, mic string) (string, error) {
	base := upper
	if share {
		base = company + "-" + class
	}
	if usMIC(mic) {
		return base, nil
	}
	if mic == "XLON" {
		if strings.HasSuffix(base, ".L") {
			return base, nil
		}
		return base + ".L", nil
	}
	if refusal, ok := nonUSSuffix(base, mic); ok {
		return "", &refusal
	}
	return "", fmt.Errorf("provider symbol: yahoo has no suffix for MIC %s", mic)
}

func stooqProvider(upper, company, class string, share bool, mic string) (string, error) {
	base := upper
	if share {
		base = company + "-" + class
	}
	if refusal, ok := nonUSSuffix(base, mic); ok {
		return "", &refusal
	}
	if !usMIC(mic) {
		return "", fmt.Errorf("provider symbol: stooq has no suffix for MIC %s", mic)
	}
	if share {
		return strings.ToLower(company+"-"+class) + ".us", nil
	}
	if i := strings.LastIndexByte(upper, '.'); i > 0 {
		code, _, err := stooqSuffixed(upper[:i], upper[i+1:])
		return code, err
	}
	return strings.ToLower(upper) + ".us", nil
}

func alpacaProvider(upper, company, class string, share bool, mic string) (string, error) {
	base := upper
	if share {
		base = company + "-" + class
	}
	if refusal, ok := nonUSSuffix(base, mic); ok {
		return "", &refusal
	}
	if !usMIC(mic) {
		return "", fmt.Errorf("provider symbol: alpaca has no symbol for MIC %s", mic)
	}
	if share {
		return company + "." + class, nil
	}
	return upper, nil
}

func openFIGIProvider(upper, company, class string, share bool, mic string) (string, error) {
	if !usMIC(mic) {
		return "", fmt.Errorf("provider symbol: openfigi has no ticker for MIC %s", mic)
	}
	if share {
		return company + "/" + class, nil
	}
	return upper, nil
}
