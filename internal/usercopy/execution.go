package usercopy

import (
	"fmt"
	"strings"
)

// ExecutionReadFailed is the sentence for an execution that couldn't be
// read, when it isn't known to be missing.
func ExecutionReadFailed(executionID, command string) string {
	return fmt.Sprintf("Couldn't read execution %s. %s", executionID, RetryStep(command))
}

// ExecutionIDInvalid is the sentence when an execution id cannot be a result key.
// The id itself is left out: a rejected value can be a path or a URL.
func ExecutionIDInvalid() string {
	return "The execution id is not valid."
}

// ExecutionResultMissing is the sentence when the execution exists and its
// stored result does not.
func ExecutionResultMissing() string {
	return "This execution has no stored result."
}

// ExecutionResultTooLarge is the sentence when the stored result is above the
// byte cap. The cap stays off the sentence.
func ExecutionResultTooLarge() string {
	return "The stored result for this execution is too large to return."
}

// ExecutionClientLost is the sentence when the connection that started the
// run closed, or a keepalive closed a vanished client, before it finished.
func ExecutionClientLost() string {
	return "The run stopped because the connection that started it closed before it finished, and no result was saved."
}

// ExecutionInterrupted is the sentence when a restart finds a run that was
// still going and had no stored result.
func ExecutionInterrupted() string {
	return "foreverbull restarted before this run finished, so it's marked aborted and no result was saved."
}

// ExecutionStatusBackfill is the sentence for a row saved before runs kept
// a status, when that row has no stored result.
func ExecutionStatusBackfill() string {
	return "This run was saved before runs kept a status, and it has no stored result."
}

// ExecutionNoticesNotSaved is the sentence when a finished run's notices
// could not be stored. The run is marked failed.
func ExecutionNoticesNotSaved() string {
	return "The backtest finished, but its notices couldn't be saved, so the run is marked failed. Run the same command again."
}

// ExecutionCreateFailed is the sentence when the execution row cannot be
// stored. The database error stays in the log.
func ExecutionCreateFailed(backtest string) string {
	return fmt.Sprintf("Couldn't create the execution for backtest '%s'. %s", strings.TrimSpace(backtest), RetryStep(executionRunCommand(backtest)))
}

// ExecutionWorkersNotStarted is the sentence when the worker pool cannot be
// created after the execution row exists.
func ExecutionWorkersNotStarted(backtest string) string {
	return fmt.Sprintf("Couldn't prepare the workers for backtest '%s', so the run wasn't started. %s", strings.TrimSpace(backtest), RetryStep(executionRunCommand(backtest)))
}

func executionRunCommand(backtest string) string {
	name := strings.TrimSpace(backtest)
	if name == "" {
		return "fbull backtest run"
	}
	return "fbull backtest run " + name
}

// ExecutionResultNotStored is the sentence when a finished run's result
// could not be saved and the cause is not already a user sentence.
func ExecutionResultNotStored() string {
	return "The backtest finished, but its result couldn't be saved. This is a bug in foreverbull. " + ReportIt
}

// ResultUnreadable is the sentence when the engine finished a run and could
// not hand over the result. The engine's text can name an internal check,
// so it stays in the log.
func ResultUnreadable() string {
	return "The backtest finished, but foreverbull couldn't read its result. " +
		"This is a problem in foreverbull, not in your algo. " + ReportIt
}

// ExecutionAlreadyFinished is the refusal to run an execution again after
// it has finished. status is completed, failed, or aborted. The stored
// status and its reason are left as they are.
func ExecutionAlreadyFinished(executionID, status string) string {
	return fmt.Sprintf("Execution %s already finished as %s, so it wasn't run again. Start a new run instead.",
		strings.TrimSpace(executionID), status)
}
