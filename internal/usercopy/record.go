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
	shownName := clipName(name)
	deleteName := name
	if shownName != name {
		deleteName = "<name>"
	}
	shown := symbols
	extra := 0
	if len(symbols) > maxShown {
		shown = symbols[:maxShown]
		extra = len(symbols) - maxShown
	}
	step := fmt.Sprintf("The backtest didn't run. Delete it with `fbull backtest delete %s`, then run `fbull backtest create` again.", deleteName)
	if len(shown) == 1 {
		return fmt.Sprintf("Couldn't start backtest '%s': foreverbull has no record of %s, so it can't tell which stock the backtest means. %s",
			shownName, clipName(shown[0]), step)
	}
	lines := make([]string, 0, len(shown)+2)
	for _, symbol := range shown {
		lines = append(lines, fmt.Sprintf(
			"Couldn't start backtest '%s': foreverbull has no record of %s, so it can't tell which stock the backtest means.",
			shownName, clipName(symbol)))
	}
	if extra > 0 {
		lines = append(lines, MoreCauses(extra))
	}
	lines = append(lines, step)
	return strings.Join(lines, "\n")
}

// SymbolsNotPointed is a backtest start, or a read of a result that has
// no stored manifest, while a provider symbol has no listing. A result
// that already has a manifest can be read. The database error stays in
// the log.
func SymbolsNotPointed() string {
	return "foreverbull is still matching symbols to their listings, so a backtest can't start and a result that has no stored manifest can't be read yet. Wait a minute, then run the same command again. If you still see this after 5 minutes, please report it at " + IssuesURL + " with this message."
}

// ManifestNotStored is a read of a result whose manifest is not stored
// yet. A new backtest can start. The database error stays in the log.
func ManifestNotStored() string {
	return "foreverbull is still storing this backtest's manifest, so its result can't be read yet. A new backtest can start. Wait a minute, then run the same command again. If you still see this after 5 minutes, please report it at " + IssuesURL + " with this message."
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

// ScreenedStore is the file tickers the screen accepted that could not be
// saved. One ticker is one sentence. Several name each ticker, then one
// closing line. More than ten names the first ten and how many remain.
// A long ticker is clipped.
func ScreenedStore(name string, symbols []string) string {
	const maxShown = 10
	if len(symbols) == 0 {
		symbols = []string{"the backtest"}
	}
	shown := symbols
	extra := 0
	if len(symbols) > maxShown {
		shown = symbols[:maxShown]
		extra = len(symbols) - maxShown
	}
	step := "The backtest wasn't saved. " + ReportIt
	if len(shown) == 1 {
		return fmt.Sprintf("Couldn't create backtest '%s': foreverbull couldn't save its record of %s. %s",
			name, clipName(shown[0]), step)
	}
	lines := make([]string, 0, len(shown)+2)
	for _, symbol := range shown {
		lines = append(lines, fmt.Sprintf(
			"Couldn't create backtest '%s': foreverbull couldn't save its record of %s.",
			name, clipName(symbol)))
	}
	if extra > 0 {
		lines = append(lines, MoreCauses(extra))
	}
	lines = append(lines, step)
	return strings.Join(lines, "\n")
}
