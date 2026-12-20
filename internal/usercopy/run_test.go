package usercopy_test

import (
	"strings"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestExecutionStopSentences(t *testing.T) {
	require.Equal(t,
		"The run stopped because the connection that started it closed before it finished, and no result was saved.",
		usercopy.ExecutionClientLost())
	require.Equal(t,
		"foreverbull restarted before this run finished, so it's marked aborted and no result was saved.",
		usercopy.ExecutionInterrupted())
	require.Equal(t,
		"This run was saved before runs kept a status, and it has no stored result.",
		usercopy.ExecutionStatusBackfill())
	require.Equal(t,
		"The backtest finished, but its notices couldn't be saved, so the run is marked failed. Run the same command again.",
		usercopy.ExecutionNoticesNotSaved())
	require.Equal(t,
		"Couldn't create the execution for backtest 'spy'. Run `fbenv status` to check that the environment is running, then run `fbull backtest run spy` again.",
		usercopy.ExecutionCreateFailed("spy"))
	require.Equal(t,
		"Couldn't prepare the workers for backtest 'spy', so the run wasn't started. Run `fbenv status` to check that the environment is running, then run `fbull backtest run spy` again.",
		usercopy.ExecutionWorkersNotStarted(" spy "))
	require.Equal(t,
		"The backtest finished, but its result couldn't be saved. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ExecutionResultNotStored())
	require.Equal(t,
		"Execution e-1 already finished as completed, so it wasn't run again. Start a new run instead.",
		usercopy.ExecutionAlreadyFinished("e-1", "completed"))
	require.Equal(t,
		"Execution e-1 already finished as failed, so it wasn't run again. Start a new run instead.",
		usercopy.ExecutionAlreadyFinished(" e-1 ", "failed"))
	require.Equal(t,
		"Execution e-1 already finished as aborted, so it wasn't run again. Start a new run instead.",
		usercopy.ExecutionAlreadyFinished("e-1", "aborted"))
}

func TestRunFailureSentences(t *testing.T) {
	fault, err := usercopy.RunAlgorithmFault("ValueError")
	require.NoError(t, err)
	require.Equal(t,
		"The backtest run stopped because your algorithm raised ValueError, and no result was saved. "+
			"Running it again will fail the same way. Fix the algorithm, then run the same command again.",
		fault)
	_, err = usercopy.RunAlgorithmFault("")
	require.EqualError(t, err, `algorithm exception type "" is not a type name`)
	_, err = usercopy.RunAlgorithmFault("Value Error")
	require.EqualError(t, err, `algorithm exception type "Value Error" is not a type name`)
	_, err = usercopy.RunAlgorithmFault("postgres://foreverbull:secret@db/foreverbull")
	require.Error(t, err)
	long := "E" + strings.Repeat("r", 63)
	_, err = usercopy.RunAlgorithmFault(long)
	require.NoError(t, err)
	_, err = usercopy.RunAlgorithmFault(long + "x")
	require.EqualError(t, err, `algorithm exception type "`+long+`x" is not a type name`)
	require.Equal(t,
		"The backtest run stopped because your algorithm raised an error, but foreverbull couldn't read the exception type, and no result was saved. "+
			"This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.RunAlgorithmTypeUnread())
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
	require.NotContains(t, fault, "postgres://")
	require.NotContains(t, fault, "boom")
	for _, sentence := range []string{
		usercopy.RunAlgorithmTypeUnread(),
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
