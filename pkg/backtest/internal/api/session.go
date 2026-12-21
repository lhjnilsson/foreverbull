package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	fbgrpc "github.com/lhjnilsson/foreverbull/internal/grpc"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/engine"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
	financebars "github.com/lhjnilsson/foreverbull/pkg/finance/bars"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/worker"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
)

// SessionKeepaliveTime is how long a session server waits without client
// activity before it pings. SessionKeepaliveTimeout is how long it then
// waits for the ping. Together they close a vanished client in about a
// minute, instead of the session idle limit of 30 minutes.
const (
	SessionKeepaliveTime    = 50 * time.Second
	SessionKeepaliveTimeout = 10 * time.Second
)

// executionStatusTimeout bounds the write that records how a run stopped.
const executionStatusTimeout = 10 * time.Second

type grpcSessionServer struct {
	servicePb.UnimplementedSessionServicerServer

	session *backtest.Session

	db              postgres.Query
	backtestSession engine.EngineSession
	wp              worker.Pool

	activity     chan bool
	activityOnce sync.Once
}

const (
	ActivityBufferSize = 5
)

func NewGRPCSessionServer(session *backtest.Session, database postgres.Query,
	ziplineEngine engine.Engine,
) (*grpc.Server, <-chan bool, error) {
	server := &grpcSessionServer{
		session: session,
		db:      database,
	}
	grpcServer := grpc.NewServer(sessionServerOptions(server)...)

	backtestSession, err := ziplineEngine.NewSession(context.Background(), session)
	if err != nil {
		log.Error().Err(err).Msg("fail to create zipline session")
		return nil, nil, fmt.Errorf("error creating session: %w", err)
	}

	activity := make(chan bool, ActivityBufferSize)
	server.backtestSession = backtestSession
	server.activity = activity
	servicePb.RegisterSessionServicerServer(grpcServer, server)

	return grpcServer, activity, nil
}

// NewSecuredGRPCSessionServer requires x-foreverbull-session on every call.
// The secret is the value minted for this session. It is not the user bearer.
func NewSecuredGRPCSessionServer(session *backtest.Session, database postgres.Query,
	ziplineEngine engine.Engine, secret string,
) (*grpc.Server, <-chan bool, error) {
	if secret == "" {
		return nil, nil, fmt.Errorf("%s is missing", auth.SessionMetadata())
	}
	server := &grpcSessionServer{
		session: session,
		db:      database,
	}
	grpcServer := grpc.NewServer(sessionServerOptions(server, auth.SessionInterceptors(secret)...)...)

	backtestSession, err := ziplineEngine.NewSession(context.Background(), session)
	if err != nil {
		log.Error().Err(err).Msg("fail to create zipline session")
		return nil, nil, fmt.Errorf("error creating session: %w", err)
	}

	activity := make(chan bool, ActivityBufferSize)
	server.backtestSession = backtestSession
	server.activity = activity
	servicePb.RegisterSessionServicerServer(grpcServer, server)
	return grpcServer, activity, nil
}

func sessionServerOptions(server *grpcSessionServer, extra ...grpc.ServerOption) []grpc.ServerOption {
	opts := []grpc.ServerOption{
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    SessionKeepaliveTime,
			Timeout: SessionKeepaliveTimeout,
		}),
		grpc.StatsHandler(sessionStats{onEnd: server.clientGone}),
	}
	return append(opts, extra...)
}

type sessionStats struct {
	onEnd func()
}

func (sessionStats) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

func (sessionStats) HandleRPC(context.Context, stats.RPCStats) {}

func (sessionStats) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

func (s sessionStats) HandleConn(_ context.Context, st stats.ConnStats) {
	if _, ok := st.(*stats.ConnEnd); ok && s.onEnd != nil {
		s.onEnd()
	}
}

func (s *grpcSessionServer) endSession() {
	if s == nil || s.activity == nil {
		return
	}
	s.activityOnce.Do(func() {
		close(s.activity)
	})
}

// clientGone marks this session's running executions aborted. The client
// connection has already ended, so the error is logged: there is no caller
// to return it to. A row left running is finished by the restart sweep.
func (s *grpcSessionServer) clientGone() {
	if s == nil {
		return
	}
	if s.db == nil || s.session == nil {
		s.endSession()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), executionStatusTimeout)
	defer cancel()
	err := (&repository.Execution{Conn: s.db}).AbortRunningInSession(ctx, s.session.GetId(), usercopy.ExecutionClientLost())
	if err != nil {
		log.Error().Err(err).Str("session", s.session.GetId()).Msg("running executions were not marked aborted")
	}
	s.endSession()
}

// storedBacktest loads the row the session was opened on. Auth-on sessions
// store the backtest id. Auth-off sessions store the name.
func (s *grpcSessionServer) storedBacktest(ctx context.Context) (*backtest.Backtest, error) {
	backtests := repository.Backtest{Conn: s.db}
	if !environment.GetAuthEnabled() {
		return backtests.Get(ctx, s.session.GetBacktest())
	}
	sessions := repository.Session{Conn: s.db}
	id, err := sessions.BacktestID(ctx, s.session.GetId())
	if err != nil {
		return nil, err
	}
	return backtests.GetByID(ctx, id)
}

func backtestLoadStatus(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return status.Error(codes.NotFound, "backtest not found")
	}
	return status.Error(codes.Internal, "could not load the backtest")
}

func (s *grpcSessionServer) pingActivity() {
	select {
	case s.activity <- true:
	default:
	}
}

func (s *grpcSessionServer) CreateExecution(ctx context.Context, req *servicePb.CreateExecutionRequest) (*servicePb.CreateExecutionResponse, error) {
	log.Debug().Msg("create execution")
	s.pingActivity()

	if environment.GetAuthEnabled() && req.GetSession() != s.session.GetId() {
		return nil, status.Error(codes.NotFound, "not found")
	}
	stored, err := s.storedBacktest(ctx)
	if err != nil {
		log.Error().Err(err).Str("session", s.session.GetId()).Msg("error getting backtest")
		return nil, backtestLoadStatus(err)
	}
	startDate, endDate, err := resolveRunDates(stored, req.GetStartDate(), req.GetEndDate())
	if err != nil {
		log.Info().Err(err).Str("backtest", s.session.GetBacktest()).Msg("execution dates rejected")
		return nil, err
	}
	if err := s.refuseRunMarkets(ctx, stored); err != nil {
		log.Info().Err(err).Str("backtest", stored.GetName()).Msg("execution refused")
		return nil, err
	}

	executions := repository.Execution{Conn: s.db}
	e := backtest.Execution{
		Session:   s.session.Id,
		StartDate: startDate,
		EndDate:   endDate,
	}

	execution, err := executions.Create(ctx, &e, executionFunctionsFromAlgorithm(req.GetAlgorithm()))
	if err != nil {
		var notReady *repository.NotReadyError
		if errors.As(err, &notReady) {
			log.Error().Err(err).Str("step", notReady.Step).Msg("execution refused until startup finishes")
			return nil, fbgrpc.UserSentence(codes.FailedPrecondition, notReady.Error())
		}
		var missing *repository.NoRecordError
		if errors.As(err, &missing) && len(missing.Symbols) > 0 {
			return nil, fbgrpc.UserSentence(codes.FailedPrecondition, usercopy.NoSecurityRecord(missing.Backtest, missing.Symbols))
		}
		if errors.As(err, &missing) {
			return nil, fbgrpc.UserSentence(codes.FailedPrecondition, usercopy.RunManifestFailed(stored.GetName()))
		}
		if market, ok := finance.SuffixMarket(err); ok {
			log.Info().Err(err).Str("backtest", stored.GetName()).Str("symbol", market.Symbol).
				Msg("execution refused: the pinned listing is outside the US")
			return nil, fbgrpc.UserSentence(codes.FailedPrecondition, usercopy.GlobalMarketsRun(stored.GetName(), []usercopy.MarketSymbol{market}, nil))
		}
		log.Error().Err(err).Str("session", s.session.GetId()).Str("backtest", stored.GetName()).Msg("error creating execution")
		return nil, status.Error(codes.Internal, usercopy.ExecutionCreateFailed(stored.GetName()))
	}

	var poolOpts []worker.Option
	if s.db != nil {
		poolOpts = append(poolOpts, worker.WithBars(financebars.New(s.db), stored.GetProvider()))
	}
	s.wp, err = worker.NewPool(ctx, req.GetAlgorithm(), poolOpts...)
	if err != nil {
		log.Error().Err(err).Str("execution_id", execution.GetId()).Str("backtest", stored.GetName()).Msg("error creating worker pool")
		sentence := usercopy.ExecutionWorkersNotStarted(stored.GetName())
		return nil, s.writeExecutionStatus(execution.GetId(), true, sentence, fbgrpc.UserSentence(codes.Internal, sentence))
	}

	configuration := s.wp.Configure()
	log.Debug().Str("execution_id", execution.GetId()).Msg("execution created")

	return &servicePb.CreateExecutionResponse{
		Execution:     execution,
		Configuration: configuration,
	}, nil
}

func (s *grpcSessionServer) RunExecution(req *servicePb.RunExecutionRequest, stream servicePb.SessionServicer_RunExecutionServer) error {
	log.Debug().Any("request", req).Msg("run execution")
	s.pingActivity()
	ctx := stream.Context()

	execution, err := s.executionForListener(ctx, req.ExecutionId)
	if err != nil {
		log.Error().Err(err).Str("execution_id", req.ExecutionId).Msg("error getting execution")
		return err
	}
	// A finished row keeps the status it already has. The work is not started.
	if err := executionAlreadyFinished(execution); err != nil {
		log.Info().Str("execution_id", execution.GetId()).Str("status", execution.GetStatus().String()).Msg("execution already finished")
		return err
	}
	stored, err := s.storedBacktest(ctx)
	if err != nil {
		log.Error().Err(err).Str("session", s.session.GetId()).Msg("error getting backtest")
		return s.failBeforeRun(execution.GetId(), backtestLoadStatus(err))
	}
	if err := s.refuseRunMarkets(ctx, stored); err != nil {
		log.Info().Err(err).Str("backtest", stored.GetName()).Msg("execution refused")
		return s.failBeforeRun(execution.GetId(), err)
	}

	periods, err := s.backtestSession.RunBacktest(ctx, execution, s.wp)
	if err != nil {
		log.Error().Err(err).Msg("error running backtest")
		// Zipline's own FailedPrecondition sentence is passed on as written.
		return s.recordExecutionStop(execution.GetId(), err)
	}

	for period := range periods {
		err := stream.Send(period)
		if err != nil {
			return s.recordStreamClosed(execution.GetId(), stream.Context(), err)
		}
	}
	if failure, ok := s.backtestSession.(interface{ RunFailure() error }); ok {
		if err := failure.RunFailure(); err != nil {
			return s.recordExecutionStop(execution.GetId(), err)
		}
	}
	if noticed, ok := s.backtestSession.(interface{ RunNotices() []string }); ok {
		// Stored before the stream ends, so the summary the client reads
		// next names the members the run left out.
		executions := repository.Execution{Conn: s.db}
		if err := executions.SetNotices(ctx, execution.GetId(), noticed.RunNotices()); err != nil {
			log.Error().Err(err).Str("execution_id", execution.GetId()).Msg("error storing run notices")
			sentence := usercopy.ExecutionNoticesNotSaved()
			return s.writeExecutionStatus(execution.GetId(), true, sentence, fbgrpc.UserSentence(codes.Internal, sentence))
		}
	}
	return nil
}

func (s *grpcSessionServer) StoreResult(ctx context.Context, req *servicePb.StoreExecutionResultRequest) (*servicePb.StoreExecutionResultResponse, error) {
	log.Debug().Any("request", req).Msg("store result")
	if _, err := s.executionForListener(ctx, req.ExecutionId); err != nil {
		return nil, err
	}
	rsp, err := s.backtestSession.GetResult(ctx, req.ExecutionId)
	if err != nil {
		return nil, s.recordStoreStop(req.ExecutionId, getResultError(log.Logger, req.ExecutionId, err))
	}
	executions := repository.Execution{Conn: s.db}
	provider, err := executions.GetProvider(ctx, req.ExecutionId)
	if err != nil {
		return nil, s.recordStoreStop(req.ExecutionId, fmt.Errorf("error getting execution provider: %w", err))
	}
	basis, err := returnBasis(provider)
	if err != nil {
		return nil, s.recordStoreStop(req.ExecutionId, fmt.Errorf("error storing result: %w", err))
	}
	err = executions.StoreResult(ctx, req.ExecutionId, basis, rsp.GetForeignDividendsGross(), rsp.Periods)
	if err != nil {
		return nil, s.recordStoreStop(req.ExecutionId, err)
	}
	return &servicePb.StoreExecutionResultResponse{}, nil
}

func (s *grpcSessionServer) recordExecutionStop(executionID string, err error) error {
	clientErr := runFailureError(log.Logger, executionID, err)
	st, ok := status.FromError(clientErr)
	if !ok {
		sentence := usercopy.RunFailureUnclassified()
		return s.writeExecutionStatus(executionID, true, sentence, fbgrpc.UserSentence(codes.Internal, sentence))
	}
	if st.Code() == codes.Canceled {
		return s.writeExecutionStatus(executionID, false, st.Message(), clientErr)
	}
	return s.writeExecutionStatus(executionID, true, st.Message(), clientErr)
}

func (s *grpcSessionServer) recordStreamClosed(executionID string, streamCtx context.Context, err error) error {
	log.Error().Err(err).Str("execution_id", executionID).Msg("execution stream closed")
	if errors.Is(streamCtx.Err(), context.Canceled) || errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled {
		return s.writeExecutionStatus(executionID, false, usercopy.RunCanceled(), fbgrpc.UserSentence(codes.Canceled, usercopy.RunCanceled()))
	}
	if status.Code(err) == codes.Unavailable || transportLost(err.Error()) {
		return s.writeExecutionStatus(executionID, false, usercopy.ExecutionClientLost(), fbgrpc.UserSentence(codes.Canceled, usercopy.ExecutionClientLost()))
	}
	return s.recordExecutionStop(executionID, err)
}

func (s *grpcSessionServer) recordStoreStop(executionID string, err error) error {
	log.Error().Err(err).Str("execution_id", executionID).Msg("execution result was not stored")
	abort, sentence, clientErr := storeStopOutcome(err)
	return s.writeExecutionStatus(executionID, !abort, sentence, clientErr)
}

// storeStopOutcome is the stored reason and the error the client sees.
// Canceled and FailedPrecondition are the user sentences. Every other
// status, including one whose text names a database error, is the fixed
// sentence.
func storeStopOutcome(err error) (abort bool, sentence string, clientErr error) {
	if errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled {
		sentence = usercopy.RunCanceled()
		return true, sentence, fbgrpc.UserSentence(codes.Canceled, sentence)
	}
	if message, tagged := fbgrpc.UserSentenceMessage(err); tagged && status.Code(err) == codes.FailedPrecondition {
		return false, message, fbgrpc.UserSentence(codes.FailedPrecondition, message)
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.FailedPrecondition && strings.TrimSpace(st.Message()) != "" {
		// An unmarked FailedPrecondition can be a raw cause. It is not marked.
		return false, st.Message(), status.Error(codes.FailedPrecondition, st.Message())
	}
	sentence = usercopy.ExecutionResultNotStored()
	return false, sentence, fbgrpc.UserSentence(codes.Internal, sentence)
}

// failBeforeRun marks a running execution failed with the sentence the
// client is about to see. The write has its own deadline, so a canceled
// caller does not drop the reason.
func (s *grpcSessionServer) failBeforeRun(executionID string, clientErr error) error {
	return s.writeExecutionStatus(executionID, true, clientStatusSentence(clientErr), clientErr)
}

// clientStatusSentence is the text stored on the row. A status message is
// already the sentence. Anything else can quote a database URL, so the
// stored reason is the fixed sentence and the cause stays in the log.
func clientStatusSentence(err error) string {
	st, ok := status.FromError(err)
	if !ok {
		return usercopy.RunFailureUnclassified()
	}
	message := strings.TrimSpace(st.Message())
	if message == "" {
		return usercopy.RunFailureUnclassified()
	}
	return message
}

// executionAlreadyFinished refuses a second run of an execution that has
// a terminal status. The row is not written.
func executionAlreadyFinished(execution *backtest.Execution) error {
	word, finished := finishedExecutionWord(execution.GetStatus())
	if !finished {
		return nil
	}
	return fbgrpc.UserSentence(codes.FailedPrecondition, usercopy.ExecutionAlreadyFinished(execution.GetId(), word))
}

func finishedExecutionWord(status backtest.ExecutionStatus) (string, bool) {
	switch status {
	case backtest.ExecutionStatus_EXECUTION_STATUS_RUNNING,
		backtest.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED:
		return "", false
	case backtest.ExecutionStatus_EXECUTION_STATUS_COMPLETED:
		return "completed", true
	case backtest.ExecutionStatus_EXECUTION_STATUS_FAILED:
		return "failed", true
	case backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED:
		return "aborted", true
	}
	return "", false
}

func (s *grpcSessionServer) writeExecutionStatus(executionID string, failed bool, reason string, clientErr error) error {
	ctx, cancel := context.WithTimeout(context.Background(), executionStatusTimeout)
	defer cancel()
	executions := repository.Execution{Conn: s.db}
	var err error
	if failed {
		_, err = executions.FailIfRunning(ctx, executionID, reason)
	} else {
		_, err = executions.AbortIfRunning(ctx, executionID, reason)
	}
	if err != nil {
		// The restart sweep marks a row left running. The client still
		// hears the run's own error.
		log.Error().Err(err).Str("execution_id", executionID).Msg("execution status was not saved")
	}
	return clientErr
}

// runFailureError is what fbull is told when the run stopped before its end.
// Zipline names a stop it knows the reason for, such as a dividend it didn't
// pay, with FailedPrecondition and the user's whole sentence. That fails the
// same way on every run, so it is passed on as written. Any other stop is
// classified. The sentence does not include the cause: the cause can quote a
// database URL or a stack, and it stays in the log.
func runFailureError(logger zerolog.Logger, executionID string, err error) error {
	event := logger.Error().Err(err).Str("execution_id", executionID)
	var reported *worker.ReportedError
	if errors.As(err, &reported) {
		event = event.Str("exception_type", reported.ExceptionType)
	}
	event.Msg("backtest run failed")
	code, message := classifyRunFailure(executionID, err)
	// Zipline's FailedPrecondition is a fixed sentence only when the engine
	// marked it. The same code also carries a raw cause, which stays unmarked
	// so an experiment does not show it.
	if engine, ok := engineStatus(err); ok && engine.Code() == codes.FailedPrecondition {
		if _, tagged := fbgrpc.UserSentenceMessage(err); !tagged {
			return status.Error(code, message)
		}
	}
	return fbgrpc.UserSentence(code, message)
}

// engineStatus is the gRPC status the engine answered with, also when err
// wraps it.
func engineStatus(err error) (*status.Status, bool) {
	var engine interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &engine) {
		return nil, false
	}
	return engine.GRPCStatus(), true
}

// engineResultErrorTag starts the message of the engine's own failure to read
// a result. It matches ENGINE_RESULT_ERROR_TAG in client/zipline
// session_service.py.
const engineResultErrorTag = "engine result error: "

// getResultError is StoreResult's error when the engine's result couldn't be
// read. Only the engine's own failure is the fixed report sentence; a lost
// connection, a cancel or a deadline is returned as it was.
func getResultError(logger zerolog.Logger, executionID string, err error) error {
	var notReady *repository.NotReadyError
	if errors.As(err, &notReady) {
		logger.Error().Err(err).Str("step", notReady.Step).Str("execution_id", executionID).Msg("result is not ready")
		return fbgrpc.UserSentence(codes.FailedPrecondition, notReady.Error())
	}
	var unread *engine.ResultUnread
	if errors.As(err, &unread) {
		return resultUnreadableError(logger, executionID, err)
	}
	if engine, ok := engineStatus(err); ok && engine.Code() == codes.Internal &&
		strings.HasPrefix(engine.Message(), engineResultErrorTag) {
		return resultUnreadableError(logger, executionID, err)
	}
	return fmt.Errorf("error getting result: %w", err)
}

// resultUnreadableError logs why the result couldn't be read and returns the
// fixed sentence: the engine's text can name internal checks and values.
func resultUnreadableError(logger zerolog.Logger, executionID string, err error) error {
	logger.Error().Err(err).Str("execution_id", executionID).Msg("error getting result")
	return fbgrpc.UserSentence(codes.FailedPrecondition, usercopy.ResultUnreadable())
}

// returnBasis is what a run's return measures, by its price provider.
// yahoo and alpaca bars leave dividends out and the run books them as
// cash: a total return. stooq bars have dividends inside the prices and
// the run books none: an adjusted-close return.
func returnBasis(provider string) (backtest.ReturnBasis, error) {
	switch provider {
	case "yahoo", "alpaca":
		return backtest.ReturnBasis_RETURN_BASIS_TOTAL, nil
	case "stooq":
		return backtest.ReturnBasis_RETURN_BASIS_ADJUSTED_CLOSE, nil
	default:
		return backtest.ReturnBasis_RETURN_BASIS_UNSPECIFIED, fmt.Errorf("execution has no known price provider (%q)", provider)
	}
}

func (s *grpcSessionServer) executionForListener(ctx context.Context, executionID string) (*backtest.Execution, error) {
	executions := repository.Execution{Conn: s.db}
	execution, err := executions.Get(ctx, executionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if !environment.GetAuthEnabled() {
				return nil, fmt.Errorf("error getting execution: %w", err)
			}
			return nil, status.Error(codes.NotFound, "not found")
		}
		// A failed read is not "not found". The client gets a sentence, so
		// the cause is logged here.
		log.Error().Err(err).Str("execution_id", executionID).Msg("error reading execution")
		return nil, status.Error(codes.Internal, usercopy.ExecutionReadFailed(executionID, "fbull backtest run "+s.session.GetBacktest()))
	}
	if environment.GetAuthEnabled() && execution.GetSession() != s.session.GetId() {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return execution, nil
}

func (s *grpcSessionServer) StopServer(_ context.Context, _ *servicePb.StopServerRequest) (*servicePb.StopServerResponse, error) {
	log.Debug().Msg("stop server")
	var closeErr error
	if s.wp != nil {
		closeErr = s.wp.Close()
	}
	// The session server stops either way; a pool that didn't close is
	// still the caller's failure.
	s.endSession()
	if closeErr != nil {
		// The socket error names local addresses, so it goes to the log.
		log.Error().Err(closeErr).Str("session", s.session.GetId()).Msg("error closing worker pool")
		return nil, status.Error(codes.Internal, usercopy.BacktestStopFailed(s.session.GetBacktest()))
	}
	return &servicePb.StopServerResponse{}, nil
}
