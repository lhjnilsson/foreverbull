package usercopy

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SnapshotCacheReadFailed is the sentence for an ETF holdings cache folder
// that couldn't be read. The folder is inside the broker, not on the
// user's disk, so the step is a report.
func SnapshotCacheReadFailed(dir, cause string) string {
	return fmt.Sprintf("Couldn't read the saved ETF holdings in %s: %s. %s", dir, cause, ReportIt)
}

// SnapshotCacheWriteFailed is the sentence for downloaded ETF holdings that
// couldn't be saved to the cache folder.
func SnapshotCacheWriteFailed(dir, cause string) string {
	return fmt.Sprintf("Couldn't save the downloaded ETF holdings in %s: %s. %s", dir, cause, ReportIt)
}

// ETFNoHoldingsAtStart is the sentence when no holdings list was published
// on or before the backtest start. first is the earliest list after it.
// The exact string is pinned in snapshot_test.go.
func ETFNoHoldingsAtStart(etf string, start, first time.Time) string {
	startText := calendarDate(start)
	firstText := calendarDate(first)
	return fmt.Sprintf("%s has no holdings list on or before %s. The first list was published on %s. Choose a start on or after %s.",
		etf, startText, firstText, firstText)
}

// ETFNoHoldingsInWindow is the sentence when no holdings list was published
// anywhere from start through end. The exact string is pinned in snapshot_test.go.
func ETFNoHoldingsInWindow(etf string, start, end time.Time) string {
	return fmt.Sprintf("%s has no holdings list between %s and %s. Choose dates that include a published list.",
		etf, calendarDate(start), calendarDate(end))
}

// HoldingsNoISIN is an Equity row with no ISIN. HoldingsUnread is a row or
// column that couldn't be read. The exact sentences are pinned in snapshot_test.go.
const (
	HoldingsNoISIN          = "no-isin"
	HoldingsUnread          = "unread"
	HoldingsUnknownExchange = "unknown-exchange"
	HoldingsBadISIN         = "bad-isin"
	HoldingsBadFX           = "bad-fx"
)

// HoldingsFault is one row or column in a holdings list that can't be used.
// Row is 1-based. Column is the JSON column name; set it and leave Row empty
// for a column. Kind is HoldingsNoISIN or HoldingsUnread.
type HoldingsFault struct {
	Row      int
	Label    string
	Column   string
	Kind     string
	Exchange string
}

func (f HoldingsFault) text() string {
	if f.Column != "" {
		return "the " + f.Column + " column couldn't be read"
	}
	head := fmt.Sprintf("row %d", f.Row)
	if f.Label != "" {
		head = fmt.Sprintf("row %d (%s)", f.Row, f.Label)
	}
	if f.Kind == HoldingsNoISIN {
		return head + " has no ISIN"
	}
	if f.Kind == HoldingsBadISIN {
		return head + " has an invalid ISIN " + quoteExchange(clipEcho(f.Exchange, 40))
	}
	if f.Kind == HoldingsBadFX {
		return head + " has a localFxRate that isn't a number (" + quoteExchange(clipEcho(f.Exchange, 40)) + ")"
	}
	if f.Kind == HoldingsUnknownExchange {
		return head + " is on an exchange foreverbull doesn't recognize (" + quoteExchange(clipEcho(f.Exchange, 40)) + ")"
	}
	return head + " couldn't be read"
}

func clipEcho(value string, limit int) string {
	var b strings.Builder
	for _, r := range value {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := b.String()
	runes := utf8.RuneCountInString(cleaned)
	if runes <= limit {
		return cleaned
	}
	return string([]rune(cleaned)[:limit]) + fmt.Sprintf(" (%d characters)", runes)
}

func quoteExchange(exchange string) string {
	return `"` + exchange + `"`
}

// HoldingsListUnusable is the sentence when a holdings list has rows or columns
// that can't be used. faults is at least one, rows before columns.
// A date adds "Choose dates that don't include <date>." A row or column that
// couldn't be read adds the report line. A message with no date adds it too:
// it cannot say which dates to avoid. Missing ISINs on a dated list stop
// after the date sentence. The exact strings are pinned in snapshot_test.go.
func HoldingsListUnusable(etf string, asOf time.Time, faults []HoldingsFault) string {
	if len(faults) == 0 {
		panic("HoldingsListUnusable called with no fault")
	}
	shown := faults
	extra := 0
	if len(faults) > 5 {
		shown = faults[:5]
		extra = len(faults) - 5
	}
	parts := make([]string, len(shown))
	unread := false
	for i, fault := range shown {
		parts[i] = fault.text()
		if fault.Kind != HoldingsNoISIN {
			unread = true
		}
	}
	if extra == 1 {
		parts = append(parts, "and 1 more")
	} else if extra > 1 {
		parts = append(parts, fmt.Sprintf("and %d more", extra))
	}
	sentence := holdingsListSubject(etf, asOf) + ": " + strings.Join(parts, "; ") + "."
	if !asOf.IsZero() {
		sentence += " Choose dates that don't include " + calendarDate(asOf) + "."
	}
	if unread || asOf.IsZero() {
		sentence += " " + ReportIt
	}
	return sentence
}

func holdingsListSubject(etf string, asOf time.Time) string {
	etf = strings.TrimSpace(etf)
	var date string
	if !asOf.IsZero() {
		date = calendarDate(asOf)
	}
	switch {
	case etf != "" && date != "":
		return "The " + etf + " holdings list for " + date + " can't be used"
	case etf != "":
		return "The " + etf + " holdings list can't be used"
	case date != "":
		return "The iShares holdings list for " + date + " can't be used"
	default:
		return "The iShares holdings list can't be used"
	}
}

// BacktestHoldingsAsOfMissing is the create refusal when a holdings
// list reached the price check without its own as-of date.
func BacktestHoldingsAsOfMissing(name string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': a holdings list has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. %s",
		name, ReportIt)
}

// HoldingsAsOfMissing is the refusal when a holdings file does not say
// which day its unit prices are for. The download date is not used
// in its place.
func HoldingsAsOfMissing(etf string, downloaded time.Time) string {
	etf = strings.TrimSpace(etf)
	if etf == "" {
		etf = "iShares"
	}
	if downloaded.IsZero() {
		return fmt.Sprintf("The %s holdings list has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. %s",
			etf, ReportIt)
	}
	return fmt.Sprintf("The %s holdings list downloaded for %s has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. %s",
		etf, calendarDate(downloaded), ReportIt)
}

// ETFHoldingsGap is the sentence when sampled months inside the backtest
// window have no holdings list. missing is those as-of dates; at least one.
// Months in a row with no list are one gap ("2020-01-31 to 2020-02-29").
// Separate months are listed. The exact strings are pinned in snapshot_test.go.
func ETFHoldingsGap(etf string, missing []time.Time) string {
	if len(missing) == 0 {
		panic("ETFHoldingsGap called with no missing month")
	}
	listed := joinHoldingsDates(missing, "and")
	avoid := joinHoldingsDates(missing, "or")
	return fmt.Sprintf("%s has no holdings list for %s. Choose dates that don't include %s.", etf, listed, avoid)
}

type holdingsRun struct {
	from time.Time
	to   time.Time
}

// holdingsAdjacent is true when next is the same month as prev or the next
// month, so successive unpublished month-ends are one gap and a published
// month between them keeps them apart.
func holdingsAdjacent(prev, next time.Time) bool {
	prev = time.Date(prev.Year(), prev.Month(), prev.Day(), 0, 0, 0, 0, time.UTC)
	next = time.Date(next.Year(), next.Month(), next.Day(), 0, 0, 0, 0, time.UTC)
	limit := time.Date(prev.Year(), prev.Month()+2, 0, 0, 0, 0, 0, time.UTC)
	return !next.After(limit)
}

func holdingsRuns(missing []time.Time) []holdingsRun {
	dates := make([]time.Time, len(missing))
	for i, day := range missing {
		dates[i] = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	}
	// dates is a copy; sort it so the sentence does not depend on caller order.
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })
	runs := []holdingsRun{{from: dates[0], to: dates[0]}}
	for _, day := range dates[1:] {
		last := &runs[len(runs)-1]
		if holdingsAdjacent(last.to, day) {
			last.to = day
			continue
		}
		runs = append(runs, holdingsRun{from: day, to: day})
	}
	return runs
}

func formatHoldingsRun(run holdingsRun) string {
	from := calendarDate(run.from)
	if run.from.Equal(run.to) {
		return from
	}
	return from + " to " + calendarDate(run.to)
}

func joinHoldingsDates(missing []time.Time, lastSep string) string {
	runs := holdingsRuns(missing)
	parts := make([]string, len(runs))
	for i, run := range runs {
		parts[i] = formatHoldingsRun(run)
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " " + lastSep + " " + parts[len(parts)-1]
}

func calendarDate(day time.Time) string {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}
