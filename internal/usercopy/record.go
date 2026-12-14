package usercopy

import (
	"fmt"
	"strings"
)

// NoSecurityRecord is a run that cannot name a symbol. Re-creating the
// backtest records the ticker from its listing date. A manual pin is dated
// today, so it does not cover a backtest that starts in the past.
func NoSecurityRecord(name string, symbols []string) string {
	const maxShown = 10
	shown := symbols
	extra := 0
	if len(symbols) > maxShown {
		shown = symbols[:maxShown]
		extra = len(symbols) - maxShown
	}
	step := fmt.Sprintf("The backtest didn't run. Delete it with `fbull backtest delete %s`, then run `fbull backtest create` again.", name)
	if len(shown) == 1 {
		return fmt.Sprintf("Couldn't start backtest '%s': foreverbull has no record of %s, so it can't tell which stock the backtest means. %s",
			name, clipName(shown[0]), step)
	}
	lines := make([]string, 0, len(shown)+2)
	for _, symbol := range shown {
		lines = append(lines, fmt.Sprintf(
			"Couldn't start backtest '%s': foreverbull has no record of %s, so it can't tell which stock the backtest means.",
			name, clipName(symbol)))
	}
	if extra > 0 {
		lines = append(lines, MoreCauses(extra))
	}
	lines = append(lines, step)
	return strings.Join(lines, "\n")
}

// RunManifestFailed is a manifest failure that is not a missing ticker.
// The raw cause stays in the log.
func RunManifestFailed(name string) string {
	return fmt.Sprintf("Couldn't start backtest '%s': foreverbull couldn't read which stocks it holds. The backtest didn't run. %s",
		name, ReportIt)
}
