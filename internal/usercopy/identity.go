package usercopy

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Role is where a symbol came from, so the sentence says what the user can change.
type Role int

const (
	// RoleFile is a symbol in the backtest file's assets.
	RoleFile Role = iota
	// RoleBenchmark is the benchmark in the backtest file.
	RoleBenchmark
	// RoleHolding is a symbol on an ETF holdings row.
	RoleHolding
	// RoleFundBenchmark is the fund's catalog benchmark. It is not a field
	// in the backtest file.
	RoleFundBenchmark
)

// PriceOn is the fund's unit price on one as-of date.
type PriceOn struct {
	AsOf     time.Time
	Unit     float64
	Currency string
}

// HoldingLine is one ETF holding the create check resolves.
type HoldingLine struct {
	FileSymbol string
	ISIN       string
	Company    string
	Currency   string
	UnitPrice  float64
	AsOf       time.Time
	// Prices is every as-of date in the window. A rename checks each one.
	Prices []PriceOn
}

// nameEchoLimit is how much of a symbol, an ISIN, or an outside name a
// sentence repeats. clipName is the only place that shortens one.
const nameEchoLimit = 80

func clipName(name string) string {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) <= nameEchoLimit {
		return name
	}
	return string([]rune(name)[:nameEchoLimit-3]) + "..."
}

func lowerFirst(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if r == utf8.RuneError && size == 0 {
		return text
	}
	return string(unicode.ToLower(r)) + text[size:]
}

func roleTail(role Role, symbol, fileSymbol, ticker string) string {
	symbol = clipName(symbol)
	fileSymbol = clipName(fileSymbol)
	ticker = clipName(ticker)
	switch role {
	case RoleFile:
		shown := symbol
		if shown == "" {
			shown = fileSymbol
		}
		return fmt.Sprintf("Remove %s from the backtest file's assets, then run `fbull backtest create` again.", shown)
	case RoleBenchmark:
		example := "SPY"
		if strings.EqualFold(symbol, "SPY") {
			example = "IVV"
		}
		return fmt.Sprintf("Set `benchmark` in the backtest file to another US-listed symbol, such as %s, then run `fbull backtest create` again.", example)
	case RoleHolding:
		shown := fileSymbol
		if shown == "" {
			shown = symbol
		}
		if ticker != "" && !strings.EqualFold(shown, ticker) {
			return fmt.Sprintf("The fund held %s (now %s) in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.", shown, ticker)
		}
		return fmt.Sprintf("The fund held %s in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.", shown)
	case RoleFundBenchmark:
		shown := symbol
		if shown == "" {
			shown = ticker
		}
		return fmt.Sprintf("The fund's benchmark is %s, so it can't be left out. Use a different fund, then run `fbull backtest create` again.", shown)
	default:
		return fmt.Sprintf("Remove %s from the backtest file's assets, then run `fbull backtest create` again.", symbol)
	}
}

// ListedAfterWindow is the create failure when the listing date is after
// the backtest starts.
func ListedAfterWindow(name, symbol, listedOn, windowStart string) string {
	// FB is a deliberate literal. The ticker now names a ProShares ETF.
	// Meta Platforms, which traded as FB, trades as META.
	if symbol == "FB" {
		return fmt.Sprintf("Couldn't create backtest '%s': FB was first listed on %s, after this backtest starts on %s, so foreverbull can't use it for this window. The backtest wasn't saved. Meta Platforms, which traded as FB, now trades as META. Use META, or start the backtest on %s or later, then run `fbull backtest create` again.",
			name, listedOn, windowStart, listedOn)
	}
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': %s was first listed on %s, after this backtest starts on %s, so foreverbull can't use it for this window. The backtest wasn't saved. Start the backtest on %s or later, or, if you meant an earlier company that traded as %s, use that company's current ticker. Then run `fbull backtest create` again.",
		name, symbol, listedOn, windowStart, listedOn, symbol)
}

// NoLongerListed is the create failure for a holding that is no longer listed.
func NoLongerListed(name, symbol, isin, company string) string {
	symbol = clipName(symbol)
	isin = clipName(isin)
	return fmt.Sprintf("Couldn't create backtest '%s': the fund held %s (%s, %s) in this window, but it's no longer listed and foreverbull has no price history for it. The backtest wasn't saved. Start the backtest after the fund stopped holding %s, then run `fbull backtest create` again.",
		name, symbol, isin, clipName(company), symbol)
}

// IdentityUnreachable is a timeout or a 5xx from OpenFIGI when no stored
// answer can finish the check.
func IdentityUnreachable(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': OpenFIGI (api.openfigi.com) didn't respond when foreverbull asked it to identify %s. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		name, symbol)
}

// MoreCauses is the line after the first 10 identity failures.
func MoreCauses(n int) string {
	if n == 1 {
		return "There's 1 more symbol with a problem like the ones above. Fix those, then run `fbull backtest create` again to see it."
	}
	return fmt.Sprintf("There are %d more symbols with problems like the ones above. Fix those, then run `fbull backtest create` again to see the rest.", n)
}

// IdentityRateLimited is a 429 after the retries.
func IdentityRateLimited(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': OpenFIGI (api.openfigi.com) refused foreverbull's requests because it sent too many, so %s couldn't be identified. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again. An OpenFIGI API key raises the limit: put it in `.foreverbull/openfigi-api-key`, then run `fbenv create` or `fbenv update` again with the same options.",
		name, symbol)
}

// IdentityKeyRejected is a 401 or 403 from OpenFIGI.
func IdentityKeyRejected(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': OpenFIGI (api.openfigi.com) refused foreverbull's API key, so %s couldn't be identified. The backtest wasn't saved. Check the key in `.foreverbull/openfigi-api-key`, or delete that file to use OpenFIGI without a key. Then run `fbenv create` or `fbenv update` again with the same options, and run `fbull backtest create` again.",
		name, symbol)
}

// IdentityRequestRejected is a request OpenFIGI did not accept: a 400,
// a redirect, or a body that could not be read.
func IdentityRequestRejected(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': OpenFIGI (api.openfigi.com) didn't accept foreverbull's request to identify %s. The backtest wasn't saved. %s",
		name, symbol, ReportIt)
}

// TypeDisagreement is the create failure when the Yahoo type and the
// OpenFIGI type are not the one accepted pair.
func TypeDisagreement(name, symbol, yahooType, openType string, role Role, fileSymbol, ticker string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': yahoo lists %s as %s but OpenFIGI lists it as %s, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. %s",
		name, symbol, yahooType, openType, roleTail(role, symbol, fileSymbol, ticker))
}

// NameDisagreement is the create failure when the current names do not match.
func NameDisagreement(name, symbol, yahooName, openName string, role Role, fileSymbol, ticker string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': yahoo names %s '%s' but OpenFIGI names it '%s', so foreverbull can't be sure they're the same company. The backtest wasn't saved. %s",
		name, symbol, clipName(yahooName), clipName(openName), roleTail(role, symbol, fileSymbol, ticker))
}

// AmbiguousIdentity is the create failure when OpenFIGI returns more than
// one US share class. foreverbull does not pick one.
func AmbiguousIdentity(name, symbol string, role Role, fileSymbol, ticker string) string {
	symbol = clipName(symbol)
	tail := roleTail(role, symbol, fileSymbol, ticker)
	if role == RoleFile {
		tail = "Use the ticker of the share class you want, such as BRK-B rather than BRK, then run `fbull backtest create` again."
	}
	return fmt.Sprintf("Couldn't create backtest '%s': OpenFIGI finds more than one US share class for %s, so foreverbull won't pick one. The backtest wasn't saved. %s",
		name, symbol, tail)
}

// NoIdentity is the create failure when OpenFIGI has no US listing.
func NoIdentity(name, symbol string, role Role, fileSymbol, ticker string) string {
	symbol = clipName(symbol)
	lead := fmt.Sprintf("Couldn't create backtest '%s': OpenFIGI has no US listing for %s, so foreverbull can't follow it across ticker changes. The backtest wasn't saved.", name, symbol)
	// A holding and a fund benchmark are not spellings the user typed.
	if role == RoleHolding || role == RoleFundBenchmark {
		return lead + " " + roleTail(role, symbol, fileSymbol, ticker)
	}
	return lead + fmt.Sprintf(" Check the spelling of %s. If it's right, %s", symbol, lowerFirst(roleTail(role, symbol, fileSymbol, ticker)))
}

// ChartAnswerMissing is the create failure when Yahoo answered but left
// out a field the identity check needs.
func ChartAnswerMissing(name, symbol, field string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': yahoo's answer for %s has no %s, so foreverbull can't check it. The backtest wasn't saved. %s",
		name, symbol, field, ReportIt)
}

// NoStartDate is the create failure when the backtest has no period start,
// so the listing check and the download have no day to use.
func NoStartDate(name string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': it has no start date, so foreverbull can't check the symbols. The backtest wasn't saved. Check that the backtest file has at least one period and that each period has a `start_date`, then run `fbull backtest create` again.", name)
}

// CloseNotReturned is the price-check refusal when Yahoo returns an HTTP
// error, including 429, and no cached close is stored for the symbol and
// date. Nothing is stored.
func CloseNotReturned(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': yahoo didn't return a closing price for %s, so foreverbull can't confirm it's the same stock the fund holds. %s Wait a few minutes, then run `fbull backtest create` again.",
		name, symbol, BacktestNotSaved)
}

// CloseOutsideLookback is the price-check refusal when the chart has no
// close within five sessions of the holdings as-of, and no cached close
// is stored. The date is the holdings file's as-of.
func CloseOutsideLookback(name, symbol string, asOf time.Time) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': yahoo has no closing price for %s within five trading days of %s, so foreverbull can't confirm it's the same stock the fund holds. %s Choose another fund, then run `fbull backtest create` again. %s",
		name, symbol, calendarDate(asOf), BacktestNotSaved, ReportIt)
}

// QuoteUnavailable is the create failure when Yahoo does not answer the
// cross-check. The provider's own text stays in the log.
func QuoteUnavailable(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': yahoo didn't respond when foreverbull checked %s. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		name, symbol)
}
