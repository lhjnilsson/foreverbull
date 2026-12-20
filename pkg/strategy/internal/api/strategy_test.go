package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	internalGrpc "github.com/lhjnilsson/foreverbull/internal/grpc"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	common "github.com/lhjnilsson/foreverbull/pkg/pb"
	financepb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	service "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy/service"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
	ss "github.com/lhjnilsson/foreverbull/pkg/strategy/internal/stream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/structpb"
)

type recordingRunner struct {
	added     []*pb.Deployment
	removed   []string
	addErr    error
	removeErr error
	onRemove  func()
}

func (r *recordingRunner) Add(_ context.Context, d *pb.Deployment) error {
	r.added = append(r.added, d)
	return r.addErr
}

func (r *recordingRunner) Remove(ctx context.Context, deploymentID string) error {
	r.removed = append(r.removed, deploymentID)
	if r.onRemove != nil {
		r.onRemove()
	}
	if r.removeErr != nil {
		return r.removeErr
	}
	return ctx.Err()
}

type stubTrading struct{}

func (stubTrading) GetPortfolio(context.Context) (*financepb.Portfolio, error) {
	return &financepb.Portfolio{}, nil
}

func (stubTrading) PlaceOrder(_ context.Context, order *financepb.Order) (*financepb.Order, error) {
	return order, nil
}

func (stubTrading) GetOrders(context.Context) ([]*financepb.Order, error) {
	return nil, nil
}

var _ supplier.Trading = stubTrading{}

type profileRegistry map[string]supplier.Trading

func (p profileRegistry) Get(name string) (supplier.Trading, bool) {
	if p == nil {
		return nil, false
	}
	client, ok := p[name]
	return client, ok
}

func paperProfiles() supplier.Registry {
	return profileRegistry{"alpaca-paper": stubTrading{}}
}

type StrategyServerTest struct {
	suite.Suite

	pgx      *pgxpool.Pool
	launcher *ss.MockExperimentLauncher
	runner   *recordingRunner

	listener     *bufconn.Listener
	server       *grpc.Server
	client       servicePb.StrategyServicerClient
	restoreQuote func()
}

func TestStrategyServer(t *testing.T) {
	suite.Run(t, new(StrategyServerTest))
}

func (test *StrategyServerTest) SetupSuite() {
	test_helper.SetupEnvironment(test.T(), &test_helper.Containers{
		Postgres: true,
	})
}

func (test *StrategyServerTest) SetupSubTest() {
	if test.pgx != nil {
		test.pgx.Close()
		test.pgx = nil
	}
	var err error
	test.pgx, err = pgxpool.New(context.Background(), environment.GetPostgresURL())
	test.Require().NoError(err)
	test.Require().NoError(repository.Recreate(context.Background(), test.pgx))

	test.launcher = new(ss.MockExperimentLauncher)
	test.runner = &recordingRunner{}
	test.restoreQuote = finance.SetQuoteReader(func(context.Context, string, string, string) (finance.Quote, error) {
		return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	path := filepath.Join(test.T().TempDir(), "profiles.yaml")
	test.Require().NoError(os.WriteFile(path, []byte("profiles:\n  - name: alpaca-paper\n    provider: alpaca\n    apiKey: key\n    apiSecret: secret\n"), 0o600))
	test.T().Setenv(environment.TradingProfilesFile, path)
	test.startServer(nil)
}

func (test *StrategyServerTest) startServer(profiles supplier.Registry) {
	if test.server != nil {
		test.server.Stop()
		test.server = nil
	}
	if test.listener != nil {
		_ = test.listener.Close()
		test.listener = nil
	}

	var err error
	test.listener = bufconn.Listen(1024 * 1024)
	test.server, err = internalGrpc.NewServer()
	test.Require().NoError(err)

	srv := api.NewStrategyServer(test.pgx, test.launcher, test.runner)
	if profiles != nil {
		srv = srv.WithProfiles(profiles)
	}
	servicePb.RegisterStrategyServicerServer(test.server, srv)

	server := test.server
	listener := test.listener
	go func() {
		_ = server.Serve(listener)
	}()

	resolver.SetDefaultScheme("passthrough")

	conn, err := grpc.NewClient("bufnet",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
			return test.listener.Dial()
		}),
	)
	test.Require().NoError(err)
	test.client = servicePb.NewStrategyServicerClient(conn)
}

func (test *StrategyServerTest) TearDownSubTest() {
	if test.restoreQuote != nil {
		test.restoreQuote()
		test.restoreQuote = nil
	}
	if test.server != nil {
		test.server.Stop()
	}
	if test.listener != nil {
		test.NoError(test.listener.Close())
	}
	// Each subtest opens its own pool. Leaving the previous one open
	// exhausts Postgres once the suite has enough cases.
	if test.pgx != nil {
		test.pgx.Close()
		test.pgx = nil
	}
}

func (test *StrategyServerTest) seedVersion(name, image string, status service.Service_Status_Status) *pb.Version {
	test.T().Helper()
	ctx := context.Background()
	_, err := test.pgx.Exec(ctx, `INSERT INTO service (image, status) VALUES ($1, $2)`, image, int(status))
	test.Require().NoError(err)

	test.storeAlgorithm(image, &service.Algorithm{
		FilePath:  "/algo.py",
		Functions: []*service.Algorithm_Function{{Name: "handle_data", ParallelExecution: true}},
	})

	strategies := repository.Strategy{Conn: test.pgx}
	_, err = strategies.Create(ctx, name, nil)
	test.Require().NoError(err)

	versions := repository.Version{Conn: test.pgx}
	version, err := versions.Create(ctx, name, image, nil)
	test.Require().NoError(err)
	return version
}

func (test *StrategyServerTest) storeAlgorithm(image string, algo *service.Algorithm) {
	test.T().Helper()
	raw, err := json.Marshal(algo)
	test.Require().NoError(err)
	_, err = test.pgx.Exec(context.Background(), `UPDATE service SET algorithm=$2 WHERE image=$1`, image, raw)
	test.Require().NoError(err)
}

func (test *StrategyServerTest) insertBacktest(name string) {
	test.T().Helper()
	_, err := test.pgx.Exec(context.Background(), `INSERT INTO backtest (name, benchmark) VALUES ($1, $2)`, name, "SPY")
	test.Require().NoError(err)
}

func (test *StrategyServerTest) insertPeriod(
	executionID, date string,
	portfolioValue, maxDrawdown, algorithmPeriodReturn float64,
	sharpe, benchmark *float64,
) {
	test.T().Helper()
	_, err := test.pgx.Exec(context.Background(), `
		INSERT INTO backtest_execution_period (
			backtest_execution, date, pnl, returns, portfolio_value,
			long_value, short_value, starting_exposure, ending_exposure, long_exposure, short_exposure,
			capital_used, gross_leverage, net_leverage,
			starting_value, ending_value, starting_cash, ending_cash,
			max_drawdown, max_leverage, excess_returns, treasury_period_return, algorithm_period_return,
			sharpe, benchmark_period_return
		) VALUES (
			$1, $2, 0, 0, $3,
			0, 0, 0, 0, 0, 0,
			0, 0, 0,
			0, 0, 0, 0,
			$4, 0, 0, 0, $5,
			$6, $7
		)`,
		executionID, date, portfolioValue, maxDrawdown, algorithmPeriodReturn, sharpe, benchmark,
	)
	test.Require().NoError(err)
}

func floatPtr(v float64) *float64 {
	return &v
}

func (test *StrategyServerTest) insertExecution(backtestName string) string {
	test.T().Helper()
	ctx := context.Background()
	var n int
	err := test.pgx.QueryRow(ctx, `SELECT COUNT(*) FROM backtest WHERE name=$1`, backtestName).Scan(&n)
	test.Require().NoError(err)
	if n == 0 {
		test.insertBacktest(backtestName)
	}

	var sessionID string
	err = test.pgx.QueryRow(ctx, `INSERT INTO session (backtest) VALUES ($1) RETURNING id`, backtestName).Scan(&sessionID)
	test.Require().NoError(err)

	var executionID string
	err = test.pgx.QueryRow(ctx,
		`INSERT INTO backtest_execution (session, start_date, end_date) VALUES ($1, $2, $3) RETURNING id`,
		sessionID, "2020-01-01", "2020-12-31",
	).Scan(&executionID)
	test.Require().NoError(err)
	return executionID
}

func recvAll(stream grpc.ServerStreamingClient[servicePb.CreateExperimentResponse]) ([]*servicePb.CreateExperimentResponse, error) {
	var out []*servicePb.CreateExperimentResponse
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, msg)
	}
}

const (
	strategyNeedsName = "A strategy needs a name, so nothing was created. " +
		"Run `fbull strategy create <name>` with a name that isn't blank."
	strategyNamedMeanRev = "There's already a strategy named 'mean-rev', so nothing was created. " +
		"Choose another name, or add a version to it with `fbull strategy version add mean-rev --image <image>`."
	versionNeedsName = "A version needs a strategy name, so nothing was added. " +
		"Run `fbull strategy version add <name> --image <image>` with the strategy's name."
	versionNeedsImageMeanRev = "A version needs a service image, so nothing was added to 'mean-rev'. " +
		"Run `fbull strategy version add mean-rev --image <image>` with an image from the Services page."
	versionStrategyMissing = "There's no strategy named 'missing', so nothing was added. " +
		"Create it with `fbull strategy create missing`, then add the version."
	versionImageMissing = "There's no service with image 'missing:image', so nothing was added to 'mean-rev'. " +
		"Register the image on the Services page, wait until it shows READY, " +
		"then run `fbull strategy version add mean-rev --image missing:image` again."
)

func (test *StrategyServerTest) TestCreateStrategy() {
	test.Run("success", func() {
		description := "  mean reversion  "
		rsp, err := test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{
			Name:        " mean-rev ",
			Description: &description,
		})
		test.Require().NoError(err)
		got := rsp.GetStrategy()
		test.Equal("mean-rev", got.GetName())
		test.Equal("mean reversion", got.GetDescription())
		test.NotEmpty(got.GetId())
		test.NotNil(got.GetCreatedAt())

		loaded, err := test.client.GetStrategy(context.Background(), &servicePb.GetStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)
		test.Equal(got.GetId(), loaded.GetStrategy().GetId())
		test.Equal("mean reversion", loaded.GetStrategy().GetDescription())
	})

	test.Run("blank description is omitted", func() {
		blank := "   "
		rsp, err := test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{
			Name:        "mean-rev",
			Description: &blank,
		})
		test.Require().NoError(err)
		test.Nil(rsp.GetStrategy().Description)
	})

	test.Run("blank name", func() {
		srv := api.NewStrategyServer(test.pgx, nil, nil)
		_, err := srv.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: ""})
		test.requireStatus(err, codes.InvalidArgument, strategyNeedsName)

		_, err = test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "   "})
		test.requireStatus(err, codes.InvalidArgument, strategyNeedsName)
	})

	test.Run("duplicate name", func() {
		_, err := test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)
		_, err = test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.requireStatus(err, codes.AlreadyExists, strategyNamedMeanRev)

		loaded, err := test.client.GetStrategy(context.Background(), &servicePb.GetStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)
		test.Equal("mean-rev", loaded.GetStrategy().GetName())
	})

	test.Run("control character and over-long name", func() {
		over := strings.Repeat("n", api.StrategyNameMaxRunes+1)
		runes := strings.Repeat("é", api.StrategyNameMaxRunes+1)
		cases := []struct {
			name string
			raw  string
			want string
		}{
			{name: "nul", raw: "mean\x00rev", want: usercopy.StrategyNameHasControl()},
			{name: "only nul", raw: "\x00", want: usercopy.StrategyNameHasControl()},
			{name: "newline", raw: "mean\nrev", want: usercopy.StrategyNameHasControl()},
			{name: "del", raw: "mean\u007frev", want: usercopy.StrategyNameHasControl()},
			{name: "c1", raw: "mean\u009frev", want: usercopy.StrategyNameHasControl()},
			{name: "nul past the cap", raw: strings.Repeat("n", api.StrategyNameMaxRunes) + "\x00", want: usercopy.StrategyNameHasControl()},
			{name: "too long", raw: over, want: usercopy.StrategyNameTooLong(utf8.RuneCountInString(over), api.StrategyNameMaxRunes)},
			{name: "too long in runes", raw: runes, want: usercopy.StrategyNameTooLong(api.StrategyNameMaxRunes+1, api.StrategyNameMaxRunes)},
		}
		for _, tc := range cases {
			_, err := test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: tc.raw})
			test.requireStatus(err, codes.InvalidArgument, tc.want)
			test.NotContains(status.Convert(err).Message(), "\x00", tc.name)
		}
		var n int
		err := test.pgx.QueryRow(context.Background(), `SELECT COUNT(*) FROM strategy`).Scan(&n)
		test.Require().NoError(err)
		test.Equal(0, n)
	})

	test.Run("name at the cap is stored", func() {
		name := strings.Repeat("é", api.StrategyNameMaxRunes)
		test.Greater(len(name), api.StrategyNameMaxRunes)
		rsp, err := test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "\n" + name + "\n"})
		test.Require().NoError(err)
		test.Equal(name, rsp.GetStrategy().GetName())

		loaded, err := test.client.GetStrategy(context.Background(), &servicePb.GetStrategyRequest{Name: name})
		test.Require().NoError(err)
		test.Equal(name, loaded.GetStrategy().GetName())
	})

	test.Run("storage is not configured", func() {
		srv := api.NewStrategyServer(nil, nil, nil)
		_, err := srv.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.requireStatus(err, codes.Internal, "strategy storage is not configured")
	})
}

func (test *StrategyServerTest) TestCreateVersion() {
	test.Run("success", func() {
		_, err := test.pgx.Exec(context.Background(), `INSERT INTO service (image, status) VALUES ($1, $2)`,
			"algo:local", int(service.Service_Status_READY))
		test.Require().NoError(err)
		_, err = test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)

		params, err := structpb.NewStruct(map[string]any{"lookback": 20.0})
		test.Require().NoError(err)
		rsp, err := test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: " mean-rev ",
			ServiceImage: " algo:local ",
			Parameters:   params,
		})
		test.Require().NoError(err)
		got := rsp.GetVersion()
		test.Equal(int32(1), got.GetRev())
		test.Equal("mean-rev", got.GetStrategyName())
		test.Equal("algo:local", got.GetServiceImage())
		test.NotEmpty(got.GetId())
		test.NotNil(got.GetCreatedAt())
		test.InEpsilon(20.0, got.GetParameters().GetFields()["lookback"].GetNumberValue(), 1e-9)

		second, err := test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev",
			ServiceImage: "algo:local",
		})
		test.Require().NoError(err)
		test.Equal(int32(2), second.GetVersion().GetRev())
		test.NotEqual(got.GetId(), second.GetVersion().GetId())
	})

	test.Run("image need not be READY", func() {
		_, err := test.pgx.Exec(context.Background(), `INSERT INTO service (image, status) VALUES ($1, $2)`,
			"algo:local", int(service.Service_Status_CREATED))
		test.Require().NoError(err)
		_, err = test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)

		rsp, err := test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev",
			ServiceImage: "algo:local",
		})
		test.Require().NoError(err)
		test.Equal(int32(1), rsp.GetVersion().GetRev())
	})

	test.Run("blank name and image", func() {
		srv := api.NewStrategyServer(test.pgx, nil, nil)
		_, err := srv.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "",
			ServiceImage: "algo:local",
		})
		test.requireStatus(err, codes.InvalidArgument, versionNeedsName)

		_, err = test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "   ",
			ServiceImage: "algo:local",
		})
		test.requireStatus(err, codes.InvalidArgument, versionNeedsName)

		_, err = srv.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev",
			ServiceImage: "   ",
		})
		test.requireStatus(err, codes.InvalidArgument, versionNeedsImageMeanRev)
	})

	test.Run("unknown strategy", func() {
		_, err := test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "missing",
			ServiceImage: "algo:local",
		})
		test.requireStatus(err, codes.NotFound, versionStrategyMissing)
	})

	test.Run("unknown image", func() {
		_, err := test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)
		_, err = test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev",
			ServiceImage: "missing:image",
		})
		test.requireStatus(err, codes.FailedPrecondition, versionImageMissing)
	})

	test.Run("control character and over-long name or image", func() {
		overName := strings.Repeat("n", api.StrategyNameMaxRunes+1)
		overImage := strings.Repeat("a", api.ServiceImageMaxRunes+1)
		cases := []struct {
			name    string
			request *servicePb.CreateVersionRequest
			want    string
		}{
			{
				name:    "nul in name",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean\x00rev", ServiceImage: "algo:local"},
				want:    usercopy.VersionStrategyNameHasControl(),
			},
			{
				name:    "only nul name",
				request: &servicePb.CreateVersionRequest{StrategyName: "\x00", ServiceImage: "algo:local"},
				want:    usercopy.VersionStrategyNameHasControl(),
			},
			{
				name:    "del in name",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean\u007frev", ServiceImage: "algo:local"},
				want:    usercopy.VersionStrategyNameHasControl(),
			},
			{
				name:    "c1 in name",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean\u009frev", ServiceImage: "algo:local"},
				want:    usercopy.VersionStrategyNameHasControl(),
			},
			{
				name:    "name too long",
				request: &servicePb.CreateVersionRequest{StrategyName: overName, ServiceImage: "algo:local"},
				want:    usercopy.VersionStrategyNameTooLong(api.StrategyNameMaxRunes+1, api.StrategyNameMaxRunes),
			},
			{
				name:    "nul in image",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo\x00:local"},
				want:    usercopy.VersionImageHasControl("mean-rev"),
			},
			{
				name:    "newline in image",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo\n:local"},
				want:    usercopy.VersionImageHasControl("mean-rev"),
			},
			{
				name:    "del in image",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo\u007f:local"},
				want:    usercopy.VersionImageHasControl("mean-rev"),
			},
			{
				name:    "c1 in image",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo\u009f:local"},
				want:    usercopy.VersionImageHasControl("mean-rev"),
			},
			{
				name:    "image too long",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: overImage},
				want:    usercopy.VersionImageTooLong("mean-rev", api.ServiceImageMaxRunes+1, api.ServiceImageMaxRunes),
			},
			{
				name:    "nul in image past the cap",
				request: &servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: strings.Repeat("a", api.ServiceImageMaxRunes) + "\x00"},
				want:    usercopy.VersionImageHasControl("mean-rev"),
			},
		}
		for _, tc := range cases {
			_, err := test.client.CreateVersion(context.Background(), tc.request)
			test.requireStatus(err, codes.InvalidArgument, tc.want)
			test.NotContains(status.Convert(err).Message(), "\x00", tc.name)
		}
		var n int
		err := test.pgx.QueryRow(context.Background(), `SELECT COUNT(*) FROM strategy_version`).Scan(&n)
		test.Require().NoError(err)
		test.Equal(0, n)
	})

	test.Run("image at the cap is stored", func() {
		image := strings.Repeat("a", api.ServiceImageMaxRunes)
		_, err := test.pgx.Exec(context.Background(), `INSERT INTO service (image, status) VALUES ($1, $2)`,
			image, int(service.Service_Status_READY))
		test.Require().NoError(err)
		_, err = test.client.CreateStrategy(context.Background(), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		test.Require().NoError(err)

		rsp, err := test.client.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: " mean-rev ",
			ServiceImage: "\n" + image + "\n",
		})
		test.Require().NoError(err)
		test.Equal(image, rsp.GetVersion().GetServiceImage())
		test.Equal(int32(1), rsp.GetVersion().GetRev())
	})

	test.Run("storage is not configured", func() {
		srv := api.NewStrategyServer(nil, nil, nil)
		_, err := srv.CreateVersion(context.Background(), &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev",
			ServiceImage: "algo:local",
		})
		test.requireStatus(err, codes.Internal, "strategy storage is not configured")
	})
}

func (test *StrategyServerTest) requireStatus(err error, code codes.Code, message string) {
	test.T().Helper()
	test.Require().Error(err)
	st, ok := status.FromError(err)
	test.True(ok)
	test.Equal(code, st.Code())
	test.Equal(message, st.Message())
}

func (test *StrategyServerTest) TestCreateExperiment() {
	test.Run("success", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		executionID := test.insertExecution("spy")

		test.launcher.On("Run", mock.Anything, mock.MatchedBy(func(in ss.RunInput) bool {
			return in.BacktestName == "spy" && in.ServiceImage == "algo:local"
		})).Return(&ss.RunOutput{ExecutionID: executionID}, nil)

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)

		msgs, err := recvAll(stream)
		test.Require().NoError(err)
		test.NotEmpty(msgs)
		last := msgs[len(msgs)-1]
		test.Equal(common.State_STATE_COMPLETED, last.GetQUEUED().GetState())
		test.Equal(common.State_STATE_COMPLETED, last.GetRUNNING().GetState())
		test.Equal(common.State_STATE_COMPLETED, last.GetCOMPLETED().GetState())
		test.Equal(pb.Experiment_COMPLETED, last.GetExperiment().GetStatus())
		test.Equal(executionID, last.GetExperiment().GetExecutionId())
		test.Equal("spy", last.GetExperiment().GetBacktestName())
	})

	test.Run("same version many backtests", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		spyExec := test.insertExecution("spy")
		euExec := test.insertExecution("eu")

		test.launcher.On("Run", mock.Anything, mock.MatchedBy(func(in ss.RunInput) bool {
			return in.BacktestName == "spy"
		})).Return(&ss.RunOutput{ExecutionID: spyExec}, nil).Once()
		test.launcher.On("Run", mock.Anything, mock.MatchedBy(func(in ss.RunInput) bool {
			return in.BacktestName == "eu"
		})).Return(&ss.RunOutput{ExecutionID: euExec}, nil).Once()

		for _, name := range []string{"spy", "eu"} {
			stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
				StrategyName: "mean-rev",
				VersionId:    version.Id,
				BacktestName: name,
			})
			test.Require().NoError(err)
			msgs, err := recvAll(stream)
			test.Require().NoError(err)
			test.Equal(name, msgs[len(msgs)-1].GetExperiment().GetBacktestName())
			test.Equal(pb.Experiment_COMPLETED, msgs[len(msgs)-1].GetExperiment().GetStatus())
		}

		listed, err := test.client.ListExperiments(context.Background(), &servicePb.ListExperimentsRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().NoError(err)
		test.Len(listed.Experiments, 2)
		names := []string{listed.Experiments[0].BacktestName, listed.Experiments[1].BacktestName}
		test.ElementsMatch([]string{"spy", "eu"}, names)
	})

	test.Run("interviewed algorithm reaches the run", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		test.storeAlgorithm("algo:local", &service.Algorithm{
			FilePath:  "/rebalance.py",
			Functions: []*service.Algorithm_Function{{Name: "rebalance", ParallelExecution: true}},
		})
		test.insertBacktest("spy")
		executionID := test.insertExecution("spy")

		test.launcher.On("Run", mock.Anything, mock.MatchedBy(func(in ss.RunInput) bool {
			functions := in.Algorithm.GetFunctions()
			return in.BacktestName == "spy" && in.ServiceImage == "algo:local" &&
				len(functions) == 1 && functions[0].GetName() == "rebalance" &&
				in.Algorithm.GetFilePath() == "/rebalance.py"
		})).Return(&ss.RunOutput{ExecutionID: executionID}, nil)

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		msgs, err := recvAll(stream)
		test.Require().NoError(err)
		test.Equal(pb.Experiment_COMPLETED, msgs[len(msgs)-1].GetExperiment().GetStatus())
		test.launcher.AssertExpectations(test.T())
	})

	test.Run("service has no algorithm", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		_, err := test.pgx.Exec(context.Background(), `UPDATE service SET algorithm = NULL WHERE image = $1`, "algo:local")
		test.Require().NoError(err)
		test.insertBacktest("spy")

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		_, err = stream.Recv()
		test.requireStatus(err, codes.FailedPrecondition, "The experiment wasn't started because service \"algo:local\" has no stored algorithm, so there's nothing to run. "+
			"Register the image again on the Services page, wait until it shows READY, "+
			"then run `fbull strategy experiment mean-rev` again with the same options.")
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
	})

	test.Run("algorithm with no functions", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		test.storeAlgorithm("algo:local", &service.Algorithm{FilePath: "/empty.py"})
		test.insertBacktest("spy")

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		_, err = stream.Recv()
		test.requireStatus(err, codes.FailedPrecondition, "The experiment wasn't started because service \"algo:local\" has no stored algorithm, so there's nothing to run. "+
			"Register the image again on the Services page, wait until it shows READY, "+
			"then run `fbull strategy experiment mean-rev` again with the same options.")
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
	})

	test.Run("service not ready", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_CREATED)
		test.insertBacktest("spy")

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		_, err = stream.Recv()
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "not READY")
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
	})

	test.Run("missing backtest", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "commodities",
		})
		test.Require().NoError(err)
		_, err = stream.Recv()
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.NotFound, st.Code())
		test.Equal("backtest 'commodities' wasn't found. Experiments don't load data on their own, so create it with `fbull backtest create`.", st.Message())
		test.NotContains(st.Message(), "do not")
		test.NotContains(st.Message(), "—")
		test.NotContains(st.Message(), "auto-ingest")
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
	})

	test.Run("launcher fails", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		test.insertBacktest("spy")
		test.launcher.On("Run", mock.Anything, mock.Anything).Return(nil, errors.New("engine down"))

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		msgs, err := recvAll(stream)
		test.Require().Error(err)
		test.NotEmpty(msgs)
		last := msgs[len(msgs)-1]
		test.Equal(pb.Experiment_FAILED, last.GetExperiment().GetStatus())
		test.Contains(last.GetExperiment().GetError(), "engine down")
		st, ok := status.FromError(err)
		test.Require().True(ok)
		test.Equal(codes.Internal, st.Code())
		test.Equal("Couldn't run experiment 'mean-rev': the backtest run failed. Run `fbenv status` to check that "+
			"the environment is running, then run `fbull strategy experiment mean-rev --backtest spy` again.", st.Message())
	})

	test.Run("service start sentence is what the client and the row show", func() {
		sentence := usercopy.ExperimentServiceNotStarted("mean-rev", "spy", "algo:local")
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		test.insertBacktest("spy")
		test.launcher.On("Run", mock.Anything, mock.Anything).Return(nil, errors.New(sentence)).Once()

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		msgs, err := recvAll(stream)
		test.Require().Error(err)
		last := msgs[len(msgs)-1]
		test.Equal(sentence, last.GetRUNNING().GetMessage())
		test.Equal(sentence, last.GetExperiment().GetError())
		test.NotContains(last.GetRUNNING().GetMessage(), "forbidden")
		test.NotContains(last.GetRUNNING().GetMessage(), "serviceaccount")
		test.NotContains(last.GetRUNNING().GetMessage(), "dial tcp")
		test.NotContains(last.GetExperiment().GetError(), "50055")
		test.NotContains(last.GetExperiment().GetError(), "also removing")
	})

	test.Run("version by rev", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		executionID := test.insertExecution("spy")
		test.launcher.On("Run", mock.Anything, mock.Anything).Return(&ss.RunOutput{ExecutionID: executionID}, nil)

		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionRev:   version.Rev,
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		msgs, err := recvAll(stream)
		test.Require().NoError(err)
		test.Equal(version.Id, msgs[len(msgs)-1].GetExperiment().GetVersionId())
	})
}

func (test *StrategyServerTest) TestGetAndListExperiments() {
	test.Run("get and list", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		executionID := test.insertExecution("spy")
		test.insertBacktest("eu")

		experiments := repository.Experiment{Conn: test.pgx}
		spy, err := experiments.Create(context.Background(), version.Id, "spy")
		test.Require().NoError(err)
		test.Require().NoError(experiments.SetExecutionID(context.Background(), spy.Id, executionID))
		test.Require().NoError(experiments.UpdateStatus(context.Background(), spy.Id, pb.Experiment_COMPLETED, nil))
		eu, err := experiments.Create(context.Background(), version.Id, "eu")
		test.Require().NoError(err)

		got, err := test.client.GetExperiment(context.Background(), &servicePb.GetExperimentRequest{
			ExperimentId: spy.Id,
		})
		test.Require().NoError(err)
		test.Equal(spy.Id, got.GetExperiment().GetId())
		test.Equal(executionID, got.GetExperiment().GetExecutionId())
		test.Require().NotNil(got.GrafanaPath)
		wantPath, err := api.GrafanaExecutionURL(environment.GetGrafanaURL(), executionID)
		test.Require().NoError(err)
		test.Equal(wantPath, *got.GrafanaPath)
		test.Contains(*got.GrafanaPath, "/d/ee9ep4jxtwkcgf?")
		test.Contains(*got.GrafanaPath, "var-execution="+executionID)
		test.Nil(got.LastPeriod)
		test.Nil(got.GetExperiment().GetStats())

		listed, err := test.client.ListExperiments(context.Background(), &servicePb.ListExperimentsRequest{
			StrategyName: "mean-rev",
		})
		test.Require().NoError(err)
		test.Len(listed.Experiments, 2)

		byBacktest, err := test.client.ListExperiments(context.Background(), &servicePb.ListExperimentsRequest{
			StrategyName: "mean-rev",
			BacktestName: "eu",
		})
		test.Require().NoError(err)
		test.Len(byBacktest.Experiments, 1)
		test.Equal(eu.Id, byBacktest.Experiments[0].Id)
	})

	test.Run("not found", func() {
		_, err := test.client.GetExperiment(context.Background(), &servicePb.GetExperimentRequest{
			ExperimentId: "missing",
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.NotFound, st.Code())
	})

	test.Run("joins last period stats", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		spyExec := test.insertExecution("spy")
		euExec := test.insertExecution("eu")
		test.insertPeriod(spyExec, "2020-01-02", 1000, -0.1, 0.01, floatPtr(0.5), nil)
		test.insertPeriod(spyExec, "2020-06-01", 1100, -0.2, 0.05, floatPtr(1.25), floatPtr(0.03))
		test.insertPeriod(euExec, "2020-06-01", 900, -0.15, 0.02, nil, floatPtr(0.01))
		test.insertBacktest("commodities")

		experiments := repository.Experiment{Conn: test.pgx}
		spy, err := experiments.Create(context.Background(), version.Id, "spy")
		test.Require().NoError(err)
		test.Require().NoError(experiments.SetExecutionID(context.Background(), spy.Id, spyExec))
		test.Require().NoError(experiments.UpdateStatus(context.Background(), spy.Id, pb.Experiment_COMPLETED, nil))
		eu, err := experiments.Create(context.Background(), version.Id, "eu")
		test.Require().NoError(err)
		test.Require().NoError(experiments.SetExecutionID(context.Background(), eu.Id, euExec))
		test.Require().NoError(experiments.UpdateStatus(context.Background(), eu.Id, pb.Experiment_COMPLETED, nil))
		queued, err := experiments.Create(context.Background(), version.Id, "commodities")
		test.Require().NoError(err)

		got, err := test.client.GetExperiment(context.Background(), &servicePb.GetExperimentRequest{
			ExperimentId: spy.Id,
		})
		test.Require().NoError(err)
		test.Require().NotNil(got.GetExperiment().GetStats())
		test.InDelta(1100, got.GetExperiment().GetStats().GetPortfolioValue(), 1e-9)
		test.InDelta(-0.2, got.GetExperiment().GetStats().GetMaxDrawdown(), 1e-9)
		test.InDelta(1.25, got.GetExperiment().GetStats().GetSharpe(), 1e-9)
		test.InDelta(0.05, got.GetExperiment().GetStats().GetAlgorithmPeriodReturn(), 1e-9)
		test.InDelta(0.03, got.GetExperiment().GetStats().GetBenchmarkPeriodReturn(), 1e-9)
		test.Require().NotNil(got.LastPeriod)
		test.Equal(int32(2020), got.LastPeriod.Date.Year)
		test.Equal(int32(6), got.LastPeriod.Date.Month)
		test.Equal(int32(1), got.LastPeriod.Date.Day)
		test.InDelta(1100, got.LastPeriod.PortfolioValue, 1e-9)
		test.InDelta(-0.2, got.LastPeriod.MaxDrawdown, 1e-9)
		test.Require().NotNil(got.LastPeriod.Sharpe)
		test.InDelta(1.25, *got.LastPeriod.Sharpe, 1e-9)
		test.InDelta(0.05, got.LastPeriod.AlgorithmPeriodReturn, 1e-9)
		test.Require().NotNil(got.LastPeriod.BenchmarkPeriodReturn)
		test.InDelta(0.03, *got.LastPeriod.BenchmarkPeriodReturn, 1e-9)

		listed, err := test.client.ListExperiments(context.Background(), &servicePb.ListExperimentsRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().NoError(err)
		test.Len(listed.Experiments, 3)
		byID := map[string]*pb.Experiment{}
		for _, e := range listed.Experiments {
			byID[e.Id] = e
		}

		test.Require().NotNil(byID[spy.Id].Stats)
		test.InDelta(1100, byID[spy.Id].Stats.PortfolioValue, 1e-9)
		test.InDelta(1.25, byID[spy.Id].Stats.GetSharpe(), 1e-9)
		test.Require().NotNil(byID[eu.Id].Stats)
		test.InDelta(900, byID[eu.Id].Stats.PortfolioValue, 1e-9)
		test.Nil(byID[eu.Id].Stats.Sharpe)
		test.InDelta(-0.15, byID[eu.Id].Stats.MaxDrawdown, 1e-9)
		test.Nil(byID[queued.Id].Stats)

		empty, err := test.client.GetExperiment(context.Background(), &servicePb.GetExperimentRequest{
			ExperimentId: queued.Id,
		})
		test.Require().NoError(err)
		test.Nil(empty.GetExperiment().GetStats())
		test.Nil(empty.LastPeriod)
		test.Nil(empty.GrafanaPath)
	})
}

func (test *StrategyServerTest) seedDeployableVersion(name, image string) *pb.Version {
	test.T().Helper()
	version := test.seedVersion(name, image, service.Service_Status_READY)
	test.insertBacktest("spy")
	experiments := repository.Experiment{Conn: test.pgx}
	created, err := experiments.Create(context.Background(), version.Id, "spy")
	test.Require().NoError(err)
	test.Require().NoError(experiments.UpdateStatus(context.Background(), created.Id, pb.Experiment_COMPLETED, nil))
	return version
}

const (
	deployNeedsRevision = "There's no version chosen for 'mean-rev', so the deployment wasn't started. " +
		"Run `fbull strategy deploy mean-rev` again with the same options plus `--rev <n>`, " +
		"where <n> is the number in the Version column of `fbull strategy status mean-rev`."
	experimentNeedsRevision = "There's no version chosen for 'mean-rev', so the experiment wasn't run. " +
		"Run `fbull strategy experiment mean-rev` again with the same options plus `--rev <n>`, " +
		"where <n> is the Rev shown by `fbull strategy version add`."
)

func (test *StrategyServerTest) TestDeployRefusesWhenNoRevisionIsChosen() {
	test.Run("a stored version is not assumed", func() {
		test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
		})
		test.requireStatus(err, codes.InvalidArgument, deployNeedsRevision)
		test.Empty(test.runner.added)
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_deployment`).Scan(&n))
		test.Zero(n)
	})

	test.Run("blank name", func() {
		_, err := test.pgx.Exec(context.Background(), `INSERT INTO strategy (name) VALUES ('')`)
		test.Require().NoError(err)
		srv := api.NewStrategyServer(test.pgx, test.launcher, test.runner)
		_, err = srv.Deploy(context.Background(), &servicePb.DeployRequest{StrategyName: ""})
		test.requireStatus(err, codes.InvalidArgument, usercopy.DeployNeedsName())
		test.Empty(test.runner.added)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_deployment`).Scan(&n))
		test.Zero(n)
	})
}

func (test *StrategyServerTest) TestCreateExperimentRefusesWhenNoRevisionIsChosen() {
	test.Run("a stored version is not assumed", func() {
		test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		test.insertBacktest("spy")
		stream, err := test.client.CreateExperiment(context.Background(), &servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			BacktestName: "spy",
		})
		test.Require().NoError(err)
		_, err = stream.Recv()
		test.requireStatus(err, codes.InvalidArgument, experimentNeedsRevision)
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_experiment`).Scan(&n))
		test.Zero(n)
	})

	test.Run("blank name", func() {
		_, err := test.pgx.Exec(context.Background(), `INSERT INTO strategy (name) VALUES ('')`)
		test.Require().NoError(err)
		srv := api.NewStrategyServer(test.pgx, test.launcher, test.runner)
		err = srv.CreateExperiment(&servicePb.CreateExperimentRequest{
			StrategyName: "",
			BacktestName: "spy",
		}, &experimentStream{ctx: context.Background()})
		test.requireStatus(err, codes.InvalidArgument, usercopy.ExperimentNeedsName())
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_experiment`).Scan(&n))
		test.Zero(n)
	})
}

func (test *StrategyServerTest) TestDeployRefusesALondonListing() {
	test.Run("one symbol", func() {
		var calls []string
		restore := finance.SetQuoteReader(func(_ context.Context, _, _, symbol string) (finance.Quote, error) {
			calls = append(calls, symbol)
			if strings.EqualFold(symbol, "VOD.L") {
				return finance.Quote{Exchange: "LSE", Currency: "GBP", Reported: true}, nil
			}
			return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
		})
		defer restore()
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Symbols:      []string{"VOD.L"},
		})
		test.Require().EqualError(err, "rpc error: code = FailedPrecondition desc = Couldn't start deployment 'mean-rev': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. The deployment wasn't started. Remove VOD.L from --symbols, then run `fbull strategy deploy mean-rev` again with the same options.")
		test.Equal([]string{"VOD.L"}, calls)
		test.Empty(test.runner.added)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_deployment`).Scan(&n))
		test.Zero(n)
	})

	test.Run("several symbols", func() {
		var calls []string
		restore := finance.SetQuoteReader(func(_ context.Context, _, _, symbol string) (finance.Quote, error) {
			calls = append(calls, symbol)
			switch strings.ToUpper(symbol) {
			case "VOD.L":
				return finance.Quote{Exchange: "LSE", Currency: "GBP", Reported: true}, nil
			case "BMW.DE":
				return finance.Quote{Exchange: "GER", Currency: "EUR", Reported: true}, nil
			default:
				return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
			}
		})
		defer restore()
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Symbols:      []string{"VOD.L", "BMW.DE"},
		})
		test.Require().EqualError(err, "rpc error: code = FailedPrecondition desc = Couldn't start deployment 'mean-rev': 2 symbols aren't US-listed in USD: BMW.DE (Xetra, EUR), VOD.L (London, GBP). Global markets aren't supported yet. The deployment wasn't started. Remove them from --symbols, then run `fbull strategy deploy mean-rev` again with the same options.")
		test.Equal([]string{"VOD.L", "BMW.DE"}, calls)
		test.Empty(test.runner.added)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_deployment`).Scan(&n))
		test.Zero(n)
	})
}

func (test *StrategyServerTest) TestDeployRefusesAnUnknownSymbol() {
	test.Run("unknown symbol", func() {
		restore := finance.SetQuoteReader(func(_ context.Context, _, _, symbol string) (finance.Quote, error) {
			if symbol == "NOPE" {
				return finance.Quote{}, finance.ErrUnknownSymbol
			}
			return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
		})
		defer restore()
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Symbols:      []string{"NOPE"},
		})
		test.Require().EqualError(err, "rpc error: code = FailedPrecondition desc = Couldn't start deployment 'mean-rev': yahoo doesn't know the symbol NOPE. The deployment wasn't started. Check NOPE, or remove it from --symbols, then run `fbull strategy deploy mean-rev` again with the same options.")
		test.Empty(test.runner.added)
		var n int
		test.Require().NoError(test.pgx.QueryRow(context.Background(), `SELECT count(*) FROM strategy_deployment`).Scan(&n))
		test.Zero(n)
	})
}

func (test *StrategyServerTest) TestDeploy() {
	test.Run("defaults paper dry-run", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")

		rsp, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Symbols:      []string{"AAPL"},
		})
		test.Require().NoError(err)
		d := rsp.GetDeployment()
		test.Equal(pb.Deployment_PAPER, d.GetMode())
		test.True(d.GetDryRun())
		test.False(d.GetSkipMissed())
		test.Empty(d.GetBackend())
		test.Equal("XNYS", d.GetCalendarCode())
		test.Equal(pb.Deployment_SESSION_CLOSE, d.GetScheduleKind())
		test.Equal(pb.Deployment_RUNNING, d.GetStatus())
		test.Equal([]string{"AAPL"}, d.GetSymbols())
		test.Require().Len(test.runner.added, 1)
		test.Equal(d.Id, test.runner.added[0].Id)
	})

	test.Run("stores skip_missed when set", func() {
		version := test.seedDeployableVersion("skip-missed", "algo:local")
		on := true
		rsp, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "skip-missed",
			VersionId:    version.Id,
			SkipMissed:   &on,
		})
		test.Require().NoError(err)
		test.True(rsp.GetDeployment().GetSkipMissed())
		test.Require().Len(test.runner.added, 1)
		test.True(test.runner.added[0].GetSkipMissed())
	})

	test.Run("rejects live", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Mode:         pb.Deployment_LIVE,
			Confirm:      true,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "live")
		test.Empty(test.runner.added)
	})

	test.Run("rejects live even with trading", func() {
		test.startServer(paperProfiles())
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := false
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Mode:         pb.Deployment_LIVE,
			DryRun:       &dry,
			Confirm:      true,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "live")
		test.Empty(test.runner.added)
	})

	test.Run("rejects dry_run false without confirm", func() {
		test.T().Setenv(environment.TradingEnabled, "true")
		test.startServer(paperProfiles())
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := false
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			DryRun:       &dry,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "confirm")
		test.Empty(test.runner.added)
	})

	test.Run("rejects dry_run false when trading disabled", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := false
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			DryRun:       &dry,
			Confirm:      true,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "TRADING_ENABLED")
		test.Empty(test.runner.added)
	})

	test.Run("allows paper dry_run false with confirm and trading", func() {
		test.T().Setenv(environment.TradingEnabled, "true")
		test.startServer(paperProfiles())
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := false
		rsp, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Backend:      "alpaca-paper",
			DryRun:       &dry,
			Confirm:      true,
			Symbols:      []string{"AAPL"},
		})
		test.Require().NoError(err)
		d := rsp.GetDeployment()
		test.Equal(pb.Deployment_PAPER, d.GetMode())
		test.False(d.GetDryRun())
		test.Equal("alpaca-paper", d.GetBackend())
		test.Equal(pb.Deployment_RUNNING, d.GetStatus())
		test.Require().Len(test.runner.added, 1)
		test.Equal(d.Id, test.runner.added[0].Id)
		test.False(test.runner.added[0].GetDryRun())
	})

	test.Run("rejects dry_run false with empty backend", func() {
		test.T().Setenv(environment.TradingEnabled, "true")
		test.startServer(paperProfiles())
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := false
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			DryRun:       &dry,
			Confirm:      true,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "profile")
		test.Empty(test.runner.added)
	})

	test.Run("rejects dry run with unknown backend", func() {
		test.startServer(paperProfiles())
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := true
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Backend:      "alpaca-papr",
			DryRun:       &dry,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Equal("There's no trading profile named 'alpaca-papr', so the deployment wasn't started. "+
			"Check the name against the trading profiles set up for foreverbull, then deploy again.", st.Message())
		test.Empty(test.runner.added)
	})

	test.Run("rejects dry run when the broker has no profiles", func() {
		test.startServer(nil)
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := true
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Backend:      "alpaca-papr",
			DryRun:       &dry,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Equal("This broker has no trading profiles set up, so it can't use 'alpaca-papr' and the deployment wasn't started. "+
			"Deploy without a trading profile to dry-run from an empty portfolio, or set up the profile, then deploy again.", st.Message())
		test.Empty(test.runner.added)
	})

	test.Run("rejects dry_run false with unknown backend", func() {
		test.T().Setenv(environment.TradingEnabled, "true")
		test.startServer(paperProfiles())
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		dry := false
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Backend:      "no-such",
			DryRun:       &dry,
			Confirm:      true,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "no-such")
		test.Empty(test.runner.added)
	})

	test.Run("requires completed experiment", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "completed experiment")
	})

	test.Run("one running deployment per strategy", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().NoError(err)

		_, err = test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().Error(err)
		st, ok := status.FromError(err)
		test.True(ok)
		test.Equal(codes.FailedPrecondition, st.Code())
		test.Contains(st.Message(), "already has a running deployment")
	})
}

func (test *StrategyServerTest) TestStopAndListDeploymentRuns() {
	test.Run("stop is idempotent and lists runs", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		deployed, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			Symbols:      []string{"SPY"},
		})
		test.Require().NoError(err)

		runs := repository.DeploymentRun{Conn: test.pgx}
		_, err = runs.Create(context.Background(), deployed.Deployment.Id,
			&common.Date{Year: 2024, Month: 3, Day: 4}, nil, false, nil)
		test.Require().NoError(err)

		stopped, err := test.client.StopDeployment(context.Background(), &servicePb.StopDeploymentRequest{
			StrategyName: "mean-rev",
		})
		test.Require().NoError(err)
		test.Equal(pb.Deployment_STOPPED, stopped.GetDeployment().GetStatus())
		test.Equal([]string{deployed.Deployment.Id}, test.runner.removed)

		again, err := test.client.StopDeployment(context.Background(), &servicePb.StopDeploymentRequest{
			StrategyName: "mean-rev",
		})
		test.Require().NoError(err)
		test.Equal(pb.Deployment_STOPPED, again.GetDeployment().GetStatus())

		listed, err := test.client.ListDeploymentRuns(context.Background(), &servicePb.ListDeploymentRunsRequest{
			StrategyName: "mean-rev",
		})
		test.Require().NoError(err)
		test.Len(listed.Runs, 1)
		test.Equal(deployed.Deployment.Id, listed.Runs[0].DeploymentId)
		test.False(listed.Runs[0].Skipped)

		deps, err := test.client.ListDeployments(context.Background(), &servicePb.ListDeploymentsRequest{
			StrategyName: "mean-rev",
		})
		test.Require().NoError(err)
		test.Require().Len(deps.Deployments, 1)
		test.Equal(deployed.Deployment.Id, deps.Deployments[0].GetId())
	})
}

// A runner that can't start the loop leaves the deployment ERROR with the
// cause, and the caller gets the sentence naming the deployment.
func (test *StrategyServerTest) TestDeployRunnerAddFails() {
	test.Run("runner add fails", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		test.runner.addErr = errors.New("loop table full")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		st, ok := status.FromError(err)
		test.Require().True(ok)
		test.Equal(codes.Internal, st.Code())
		test.Equal("Couldn't start deployment 'mean-rev'. Run `fbenv status` to check that the environment is running, "+
			"then run `fbull strategy deploy mean-rev` again.", st.Message())

		deployments := repository.Deployment{Conn: test.pgx}
		list, err := deployments.List(context.Background(), "mean-rev")
		test.Require().NoError(err)
		test.Require().Len(list, 1)
		test.Equal(pb.Deployment_ERROR, list[0].GetStatus())
		test.Equal("loop table full", list[0].GetError())
	})
}

// A runner that can't start and an ERROR that can't be saved either: the
// row still reads RUNNING, so the sentence says so and stops it first.
func (test *StrategyServerTest) TestDeployRunnerAddFailsAndErrorNotStored() {
	test.Run("error not stored", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.pgx.Exec(context.Background(), `
			CREATE OR REPLACE FUNCTION refuse_deployment_error() RETURNS trigger AS $$
			BEGIN RAISE EXCEPTION 'disk full'; END $$ LANGUAGE plpgsql;
			CREATE TRIGGER refuse_deployment_error BEFORE UPDATE ON strategy_deployment
			FOR EACH ROW WHEN (NEW.error IS NOT NULL) EXECUTE FUNCTION refuse_deployment_error();`)
		test.Require().NoError(err)
		test.runner.addErr = errors.New("loop table full")

		_, err = test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		st, ok := status.FromError(err)
		test.Require().True(ok)
		test.Equal(codes.Internal, st.Code())
		test.Equal("Couldn't start deployment 'mean-rev', and the failure couldn't be saved, so the deployment still shows as running. "+
			"Run `fbenv status` to check that the environment is running, "+
			"then run `fbull strategy stop mean-rev`, then `fbull strategy deploy mean-rev`.", st.Message())

		deployments := repository.Deployment{Conn: test.pgx}
		list, err := deployments.List(context.Background(), "mean-rev")
		test.Require().NoError(err)
		test.Require().Len(list, 1)
		test.Equal(pb.Deployment_RUNNING, list[0].GetStatus())
	})
}

// experimentStream is a CreateExperiment server stream whose Send fails
// on call failAt (1-based; 0 never fails).
type experimentStream struct {
	grpc.ServerStream
	ctx    context.Context
	sends  int
	failAt int
}

func (s *experimentStream) Context() context.Context { return s.ctx }

func (s *experimentStream) Send(*servicePb.CreateExperimentResponse) error {
	s.sends++
	if s.sends == s.failAt {
		return errors.New("client went away")
	}
	return nil
}

// A RUNNING step that can't be sent stops the experiment before the run,
// and the row is FAILED instead of left RUNNING.
func (test *StrategyServerTest) TestCreateExperimentRunningNotSent() {
	test.Run("running not sent", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		test.insertBacktest("spy")
		srv := api.NewStrategyServer(test.pgx, test.launcher, test.runner)

		err := srv.CreateExperiment(&servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		}, &experimentStream{ctx: context.Background(), failAt: 3})
		st, ok := status.FromError(err)
		test.Require().True(ok)
		test.Equal(codes.Internal, st.Code())
		test.Equal("Couldn't run experiment 'mean-rev': fbull couldn't be told the run had started. "+
			"Run `fbenv status` to check that the environment is running, "+
			"then run `fbull strategy experiment mean-rev --backtest spy` again.", st.Message())
		test.launcher.AssertNotCalled(test.T(), "Run", mock.Anything, mock.Anything)

		experiments := repository.Experiment{Conn: test.pgx}
		list, err := experiments.List(context.Background(), "mean-rev", "", "")
		test.Require().NoError(err)
		test.Require().Len(list, 1)
		test.Equal(pb.Experiment_FAILED, list[0].GetStatus())
		test.Equal("send running: client went away", list[0].GetError())
	})
}

// A client that goes away during the run still gets the row COMPLETED with
// its execution: neither write runs on the request's context.
func (test *StrategyServerTest) TestCreateExperimentCompletesAfterClientLeft() {
	test.Run("client left during run", func() {
		version := test.seedVersion("mean-rev", "algo:local", service.Service_Status_READY)
		executionID := test.insertExecution("spy")
		srv := api.NewStrategyServer(test.pgx, test.launcher, test.runner)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		test.launcher.On("Run", mock.Anything, mock.Anything).
			Run(func(mock.Arguments) { cancel() }).
			Return(&ss.RunOutput{ExecutionID: executionID}, nil)

		err := srv.CreateExperiment(&servicePb.CreateExperimentRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
			BacktestName: "spy",
		}, &experimentStream{ctx: ctx})
		test.Require().Error(err)

		experiments := repository.Experiment{Conn: test.pgx}
		list, err := experiments.List(context.Background(), "mean-rev", "", "")
		test.Require().NoError(err)
		test.Require().Len(list, 1)
		test.Equal(pb.Experiment_COMPLETED, list[0].GetStatus())
		test.Equal(executionID, list[0].GetExecutionId())
	})
}

// A runner that can't stop the loop fails StopDeployment with a sentence
// instead of reporting a clean stop.
func (test *StrategyServerTest) TestStopDeploymentRunnerRemoveFails() {
	test.Run("runner remove fails", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().NoError(err)
		test.runner.removeErr = errors.New("loop is busy")

		_, err = test.client.StopDeployment(context.Background(), &servicePb.StopDeploymentRequest{
			StrategyName: "mean-rev",
		})
		st, ok := status.FromError(err)
		test.Require().True(ok)
		test.Equal(codes.Internal, st.Code())
		test.Equal("Couldn't stop deployment 'mean-rev'. Run `fbenv status` to check that the environment is running, "+
			"then run `fbull strategy stop mean-rev` again.", st.Message())

		// The loop didn't stop, so the row isn't STOPPED either.
		deployments := repository.Deployment{Conn: test.pgx}
		list, err := deployments.List(context.Background(), "mean-rev")
		test.Require().NoError(err)
		test.Require().Len(list, 1)
		test.Equal(pb.Deployment_RUNNING, list[0].GetStatus())
	})
}

// A client that goes away while the loop stops still gets the row STOPPED:
// neither the wait for the loop nor the STOPPED write runs on the request's
// context.
func (test *StrategyServerTest) TestStopDeploymentStopsAfterClientLeft() {
	test.Run("client left during stop", func() {
		version := test.seedDeployableVersion("mean-rev", "algo:local")
		_, err := test.client.Deploy(context.Background(), &servicePb.DeployRequest{
			StrategyName: "mean-rev",
			VersionId:    version.Id,
		})
		test.Require().NoError(err)
		srv := api.NewStrategyServer(test.pgx, test.launcher, test.runner)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		test.runner.onRemove = cancel

		rsp, err := srv.StopDeployment(ctx, &servicePb.StopDeploymentRequest{StrategyName: "mean-rev"})
		test.Require().NoError(err)
		test.Equal(pb.Deployment_STOPPED, rsp.GetDeployment().GetStatus())

		deployments := repository.Deployment{Conn: test.pgx}
		list, err := deployments.List(context.Background(), "mean-rev")
		test.Require().NoError(err)
		test.Require().Len(list, 1)
		test.Equal(pb.Deployment_STOPPED, list[0].GetStatus())
	})
}
