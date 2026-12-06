package usercopy_test

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestRunFailureSentences(t *testing.T) {
	require.Equal(t,
		"The backtest run stopped because your algorithm raised or returned an error, and no result was saved. "+
			"Running it again will fail the same way. Fix the algorithm, then run the same command again.",
		usercopy.RunAlgorithmFault())
	require.Equal(t,
		"The backtest run stopped because your algorithm's service stopped answering partway through, and no result was saved. "+
			"Run `fbenv status` to check that the environment is running, then run the same command again.",
		usercopy.RunWorkerLost())
	require.Equal(t,
		"The backtest run stopped because foreverbull lost its connection to the backtest engine, and no result was saved. "+
			"Run `fbenv status` to check that the environment is running, then run the same command again.",
		usercopy.RunEngineLost())
	require.Equal(t,
		"The backtest run stopped because the backtest engine hit an unexpected error, and no result was saved. "+
			"This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.RunEngineCrashed(""))
	require.Equal(t,
		"Execution e-1 stopped because the backtest engine hit an unexpected error, and no result was saved. "+
			"This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.RunEngineCrashed(" e-1 "))
	require.Equal(t,
		"The backtest run was canceled before it finished, and no result was saved. "+
			"Run the same command again to start a new run.",
		usercopy.RunCanceled())
	require.Equal(t,
		"The backtest run stopped because of an error inside foreverbull, and no result was saved. "+
			"Run `fbenv status` to check that the environment is running, then run the same command again. "+
			"If it stops again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.RunFailureUnclassified())
	for _, sentence := range []string{
		usercopy.RunAlgorithmFault(),
		usercopy.RunWorkerLost(),
		usercopy.RunEngineLost(),
		usercopy.RunEngineCrashed("e-1"),
		usercopy.RunCanceled(),
		usercopy.RunFailureUnclassified(),
	} {
		require.NotContains(t, sentence, "postgres://")
		require.NotContains(t, sentence, "fbenv logs")
		require.NotContains(t, sentence, "ValueError")
	}
}
