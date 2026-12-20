package command_test

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	workerpb "github.com/lhjnilsson/foreverbull/pkg/pb/service/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/dependency"
	st "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRunInterviewPinsAndStoresInOneTransaction(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/acme/algo:local"
	algo := &pb.Algorithm{
		FilePath:  "crossover.py",
		Functions: []*pb.Algorithm_Function{{Name: "rebalance"}},
	}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(net.JoinHostPort(host, strconv.Itoa(int(port))), nil)
	eng.On("Start", mock.Anything, image, "worker-1").Return(pod, nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	require.NoError(t, command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1")))

	var combined int
	var algorithmOnly int
	for _, call := range conn.execs {
		pins := strings.Contains(call.sql, "UPDATE strategy_version")
		stores := strings.Contains(call.sql, "UPDATE service SET algorithm")
		if pins && stores {
			combined++
			require.Contains(t, call.sql, "AND status=$")
			require.Equal(t, pb.Service_Status_INTERVIEW, call.args[len(call.args)-1])
		}
		if stores && !pins {
			algorithmOnly++
		}
	}
	require.Equal(t, 1, combined)
	require.Zero(t, algorithmOnly)
	stored := conn.storedAlgorithm()
	require.NotNil(t, stored)
	require.Equal(t, "rebalance", stored.GetFunctions()[0].GetName())
}

func TestInstanceInterviewStoresTheAlgorithmThenMarksReady(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	algo := &pb.Algorithm{
		FilePath:  "crossover.py",
		Functions: []*pb.Algorithm_Function{{Name: "rebalance"}},
	}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, eng, image, "worker-1"))
	require.NoError(t, err)

	stored := conn.storedAlgorithm()
	require.NotNil(t, stored)
	require.Equal(t, "crossover.py", stored.GetFilePath())
	require.Equal(t, "rebalance", stored.GetFunctions()[0].GetName())
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_READY, status)
	require.Empty(t, text)
	require.GreaterOrEqual(t, algorithmExecIndex(conn), 0)
	require.Less(t, algorithmExecIndex(conn), statusExecIndex(conn, pb.Service_Status_READY))
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestInstanceInterviewFailuresMarkErrorAndDoNotStore(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	algo := &pb.Algorithm{
		FilePath:  "crossover.py",
		Functions: []*pb.Algorithm_Function{{Name: "rebalance"}},
	}

	t.Run("no instance", func(t *testing.T) {
		conn := &recordingConn{image: image, instanceMissing: true}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewInstanceMissing(), "")
	})

	t.Run("no algorithm", func(t *testing.T) {
		host, port := startInfoServer(t, nil, nil)
		conn := &recordingConn{image: image, host: host, port: port}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewNoInfo(), "worker returned no algorithm")
	})

	t.Run("unimplemented worker", func(t *testing.T) {
		host, port := startInfoServer(t, nil, status.Error(codes.Unimplemented, "method GetServiceInfo not implemented"))
		conn := &recordingConn{image: image, host: host, port: port}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewNoInfo(), "GetServiceInfo not implemented")
	})

	t.Run("unreachable", func(t *testing.T) {
		host, port := startInfoServer(t, nil, status.Error(codes.Internal, "worker exploded at "+image))
		conn := &recordingConn{image: image, host: host, port: port}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewUnreachable(), "worker exploded")
	})

	t.Run("no functions", func(t *testing.T) {
		host, port := startInfoServer(t, &pb.Algorithm{FilePath: "algo.py"}, nil)
		conn := &recordingConn{image: image, host: host, port: port}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewNoFunctions(), "")
	})

	t.Run("blank function name", func(t *testing.T) {
		host, port := startInfoServer(t, &pb.Algorithm{Functions: []*pb.Algorithm_Function{{Name: "  "}}}, nil)
		conn := &recordingConn{image: image, host: host, port: port}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewNoFunctions(), "")
	})

	t.Run("store error", func(t *testing.T) {
		host, port := startInfoServer(t, algo, nil)
		conn := &recordingConn{image: image, host: host, port: port, failAlgorithm: true}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewNotStored(), "disk full")
	})

	t.Run("worker already failed", func(t *testing.T) {
		conn := &recordingConn{image: image, host: "127.0.0.1", port: 1, instanceStatus: pb.Instance_Status_ERROR}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		assertInterviewError(t, conn, eng, image, usercopy.InterviewInstanceDown(), "instance status ERROR")
	})

	t.Run("timeout", func(t *testing.T) {
		conn := &recordingConn{image: image, host: "127.0.0.1", port: 1}
		eng := new(container.MockEngine)
		eng.On("Remove", mock.Anything, "worker-1").Return(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		logs := captureCommandLog(t)
		err := command.InstanceInterview(ctx, interviewMessage(t, conn, eng, image, "worker-1"))
		require.EqualError(t, err, usercopy.InterviewTimedOut())
		status, text, ok := conn.statusUpdate()
		require.True(t, ok)
		require.Equal(t, pb.Service_Status_ERROR, status)
		require.Equal(t, usercopy.InterviewTimedOut(), text)
		require.NotContains(t, text, "127.0.0.1")
		require.Nil(t, conn.storedAlgorithm())
		require.Contains(t, logs.String(), "127.0.0.1")
		eng.AssertNumberOfCalls(t, "Remove", 1)
	})
}

func TestInstanceInterviewLeavesARowThatIsNoLongerInInterview(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	host, port := startInfoServer(t, nil, nil)
	conn := &recordingConn{
		image:        image,
		host:         host,
		port:         port,
		rowStatus:    pb.Service_Status_READY,
		rowStatusSet: true,
	}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, eng, image, "worker-1"))
	require.NoError(t, err)
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.InterviewNoInfo(), text)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestInterviewStopThatDoesNotFinishMarksErrorAndSkipsReady(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	algo := &pb.Algorithm{Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	var stops int
	eng.On("Remove", mock.Anything, "worker-1").Run(func(args mock.Arguments) {
		stops++
		ctx := args.Get(0).(context.Context)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		// interviewStopWait is 30s. The failure stop uses that same budget.
		require.WithinDuration(t, time.Now().Add(30*time.Second), deadline, 2*time.Second)
		if stops == 1 {
			<-ctx.Done()
		}
	}).Return(context.DeadlineExceeded)

	started := time.Now()
	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, eng, image, "worker-1"))
	require.EqualError(t, err, usercopy.InterviewNotStopped())
	require.GreaterOrEqual(t, time.Since(started), 30*time.Second)
	require.Equal(t, 2, stops)
	for _, write := range conn.serviceStatuses() {
		require.NotEqual(t, pb.Service_Status_READY, write.status)
	}
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.InterviewNotStopped(), text)
}

func TestInstanceSanityCheckWaitsUntilTheWorkerAnswers(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	host, port := startInfoServer(t, &pb.Algorithm{Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)

	err := command.InstanceSanityCheck(context.Background(), sanityMessage(t, conn, eng, image, "worker-1"))
	require.NoError(t, err)
	require.Nil(t, conn.storedAlgorithm())
	_, _, wrote := conn.statusUpdate()
	require.False(t, wrote)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestInstanceSanityCheckTimesOutAndStops(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	conn := &recordingConn{image: image, host: "127.0.0.1", port: 1}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	err := command.InstanceSanityCheck(ctx, sanityMessage(t, conn, eng, image, "worker-1"))
	require.EqualError(t, err, usercopy.InterviewTimedOut())
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.InterviewTimedOut(), text)
	require.NotContains(t, text, "127.0.0.1")
	require.Nil(t, conn.storedAlgorithm())
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestUpdateServiceStatusWritesTheReason(t *testing.T) {
	conn := &recordingConn{image: "algo:local", rowStatus: pb.Service_Status_INTERVIEW, rowStatusSet: true}
	msg := new(stream.MockMessage)
	msg.On("MustGet", stream.DBDep).Return(conn)
	msg.On("ParsePayload", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		command := args.Get(0).(*st.UpdateServiceStatusCommand)
		command.Image = "algo:local"
		command.Status = pb.Service_Status_ERROR
		command.Reason = usercopy.InterviewNoInfo()
	})

	require.NoError(t, command.UpdateServiceStatus(context.Background(), msg))
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.InterviewNoInfo(), text)
}

func assertInterviewError(t *testing.T, conn *recordingConn, eng *container.MockEngine, image, sentence, logged string) {
	t.Helper()
	logs := captureCommandLog(t)
	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, eng, image, "worker-1"))
	require.EqualError(t, err, sentence)
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, sentence, text)
	require.Nil(t, conn.storedAlgorithm())
	for _, write := range conn.serviceStatuses() {
		require.NotEqual(t, pb.Service_Status_READY, write.status)
	}
	if logged != "" {
		require.Contains(t, logs.String(), logged)
		require.NotContains(t, text, logged)
	}
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func interviewMessage(t *testing.T, conn *recordingConn, eng container.Engine, image, id string) *stream.MockMessage {
	t.Helper()
	msg := new(stream.MockMessage)
	if !conn.rowStatusSet {
		conn.rowStatus = pb.Service_Status_INTERVIEW
		conn.rowStatusSet = true
	}
	msg.On("MustGet", stream.DBDep).Return(conn)
	msg.On("MustGet", dependency.ContainerDep).Return(eng)
	msg.On("ParsePayload", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*st.InstanceInterviewCommand)
		payload.ID = id
		payload.Image = image
	})
	return msg
}

func sanityMessage(t *testing.T, conn *recordingConn, eng container.Engine, image, id string) *stream.MockMessage {
	t.Helper()
	msg := new(stream.MockMessage)
	if !conn.rowStatusSet {
		conn.rowStatus = pb.Service_Status_INTERVIEW
		conn.rowStatusSet = true
	}
	msg.On("MustGet", stream.DBDep).Return(conn)
	msg.On("MustGet", dependency.ContainerDep).Return(eng)
	msg.On("ParsePayload", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*st.InstanceSanityCheckCommand)
		payload.IDs = []string{id}
		payload.Image = image
	})
	return msg
}

type infoServer struct {
	workerpb.UnimplementedWorkerServer
	algo *pb.Algorithm
	err  error
}

func (s *infoServer) GetServiceInfo(context.Context, *workerpb.GetServiceInfoRequest) (*workerpb.GetServiceInfoResponse, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &workerpb.GetServiceInfoResponse{Algorithm: s.algo}, nil
}

func startInfoServer(t *testing.T, algo *pb.Algorithm, callErr error) (string, int32) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	workerpb.RegisterWorkerServer(srv, &infoServer{algo: algo, err: callErr})
	go srv.Serve(lis) //nolint:errcheck
	t.Cleanup(srv.Stop)
	host, portText, err := net.SplitHostPort(lis.Addr().String())
	require.NoError(t, err)
	parsed, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return host, int32(parsed)
}

func algorithmExecIndex(conn *recordingConn) int {
	for i, call := range conn.execs {
		if strings.Contains(call.sql, "UPDATE service SET algorithm") {
			return i
		}
	}
	return -1
}

func statusExecIndex(conn *recordingConn, want pb.Service_Status_Status) int {
	for i, call := range conn.execs {
		if !strings.Contains(call.sql, "UPDATE service SET status") {
			continue
		}
		if call.args[1].(pb.Service_Status_Status) == want {
			return i
		}
	}
	return -1
}

type digestEngine struct {
	container.Engine
	digest string
	err    error
}

func (d digestEngine) ImageDigest(context.Context, string) (string, error) {
	return d.digest, d.err
}

func TestInterviewStoresRegistryDigestFromImageID(t *testing.T) {
	const image = "ghcr.io/acme/algo:v1"
	digest := "sha256:" + strings.Repeat("ab", 32)
	algo := &pb.Algorithm{
		FilePath:  "crossover.py",
		Functions: []*pb.Algorithm_Function{{Name: "rebalance"}},
	}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)
	runtime := digestEngine{Engine: eng, digest: "docker-pullable://ghcr.io/acme/algo@" + digest}

	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, runtime, image, "worker-1"))
	require.NoError(t, err)
	stored := conn.storedAlgorithm()
	require.NotNil(t, stored)
	var pinned string
	for _, call := range conn.execs {
		if strings.Contains(call.sql, "UPDATE service SET algorithm") && strings.Contains(call.sql, "image_digest") {
			pinned, _ = call.args[2].(string)
		}
	}
	require.Equal(t, digest, pinned)
}

func TestInstanceInterviewRefusesARemoteImageWithoutADigest(t *testing.T) {
	const image = "ghcr.io/acme/algo:v1"
	algo := &pb.Algorithm{
		FilePath:  "crossover.py",
		Functions: []*pb.Algorithm_Function{{Name: "rebalance"}},
	}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, eng, image, "worker-1"))
	require.EqualError(t, err, usercopy.InterviewNoDigest())
	require.Nil(t, conn.storedAlgorithm())

	conn = &recordingConn{image: image, host: host, port: port}
	localID := digestEngine{Engine: eng, digest: "docker://sha256:" + strings.Repeat("ab", 32)}
	err = command.InstanceInterview(context.Background(), interviewMessage(t, conn, localID, image, "worker-1"))
	require.EqualError(t, err, usercopy.InterviewNoDigest())
	require.Nil(t, conn.storedAlgorithm())

	conn = &recordingConn{image: image, host: host, port: port}
	runtime := digestEngine{Engine: eng, digest: "sha256:" + strings.Repeat("cd", 32)}
	pinnedImage := image + "@sha256:" + strings.Repeat("ab", 32)
	err = command.InstanceInterview(context.Background(), interviewMessage(t, conn, runtime, pinnedImage, "worker-1"))
	require.EqualError(t, err, usercopy.InterviewDigestMismatch())
	require.Nil(t, conn.storedAlgorithm())
}

func captureCommandLog(t *testing.T) *strings.Builder {
	t.Helper()
	var buf strings.Builder
	previous := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = previous })
	return &buf
}
