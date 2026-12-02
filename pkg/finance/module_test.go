package finance_test

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/fx"
	"google.golang.org/grpc"
)

type FinanceModuleTest struct {
	suite.Suite

	app *fx.App

	pool *pgxpool.Pool
}

func TestFinanceModule(t *testing.T) {
	suite.Run(t, new(FinanceModuleTest))
}

// listenOnFreePort binds 127.0.0.1:0 and leaves GRPC_PORT alone.
// SetupEnv pins that variable to 60066, and grpc.Module listens there
// in the backtest integration tests. Binding inside this helper would
// make a second call in the same test fail, or overwrite the first
// server's port, because t.Setenv is process-wide.
func listenOnFreePort(t *testing.T) net.Listener {
	t.Helper()

	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", "0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	return listener
}

// moduleGRPCPort is the GRPC_PORT value for listener. It does not set
// the process environment. SetupTest is the only caller that does.
func moduleGRPCPort(t *testing.T, listener net.Listener) string {
	t.Helper()

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	require.Equal(t, "127.0.0.1", tcpAddr.IP.String())
	require.NotZero(t, tcpAddr.Port)

	return strconv.Itoa(tcpAddr.Port)
}

// serveModuleListener is the serve path SetupTest starts. ErrServerStopped
// means Stop won the race and closed the listener.
func serveModuleListener(server *grpc.Server, listener net.Listener) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			panic(err)
		}
	}()

	return done
}

type runningModuleServer struct {
	listener net.Listener
	server   *grpc.Server
	grpcPort string
	done     <-chan struct{}
}

func startModuleServer(t *testing.T) runningModuleServer {
	t.Helper()

	listener := listenOnFreePort(t)
	server := grpc.NewServer()

	return runningModuleServer{
		listener: listener,
		server:   server,
		grpcPort: moduleGRPCPort(t, listener),
		done:     serveModuleListener(server, listener),
	}
}

// TestModuleServersListenTogether is the regression check: two module
// servers, each through listenOnFreePort and a grpc.Server on that
// listener, accept at the same time on different ports. Each server's
// GRPC_PORT value is the port it bound, not a shared environment value.
func TestModuleServersListenTogether(t *testing.T) {
	first := startModuleServer(t)
	second := startModuleServer(t)

	require.NotEqual(t, first.grpcPort, second.grpcPort)
	require.Equal(t, first.grpcPort, moduleGRPCPort(t, first.listener))
	require.Equal(t, second.grpcPort, moduleGRPCPort(t, second.listener))

	// Hold both connections. Closing the first before dialing the second
	// would not show that both are accepting together.
	firstConn := dialModuleServer(t, first.listener.Addr().String())
	secondConn := dialModuleServer(t, second.listener.Addr().String())
	require.NoError(t, firstConn.Close())
	require.NoError(t, secondConn.Close())

	stopModuleServer(t, first)
	stopModuleServer(t, second)
	requireRebound(t, first.grpcPort)
	requireRebound(t, second.grpcPort)
}

// Stop can run before Serve registers the listener. Closing after Stop is
// what makes the port bindable again in that order. Once Serve is accepting,
// Stop alone must release the port.
func TestStoppedModuleServerReleasesItsPort(t *testing.T) {
	t.Run("before serve", func(t *testing.T) {
		listener := listenOnFreePort(t)
		releaseModuleServer(t, listener, false)
	})

	t.Run("while serving", func(t *testing.T) {
		listener := listenOnFreePort(t)
		releaseModuleServer(t, listener, true)
	})
}

func releaseModuleServer(t *testing.T, listener net.Listener, waitUntilAccepting bool) {
	t.Helper()

	server := grpc.NewServer()
	running := runningModuleServer{
		listener: listener,
		server:   server,
		grpcPort: moduleGRPCPort(t, listener),
		done:     serveModuleListener(server, listener),
	}

	if waitUntilAccepting {
		waitUntilModuleServerAccepts(t, listener.Addr().String())
	}

	stopModuleServer(t, running)
	requireRebound(t, running.grpcPort)
}

func stopModuleServer(t *testing.T, running runningModuleServer) {
	t.Helper()

	running.server.Stop()
	// Serve may already have closed the listener. A second close is fine.
	_ = running.listener.Close()

	select {
	case <-running.done:
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after Stop")
	}
}

func requireRebound(t *testing.T, port string) {
	t.Helper()

	rebound, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	require.NoError(t, err)
	require.NoError(t, rebound.Close())
}

func waitUntilModuleServerAccepts(t *testing.T, address string) {
	t.Helper()

	require.NoError(t, dialModuleServer(t, address).Close())
}

func dialModuleServer(t *testing.T, address string) net.Conn {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	var dialErr error
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", address, 50*time.Millisecond)
		if err == nil {
			return conn
		}
		dialErr = err
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("server did not accept: %v", dialErr)

	return nil
}

func (test *FinanceModuleTest) SetupTest() {
	var err error

	test_helper.SetupEnvironment(test.T(), &test_helper.Containers{
		Postgres: true,
		NATS:     true,
	})

	test.pool, err = pgxpool.New(context.Background(), environment.GetPostgresURL())
	test.Require().NoError(err)
	err = repository.Recreate(context.Background(), test.pool)
	test.Require().NoError(err)

	listener := listenOnFreePort(test.T())
	// The only GRPC_PORT write. listenOnFreePort must not set it: a second
	// server in this process would otherwise replace this value.
	test.T().Setenv(environment.GRPCPort, moduleGRPCPort(test.T(), listener))
	grpcServer := grpc.NewServer()
	// SetupTest failing skips TearDownTest. Stop returns without closing a
	// listener Serve has not registered, so Close is what releases the port.
	test.T().Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})

	var marketdata supplier.Marketdata = supplier.NewMockMarketdata(test.T())
	test.app = fx.New(
		fx.Provide(
			func() *pgxpool.Pool {
				return test.pool
			},
			func() *grpc.Server {
				return grpcServer
			},
		),
		fx.Replace(fx.Annotate(marketdata, fx.As(new(supplier.Marketdata)))),
		fx.Invoke(
			func(lc fx.Lifecycle, gServer *grpc.Server) error {
				lc.Append(fx.Hook{
					OnStart: func(context.Context) error {
						serveModuleListener(gServer, listener)
						return nil
					},
					OnStop: func(context.Context) error {
						gServer.Stop()
						return nil
					},
				})
				return nil
			},
		),
		stream.Module,
		finance.Module,
	)
	test.Require().NoError(test.app.Start(context.TODO()))
}

func (test *FinanceModuleTest) TearDownTest() {
	test.NoError(test.app.Stop(context.Background()))
}

func (test *FinanceModuleTest) TestBlank() {}
