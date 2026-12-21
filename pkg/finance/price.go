package finance

import (
	"errors"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
)

// FormatProviderSymbol is the ticker provider is asked for. ticker is the
// stored dash form of a share class, or a plain ticker. An empty mic is
// the US composite. A joined ticker is not split.
func FormatProviderSymbol(provider, ticker, mic string) (string, error) {
	return mapping.FormatProvider(provider, ticker, mic)
}

// ProviderSpelling is the symbol provider is asked for. hints are the
// instrument's ticker identifiers and provider_symbol values. A hint is
// used only when it is the same folded ticker. mic is the listing MIC;
// an empty MIC is the US composite.
func ProviderSpelling(provider, symbol, mic string, hints []string) (string, error) {
	return mapping.Spell(provider, symbol, mic, hints)
}

// SuffixMarket is the non-US listing a provider spelling refused because
// the MIC spells a suffix. ok is false when err is some other failure.
// The symbol includes the suffix, and the fields are the ones the
// non-US refusal sentence already uses.
func SuffixMarket(err error) (usercopy.MarketSymbol, bool) {
	var off *mapping.NonUSSuffixError
	if !errors.As(err, &off) || off == nil || off.Symbol == "" {
		return usercopy.MarketSymbol{}, false
	}
	got, refused, classErr := marketdata.Classify("yahoo", off.Symbol, marketdata.Quote{}, nil)
	if classErr != nil || !refused {
		got = usercopy.MarketSymbol{Symbol: off.Symbol, Suffix: off.Suffix}
	}
	return suffixCurrency(got), true
}

// suffixCurrency fills the currency the suffix refusal already names when
// the quote did not. London is GBP. Xetra is EUR.
func suffixCurrency(s usercopy.MarketSymbol) usercopy.MarketSymbol {
	if s.Currency != "" {
		return s
	}
	switch strings.ToUpper(s.Suffix) {
	case "L", "UK":
		s.Currency = "GBP"
	case "DE":
		s.Currency = "EUR"
	}
	return s
}

// CanonicalTicker is the one stored spelling of ticker. A separated share
// class is the dash form. A joined ticker is unchanged.
func CanonicalTicker(ticker string) string {
	return mapping.CanonicalTicker(ticker)
}

// ValidatePriceSource checks a backtest price source before download.
// yahoo and stooq only check the name. alpaca resolves a profile from the
// profiles file and fails when that profile cannot be chosen.
// It does not construct a Yahoo client and does not download bars.
func ValidatePriceSource(provider, profile string) error {
	return marketdata.ValidatePriceSource(provider, profile, environment.GetTradingProfilesFile())
}

// StoredSymbol is the folded form of a separated share class. BRK.B,
// BRK-B, BRK/B and BRK B all store as BRKB. A joined iShares ticker is
// that name already and is not split. Every other symbol, including an
// exchange suffix such as VOD.L, is returned exactly as typed. A provider
// is asked for the spelling on the instrument's ticker or provider_symbol
// window, not this folded name.
func StoredSymbol(symbol string) string {
	return marketdata.StoredSymbol(symbol)
}

// YahooSymbol is the ticker Yahoo is asked for. A joined ticker is not split.
func YahooSymbol(symbol string) string {
	return marketdata.YahooSymbol(symbol)
}

// StooqExchangeLead is Stooq's refusal of symbol without the provider step.
// ok is false when symbol has no exchange suffix. Create uses it as the
// lead; the full GetOHLC sentence is this plus " Try another provider with
// --provider."
func StooqExchangeLead(symbol string) (string, bool) {
	return marketdata.StooqExchangeLead(symbol)
}

// IsStooqExchangeRefusal reports whether text is the full GetOHLC sentence
// for symbol, including that step.
func IsStooqExchangeRefusal(text, symbol string) bool {
	return marketdata.IsStooqExchangeRefusal(text, symbol)
}

// LastCompletedSessionDate is the date of the last completed XNYS session as
// of now, at midnight UTC: today from 16:30 America/New_York, yesterday
// before. Every provider's fetch stops there, so a check of stored bars
// stops there too.
func LastCompletedSessionDate(now time.Time) time.Time {
	return marketdata.LastCompletedSessionDate(now)
}

// NoClosedSessionReason says that no session from start to end has closed
// yet, naming the New York time a session counts as closed at, the same
// time every fetch stops at: "no trading session between 2026-10-31 and
// 2026-10-31 has closed yet (sessions count as closed at 16:30 New York
// time)". Use it wherever that is said, rather than writing it again.
func NoClosedSessionReason(start, end time.Time) string {
	return marketdata.NoClosedSessionReason(start, end)
}

// UnclosedSessionsNotice says that the sessions from first to last were
// left out of a backtest because they haven't closed yet, with the same
// closing time as NoClosedSessionReason: "2026-10-30 isn't included because
// its trading session hasn't closed yet (sessions count as closed at 16:30
// New York time)."
func UnclosedSessionsNotice(first, last time.Time) string {
	return marketdata.UnclosedSessionsNotice(first, last)
}
