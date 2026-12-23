package usercopy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNoSecurityRecordNamesTheTickerAndTheRecreateStep(t *testing.T) {
	require.Equal(t,
		"Couldn't start backtest 'demo': foreverbull has no record of AAPL, so it can't tell which stock the backtest means. The backtest didn't run. Delete it with `fbull backtest delete demo`, then run `fbull backtest create` again.",
		NoSecurityRecord("demo", []string{"AAPL"}))
	require.Equal(t,
		"Couldn't start backtest 'demo': foreverbull has no record of AAPL, so it can't tell which stock the backtest means.\n"+
			"Couldn't start backtest 'demo': foreverbull has no record of MSFT, so it can't tell which stock the backtest means.\n"+
			"The backtest didn't run. Delete it with `fbull backtest delete demo`, then run `fbull backtest create` again.",
		NoSecurityRecord("demo", []string{"AAPL", "MSFT"}))
	require.NotContains(t, NoSecurityRecord("demo", []string{"AAPL", "MSFT"}), "instrument")
	require.NotContains(t, NoSecurityRecord("demo", []string{"AAPL", "MSFT"}), "MIC")
}

func TestNoSecurityRecordClipsALongBacktestName(t *testing.T) {
	long := strings.Repeat("n", 90)
	clipped := strings.Repeat("n", 77) + "..."
	got := NoSecurityRecord(long, []string{"AAPL"})
	require.Equal(t,
		"Couldn't start backtest '"+clipped+"': foreverbull has no record of AAPL, so it can't tell which stock the backtest means. The backtest didn't run. Delete it with `fbull backtest delete <name>`, then run `fbull backtest create` again.",
		got)
	require.NotContains(t, got, long)
	require.NotContains(t, got, "fbull backtest delete "+clipped)

	short := strings.Repeat("n", 80)
	require.Equal(t,
		"Couldn't start backtest '"+short+"': foreverbull has no record of AAPL, so it can't tell which stock the backtest means. The backtest didn't run. Delete it with `fbull backtest delete "+short+"`, then run `fbull backtest create` again.",
		NoSecurityRecord(short, []string{"AAPL"}))
}

func TestNoSecurityRecordCapsTheList(t *testing.T) {
	symbols := []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K"}
	lines := make([]string, 0, 10)
	for _, symbol := range symbols[:10] {
		lines = append(lines, "Couldn't start backtest 'demo': foreverbull has no record of "+symbol+
			", so it can't tell which stock the backtest means.")
	}
	lines = append(lines, MoreCauses(1))
	lines = append(lines, "The backtest didn't run. Delete it with `fbull backtest delete demo`, then run `fbull backtest create` again.")
	got := NoSecurityRecord("demo", symbols)
	require.Equal(t, strings.Join(lines, "\n"), got)
	require.NotContains(t, got, "no record of K")
}

func TestStartupGateSentencesNameWhatIsBlocked(t *testing.T) {
	require.Equal(t, "foreverbull is still matching symbols to their listings, so a backtest can't start and a result that has no stored manifest can't be read yet. Wait a minute, then run the same command again. If you still see this after 5 minutes, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", SymbolsNotPointed())
	require.Equal(t, "foreverbull is still storing this backtest's manifest, so its result can't be read yet. A new backtest can start. Wait a minute, then run the same command again. If you still see this after 5 minutes, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", ManifestNotStored())
	require.NotContains(t, SymbolsNotPointed(), "or read their results")
	require.NotContains(t, ManifestNotStored(), "can't run backtests")
}

func TestRunManifestFailed(t *testing.T) {
	require.Equal(t,
		"Couldn't start backtest 'demo': foreverbull couldn't read which stocks it holds. The backtest didn't run. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		RunManifestFailed("demo"))
	require.NotContains(t, RunManifestFailed("demo"), "instrument")
	require.NotContains(t, RunManifestFailed("demo"), "MIC")
	require.NotContains(t, RunManifestFailed("demo"), "provider symbol")
}

func TestScreenedSentences(t *testing.T) {
	require.Equal(t,
		"Couldn't create backtest 'demo': foreverbull already has AAPL recorded as a different stock. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		ScreenedConflict("demo", "AAPL"))
	require.Equal(t,
		"Couldn't create backtest 'demo': foreverbull couldn't save its record of AAPL. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		ScreenedStore("demo", []string{"AAPL"}))
	require.Equal(t,
		"Couldn't create backtest 'demo': foreverbull couldn't save its record of the backtest. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		ScreenedStore("demo", nil))
}

func TestScreenedStoreNamesEveryAcceptedTicker(t *testing.T) {
	step := "The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
	require.Equal(t,
		"Couldn't create backtest 'demo': foreverbull couldn't save its record of AAPL.\n"+
			"Couldn't create backtest 'demo': foreverbull couldn't save its record of MSFT.\n"+
			step,
		ScreenedStore("demo", []string{"AAPL", "MSFT"}))

	symbols := []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K"}
	lines := make([]string, 0, 12)
	for _, symbol := range symbols[:10] {
		lines = append(lines, "Couldn't create backtest 'demo': foreverbull couldn't save its record of "+symbol+".")
	}
	lines = append(lines, MoreCauses(1), step)
	got := ScreenedStore("demo", symbols)
	require.Equal(t, strings.Join(lines, "\n"), got)
	require.NotContains(t, got, "record of K")

	long := strings.Repeat("A", 90)
	clipped := ScreenedStore("demo", []string{long})
	require.Contains(t, clipped, strings.Repeat("A", 77)+"...")
	require.NotContains(t, clipped, long)
	require.Contains(t, clipped, step)
}
