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

// StartupNotFinished is a run or a stored result asked for while startup
// data steps have not finished. The database error stays in the log.
func StartupNotFinished() string {
	return "foreverbull is still finishing startup, so it can't run backtests or read their results yet. Wait a minute, then run the same command again. If you still see this after 5 minutes, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// RunManifestFailed is a manifest failure that is not a missing ticker.
// The raw cause stays in the log.
func RunManifestFailed(name string) string {
	return fmt.Sprintf("Couldn't start backtest '%s': foreverbull couldn't read which stocks it holds. The backtest didn't run. %s",
		name, ReportIt)
}

// ScreenedConflict is a file ticker the screen accepted whose FIGI already
// belongs to another instrument.
func ScreenedConflict(name, symbol string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': foreverbull already has %s recorded as a different stock. The backtest wasn't saved. %s",
		name, clipName(symbol), ReportIt)
}

// ScreenedStore is a file ticker the screen accepted that could not be saved.
func ScreenedStore(name, symbol string) string {
	return fmt.Sprintf("Couldn't create backtest '%s': foreverbull couldn't save its record of %s. The backtest wasn't saved. %s",
		name, clipName(symbol), ReportIt)
}
