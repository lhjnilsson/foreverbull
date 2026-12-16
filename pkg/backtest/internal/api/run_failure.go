package api

import (
	"context"
	"errors"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/socket"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/service/worker"
	"google.golang.org/grpc/codes"
)

// classifyRunFailure is the code and sentence for a run that stopped before
// its end. Zipline's own FailedPrecondition sentence is returned as written.
// The cause is not copied into any other sentence. executionID is the
// execution this run already created, used when the stop is foreverbull's bug.
func classifyRunFailure(executionID string, err error) (codes.Code, string) {
	if engine, ok := engineStatus(err); ok && engine.Code() == codes.FailedPrecondition {
		return codes.FailedPrecondition, engine.Message()
	}
	if errors.Is(err, context.Canceled) || grpcCode(err) == codes.Canceled {
		return codes.Canceled, usercopy.RunCanceled()
	}
	if workerLost(err) {
		return codes.Unavailable, usercopy.RunWorkerLost()
	}
	if message, ok := marketDataDenied(err); ok {
		return codes.FailedPrecondition, message
	}
	// A missing algorithm is refused before a run. Reaching the bar loop
	// without functions is foreverbull's bug, the same report as an engine crash.
	if errors.Is(err, worker.ErrNoFunctions) || errors.Is(err, worker.ErrAlgorithmNotSet) {
		return codes.Internal, usercopy.RunEngineCrashed(executionID)
	}
	if algorithmFault(err) {
		var reported *worker.ReportedError
		if !errors.As(err, &reported) {
			return codes.Internal, usercopy.RunAlgorithmTypeUnread()
		}
		sentence, sentenceErr := usercopy.RunAlgorithmFault(reported.ExceptionType)
		if sentenceErr != nil {
			return codes.Internal, usercopy.RunAlgorithmTypeUnread()
		}
		return codes.FailedPrecondition, sentence
	}
	if engineCrashed(err) {
		return codes.Internal, usercopy.RunEngineCrashed(executionID)
	}
	if engineLost(err) {
		if errors.Is(err, context.DeadlineExceeded) || grpcCode(err) == codes.DeadlineExceeded {
			return codes.DeadlineExceeded, usercopy.RunEngineLost()
		}
		return codes.Unavailable, usercopy.RunEngineLost()
	}
	return codes.Internal, usercopy.RunFailureUnclassified()
}

func grpcCode(err error) codes.Code {
	engine, ok := engineStatus(err)
	if !ok {
		return codes.OK
	}
	return engine.Code()
}

// workerLost is a socket the worker stopped answering on. The wrap is only
// used for that socket, in pool.Process.
func workerLost(err error) bool {
	return errors.Is(err, socket.ErrClosed) ||
		errors.Is(err, socket.ErrReadTimeout) ||
		errors.Is(err, socket.ErrSendTimeout) ||
		strings.Contains(err.Error(), "error processing request:")
}

// marketDataDenied is the worker's install-bug sentence. The worker builds
// it without the SQL, so it can be shown as written.
func marketDataDenied(err error) (string, bool) {
	var reported *worker.ReportedError
	if !errors.As(err, &reported) {
		return "", false
	}
	message := reported.Error()
	if strings.Contains(message, "the data service can't read market data") &&
		strings.Contains(message, "not in your strategy") {
		return message, true
	}
	return "", false
}

// algorithmFault is the worker's report that the user's function raised or
// returned an error. The text is not shown: it is repr(exc) and can quote a
// database URL. A missing algorithm is not this case.
func algorithmFault(err error) bool {
	var reported *worker.ReportedError
	return errors.As(err, &reported)
}

// engineCrashed is the engine handler raising. grpc-python reports that as
// Unknown, "Exception calling application: …". A transport failure uses a
// different code or text and is engineLost.
func engineCrashed(err error) bool {
	engine, ok := engineStatus(err)
	if !ok || engine.Code() != codes.Unknown {
		return false
	}
	return !transportLost(engine.Message())
}

// engineLost is the connection to the engine dying, or the call running out
// of time. The engine's own text can name addresses, so it is not shown.
func engineLost(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	engine, ok := engineStatus(err)
	if !ok {
		return false
	}
	switch engine.Code() {
	case codes.Unavailable, codes.DeadlineExceeded:
		return true
	case codes.Internal, codes.Unknown:
		return transportLost(engine.Message())
	case codes.OK, codes.Canceled, codes.InvalidArgument, codes.NotFound,
		codes.AlreadyExists, codes.PermissionDenied, codes.ResourceExhausted,
		codes.FailedPrecondition, codes.Aborted, codes.OutOfRange,
		codes.Unimplemented, codes.DataLoss, codes.Unauthenticated:
		return false
	default:
		return false
	}
}

func transportLost(message string) bool {
	lower := strings.ToLower(message)
	for _, needle := range []string{
		"connection refused",
		"connection reset",
		"broken pipe",
		"transport is closing",
		"error reading from server",
		"rst_stream",
		" eof",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return strings.Contains(message, "EOF")
}
