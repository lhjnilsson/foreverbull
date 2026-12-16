package usercopy

import (
	"fmt"
	"regexp"
	"strings"
)

// Sentences for a backtest run that stopped before its end. None of them
// includes the cause. The cause stays in the log, because it can quote a
// database URL or a stack.

// exceptionTypeName is a Python exception class name, at most 64 characters.
// The message and the function name stay out of the sentence: the message
// can quote a database URL.
var exceptionTypeName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// RunAlgorithmFault is a deterministic failure in the user's algorithm.
// exceptionType is the class name the worker reported, such as ValueError.
// A name that is not a class name, or is longer than 64 characters, is
// refused so it cannot be written into the sentence. The function name is
// not included.
func RunAlgorithmFault(exceptionType string) (string, error) {
	name := strings.TrimSpace(exceptionType)
	if !exceptionTypeName.MatchString(name) {
		return "", fmt.Errorf("algorithm exception type %q is not a type name", exceptionType)
	}
	return "The backtest run stopped because your algorithm raised " + name + ", and no result was saved. " +
		"Running it again will fail the same way. Fix the algorithm, then run the same command again.", nil
}

// RunAlgorithmTypeUnread is a strategy failure whose exception type was
// missing or not a class name. The type is not included.
func RunAlgorithmTypeUnread() string {
	return "The backtest run stopped because your algorithm raised an error, but foreverbull couldn't read the exception type, and no result was saved. " +
		"This is a bug in foreverbull. " + ReportIt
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
