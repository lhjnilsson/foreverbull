package usercopy_test

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestRetryStepNamesTheCommand(t *testing.T) {
	got := usercopy.RetryStep("fbull backtest run spy")
	require.Equal(t,
		"Run `fbenv status` to check that the environment is running, then run `fbull backtest run spy` again.",
		got)
	require.NotContains(t, got, "try again")
}

func TestRetryStepRejectsAnEmptyCommand(t *testing.T) {
	require.PanicsWithValue(t, "RetryStep called with no command", func() {
		usercopy.RetryStep("")
	})
	require.PanicsWithValue(t, "RetryStep called with no command", func() {
		usercopy.RetryStep("   ")
	})
}

func TestBacktestRunUnreachableNamesAStep(t *testing.T) {
	withCommand := usercopy.BacktestRunUnreachable("spy", "fbull strategy experiment mean-rev --backtest spy")
	require.Equal(t,
		"Couldn't run backtest 'spy': foreverbull's services couldn't reach each other. "+
			"Run `fbenv status` to check that the environment is running, then run "+
			"`fbull strategy experiment mean-rev --backtest spy` again.",
		withCommand)
	require.NotContains(t, withCommand, "try again")

	noCommand := usercopy.BacktestRunUnreachable("spy", "")
	require.Equal(t,
		"Couldn't run backtest 'spy': foreverbull's services couldn't reach each other. "+
			"Run `fbenv status` to check that the environment is running, then run the backtest again with the same options.",
		noCommand)
	require.NotContains(t, noCommand, "try again")

	require.Equal(t, noCommand, usercopy.BacktestRunUnreachable("spy", "   "))
	require.Equal(t, noCommand, usercopy.BacktestRunUnreachable("spy", "\t"))
}
