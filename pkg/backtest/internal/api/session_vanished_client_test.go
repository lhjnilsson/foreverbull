package api

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/worker"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// A client that stops reading and writing, without closing, is the shape of
// a vanished connection. The session server's keepalive closes it, cancels
// the stream, and aborts the running execution. The timings here are the
// test's. Production stays at SessionKeepaliveTime and SessionKeepaliveTimeout.
func TestVanishedClientIsAbortedByKeepalive(t *testing.T) {
	require.Equal(t, 50*time.Second, SessionKeepaliveTime)
	require.Equal(t, 10*time.Second, SessionKeepaliveTimeout)

	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))

	backtests := repository.Backtest{Conn: pool}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name:     "backtest",
		Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
		}},
	})
	require.NoError(t, err)
	sessions := repository.Session{Conn: pool}
	session, err := sessions.Create(ctx, "backtest")
	require.NoError(t, err)
	executions := repository.Execution{Conn: pool}
	execution, err := executions.Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 31},
	}, nil)
	require.NoError(t, err)
	require.Equal(t, backtest.ExecutionStatus_EXECUTION_STATUS_RUNNING, execution.GetStatus())

	hold := &holdSession{
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(hold.release) }) }

	server := &grpcSessionServer{
		session:         session,
		db:              pool,
		backtestSession: hold,
		activity:        make(chan bool, ActivityBufferSize),
	}
	// One second is the shortest interval grpc will send. The timeout is
	// only how long an unanswered ping is allowed to sit.
	const keepaliveTime = time.Second
	const keepaliveTimeout = 200 * time.Millisecond
	grpcServer := grpc.NewServer(
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    keepaliveTime,
			Timeout: keepaliveTimeout,
		}),
		grpc.StatsHandler(sessionStats{onEnd: server.clientGone}),
	)
	servicePb.RegisterSessionServicerServer(grpcServer, server)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		release()
		// GracefulStop waits for the handler. Stop does not, and the
		// handler still writes the run's status after release.
		grpcServer.GracefulStop()
		_ = listener.Close()
	})

	var (
		dialOnce sync.Mutex
		dialed   bool
		frozen   *frozenConn
	)
	clientConn, err := grpc.NewClient("passthrough:///"+listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			dialOnce.Lock()
			defer dialOnce.Unlock()
			if dialed {
				return nil, errors.New("the vanished-client test dials once")
			}
			dialed = true
			raw, dialErr := net.Dial("tcp", listener.Addr().String())
			if dialErr != nil {
				return nil, dialErr
			}
			frozen = newFrozenConn(raw)
			return frozen, nil
		}),
	)
	require.NoError(t, err)
	client := servicePb.NewSessionServicerClient(clientConn)
	// Release the handler before stopping the server. Stop waits until the
	// handler returns, and the handler is parked on release.
	t.Cleanup(func() {
		release()
		if frozen != nil {
			_ = frozen.Close()
		}
		_ = clientConn.Close()
		grpcServer.GracefulStop()
		_ = listener.Close()
	})

	go func() {
		stream, runErr := client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{
			ExecutionId: execution.GetId(),
		})
		if runErr != nil {
			return
		}
		_, _ = stream.Recv()
	}()

	select {
	case <-hold.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not start")
	}
	require.NotNil(t, frozen)
	frozen.Freeze()

	var (
		lastStatus = backtest.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED
		lastReason string
		gotCancel  bool
	)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-hold.canceled:
			gotCancel = true
		default:
		}
		stored, readErr := executions.Get(context.Background(), execution.GetId())
		if readErr == nil {
			lastStatus = stored.GetStatus()
			lastReason = stored.GetStatusReason()
		}
		if gotCancel && lastStatus == backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED &&
			lastReason == usercopy.ExecutionClientLost() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	require.True(t, gotCancel, "stream context was not canceled; status %s reason %q", lastStatus, lastReason)
	require.Equal(t, backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED, lastStatus)
	require.Equal(t, usercopy.ExecutionClientLost(), lastReason)
}

// holdSession blocks in the run until release, and reports when the stream
// context is canceled. It does not return on that cancel, so the handler
// does not write a status of its own before the connection-end hook does.
type holdSession struct {
	entered    chan struct{}
	release    chan struct{}
	canceled   chan struct{}
	onceEnter  sync.Once
	onceCancel sync.Once
}

func (h *holdSession) RunBacktest(ctx context.Context, _ *backtest.Execution, _ worker.Pool) (chan *servicePb.RunExecutionResponse, error) {
	h.onceEnter.Do(func() { close(h.entered) })
	go func() {
		<-ctx.Done()
		h.onceCancel.Do(func() { close(h.canceled) })
	}()
	<-h.release
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	periods := make(chan *servicePb.RunExecutionResponse)
	close(periods)
	return periods, nil
}

func (h *holdSession) GetResult(context.Context, string) (*servicePb.GetResultResponse, error) {
	return nil, errors.New("result was not asked for")
}

// frozenConn stops handing bytes to the caller when frozen, and does not
// close the socket. The peer stays open and unanswered.
type frozenConn struct {
	net.Conn
	frozen   atomic.Bool
	released chan struct{}
	once     sync.Once
}

func newFrozenConn(conn net.Conn) *frozenConn {
	return &frozenConn{Conn: conn, released: make(chan struct{})}
}

func (c *frozenConn) Freeze() {
	c.frozen.Store(true)
}

func (c *frozenConn) Read(p []byte) (int, error) {
	for {
		if c.frozen.Load() {
			<-c.released
			return 0, io.EOF
		}
		_ = c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
		n, err := c.Conn.Read(p)
		if c.frozen.Load() {
			<-c.released
			return 0, io.EOF
		}
		if n > 0 {
			return n, nil
		}
		if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			continue
		}
		return 0, err
	}
}

func (c *frozenConn) Write(p []byte) (int, error) {
	if c.frozen.Load() {
		<-c.released
		return 0, io.EOF
	}
	return c.Conn.Write(p)
}

func (c *frozenConn) Close() error {
	c.once.Do(func() { close(c.released) })
	return c.Conn.Close()
}
