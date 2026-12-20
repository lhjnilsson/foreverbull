package stream_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	backtestpb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	servicepb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	workerpb "github.com/lhjnilsson/foreverbull/pkg/pb/service/service"
	ss "github.com/lhjnilsson/foreverbull/pkg/strategy/internal/stream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// runWorker is the strategy pod for one test. The first GetServiceInfo can
// refuse, the way a process that is still binding its port does.
type runWorker struct {
	workerpb.UnimplementedWorkerServer

	mu        sync.Mutex
	refusals  int
	fail      error
	broker    int32
	namespace int32
	running   bool
}

func (w *runWorker) GetServiceInfo(context.Context, *workerpb.GetServiceInfoRequest) (*workerpb.GetServiceInfoResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fail != nil {
		return nil, w.fail
	}
	if w.refusals > 0 {
		w.refusals--
		return nil, status.Error(codes.Unavailable, "not listening")
	}
	return &workerpb.GetServiceInfoResponse{}, nil
}

func (w *runWorker) ConfigureExecution(_ context.Context, req *workerpb.ConfigureExecutionRequest) (*workerpb.ConfigureExecutionResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.broker = req.GetConfiguration().GetBrokerPort()
	w.namespace = req.GetConfiguration().GetNamespacePort()
	return &workerpb.ConfigureExecutionResponse{}, nil
}

func (w *runWorker) RunExecution(context.Context, *workerpb.RunExecutionRequest) (*workerpb.RunExecutionResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.running = true
	return &workerpb.RunExecutionResponse{}, nil
}

func (w *runWorker) snapshot() (broker, namespace int32, running bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.broker, w.namespace, w.running
}

func serveWorker(t *testing.T, worker *runWorker) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	workerpb.RegisterWorkerServer(server, worker)
	go server.Serve(lis) //nolint:errcheck
	t.Cleanup(func() {
		server.Stop()
		lis.Close() //nolint:errcheck
	})
	return lis.Addr().String()
}

func TestSessionLauncherStartsTheServiceWorker(t *testing.T) {
	t.Parallel()

	worker := &runWorker{refusals: 1}
	address := serveWorker(t, worker)

	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(address, nil)
	engine := new(container.MockEngine)
	var started string
	engine.On("Start", mock.Anything, "algo:local", mock.MatchedBy(func(name string) bool {
		return strings.HasPrefix(name, "run-") && len(name) <= 63
	})).Run(func(args mock.Arguments) {
		started = args.String(2)
	}).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(nil)
	engine.On("Remove", mock.Anything, mock.MatchedBy(func(name string) bool {
		return name == started
	})).Return(nil)

	port := int64(27001)
	store := new(mockStore)
	store.On("GetBacktest", mock.Anything, "spy").Return(&backtestpb.Backtest{
		Name: "spy", Provider: "yahoo", Periods: []*backtestpb.Backtest_Period{spyPeriod()},
	}, nil)
	store.On("CreateSession", mock.Anything, "spy").Return(&backtestpb.Session{Id: "session-1", Backtest: "spy"}, nil)
	store.On("GetSession", mock.Anything, "session-1").Return(&backtestpb.Session{
		Id: "session-1", Backtest: "spy", Port: &port,
	}, nil)
	eventStream := new(stream.MockStream)
	eventStream.On("Publish", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1", Session: "session-1"},
		Configuration: &servicepb.ExecutionConfiguration{
			BrokerPort:    27010,
			NamespacePort: 27011,
		},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(nil).Run(func(mock.Arguments) {
		_, _, running := worker.snapshot()
		require.True(t, running)
	})
	client.On("StoreResult", mock.Anything, "exec-1").Return(nil)
	client.On("Close", mock.Anything).Return(nil)

	launcher := &ss.SessionLauncher{
		Store:   store,
		Stream:  eventStream,
		Workers: engine,
		Dial:    func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	out, err := launcher.Run(context.Background(), ss.RunInput{
		BacktestName: "spy",
		ServiceImage: "algo:local",
		Algorithm:    &servicepb.Algorithm{Functions: []*servicepb.Algorithm_Function{{Name: "handle_data"}}},
	})
	require.NoError(t, err)
	require.Equal(t, "exec-1", out.ExecutionID)
	broker, namespace, running := worker.snapshot()
	require.Equal(t, int32(27010), broker)
	require.Equal(t, int32(27011), namespace)
	require.True(t, running)
	engine.AssertCalled(t, "Remove", mock.Anything, started)
	client.AssertCalled(t, "RunExecution", mock.Anything, "exec-1")
}

func TestSessionLauncherRemovesTheWorkerWhenItDoesNotStart(t *testing.T) {
	t.Parallel()

	pod := new(container.MockContainer)
	engine := new(container.MockEngine)
	var started string
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Run(func(args mock.Arguments) {
		started = args.String(2)
	}).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(errors.New("pod not running"))
	engine.On("Remove", mock.Anything, mock.Anything).Return(nil)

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

	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1"},
		Configuration: &servicepb.ExecutionConfiguration{
			BrokerPort: 27010, NamespacePort: 27011,
		},
	}, nil)
	client.On("Close", mock.Anything).Return(nil)

	launcher := &ss.SessionLauncher{
		Store:   store,
		Stream:  eventStream,
		Workers: engine,
		Dial:    func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	out, err := launcher.Run(context.Background(), ss.RunInput{
		StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ExperimentServiceNotStarted("mean-rev", "spy", "algo:local"))
	assertNoClusterText(t, err.Error())
	require.Equal(t, "exec-1", out.ExecutionID)
	engine.AssertCalled(t, "Remove", mock.Anything, started)
	client.AssertNotCalled(t, "RunExecution", mock.Anything, mock.Anything)
	pod.AssertNotCalled(t, "GetConnectionString")
}

func TestSessionLauncherRefusesAWorkerWithoutPorts(t *testing.T) {
	t.Parallel()

	engine := new(container.MockEngine)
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

	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1"},
	}, nil)
	client.On("Close", mock.Anything).Return(nil)

	launcher := &ss.SessionLauncher{
		Store:   store,
		Stream:  eventStream,
		Workers: engine,
		Dial:    func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{
		StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ExperimentServiceNotStarted("mean-rev", "spy", "algo:local"))
	assertNoClusterText(t, err.Error())
	engine.AssertNotCalled(t, "Start", mock.Anything, mock.Anything, mock.Anything)
	client.AssertNotCalled(t, "RunExecution", mock.Anything, mock.Anything)
}

// An image with no worker runtime is the unit-test launcher: nothing is started.
func TestSessionLauncherSkipsTheWorkerWithoutARuntime(t *testing.T) {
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

	client := new(mockSessionClient)
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1"},
	}, nil)
	client.On("RunExecution", mock.Anything, "exec-1").Return(nil)
	client.On("StoreResult", mock.Anything, "exec-1").Return(nil)
	client.On("Close", mock.Anything).Return(nil)

	launcher := &ss.SessionLauncher{
		Store:  store,
		Stream: eventStream,
		Dial:   func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
	_, err := launcher.Run(context.Background(), ss.RunInput{BacktestName: "spy", ServiceImage: "algo:local"})
	require.NoError(t, err)
	client.AssertCalled(t, "RunExecution", mock.Anything, "exec-1")
}

func experimentLauncher(t *testing.T, engine *container.MockEngine, client *mockSessionClient) *ss.SessionLauncher {
	t.Helper()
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
	if client == nil {
		client = new(mockSessionClient)
	}
	client.On("CreateExecution", mock.Anything, mock.Anything).Return(&servicePb.CreateExecutionResponse{
		Execution: &backtestpb.Execution{Id: "exec-1"},
		Configuration: &servicepb.ExecutionConfiguration{
			BrokerPort: 27010, NamespacePort: 27011,
		},
	}, nil)
	client.On("Close", mock.Anything).Return(nil)
	return &ss.SessionLauncher{
		Store:   store,
		Stream:  eventStream,
		Workers: engine,
		Dial:    func(context.Context, int64) (ss.SessionClient, error) { return client, nil },
	}
}

func assertNoClusterText(t *testing.T, text string) {
	t.Helper()
	for _, raw := range []string{
		"forbidden", "serviceaccount", "dial tcp", "10.1.2.3", "50055",
		"also removing", "transport:", "connection refused",
	} {
		require.NotContains(t, text, raw)
	}
}

func TestSessionLauncherUsesTheBacktestSentenceWithoutAStrategy(t *testing.T) {
	t.Parallel()
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(nil, errors.New(
		`pods "run-1" is forbidden: User "system:serviceaccount:foreverbull:foreverbull" cannot create resource "pods"`))
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.BacktestServiceNotStarted("spy", "algo:local"))
	assertNoClusterText(t, err.Error())
	require.NotContains(t, err.Error(), "experiment")
	require.NotContains(t, err.Error(), "marked FAILED")
}

func TestSessionLauncherHidesAForbiddenStart(t *testing.T) {
	t.Parallel()
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(nil, errors.New(
		`pods "run-1" is forbidden: User "system:serviceaccount:foreverbull:foreverbull" cannot create resource "pods"`))
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ExperimentServiceNotStarted("mean-rev", "spy", "algo:local"))
	assertNoClusterText(t, err.Error())
}

func TestSessionLauncherRefusesWhenThePodCapIsReached(t *testing.T) {
	t.Parallel()
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(nil, &container.PodCapError{Running: 8, Limit: 8})
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ServicePodsAtCap("algo:local", 8))
	engine.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
	engine.AssertNotCalled(t, "WaitRunning", mock.Anything, mock.Anything)
}

func TestSessionLauncherHidesAPullFailureAndAPodStop(t *testing.T) {
	t.Parallel()
	pod := new(container.MockContainer)
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(&container.ImagePullError{Image: "algo:local", Reason: "ErrImagePull"})
	engine.On("Remove", mock.Anything, mock.Anything).Return(errors.New("also removing the strategy pod: forbidden: serviceaccount"))
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ServiceImagePull("algo:local"))
	assertNoClusterText(t, err.Error())
}

func TestSessionLauncherSaysWhenThePodFailedImmediately(t *testing.T) {
	t.Parallel()
	pod := new(container.MockContainer)
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(&container.PodExitError{
		Name: "run-1", Phase: container.PodPhaseFailed, Reason: "OOMKilled",
	})
	engine.On("Remove", mock.Anything, mock.Anything).Return(nil)
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	sentence, ok := usercopy.ServiceStoppedBeforeRunning("algo:local", container.PodPhaseFailed, "OOMKilled")
	require.True(t, ok)
	require.EqualError(t, err, sentence)
	require.NotContains(t, err.Error(), "10 seconds")
	require.NotContains(t, err.Error(), "run-1")
	var exited *container.PodExitError
	require.ErrorAs(t, err, &exited)
	assertNoClusterText(t, err.Error())
}

func TestSessionLauncherSaysWhenThePodExited(t *testing.T) {
	t.Parallel()
	pod := new(container.MockContainer)
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(&container.NotRunningError{Name: "run-1"})
	engine.On("Remove", mock.Anything, mock.Anything).Return(nil)
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ServiceDidNotRun("algo:local", container.ServiceRunningWait))
	assertNoClusterText(t, err.Error())
}

func TestSessionLauncherHidesAWorkerThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	worker := &runWorker{}
	address := serveWorker(t, worker)
	// The stub answers with the cluster text. The client must not see it.
	worker.mu.Lock()
	worker.fail = status.Error(codes.Internal, "dial tcp 10.1.2.3:50055: connect: connection refused")
	worker.mu.Unlock()

	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(address, nil)
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(nil)
	engine.On("Remove", mock.Anything, mock.Anything).Return(nil)
	launcher := experimentLauncher(t, engine, nil)
	_, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.EqualError(t, err, usercopy.ExperimentServiceNotStarted("mean-rev", "spy", "algo:local"))
	assertNoClusterText(t, err.Error())
}

func TestSessionLauncherKeepsAFinishedRunWhenThePodStopFails(t *testing.T) {
	t.Parallel()
	worker := &runWorker{}
	address := serveWorker(t, worker)
	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(address, nil)
	engine := new(container.MockEngine)
	engine.On("Start", mock.Anything, "algo:local", mock.Anything).Return(pod, nil)
	engine.On("WaitRunning", mock.Anything, mock.Anything).Return(nil)
	engine.On("Remove", mock.Anything, mock.Anything).Return(errors.New("forbidden: serviceaccount timed out"))

	client := new(mockSessionClient)
	client.On("RunExecution", mock.Anything, "exec-1").Return(nil)
	client.On("StoreResult", mock.Anything, "exec-1").Return(nil)
	launcher := experimentLauncher(t, engine, client)
	out, err := launcher.Run(context.Background(), ss.RunInput{
		ExperimentID: "exp-1", StrategyName: "mean-rev", BacktestName: "spy", ServiceImage: "algo:local",
	})
	require.NoError(t, err)
	require.Equal(t, "exec-1", out.ExecutionID)
	engine.AssertCalled(t, "Remove", mock.Anything, mock.Anything)
}
