package usercopy

import (
	"fmt"
	"sort"
	"strings"
)

// nameCap is how many symbols a create sentence names before it counts the rest.
const nameCap = 5

// OffMarketHoldings is the create refusal for holdings that are not listed
// in the backtest's market. place is the country phrase, such as "the United States".
func OffMarketHoldings(name, place, currency string, symbols []string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': %s. foreverbull runs each backtest in one market. %s Choose a fund that holds only stocks listed in %s, then run `fbull backtest create` again.",
		name, fundNotListed(symbols, place, currency), BacktestNotSaved, place)
}

// MappingUnusable is the create refusal for an invalid ISIN or a duplicate FIGI.
func MappingUnusable(name string, isins []string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': %s. %s Choose another fund, then run `fbull backtest create` again. %s",
		name, unusableISINs(cleanIDs(isins)), BacktestNotSaved, ReportIt)
}

// InstrumentNotStored is the create refusal when a share class was found
// for an ISIN that has no instrument row. The database error stays in the log.
func InstrumentNotStored(name, isin string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': foreverbull couldn't find its own record for %s while checking the fund's stocks. %s %s",
		name, strings.TrimSpace(isin), BacktestNotSaved, ReportIt)
}

// ListingRace is the create refusal when two creates insert the same
// listing at the same time. The database error stays in the log.
func ListingRace(name, symbol string) string {
	symbol = clipName(symbol)
	return fmt.Sprintf("Couldn't create backtest '%s': another backtest that was being created at the same time also saved a listing for %s. %s Wait for the other `fbull backtest create` to finish, then run `fbull backtest create` again.",
		name, symbol, BacktestNotSaved)
}

// MappingUnchecked is the create refusal when OpenFIGI has not answered yet.
func MappingUnchecked(name string, isins []string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': %s. %s Wait a few minutes, then run `fbull backtest create` again.",
		name, uncheckedISINs(cleanIDs(isins)), BacktestNotSaved)
}

func unusableISINs(names []string) string {
	switch len(names) {
	case 0:
		return "the fund holds an ISIN foreverbull can't use"
	case 1:
		return "the fund holds " + names[0] + ", an ISIN foreverbull can't use"
	default:
		if len(names) <= nameCap {
			return "the fund holds " + joinedNames(names) + ", ISINs foreverbull can't use"
		}
		return "the fund holds " + cappedISINs(names) + ", which foreverbull can't use"
	}
}

func uncheckedISINs(names []string) string {
	switch len(names) {
	case 0:
		return "foreverbull hasn't finished looking up the fund's stocks yet"
	case 1:
		return "foreverbull hasn't finished looking up " + names[0] + " yet"
	default:
		if len(names) <= nameCap {
			return "foreverbull hasn't finished looking up " + joinedNames(names) + " yet"
		}
		return "foreverbull hasn't finished looking up " + cappedISINs(names) + " yet"
	}
}

func cappedISINs(names []string) string {
	extra := len(names) - nameCap
	head := strings.Join(names[:nameCap], ", ")
	if extra == 1 {
		return head + " and 1 more ISIN"
	}
	return fmt.Sprintf("%s and %d more ISINs", head, extra)
}

func cleanIDs(isins []string) []string {
	names, _ := cleanSymbols(isins)
	return names
}

// VenueDisagreement is the create refusal when two snapshots name different
// venues for one holding. foreverbull does not keep the first and drop the second.
func VenueDisagreement(name, symbol, first, second string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': %s is listed as %s and as %s in the fund's holdings, so foreverbull won't pick one. %s %s",
		name, symbol, strings.TrimSpace(first), strings.TrimSpace(second), BacktestNotSaved, ReportIt)
}

// OffMarketBenchmark is the create refusal when the benchmark is not listed
// in the backtest's market.
func OffMarketBenchmark(name, symbol, place, currency string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': the benchmark %s isn't listed in %s (%s). foreverbull runs each backtest in one market. %s Choose a benchmark listed in %s, then run `fbull backtest create` again.",
		name, symbol, place, currency, BacktestNotSaved, place)
}

// ListingPin is the create refusal when a symbol has no listing in the
// market, or still has more than one after the venue order is applied.
// An empty missing list and a nil ambiguous list is the no-symbol fallback.
// A non-nil empty ambiguous list, with no missing symbols, is the
// ambiguous fallback: the pin knows the failure and not the symbol.
func ListingPin(name, place, currency string, missing, ambiguous []string) string {
	miss, _ := cleanSymbols(missing)
	amb, ambAsked := cleanSymbols(ambiguous)
	switch {
	case len(miss) == 0 && len(amb) == 0 && ambAsked && missing == nil:
		return fmt.Sprintf("Couldn't create backtest '%s': %s. %s Choose another fund, then run `fbull backtest create` again. %s",
			name, ambiguousFallback(place, currency), BacktestNotSaved, ReportIt)
	case len(miss) == 0 && len(amb) == 0:
		return fmt.Sprintf("Couldn't create backtest '%s': the fund holds a stock that has no single listing in %s (%s). %s Choose a fund that holds only stocks listed in %s, then run `fbull backtest create` again. %s",
			name, place, currency, BacktestNotSaved, place, ReportIt)
	case len(amb) == 0:
		return OffMarketHoldings(name, place, currency, miss)
	case len(miss) == 0:
		return fmt.Sprintf("Couldn't create backtest '%s': %s. %s Choose another fund, then run `fbull backtest create` again. %s",
			name, ambiguousClause(amb, place, currency), BacktestNotSaved, ReportIt)
	default:
		return fmt.Sprintf("Couldn't create backtest '%s': the fund holds %s, and %s. %s Choose a fund that holds only stocks listed in %s, then run `fbull backtest create` again. %s",
			name, notListedFragment(miss, place, currency), ambiguousThere(amb), BacktestNotSaved, place, ReportIt)
	}
}

func fundNotListed(symbols []string, place, currency string) string {
	if len(symbols) == 0 {
		return fmt.Sprintf("the fund holds a stock that isn't listed in %s (%s)", place, currency)
	}
	names, _ := cleanSymbols(symbols)
	if len(names) == 0 {
		return fmt.Sprintf("the fund holds a stock that isn't listed in %s (%s)", place, currency)
	}
	which := "isn't"
	if len(names) > 1 {
		which = "aren't"
	}
	return fmt.Sprintf("the fund holds %s, which %s listed in %s (%s)", cappedHoldings(names), which, place, currency)
}

func notListedFragment(symbols []string, place, currency string) string {
	which := "isn't"
	if len(symbols) > 1 {
		which = "aren't"
	}
	return fmt.Sprintf("%s, which %s listed in %s (%s)", cappedHoldings(symbols), which, place, currency)
}

func ambiguousClause(symbols []string, place, currency string) string {
	if len(symbols) == 0 {
		return ambiguousFallback(place, currency)
	}
	which := "has"
	if len(symbols) > 1 {
		which = "have"
	}
	return fmt.Sprintf("the fund holds %s, which %s more than one listing in %s (%s), so foreverbull can't tell which one to use",
		cappedHoldings(symbols), which, place, currency)
}

func ambiguousThere(symbols []string) string {
	which := "has"
	if len(symbols) > 1 {
		which = "have"
	}
	return fmt.Sprintf("%s, which %s more than one listing there", cappedHoldings(symbols), which)
}

func ambiguousFallback(place, currency string) string {
	return fmt.Sprintf("the fund holds a stock that has more than one listing in %s (%s), so foreverbull can't tell which one to use", place, currency)
}

func cappedHoldings(sorted []string) string {
	if len(sorted) <= nameCap {
		return joinedNames(sorted)
	}
	extra := len(sorted) - nameCap
	head := strings.Join(sorted[:nameCap], ", ")
	if extra == 1 {
		return head + " and 1 more stock"
	}
	return fmt.Sprintf("%s and %d more stocks", head, extra)
}

func cleanSymbols(symbols []string) (names []string, asked bool) {
	asked = symbols != nil
	for _, symbol := range symbols {
		symbol = strings.TrimSpace(symbol)
		if symbol == "" {
			continue
		}
		names = append(names, symbol)
	}
	sort.Strings(names)
	return names, asked
}
