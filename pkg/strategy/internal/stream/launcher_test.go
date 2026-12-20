package stream_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	fbgrpc "github.com/lhjnilsson/foreverbull/internal/grpc"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest"
	common "github.com/lhjnilsson/foreverbull/pkg/pb"
	backtestpb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	servicepb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	ss "github.com/lhjnilsson/foreverbull/pkg/strategy/internal/stream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type mockStore struct {
	mock.Mock
}

func (m *mockStore) GetBacktest(ctx context.Context, name string) (*backtestpb.Backtest, error) {
	args := m.Called(ctx, name)
	bt, _ := args.Get(0).(*backtestpb.Backtest)
	return bt, args.Error(1)
}

func (m *mockStore) CreateSession(ctx context.Context, backtestName string) (*backtestpb.Session, error) {
	args := m.Called(ctx, backtestName)
	session, _ := args.Get(0).(*backtestpb.Session)
	return session, args.Error(1)
}

func (m *mockStore) GetSession(ctx context.Context, id string) (*backtestpb.Session, error) {
	args := m.Called(ctx, id)
	session, _ := args.Get(0).(*backtestpb.Session)
	return session, args.Error(1)
}

var _ backtest.Store = (*mockStore)(nil)

type mockSessionClient struct {
	mock.Mock
}

func (m *mockSessionClient) CreateExecution(ctx context.Context, req *servicePb.CreateExecutionRequest) (*servicePb.CreateExecutionResponse, error) {
	args := m.Called(ctx, req)
	rsp, _ := args.Get(0).(*servicePb.CreateExecutionResponse)
	return rsp, args.Error(1)
}

func (m *mockSessionClient) RunExecution(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *mockSessionClient) StoreResult(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *mockSessionClient) Close(ctx context.Context) error {
	args := m.Called(ctx)
	return args.Error(0)
}

func spyPeriod() *backtestpb.Backtest_Period {
	return &backtestpb.Backtest_Period{
		StartDate: &common.Date{Year: 2020, Month: 1, Day: 2},
		EndDate:   &common.Date{Year: 2020, Month: 12, Day: 31},
	}
}

func TestSessionLauncherRun(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	port := int64(27001)
	session := &backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}
	universe := &backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(universe, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(session, nil)

	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(nil)
	client.On("StoreResult", mock.Anything, "exec-1").Return(nil)
	client.On("Close", mock.Anything).Return(nil)

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial: func(_ context.Context, gotPort int64) (ss.SessionClient, error) {
			require.Equal(t, port, gotPort)
			return client, nil
		},
	}

	out, err := launcher.Run(ctx, ss.RunInput{BacktestName: "spy"})
	require.NoError(t, err)
	require.Equal(t, "session-1", out.SessionID)
	require.Equal(t, "exec-1", out.ExecutionID)
	client.AssertCalled(t, "CreateExecution", mock.Anything, mock.Anything)
	client.AssertCalled(t, "RunExecution", mock.Anything, "exec-1")
	client.AssertCalled(t, "StoreResult", mock.Anything, "exec-1")
	eventStream.AssertCalled(t, "Publish", mock.Anything, mock.Anything, mock.Anything)
}

// The algorithm on the input is the one the session is created with.
// A missing algorithm is not replaced with an empty one.
func TestSessionLauncherPassesTheAlgorithm(t *testing.T) {
	t.Parallel()

	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
		Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()},
	}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{
		Id: "session-1", Backtest: "spy", Port: &port,
	}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	algo := &servicepb.Algorithm{
		FilePath:  "/rebalance.py",
		Functions: []*servicepb.Algorithm_Function{{Name: "rebalance"}},
	}
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.MatchedBy(func(req *servicePb.CreateExecutionRequest) bool {
		got := req.GetAlgorithm()
		return got.GetFilePath() == "/rebalance.py" &&
			len(got.GetFunctions()) == 1 && got.GetFunctions()[0].GetName() == "rebalance"
	})).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(nil)
	client.On("StoreResult", mock.Anything, "exec-1").Return(nil)
	client.On("Close", mock.Anything).Return(nil)

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy", Algorithm: algo})
	require.NoError(t, err)
	client.AssertExpectations(t)
}

func TestSessionLauncherRefusesASessionWithoutAPort(t *testing.T) {
	t.Parallel()

	const want = "Couldn't run experiment 'mean-rev': backtest 'spy' has no data to run. Experiments don't load data on their own, " +
		"so delete it with `fbull backtest delete spy`, then create it again with `fbull backtest create`, " +
		"then run `fbull strategy experiment mean-rev --backtest spy` again."
	require.Equal(t, want, usercopy.ExperimentSessionDidNotStart("mean-rev", "spy"))

	period := &backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}
	in := ss.RunInput{ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy"}
	zero := int64(0)
	for _, port := range []*int64{nil, &zero} {
		store := new(mockStore)
		store.On("GetBacktest", mock.Anything, "spy").Return(period, nil)
		store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
		store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{
			Id: "session-1", Backtest: "spy", Port: port,
		}, nil)
		eventStream := new(stream.MockStream)
		eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		dialed := false
		launcher := &ss.SessionLauncher{
			Store:  store,
			Stream: eventStream,
			Dial: func(context.Context, int64) (ss.SessionClient, error) {
				dialed = true
				return nil, errors.New("dialed")
			},
		}
		_, err := launcher.Run(context.Background(), in)
		require.EqualError(t, err, want)
		require.False(t, dialed)
		require.NotContains(t, err.Error(), "auto-ingest")
		require.NotContains(t, err.Error(), "did not start")
		require.NotContains(t, err.Error(), "Kubernetes")
		require.NotContains(t, err.Error(), "Foreverbull")
	}
}

func TestSessionLauncherMissingBacktest(t *testing.T) {
	t.Parallel()

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "missing").Return(nil, errors.New("no rows"))

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: new(stream.MockStream),
	}

	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "missing"})
	require.EqualError(t, err, "backtest 'missing' wasn't found. Experiments don't load data on their own, so create it with `fbull backtest create`.")
	require.ErrorIs(t, err, ss.ErrBacktestMissing)
	require.NotContains(t, err.Error(), "do not")
	require.NotContains(t, err.Error(), "—")
	require.NotContains(t, err.Error(), "auto-ingest")
	require.NotContains(t, err.Error(), "no rows")
}

func TestSessionLauncherNoPeriods(t *testing.T) {
	t.Parallel()

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy"}, nil)

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: new(stream.MockStream),
	}

	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy"})
	require.Error(t, err)
	require.Equal(t, "backtest 'spy' has no data to run. Experiments don't load data on their own, "+
		"so delete it with `fbull backtest delete spy`, then create it again with `fbull backtest create`.", err.Error())
	require.NotContains(t, err.Error(), "auto-ingest")
}

func TestSessionLauncherHidesDialRunAndStoreErrors(t *testing.T) {
	t.Parallel()

	const secret = "postgres://foreverbull:secret-token@postgres:5432/foreverbull"
	port := int64(27001)
	session := &backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}

	dial := func(cause error) error {
		store := new(mockStore)
		store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
		store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
		store.On("GetSession", mock.Anything, "session-1").Return(session, nil)
		eventStream := new(stream.MockStream)
		eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		launcher := &ss.SessionLauncher{
			Store:  store,
			Stream: eventStream,
			Dial:   func(context.Context, int64) (ss.SessionClient, error) { return nil, cause },
		}
		_, err := launcher.Run(context.Background(), ss.RunInput{
			ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
		})
		return err
	}
	err := dial(errors.New("connection refused: " + secret))
	require.EqualError(t, err, "Couldn't run experiment 'mean-rev': foreverbull couldn't connect to the backtest session, so the run wasn't started. Run `fbenv status` to check that the environment is running, then run `fbull strategy experiment mean-rev --backtest spy` again.")
	require.NotContains(t, err.Error(), "connection refused")
	require.NotContains(t, err.Error(), "secret-token")
	require.NotContains(t, err.Error(), "dial backtest session")

	runStore := func(runErr, storeErr error) error {
		store := new(mockStore)
		store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
		store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
		store.On("GetSession", mock.Anything, "session-1").Return(session, nil)
		eventStream := new(stream.MockStream)
		eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		client := new(mockSessionClient)
		client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
			Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
		}, nil)
		client.On("RunExecution", mock.Anything, "exec-1").Return(runErr)
		client.On("StoreResult", mock.Anything, "exec-1").Return(storeErr)
		client.On("Close", mock.Anything).Return(nil)
		launcher := &ss.SessionLauncher{
			Store:  store,
			Stream: eventStream,
			Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
		}
		out, err := launcher.Run(context.Background(), ss.RunInput{
			ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
		})
		require.Equal(t, "exec-1", out.ExecutionID)
		return err
	}
	err = runStore(status.Error(codes.Internal, "rpc error "+secret), nil)
	require.EqualError(t, err, "Couldn't run experiment 'mean-rev': the backtest run failed, and no result was saved. Run `fbenv status` to check that the environment is running, then run `fbull strategy experiment mean-rev --backtest spy` again.")
	require.NotContains(t, err.Error(), "rpc error")
	require.NotContains(t, err.Error(), "secret-token")
	require.NotContains(t, err.Error(), "run execution")

	err = runStore(nil, errors.New("error storing result: "+secret))
	require.EqualError(t, err, "Couldn't run experiment 'mean-rev': the backtest finished, but its result couldn't be saved. Run `fbenv status` to check that the environment is running, then run `fbull strategy experiment mean-rev --backtest spy` again.")
	require.NotContains(t, err.Error(), "error storing result")
	require.NotContains(t, err.Error(), "secret-token")
}

func TestSessionLauncherKeepsTheRunFailureSentence(t *testing.T) {
	t.Parallel()

	fault, err := usercopy.RunAlgorithmFault("ValueError")
	require.NoError(t, err)
	runErr := fbgrpc.UserSentence(codes.FailedPrecondition, fault)

	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(runErr)
	client.On("Close", mock.Anything).Return(nil)
	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err = launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
	})
	require.EqualError(t, err, "Couldn't run experiment 'mean-rev': "+strings.ToLower(fault[:1])+fault[1:])
	require.Contains(t, err.Error(), ": the backtest run stopped because your algorithm raised ValueError")
	require.Contains(t, err.Error(), "raised ValueError")
	require.NotContains(t, err.Error(), "fbenv status")
	require.NotContains(t, err.Error(), "rpc error")
}

// A market refusal already starts "Couldn't run backtest". Wrapping it under
// the experiment must not say Couldn't run twice. The session server tags
// that sentence with USER_COPY; an unmarked status stays off the experiment.
func TestSessionLauncherDropsTheBacktestLeadOnAMarketRefusal(t *testing.T) {
	t.Parallel()

	sentence := usercopy.GlobalMarketsRun("spy", []usercopy.MarketSymbol{{
		Symbol: "AAPL", Place: "London", Currency: "GBP",
	}}, nil)
	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(fbgrpc.UserSentence(codes.FailedPrecondition, sentence))
	client.On("Close", mock.Anything).Return(nil)
	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
	})
	require.EqualError(t, err, "Couldn't run experiment 'mean-rev': AAPL is listed outside the US (London, GBP). Global markets aren't supported yet. Nothing was run. Delete it with `fbull backtest delete spy`, remove AAPL from the backtest file, then create it again with `fbull backtest create`.")
	require.NotContains(t, err.Error(), "couldn't run backtest")
	require.NotContains(t, err.Error(), "rpc error")
}

func TestSessionLauncherKeepsAnAlreadyFinishedSentence(t *testing.T) {
	t.Parallel()

	sentence := usercopy.ExecutionAlreadyFinished("e-1", "completed")
	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(fbgrpc.UserSentence(codes.FailedPrecondition, sentence))
	client.On("Close", mock.Anything).Return(nil)
	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
	})
	require.EqualError(t, err, "Couldn't run experiment 'mean-rev': execution e-1 already finished as completed, so it wasn't run again. Start a new run instead.")
	require.NotContains(t, err.Error(), "rpc error")
}

func TestSessionLauncherKeepsEngineRefusalSentences(t *testing.T) {
	t.Parallel()

	benchmark := "Couldn't run backtest 'spy': the benchmark SPY has no prices on 1 trading day: 2024-01-03. " +
		"Nothing was run. Run `fbull backtest create` again to reload its prices, or choose another benchmark."
	unread := usercopy.ResultUnreadable()
	workers := usercopy.ExecutionWorkersNotStarted("spy")
	hint := "Start 2023-12-29 is before backtest 'spy' begins. " +
		"Pick dates between 2024-01-01 and 2024-12-31, or leave out the dates to run the whole backtest."

	t.Run("benchmark missing", func(t *testing.T) {
		t.Parallel()
		err := runMarkedSentence(t, nil, fbgrpc.UserSentence(codes.FailedPrecondition, benchmark), nil)
		require.EqualError(t, err, usercopy.ExperimentExecutionReported("mean-rev", benchmark))
		require.Contains(t, err.Error(), "the benchmark SPY has no prices")
		require.NotContains(t, err.Error(), "the backtest run failed, and no result was saved")
	})
	t.Run("result unreadable", func(t *testing.T) {
		t.Parallel()
		err := runMarkedSentence(t, nil, nil, fbgrpc.UserSentence(codes.FailedPrecondition, unread))
		require.EqualError(t, err, usercopy.ExperimentExecutionReported("mean-rev", unread))
		require.Contains(t, err.Error(), "couldn't read its result")
		require.NotContains(t, err.Error(), "its result couldn't be saved")
	})
	t.Run("worker pool", func(t *testing.T) {
		t.Parallel()
		err := runMarkedSentence(t, fbgrpc.UserSentence(codes.Internal, workers), nil, nil)
		require.EqualError(t, err, usercopy.ExperimentExecutionReported("mean-rev", workers))
		require.Contains(t, err.Error(), "couldn't prepare the workers")
	})
	t.Run("date hint", func(t *testing.T) {
		t.Parallel()
		err := runMarkedSentence(t, fbgrpc.UserSentence(codes.InvalidArgument, hint), nil, nil)
		require.EqualError(t, err, usercopy.ExperimentExecutionReported("mean-rev", hint))
		require.Contains(t, err.Error(), "before backtest 'spy' begins")
	})
}

// runMarkedSentence runs the launcher until the first of createErr, runErr,
// or storeErr. A nil error is success for that step.
func runMarkedSentence(t *testing.T, createErr, runErr, storeErr error) error {
	t.Helper()
	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	client := new(mockSessionClient)
	if createErr != nil {
		client.On("CreateExecution", mock.Anything, mock.Anything).Return(nil, createErr)
	} else {
		client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
			Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
		}, nil)
		client.On("RunExecution", mock.Anything, "exec-1").Return(runErr)
		if runErr == nil {
			client.On("StoreResult", mock.Anything, "exec-1").Return(storeErr)
		}
	}
	client.On("Close", mock.Anything).Return(nil)
	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
	})
	return err
}

func TestSessionLauncherHidesRawFailedPreconditionFromCreate(t *testing.T) {
	t.Parallel()

	const secret = "/etc/foreverbull/profiles.yaml"
	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(nil, status.Error(codes.FailedPrecondition, "markets.go:45: open "+secret+": permission denied"))
	client.On("Close", mock.Anything).Return(nil)
	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy",
	})
	require.EqualError(t, err, usercopy.ExperimentExecutionNotCreated("mean-rev", "spy"))
	require.NotContains(t, err.Error(), secret)
	require.NotContains(t, err.Error(), "permission denied")
	require.NotContains(t, err.Error(), "markets.go")
	require.NotContains(t, err.Error(), "open ")
}

func TestSessionLauncherHidesSessionAndExecutionCreateErrors(t *testing.T) {
	t.Parallel()

	const secret = "postgres://foreverbull:secret-token@postgres:5432/foreverbull"
	in := ss.RunInput{ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy"}
	period := &backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(period, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(nil, errors.New("insert session: "+secret))
	launcher := &ss.SessionLauncher{Store: store, Stream: new(stream.MockStream)}
	_, err := launcher.Run(context.Background(), in)
	require.EqualError(t, err, usercopy.ExperimentSessionNotCreated("mean-rev", "spy"))
	require.NotContains(t, err.Error(), "secret-token")

	store = new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(period, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(nil, errors.New("select session: "+secret))
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	launcher = &ss.SessionLauncher{Store: store, Stream: eventStream}
	_, err = launcher.Run(context.Background(), in)
	require.EqualError(t, err, usercopy.ExperimentSessionNotRead("mean-rev", "spy"))
	require.NotContains(t, err.Error(), "secret-token")

	port := int64(27001)
	store = new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(period, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream = new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(nil, errors.New("error creating execution: "+secret))
	client.On("Close", mock.Anything).Return(nil)
	launcher = &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err = launcher.Run(context.Background(), in)
	require.EqualError(t, err, usercopy.ExperimentExecutionNotCreated("mean-rev", "spy"))
	require.NotContains(t, err.Error(), "secret-token")
	require.NotContains(t, err.Error(), "error creating execution")
}

func TestSessionLauncherSessionRunFails(t *testing.T) {
	t.Parallel()

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
		Name:    "spy",
		Periods: []*backtestpb.Backtest_Period{spyPeriod()},
	}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1"}, nil)

	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(errors.New("no ingestions found"))

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
	}

	_, err := launcher.Run(context.Background(), ss.RunInput{StrategyName: "mean-rev", BacktestName: "spy"})
	require.EqualError(t, err, usercopy.ExperimentSessionNotStarted("mean-rev", "spy"))
	require.NotContains(t, err.Error(), "no ingestions found")
}

// A session server that can't stop after a run that succeeded fails the
// run with the server's sentence, without the gRPC wrap.
func TestSessionLauncherCloseFails(t *testing.T) {
	t.Parallel()

	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{Name: "spy", Periods: []*backtestpb.Backtest_Period{spyPeriod()}}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy", Port: &port}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	sentence := "Backtest 'spy' finished, but foreverbull couldn't stop the processes running your strategy. " +
		"Run `fbenv status` to check the environment before the next run."
	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(nil)
	client.On("StoreResult", mock.Anything, "exec-1").Return(nil)
	client.On("Close", mock.Anything).Return(status.Error(codes.Internal, sentence))

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	out, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy"})
	require.EqualError(t, err, sentence)
	require.Equal(t, "exec-1", out.ExecutionID)
}

// A session run whose services couldn't reach each other fails with the
// sentence naming the backtest and the experiment's command.
func TestSessionLauncherServicesUnreachable(t *testing.T) {
	t.Parallel()

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
		Name:    "spy",
		Periods: []*backtestpb.Backtest_Period{spyPeriod()},
	}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1"}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(stream.ErrServicesUnreachable)

	launcher := &ss.SessionLauncher{Store: store, Stream: eventStream}
	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy", StrategyName: "mean-rev"})
	require.EqualError(t, err, "Couldn't run backtest 'spy': foreverbull's services couldn't reach each other. "+
		"Run `fbenv status` to check that the environment is running, then run "+
		"`fbull strategy experiment mean-rev --backtest spy` again.")
}

// A session run with no strategy is a backtest run, not an experiment, so
// the step does not invent an experiment command and does not say to try
// again.
func TestSessionLauncherServicesUnreachableWithoutStrategy(t *testing.T) {
	t.Parallel()

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
		Name:    "spy",
		Periods: []*backtestpb.Backtest_Period{spyPeriod()},
	}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1"}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(stream.ErrServicesUnreachable)

	launcher := &ss.SessionLauncher{Store: store, Stream: eventStream}
	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy"})
	require.EqualError(t, err, "Couldn't run backtest 'spy': foreverbull's services couldn't reach each other. "+
		"Run `fbenv status` to check that the environment is running, then run the backtest again with the same options.")
	require.NotContains(t, err.Error(), "try again")
}

// A session run on a full task queue fails with its own sentence, without the
// ingest hint, which wouldn't help.
func TestSessionLauncherQueueFull(t *testing.T) {
	t.Parallel()

	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
		Name:    "spy",
		Periods: []*backtestpb.Backtest_Period{spyPeriod()},
	}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1"}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(fmt.Errorf("wait: %w", stream.ErrStateNotRecorded))

	launcher := &ss.SessionLauncher{Store: store, Stream: eventStream}
	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy", StrategyName: "mean-rev"})
	require.EqualError(t, err, "Couldn't start a backtest session for strategy experiment 'mean-rev': "+
		"foreverbull's task queue is full, so it couldn't record the task's progress. "+
		"Old tasks leave the queue after 24 hours, so run the experiment again once they have. "+
		"Restarting fbenv won't clear the queue.")
	require.NotContains(t, err.Error(), "ingest it first")
}

func TestSessionLauncherTaskOutcomeSentences(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		cause    error
		sentence string
	}{
		{
			name:     "finished",
			cause:    stream.ErrTaskFinishedNotSaved,
			sentence: "foreverbull couldn't record the task as finished. Run it again. If it repeats, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		},
		{
			name:     "unconfirmed",
			cause:    stream.ErrTaskEndNotConfirmed,
			sentence: "foreverbull couldn't confirm whether the task finished. Don't assume it completed. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := new(mockStore)
			store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
				Name:    "spy",
				Periods: []*backtestpb.Backtest_Period{spyPeriod()},
			}, nil)
			store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1"}, nil)
			eventStream := new(stream.MockStream)
			eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(fmt.Errorf("wait: %w", tc.cause))

			launcher := &ss.SessionLauncher{Store: store, Stream: eventStream}
			_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy", StrategyName: "mean-rev"})
			require.ErrorIs(t, err, tc.cause)
			require.EqualError(t, err, tc.sentence)
			require.NotContains(t, err.Error(), "ingest it first")
		})
	}
}
