package securitymaster

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// PeriodSymbol is a backtest_period_asset row whose ticker had no single
// covering asset_symbol window, so instrument_id was left NULL.
type PeriodSymbol struct {
	Backtest string
	Symbol   string
	Start    string
	End      string
}

// Report is what a migration pass found and did not guess.
type Report struct {
	UnmatchedISINs    []string
	AmbiguousISINs    []string
	InvalidISINs      []string
	DuplicateFIGIs    []string
	FailedISINs       []string
	CompositeOmitted  []string
	NullPeriodSymbols []PeriodSymbol
	UndatedISINs      []string
	Elapsed           time.Duration
	failed            []isinFailure
}

// Text is the stable report. Empty sections are omitted. Names are sorted.
func (r Report) Text() string {
	var lines []string
	if line := joinLine("unmatched ISINs", r.UnmatchedISINs); line != "" {
		lines = append(lines, line)
	}
	if line := joinLine("ambiguous ISINs", r.AmbiguousISINs); line != "" {
		lines = append(lines, line)
	}
	if line := joinLine("invalid ISINs", r.InvalidISINs); line != "" {
		lines = append(lines, line)
	}
	if line := joinLine("duplicate FIGIs", r.DuplicateFIGIs); line != "" {
		lines = append(lines, line)
	}
	if line := joinLine("unmapped ISINs", r.FailedISINs); line != "" {
		lines = append(lines, line)
	}
	if line := failureLine(r.failed); line != "" {
		lines = append(lines, line)
	}
	if line := periodLine(r.NullPeriodSymbols); line != "" {
		lines = append(lines, line)
	}
	if line := joinLine("ISINs with no alias date", r.UndatedISINs); line != "" {
		lines = append(lines, line)
	}
	if r.Elapsed > 0 {
		lines = append(lines, "elapsed: "+r.Elapsed.Round(time.Millisecond).String())
	}
	return strings.Join(lines, "\n")
}

func joinLine(label string, values []string) string {
	if len(values) == 0 {
		return ""
	}
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	return label + ": " + capList(sorted)
}

func capList(sorted []string) string {
	const max = 5
	if len(sorted) <= max {
		return strings.Join(sorted, ", ")
	}
	extra := len(sorted) - max
	head := strings.Join(sorted[:max], ", ")
	if extra == 1 {
		return head + " and 1 more"
	}
	return fmt.Sprintf("%s and %d more", head, extra)
}

func failureLine(failed []isinFailure) string {
	if len(failed) == 0 {
		return ""
	}
	sort.Slice(failed, func(i, j int) bool { return failed[i].isin < failed[j].isin })
	parts := make([]string, len(failed))
	for i, item := range failed {
		parts[i] = item.isin + " (" + item.err.Error() + ")"
	}
	return "openfigi did not answer for " + capList(parts)
}

func periodLine(rows []PeriodSymbol) string {
	if len(rows) == 0 {
		return ""
	}
	sorted := append([]PeriodSymbol(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Backtest != sorted[j].Backtest {
			return sorted[i].Backtest < sorted[j].Backtest
		}
		if sorted[i].Symbol != sorted[j].Symbol {
			return sorted[i].Symbol < sorted[j].Symbol
		}
		return sorted[i].Start < sorted[j].Start
	})
	parts := make([]string, len(sorted))
	for i, row := range sorted {
		parts[i] = fmt.Sprintf("%s %s %s/%s", row.Backtest, row.Symbol, row.Start, row.End)
	}
	return "period symbols with no covering alias: " + strings.Join(parts, ", ")
}
