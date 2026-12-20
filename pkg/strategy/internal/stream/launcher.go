package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest"
	backtestStream "github.com/lhjnilsson/foreverbull/pkg/backtest/stream"
	common "github.com/lhjnilsson/foreverbull/pkg/pb"
	backtestpb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ErrBacktestMissing is returned when the named backtest does not exist.
// Callers should not ingest; point the user at `fbull backtest create`.
var ErrBacktestMissing = errors.New("backtest not found")

// SessionClient is the existing backtest SessionServicer (CreateExecution /
// RunExecution / StoreResult). Tests inject a mock.
type SessionClient interface {
	CreateExecution(ctx context.Context, req *servicePb.CreateExecutionRequest) (*servicePb.CreateExecutionResponse, error)
	RunExecution(ctx context.Context, executionID string) error
	StoreResult(ctx context.Context, executionID string) error
	Close(ctx context.Context) error
}

// SessionDialer opens a SessionClient for a session gRPC port.
type SessionDialer func(ctx context.Context, port int64) (SessionClient, error)

// SessionLauncher runs an experiment through CreateSession + session
// CreateExecution / RunExecution / StoreResult. It does not call Zipline
// directly.
type SessionLauncher struct {
	Store  backtest.Store
	Stream stream.Stream
	Dial   SessionDialer
	// Workers starts the strategy image for one run. Interview stops that
	// pod after storing the algorithm, so the run starts another one.
	// Unset means the caller connects workers itself.
	Workers container.Engine
}

var _ ExperimentLauncher = (*SessionLauncher)(nil)

func NewSessionLauncher(store backtest.Store, eventStream stream.Stream) *SessionLauncher {
	return &SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   DialSession,
	}
}

func (l *SessionLauncher) Run(ctx context.Context, in RunInput) (out *RunOutput, err error) {
	if l.Store == nil {
		return nil, fmt.Errorf("backtest store is not configured")
	}
	if l.Stream == nil {
		return nil, fmt.Errorf("stream is not configured")
	}
	dial := l.Dial
	if dial == nil {
		dial = DialSession
	}

	bt, err := l.loadBacktest(ctx, in)
	if err != nil {
		return nil, err
	}
	start, end := in.StartDate, in.EndDate
	if start == nil || end == nil {
		start, end, err = periodRange(bt)
		if err != nil {
			return nil, err
		}
	}

	session, secret, err := l.openSession(ctx, in)
	if err != nil {
		return nil, err
	}

	session, err = l.Store.GetSession(ctx, session.GetId())
	if err != nil {
		log.Error().Err(err).Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("get backtest session")
		return nil, errors.New(usercopy.ExperimentSessionNotRead(in.StrategyName, in.BacktestName))
	}
	// A session with no port never started listening. Experiments don't
	// load prices, so the next step is to create the backtest.
	if session.Port == nil || session.GetPort() == 0 {
		return nil, errors.New(usercopy.ExperimentSessionDidNotStart(in.StrategyName, in.BacktestName))
	}

	var client SessionClient
	if environment.GetAuthEnabled() {
		client, err = DialSessionSecret(ctx, session.GetPort(), secret)
	} else {
		client, err = dial(ctx, session.GetPort())
	}
	if err != nil {
		// No execution exists yet: create has not run.
		log.Error().Err(err).Str("experiment", in.ExperimentID).Msg("dial backtest session")
		return nil, errors.New(usercopy.ExperimentSessionDialFailed(in.StrategyName, in.BacktestName))
	}
	// Close stops the session server. When it fails after a run that
	// succeeded, the run fails with the server's sentence; after a run that
	// already failed, the run's own error stays and the close is logged.
	defer func() {
		closeErr := sessionCloseError(client.Close(ctx))
		switch {
		case closeErr == nil:
		case err == nil:
			err = closeErr
		default:
			log.Error().Err(closeErr).Str("experiment", in.ExperimentID).Msg("error stopping backtest session after a failed run")
		}
	}()

	created, err := client.CreateExecution(ctx, &servicePb.CreateExecutionRequest{
		Session:   session.Id,
		StartDate: start,
		EndDate:   end,
		Algorithm: in.Algorithm,
	})
	if err != nil {
		log.Error().Err(err).Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("create execution")
		return nil, executionCreateError(in.StrategyName, in.BacktestName, err)
	}
	if created.GetExecution() == nil || created.GetExecution().GetId() == "" {
		log.Error().Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("create execution returned an empty id")
		return nil, errors.New(usercopy.ExperimentExecutionNotCreated(in.StrategyName, in.BacktestName))
	}

	out = &RunOutput{
		SessionID:   session.Id,
		ExecutionID: created.GetExecution().GetId(),
	}

	stopWorker, attachErr := attachServiceWorker(ctx, l.Workers, serviceAttach{
		Image:        in.ServiceImage,
		Provider:     bt.GetProvider(),
		Strategy:     in.StrategyName,
		Backtest:     in.BacktestName,
		ExperimentID: in.ExperimentID,
		ExecutionID:  out.ExecutionID,
		RecordPod:    in.RecordPod,
		Config:       created.GetConfiguration(),
	})
	if attachErr != nil {
		return out, attachErr
	}
	if stopWorker != nil {
		defer func() {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerStopWait)
			defer cancel()
			stopErr := stopWorker(stopCtx)
			if stopErr == nil {
				return
			}
			// A stop that fails after the result is stored leaves the run
			// successful. The pod may still be running; the log has the cause.
			log.Error().Err(stopErr).
				Str("experiment", in.ExperimentID).
				Str("execution", out.ExecutionID).
				Msg("strategy service was not stopped")
		}()
	}

	if err := client.RunExecution(ctx, out.ExecutionID); err != nil {
		log.Error().Err(err).
			Str("experiment", in.ExperimentID).
			Str("execution", out.ExecutionID).
			Msg("backtest run failed")
		return out, runExecutionError(in.StrategyName, in.BacktestName, err)
	}
	if err := client.StoreResult(ctx, out.ExecutionID); err != nil {
		log.Error().Err(err).
			Str("experiment", in.ExperimentID).
			Str("execution", out.ExecutionID).
			Msg("store execution result failed")
		return out, storeResultError(in.StrategyName, in.BacktestName, err)
	}

	return out, nil
}

// sessionCloseError keeps a session server's sentence without the gRPC
// "rpc error: code = … desc =" wrap.
func sessionCloseError(err error) error {
	if err == nil {
		return nil
	}
	if st, ok := status.FromError(err); ok {
		return errors.New(st.Message())
	}
	return err
}

func (l *SessionLauncher) loadBacktest(ctx context.Context, in RunInput) (*backtestpb.Backtest, error) {
	if environment.GetAuthEnabled() {
		if in.BacktestID == "" {
			return nil, errors.New("backtest id is empty")
		}
		reader, ok := l.Store.(interface {
			GetBacktestByID(context.Context, string) (*backtestpb.Backtest, error)
		})
		if !ok {
			return nil, errors.New("backtest id is empty")
		}
		bt, err := reader.GetBacktestByID(ctx, in.BacktestID)
		if err != nil {
			log.Error().Err(err).Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("backtest was not found")
			return nil, missingBacktest(in.BacktestName)
		}
		return bt, nil
	}
	bt, err := l.Store.GetBacktest(ctx, in.BacktestName)
	if err != nil {
		log.Error().Err(err).Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("backtest was not found")
		return nil, missingBacktest(in.BacktestName)
	}
	return bt, nil
}

func missingBacktest(name string) error {
	return backtestMissingError{name: name}
}

// backtestMissingError is the sentence a user sees. Unwrap keeps
// ErrBacktestMissing so callers can still branch on it.
type backtestMissingError struct {
	name string
}

func (e backtestMissingError) Error() string {
	return usercopy.ExperimentBacktestMissing(e.name)
}

func (e backtestMissingError) Unwrap() error {
	return ErrBacktestMissing
}

func (l *SessionLauncher) openSession(ctx context.Context, in RunInput) (*backtestpb.Session, string, error) {
	if environment.GetAuthEnabled() {
		return l.openOwnedSession(ctx, in)
	}
	session, err := l.Store.CreateSession(ctx, in.BacktestName)
	if err != nil {
		log.Error().Err(err).Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("create backtest session")
		return nil, "", errors.New(usercopy.ExperimentSessionNotCreated(in.StrategyName, in.BacktestName))
	}
	if err := l.publishSession(ctx, in.ExperimentID, in.StrategyName, in.BacktestName, session.GetId()); err != nil {
		return nil, "", err
	}
	return session, "", nil
}

func (l *SessionLauncher) openOwnedSession(ctx context.Context, in RunInput) (*backtestpb.Session, string, error) {
	creator, ok := l.Store.(interface {
		CreateSessionFor(context.Context, string) (*backtestpb.Session, error)
	})
	if !ok || in.BacktestID == "" {
		return nil, "", errors.New("backtest id is empty")
	}
	session, err := creator.CreateSessionFor(ctx, in.BacktestID)
	if err != nil {
		log.Error().Err(err).Str("experiment", in.ExperimentID).Str("backtest", in.BacktestName).Msg("create backtest session")
		return nil, "", errors.New(usercopy.ExperimentSessionNotCreated(in.StrategyName, in.BacktestName))
	}
	secret, err := auth.MintBacktestSecret(session.GetId())
	if err != nil {
		log.Error().Err(err).Str("experiment", in.ExperimentID).Str("session", session.GetId()).Msg("mint backtest secret")
		return nil, "", errors.New(usercopy.ExperimentSessionNotStarted(in.StrategyName, in.BacktestName))
	}
	if err := l.publishSession(ctx, in.ExperimentID, in.StrategyName, in.BacktestName, session.GetId()); err != nil {
		auth.ForgetBacktestSecret(session.GetId())
		return nil, "", err
	}
	return session, secret, nil
}

// retryCommand is the command that runs the experiment again, or none
// when the strategy isn't known.
func (l *SessionLauncher) retryCommand(strategy, backtest string) string {
	if strategy == "" {
		return ""
	}
	return usercopy.ExperimentCommand(strategy, backtest)
}

func (l *SessionLauncher) publishSession(ctx context.Context, experimentID, strategy, name, sessionID string) error {
	msg, err := backtestStream.NewSessionRunCommand(name, sessionID)
	if err != nil {
		log.Error().Err(err).Str("experiment", experimentID).Str("backtest", name).Str("session", sessionID).Msg("create session run command")
		return errors.New(usercopy.ExperimentSessionNotStarted(strategy, name))
	}
	if err := l.Stream.Publish(ctx, msg, stream.WaitForCompletion()); err != nil {
		switch {
		case errors.Is(err, stream.ErrTaskFinishedNotSaved):
			return stream.ErrTaskFinishedNotSaved
		case errors.Is(err, stream.ErrTaskEndNotConfirmed):
			return stream.ErrTaskEndNotConfirmed
		case errors.Is(err, stream.ErrServicesUnreachable):
			return errors.New(usercopy.BacktestRunUnreachable(name, l.retryCommand(strategy, name)))
		case errors.Is(err, stream.ErrStateNotRecorded):
			return errors.New(usercopy.ExperimentQueueFull(strategy))
		}
		log.Error().Err(err).Str("experiment", experimentID).Str("backtest", name).Str("session", sessionID).Msg("start backtest session")
		return errors.New(usercopy.ExperimentSessionNotStarted(strategy, name))
	}
	return nil
}

// runExecutionError keeps a run's own sentence. A transport error, whose
// text can name addresses, uses the generic sentence.
func runExecutionError(strategy, backtest string, err error) error {
	if message, ok := fixedRunStatus(err); ok {
		return errors.New(usercopy.ExperimentExecutionReported(strategy, message))
	}
	return errors.New(usercopy.ExperimentExecutionRunFailed(strategy, backtest))
}

func storeResultError(strategy, backtest string, err error) error {
	if message, ok := fixedRunStatus(err); ok {
		return errors.New(usercopy.ExperimentExecutionReported(strategy, message))
	}
	return errors.New(usercopy.ExperimentExecutionResultNotStored(strategy, backtest))
}

func executionCreateError(strategy, backtest string, err error) error {
	if message, ok := fixedRunStatus(err); ok {
		return errors.New(usercopy.ExperimentExecutionReported(strategy, message))
	}
	return errors.New(usercopy.ExperimentExecutionNotCreated(strategy, backtest))
}

// fixedRunStatus is the message of a gRPC status built from a fixed
// sentence. FailedPrecondition and Canceled are included only for those
// sentences too: the same codes also carry a raw cause, such as a
// profiles-file path.
func fixedRunStatus(err error) (string, bool) {
	st, ok := status.FromError(err)
	if !ok {
		return "", false
	}
	message := strings.TrimSpace(st.Message())
	if message == "" || !fixedRunMessage(message) {
		return "", false
	}
	code := st.Code()
	if code == codes.FailedPrecondition || code == codes.Canceled ||
		code == codes.Internal || code == codes.Unavailable || code == codes.DeadlineExceeded {
		return message, true
	}
	return "", false
}

func fixedRunMessage(message string) bool {
	switch message {
	case usercopy.RunWorkerLost(),
		usercopy.RunEngineLost(),
		usercopy.RunAlgorithmTypeUnread(),
		usercopy.RunFailureUnclassified(),
		usercopy.RunCanceled(),
		usercopy.SymbolsNotPointed(),
		usercopy.ManifestNotStored(),
		usercopy.ExecutionResultNotStored(),
		usercopy.ExecutionNoticesNotSaved(),
		usercopy.ExecutionClientLost(),
		unpaidDividendSentence:
		return true
	}
	if algorithmFaultSentence(message) {
		return true
	}
	if strings.Contains(message, "stopped because the backtest engine hit an unexpected error") &&
		strings.Contains(message, "This is a bug in foreverbull.") {
		return true
	}
	if strings.Contains(message, "the data service can't read market data") &&
		strings.Contains(message, "not in your strategy") {
		return true
	}
	if strings.Contains(message, "foreverbull has no record of") &&
		strings.Contains(message, "can't tell which stock the backtest means") {
		return true
	}
	if strings.Contains(message, "foreverbull couldn't read which stocks it holds") {
		return true
	}
	if strings.Contains(message, "Global markets aren't supported yet.") ||
		strings.Contains(message, "didn't respond when checking where ") {
		return true
	}
	if strings.Contains(message, "already finished as ") &&
		strings.Contains(message, "so it wasn't run again. Start a new run instead.") {
		return true
	}
	return strings.Contains(message, "has no data to run") &&
		strings.Contains(message, "fbull backtest create")
}

// unpaidDividendSentence is the fixed line the engine returns when a
// dividend is still unpaid at a close.
const unpaidDividendSentence = "The backtest run stopped: foreverbull didn't pay a dividend on its ex-date. " +
	"This is a problem in foreverbull, not in your algo. " +
	"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."

func algorithmFaultSentence(message string) bool {
	const prefix = "The backtest run stopped because your algorithm raised "
	const suffix = ", and no result was saved. Running it again will fail the same way. Fix the algorithm, then run the same command again."
	if !strings.HasPrefix(message, prefix) || !strings.HasSuffix(message, suffix) {
		return false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(message, prefix), suffix)
	if name == "" || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && c != '_' {
			return false
		}
		if i > 0 && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func periodRange(bt *backtestpb.Backtest) (*common.Date, *common.Date, error) {
	if bt == nil || len(bt.Periods) == 0 {
		name := ""
		if bt != nil {
			name = bt.Name
		}
		// The agreed copy for a backtest without data is whole sentences, so it
		// ends with a period; the CLI prints it after ✖ as is.
		return nil, nil, fmt.Errorf("backtest '%[1]s' has no data to run. Experiments don't load data on their own, "+ //nolint:staticcheck // ST1005: agreed user-facing copy ends with a period
			"so delete it with `fbull backtest delete %[1]s`, then create it again with `fbull backtest create`.", name)
	}

	start := bt.Periods[0].StartDate
	end := bt.Periods[0].EndDate
	for _, p := range bt.Periods[1:] {
		if dateBefore(p.StartDate, start) {
			start = p.StartDate
		}
		if dateBefore(end, p.EndDate) {
			end = p.EndDate
		}
	}
	if start == nil || end == nil {
		return nil, nil, fmt.Errorf("backtest %q has no period dates; create and ingest it with `fbull backtest create`", bt.Name)
	}
	return start, end, nil
}

func dateBefore(a, b *common.Date) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Year != b.Year {
		return a.Year < b.Year
	}
	if a.Month != b.Month {
		return a.Month < b.Month
	}
	return a.Day < b.Day
}

type grpcSessionClient struct {
	conn   *grpc.ClientConn
	client servicePb.SessionServicerClient
	secret string
}

// DialSession connects to a backtest SessionServicer on localhost:port.
func DialSession(_ context.Context, port int64) (SessionClient, error) {
	conn, err := grpc.NewClient(
		fmt.Sprintf("localhost:%d", port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("dial session :%d: %w", port, err)
	}
	return &grpcSessionClient{
		conn:   conn,
		client: servicePb.NewSessionServicerClient(conn),
	}, nil
}

// DialSessionSecret connects to a backtest SessionServicer and sends the session secret.
// The user bearer is not attached.
func DialSessionSecret(ctx context.Context, port int64, secret string) (SessionClient, error) {
	client, err := DialSession(ctx, port)
	if err != nil {
		return nil, err
	}
	secured, ok := client.(*grpcSessionClient)
	if !ok {
		return nil, fmt.Errorf("%s is missing", auth.SessionMetadata())
	}
	secured.secret = secret
	return secured, nil
}

func (c *grpcSessionClient) withSecret(ctx context.Context) context.Context {
	if c == nil || c.secret == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, auth.SessionMetadata(), c.secret)
}

func (c *grpcSessionClient) CreateExecution(ctx context.Context, req *servicePb.CreateExecutionRequest) (*servicePb.CreateExecutionResponse, error) {
	return c.client.CreateExecution(c.withSecret(ctx), req)
}

func (c *grpcSessionClient) RunExecution(ctx context.Context, executionID string) error {
	recv, err := c.client.RunExecution(c.withSecret(ctx), &servicePb.RunExecutionRequest{ExecutionId: executionID})
	if err != nil {
		return err
	}
	for {
		_, err := recv.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (c *grpcSessionClient) StoreResult(ctx context.Context, executionID string) error {
	_, err := c.client.StoreResult(c.withSecret(ctx), &servicePb.StoreExecutionResultRequest{ExecutionId: executionID})
	return err
}

func (c *grpcSessionClient) Close(ctx context.Context) error {
	_, stopErr := c.client.StopServer(c.withSecret(ctx), &servicePb.StopServerRequest{})
	closeErr := c.conn.Close()
	if stopErr != nil {
		return stopErr
	}
	return closeErr
}
