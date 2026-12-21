package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	fbgrpc "github.com/lhjnilsson/foreverbull/internal/grpc"
	"github.com/lhjnilsson/foreverbull/internal/socket"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/engine"
	"github.com/lhjnilsson/foreverbull/pkg/service/worker"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A session run whose services couldn't reach each other, or whose backtest
// has no ingestion, is named for the user. Any other failure stays internal.
func TestSessionRunError(t *testing.T) {
	err := sessionRunError("spy", fmt.Errorf("wait: %w", stream.ErrServicesUnreachable))
	st, ok := status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.Unavailable, st.Code())
	require.Equal(t, "Couldn't run backtest 'spy': foreverbull's services couldn't reach each other. "+
		"Run `fbenv status` to check that the environment is running, then run `fbull backtest run spy` again.", st.Message())

	err = sessionRunError("spy", fmt.Errorf("wait: %w", stream.ErrStateNotRecorded))
	st, ok = status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.ResourceExhausted, st.Code())
	require.Equal(t, "Couldn't start the session for backtest 'spy': foreverbull's task queue is full, so it couldn't record the task's progress. "+
		"Old tasks leave the queue after 24 hours, so run `fbull backtest run spy` again once they have. "+
		"Restarting fbenv won't clear the queue.", st.Message())

	err = sessionRunError("spy", fmt.Errorf("wait: %w", stream.ErrTaskFinishedNotSaved))
	st, ok = status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.Internal, st.Code())
	require.Equal(t, "foreverbull couldn't record the task as finished. Run it again. If it repeats, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", st.Message())

	err = sessionRunError("spy", fmt.Errorf("wait: %w", stream.ErrTaskEndNotConfirmed))
	st, ok = status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.Internal, st.Code())
	require.Equal(t, "foreverbull couldn't confirm whether the task finished. Don't assume it completed. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", st.Message())
	require.NotContains(t, st.Message(), "Run it again")

	err = sessionRunError("spy", errors.New("no ingestions found"))
	require.EqualError(t, err, "error publishing session run command: no ingestions found")

	err = sessionRunError("spy", errors.New(usercopy.BacktestIngestionMissing("spy")))
	st, ok = status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Equal(t, usercopy.BacktestIngestionMissing("spy"), st.Message())
}

// An engine error while reading the result reaches fbull only as the fixed
// sentence, never as the engine's own text.
func TestResultUnreadableErrorHidesTheEngineText(t *testing.T) {
	err := resultUnreadableError(log.Logger, "e-1", status.Error(codes.Unknown,
		"error getting result: Exception calling application: a reported metric has no value"))
	st, ok := status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Equal(t, "The backtest finished, but foreverbull couldn't read its result. "+
		"This is a problem in foreverbull, not in your algo. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", st.Message())
	require.Equal(t, usercopy.ResultUnreadable(), st.Message())
	message, tagged := fbgrpc.UserSentenceMessage(err)
	require.True(t, tagged)
	require.Equal(t, usercopy.ResultUnreadable(), message)
	require.NotContains(t, st.Message(), "metric")
}

func TestGetResultMapsAMissingManifestToTheReportSentence(t *testing.T) {
	logger, logs := captureRunLog()
	raw := errors.New("POSTGRES_URL is not set")
	err := getResultError(logger, "exec-1", &engine.ResultUnread{Err: fmt.Errorf("execution exec-1: the manifest could not be read: %w", raw)})
	st, ok := status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Equal(t, usercopy.ResultUnreadable(), st.Message())
	_, tagged := fbgrpc.UserSentenceMessage(err)
	require.True(t, tagged)
	require.NotContains(t, st.Message(), "POSTGRES_URL")
	require.Contains(t, logs.String(), "POSTGRES_URL is not set")

	err = getResultError(logger, "exec-1", status.Error(codes.Internal,
		engineResultErrorTag+"execution exec-1: the result request has no manifest, so the result was not stored"))
	st, ok = status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Equal(t, usercopy.ResultUnreadable(), st.Message())
	_, tagged = fbgrpc.UserSentenceMessage(err)
	require.True(t, tagged)
	require.NotContains(t, st.Message(), "no manifest")
	require.Contains(t, logs.String(), "no manifest")
}

// A stop Zipline names is passed on as written. Every other stop is classified,
// and the sentence does not carry the cause. The cause stays in the log.
func TestRunFailureErrorClassifiesTheStop(t *testing.T) {
	logger, logs := captureRunLog()
	secret := "postgres://foreverbull:secret-token@postgres:5432/foreverbull"
	unpaid := "The backtest run stopped: foreverbull didn't pay a dividend on its ex-date. " +
		"This is a problem in foreverbull, not in your algo. " +
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
	denied := "Couldn't run backtest: the data service can't read market data. " +
		"This is a bug in the Foreverbull install, not in your strategy."
	stack := "Exception calling application: Traceback (most recent call last):\n  File \"engine.py\", line 1, in run\n" + secret

	cases := []struct {
		name    string
		err     error
		code    codes.Code
		message string
		logged  string
	}{
		{
			name:    "zipline sentence",
			err:     fmt.Errorf("get current period: %w", status.Error(codes.FailedPrecondition, unpaid)),
			code:    codes.FailedPrecondition,
			message: unpaid,
			logged:  "didn't pay a dividend",
		},
		{
			name:    "tagged zipline sentence",
			err:     fmt.Errorf("get current period: %w", fbgrpc.UserSentence(codes.FailedPrecondition, unpaid)),
			code:    codes.FailedPrecondition,
			message: unpaid,
			logged:  "didn't pay a dividend",
		},
		{
			name:    "worker raised",
			err:     &worker.ReportedError{Message: "ValueError('boom')", ExceptionType: "ValueError"},
			code:    codes.FailedPrecondition,
			message: "The backtest run stopped because your algorithm raised ValueError, and no result was saved. Running it again will fail the same way. Fix the algorithm, then run the same command again.",
			logged:  "ValueError('boom')",
		},
		{
			name:    "worker raised with a database url",
			err:     &worker.ReportedError{Message: "OperationalError('" + secret + "')", ExceptionType: "OperationalError"},
			code:    codes.FailedPrecondition,
			message: "The backtest run stopped because your algorithm raised OperationalError, and no result was saved. Running it again will fail the same way. Fix the algorithm, then run the same command again.",
			logged:  "secret-token",
		},
		{
			name:    "worker raised without a type",
			err:     &worker.ReportedError{Message: "ValueError('boom')"},
			code:    codes.Internal,
			message: "The backtest run stopped because your algorithm raised an error, but foreverbull couldn't read the exception type, and no result was saved. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "ValueError('boom')",
		},
		{
			name:    "worker raised with a type that is not a class name",
			err:     &worker.ReportedError{Message: "boom", ExceptionType: "not a type"},
			code:    codes.Internal,
			message: "The backtest run stopped because your algorithm raised an error, but foreverbull couldn't read the exception type, and no result was saved. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "boom",
		},
		{
			name:    "no functions",
			err:     fmt.Errorf("error getting ordered functions: %w", worker.ErrNoFunctions),
			code:    codes.Internal,
			message: "Execution e-1 stopped because the backtest engine hit an unexpected error, and no result was saved. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "no functions in algorithm",
		},
		{
			name:    "algorithm not set",
			err:     worker.ErrAlgorithmNotSet,
			code:    codes.Internal,
			message: "Execution e-1 stopped because the backtest engine hit an unexpected error, and no result was saved. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "algorithm not set",
		},
		{
			name:    "market data denied",
			err:     &worker.ReportedError{Message: denied},
			code:    codes.FailedPrecondition,
			message: denied,
			logged:  "not in your strategy",
		},
		{
			name:    "worker socket closed",
			err:     fmt.Errorf("error processing request: %w", socket.ErrClosed),
			code:    codes.Unavailable,
			message: "The backtest run stopped because your algorithm's service stopped answering partway through, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again.",
			logged:  "socket closed",
		},
		{
			name:    "worker read timed out",
			err:     fmt.Errorf("error processing request: %w", socket.ErrReadTimeout),
			code:    codes.Unavailable,
			message: "The backtest run stopped because your algorithm's service stopped answering partway through, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again.",
			logged:  "read timeout",
		},
		{
			name:    "worker socket error",
			err:     fmt.Errorf("error processing request: socket error: %w", errors.New("connection reset by peer")),
			code:    codes.Unavailable,
			message: "The backtest run stopped because your algorithm's service stopped answering partway through, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again.",
			logged:  "connection reset by peer",
		},
		{
			name:    "engine connection refused",
			err:     fmt.Errorf("get current period: %w", status.Error(codes.Unavailable, "connection refused")),
			code:    codes.Unavailable,
			message: "The backtest run stopped because foreverbull lost its connection to the backtest engine, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again.",
			logged:  "connection refused",
		},
		{
			name:    "engine stream reset",
			err:     status.Error(codes.Internal, "stream terminated by RST_STREAM with error code: INTERNAL_ERROR"),
			code:    codes.Unavailable,
			message: "The backtest run stopped because foreverbull lost its connection to the backtest engine, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again.",
			logged:  "RST_STREAM",
		},
		{
			name:    "engine deadline",
			err:     status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
			code:    codes.DeadlineExceeded,
			message: "The backtest run stopped because foreverbull lost its connection to the backtest engine, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again.",
			logged:  "context deadline exceeded",
		},
		{
			name:    "engine crashed",
			err:     status.Error(codes.Unknown, stack),
			code:    codes.Internal,
			message: "Execution e-1 stopped because the backtest engine hit an unexpected error, and no result was saved. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "Traceback",
		},
		{
			name:    "caller canceled",
			err:     context.Canceled,
			code:    codes.Canceled,
			message: "The backtest run was canceled before it finished, and no result was saved. Run the same command again to start a new run.",
			logged:  "context canceled",
		},
		{
			name:    "membership read",
			err:     fmt.Errorf("error listing universe members of spy: %s", secret),
			code:    codes.Internal,
			message: "The backtest run stopped because of an error inside foreverbull, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again. If it stops again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "secret-token",
		},
		{
			name:    "bars failed to load",
			err:     fmt.Errorf("load bars: %s", secret),
			code:    codes.Internal,
			message: "The backtest run stopped because of an error inside foreverbull, and no result was saved. Run `fbenv status` to check that the environment is running, then run the same command again. If it stops again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
			logged:  "secret-token",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			clientErr := runFailureError(logger, "e-1", tc.err)
			st, ok := status.FromError(clientErr)
			require.True(t, ok)
			require.Equal(t, tc.code, st.Code())
			require.Equal(t, tc.message, st.Message())
			_, tagged := fbgrpc.UserSentenceMessage(clientErr)
			// An engine FailedPrecondition is marked only when the engine
			// marked it. Every sentence this process writes is marked.
			if tc.name == "zipline sentence" {
				require.False(t, tagged)
			} else {
				require.True(t, tagged)
			}
			require.NotContains(t, st.Message(), "secret-token")
			require.NotContains(t, st.Message(), "postgres://")
			require.NotContains(t, st.Message(), "Traceback")
			require.NotContains(t, st.Message(), "ValueError('")
			require.NotContains(t, st.Message(), "boom")
			require.NotContains(t, st.Message(), "not a type")
			require.NotContains(t, st.Message(), "fbenv logs")
			require.Contains(t, logs.String(), "backtest run failed")
			// The log keeps the cause. JSON escapes quotes and newlines, so
			// the check is a fragment of that cause, not err.Error() whole.
			require.Contains(t, logs.String(), tc.logged)
		})
	}

	st, ok := status.FromError(runFailureError(logger, "", status.Error(codes.Unknown, "Exception calling application: boom")))
	require.True(t, ok)
	require.Equal(t, codes.Internal, st.Code())
	require.Equal(t, "The backtest run stopped because the backtest engine hit an unexpected error, and no result was saved. "+
		"This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", st.Message())
}

// captureRunLog writes into the buffer so the test can read the cause
// without replacing the process logger.
func captureRunLog() (zerolog.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	return zerolog.New(buf), buf
}

// Only the engine's own failure to read the result is the report sentence. A
// lost connection, a cancel or a deadline is returned as before.
func TestGetResultErrorTellsTheEngineFromTheConnection(t *testing.T) {
	engine := fmt.Errorf("error getting result: %w",
		status.Error(codes.Internal, "engine result error: a reported metric has no value"))
	st, ok := status.FromError(getResultError(log.Logger, "e-1", engine))
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Equal(t, usercopy.ResultUnreadable(), st.Message())
	_, tagged := fbgrpc.UserSentenceMessage(getResultError(log.Logger, "e-1", engine))
	require.True(t, tagged)

	for _, kept := range []error{
		status.Error(codes.Unavailable, "connection reset by peer"),
		status.Error(codes.Canceled, "context canceled"),
		status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
		status.Error(codes.Internal, "stream terminated by RST_STREAM with error code: INTERNAL_ERROR"),
		context.Canceled,
		context.DeadlineExceeded,
	} {
		err := getResultError(log.Logger, "e-1", kept)
		require.EqualError(t, err, "error getting result: "+kept.Error())
		require.ErrorIs(t, err, kept)
		require.Equal(t, status.Code(kept), status.Code(err))
	}
}

func TestStoreStopOutcomeKeepsUserSentencesAndHidesRawText(t *testing.T) {
	abort, sentence, clientErr := storeStopOutcome(status.Error(codes.Canceled, "context canceled"))
	require.True(t, abort)
	require.Equal(t, usercopy.RunCanceled(), sentence)
	require.Equal(t, codes.Canceled, status.Code(clientErr))
	require.Equal(t, usercopy.RunCanceled(), status.Convert(clientErr).Message())
	_, tagged := fbgrpc.UserSentenceMessage(clientErr)
	require.True(t, tagged)

	fault, err := usercopy.RunAlgorithmFault("ValueError")
	require.NoError(t, err)
	abort, sentence, clientErr = storeStopOutcome(status.Error(codes.FailedPrecondition, fault))
	require.False(t, abort)
	require.Equal(t, fault, sentence)
	require.Equal(t, codes.FailedPrecondition, status.Code(clientErr))
	require.Contains(t, status.Convert(clientErr).Message(), "raised ValueError")
	_, tagged = fbgrpc.UserSentenceMessage(clientErr)
	require.False(t, tagged)

	abort, sentence, clientErr = storeStopOutcome(fbgrpc.UserSentence(codes.FailedPrecondition, fault))
	require.False(t, abort)
	require.Equal(t, fault, sentence)
	message, tagged := fbgrpc.UserSentenceMessage(clientErr)
	require.True(t, tagged)
	require.Equal(t, fault, message)

	raw := status.Error(codes.Internal, "error storing result: postgres://foreverbull:secret@db/foreverbull")
	abort, sentence, clientErr = storeStopOutcome(raw)
	require.False(t, abort)
	require.Equal(t, usercopy.ExecutionResultNotStored(), sentence)
	require.Equal(t, codes.Internal, status.Code(clientErr))
	require.Equal(t, usercopy.ExecutionResultNotStored(), status.Convert(clientErr).Message())
	_, tagged = fbgrpc.UserSentenceMessage(clientErr)
	require.True(t, tagged)
	require.NotContains(t, clientErr.Error(), "postgres://")
	require.NotContains(t, clientErr.Error(), "secret")
}
