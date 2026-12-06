package usercopy

import (
	"fmt"
	"strings"
)

// Sentences for a backtest run that stopped before its end. None of them
// includes the cause. The cause stays in the log, because it can quote a
// database URL or a stack.

// RunAlgorithmFault is a deterministic failure in the user's algorithm or
// in the service that runs it. The exception type and the function name
// are not included: the worker sends them only inside its own text.
func RunAlgorithmFault() string {
	return "The backtest run stopped because your algorithm raised or returned an error, and no result was saved. " +
		"Running it again will fail the same way. Fix the algorithm, then run the same command again."
}

// RunWorkerLost is a strategy worker that stopped, or a connection to it
// that was lost.
func RunWorkerLost() string {
	return "The backtest run stopped because your algorithm's service stopped answering partway through, and no result was saved. " +
		"Run `fbenv status` to check that the environment is running, then run the same command again."
}

// RunEngineLost is a lost connection to the backtest engine, including a
// call that ran out of time.
func RunEngineLost() string {
	return "The backtest run stopped because foreverbull lost its connection to the backtest engine, and no result was saved. " +
		"Run `fbenv status` to check that the environment is running, then run the same command again."
}

// RunEngineCrashed is the engine process failing a call, and a run that
// reached the bar loop with no functions. executionID is the execution
// this run already created. An empty id keeps the sentence about the
// backtest run.
func RunEngineCrashed(executionID string) string {
	const cause = "hit an unexpected error, and no result was saved. This is a bug in foreverbull. "
	id := strings.TrimSpace(executionID)
	if id == "" {
		return "The backtest run stopped because the backtest engine " + cause + ReportIt
	}
	return fmt.Sprintf("Execution %s stopped because the backtest engine %s%s", id, cause, ReportIt)
}

// RunCanceled is a run whose caller went away.
func RunCanceled() string {
	return "The backtest run was canceled before it finished, and no result was saved. " +
		"Run the same command again to start a new run."
}

// RunFailureUnclassified is a run that stopped for a reason that is not one
// of the named faults.
func RunFailureUnclassified() string {
	return "The backtest run stopped because of an error inside foreverbull, and no result was saved. " +
		"Run `fbenv status` to check that the environment is running, then run the same command again. " +
		"If it stops again, please report it at " + IssuesURL + " with this message."
}
