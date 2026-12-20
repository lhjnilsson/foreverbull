package usercopy

import (
	"strings"
	"time"
	"unicode"
)

// TradingProviderMissing is the sentence when a trading session has no price
// provider. backtest is the backtest name when the caller has it. An empty
// name leaves out the delete step.
func TradingProviderMissing(backtest string) string {
	return tradingProviderSentence(
		"This backtest has no price provider, so trading can't load prices.",
		backtest,
		"Create the backtest again with --provider yahoo, stooq, or alpaca, then run `fbull trading run` again.",
	)
}

// TradingProviderUnknown is the sentence when that provider is not one of
// yahoo, stooq, or alpaca. provider is the value that was set. backtest is
// the backtest name when the caller has it.
func TradingProviderUnknown(provider, backtest string) string {
	shown := shownSetting(provider)
	lead := "Trading can't use price provider " + shown + ". It must be yahoo, stooq, or alpaca."
	if shown == "that value" {
		lead = "Trading can't use that price provider. It must be yahoo, stooq, or alpaca."
	}
	return tradingProviderSentence(
		lead,
		backtest,
		"Create the backtest again with --provider set to one of those, then run `fbull trading run` again.",
	)
}

func tradingProviderSentence(lead, backtest, create string) string {
	name := strings.TrimSpace(backtest)
	if name == "" {
		return lead + " " + create
	}
	return lead + " Run `fbull backtest delete " + name + "` first. " + create
}

// StooqExchangeMissing is the sentence when Stooq is used without an exchange.
// US is the only exchange Stooq is asked with, and it still requests the same
// symbols, such as aapl.us.
const StooqExchangeMissing = "Stooq needs an exchange, but STOOQ_EXCHANGE isn't set on the broker. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again. With US, foreverbull asks Stooq for symbols such as aapl.us."

// StooqExchangeUnsupported is the sentence when STOOQ_EXCHANGE or a Stooq
// client is given an exchange other than US. exchange is the value that was set.
func StooqExchangeUnsupported(exchange string) string {
	rest := " Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again."
	shown := shownSetting(exchange)
	if shown == "that value" {
		return "Stooq doesn't support that exchange yet." + rest
	}
	return "Stooq doesn't support exchange " + shown + " yet." + rest
}

// shownSetting quotes a short setting value. A blank, long, or non-printing
// value is not echoed.
func shownSetting(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 32 || strings.ContainsFunc(raw, func(r rune) bool {
		return r < 0x20 || r >= unicode.MaxASCII || r == '\'' || r == '`'
	}) {
		return "that value"
	}
	return "'" + raw + "'"
}

// XNYSCalendarNotStored is the trading refusal when trading_calendar_date
// has no XNYS row. The broker loads those sessions when it starts.
func XNYSCalendarNotStored() string {
	return "trading: foreverbull has no XNYS trading sessions stored, so it won't trade. " +
		"Restart foreverbull with `fbenv stop && fbenv start`, then run `fbull trading run` again."
}

// ScheduleCalendarNotStored is the sentence stored on a deployment whose
// calendar has no sessions. XNYS is loaded when foreverbull starts. Any
// other code is not.
func ScheduleCalendarNotStored(code string) string {
	name, ok := shownCalendar(code)
	if ok && name == "XNYS" {
		return "foreverbull has no XNYS trading calendar stored, so it can't schedule a session. " +
			"Restart foreverbull with `fbenv stop && fbenv start`."
	}
	if !ok {
		return "foreverbull has no trading calendar for that exchange. It loads XNYS sessions when it starts."
	}
	return "foreverbull has no " + name + " trading calendar. It loads XNYS sessions when it starts."
}

// CalendarNotStored is the sentence when a calendar code has no rows.
func CalendarNotStored(code string) string {
	name, ok := shownCalendar(code)
	if !ok {
		return "foreverbull has no trading calendar stored for that exchange."
	}
	return "foreverbull has no trading calendar stored for " + name + "."
}

// calendarDateUnusable is the sentence when a date in a calendar error is
// not a civil date. The raw value is not echoed.
const calendarDateUnusable = "foreverbull's trading calendar doesn't cover that date."

// CalendarOutside names why from and to are not covered by a calendar whose
// stored sessions run from first through last, all YYYY-MM-DD. A date that
// is not that shape is not echoed.
func CalendarOutside(code, from, to, first, last string) string {
	fromDate, fromOK := civilDate(from)
	toDate, toOK := civilDate(to)
	firstDate, firstOK := civilDate(first)
	lastDate, lastOK := civilDate(last)
	if !fromOK || !toOK || !firstOK || !lastOK {
		return calendarDateUnusable
	}
	name := calendarName(code)
	before := fromDate < firstDate
	after := toDate > lastDate
	if before && after {
		return fromDate + " is before the " + name + " calendar's first session " + firstDate +
			", and the " + name + " calendar ends on " + lastDate + "."
	}
	if before {
		return fromDate + " is before the " + name + " calendar's first session " + firstDate + "."
	}
	if after {
		return "The " + name + " calendar ends on " + lastDate + "."
	}
	if fromDate == toDate {
		return "The " + name + " calendar has no session on " + fromDate + "."
	}
	return "The " + name + " calendar doesn't include every date from " + fromDate + " through " + toDate + "."
}

func calendarName(code string) string {
	name, ok := shownCalendar(code)
	if !ok {
		return "trading"
	}
	return name
}

func shownCalendar(code string) (string, bool) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 8 {
		return "", false
	}
	for _, r := range code {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return "", false
		}
	}
	return code, true
}

func civilDate(raw string) (string, bool) {
	parsed, err := time.Parse(time.DateOnly, raw)
	if err != nil || parsed.Format(time.DateOnly) != raw {
		return "", false
	}
	return raw, true
}
