package api_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/engine"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	service_pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

type SessionTest struct {
	suite.Suite

	conn *pgxpool.Pool

	listener   *bufconn.Listener
	baseServer *grpc.Server
	activity   <-chan bool

	mockEngine        *engine.MockEngine
	mockEngineSession *engine.MockEngineSession
	client            servicePb.SessionServicerClient

	backtest *backtest.Backtest
	session  *backtest.Session
}

func TestSessionManual(t *testing.T) {
	suite.Run(t, new(SessionTest))
}

func (s *SessionTest) SetupSuite() {
	test_helper.SetupEnvironment(s.T(), &test_helper.Containers{
		Postgres: true,
	})

	var err error
	s.conn, err = pgxpool.New(context.Background(), environment.GetPostgresURL())
	s.Require().NoError(err)
}

func (s *SessionTest) TearDownSuite() {
}

func (s *SessionTest) SetupTest() {
	err := repository.Recreate(context.Background(), s.conn)
	s.Require().NoError(err)

	backtests := repository.Backtest{Conn: s.conn}
	backtest := backtest.Backtest{
		Name:     "backtest",
		Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{
			{StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1}, EndDate: &pb.Date{Year: 2024, Month: 12, Day: 31}},
		},
	}
	_, s.backtest, err = backtests.Create(context.Background(), &backtest)
	s.Require().NoError(err)
	sessions := repository.Session{Conn: s.conn}
	s.session, err = sessions.Create(context.TODO(), "backtest")
	s.Require().NoError(err)

	s.listener = bufconn.Listen(1024 * 1024)

	s.mockEngine = new(engine.MockEngine)
	s.mockEngineSession = new(engine.MockEngineSession)
	s.mockEngine.On("NewSession", mock.Anything, mock.Anything).Return(s.mockEngineSession, nil)

	s.baseServer, s.activity, err = api.NewGRPCSessionServer(s.session, s.conn, s.mockEngine)
	s.Require().NoError(err)

	go func() {
		if err := s.baseServer.Serve(s.listener); err != nil {
			log.Printf("error serving server: %v", err)
		}
	}()

	resolver.SetDefaultScheme("passthrough")

	conn, err := grpc.NewClient(s.listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
			return s.listener.Dial()
		}),
	)
	if err != nil {
		log.Printf("error connecting to server: %v", err)
	}

	s.client = servicePb.NewSessionServicerClient(conn)
}

func (s *SessionTest) TearDownTest() {
	err := s.listener.Close()
	if err != nil {
		s.Failf("error closing listener: %s", err.Error())
	}

	s.baseServer.Stop()
}

func (s *SessionTest) TestCreateExecution() {
	rsp, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Id:        "execution_123",
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().NoError(err)
	s.Require().NotNil(rsp)
	select {
	case <-s.activity:
	case <-time.After(5 * time.Second):
		s.Require().Fail("timeout waiting for activity")
	}
}

func (s *SessionTest) TestCreateExecutionRefusesALondonListing() {
	restore := finance.SetQuoteReader(func(_ context.Context, _, _, symbol string) (finance.Quote, error) {
		if strings.EqualFold(symbol, "VOD.L") {
			return finance.Quote{Exchange: "LSE", Currency: "GBP", Reported: true}, nil
		}
		return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()

	backtests := repository.Backtest{Conn: s.conn}
	_, _, err := backtests.Create(context.Background(), &backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "VOD.L", Enabled: true}},
		}},
	})
	s.Require().NoError(err)
	sessions := repository.Session{Conn: s.conn}
	session, err := sessions.Create(context.Background(), "uk-2024")
	s.Require().NoError(err)

	engineSession := new(engine.MockEngineSession)
	eng := new(engine.MockEngine)
	eng.On("NewSession", mock.Anything, mock.Anything).Return(engineSession, nil)
	grpcServer, _, err := api.NewGRPCSessionServer(session, s.conn, eng)
	s.Require().NoError(err)
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = grpcServer.Serve(listener) }()
	s.T().Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient(listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = conn.Close() })
	client := servicePb.NewSessionServicerClient(conn)

	_, err = client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().EqualError(err, "rpc error: code = FailedPrecondition desc = Couldn't run backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. Nothing was run. Delete it with `fbull backtest delete uk-2024`, remove VOD.L from the backtest file, then create it again with `fbull backtest create`.")
	engineSession.AssertNotCalled(s.T(), "RunBacktest", mock.Anything, mock.Anything, mock.Anything)
	var executions int
	s.Require().NoError(s.conn.QueryRow(context.Background(), `SELECT count(*) FROM backtest_execution`).Scan(&executions))
	s.Zero(executions)
}

func (s *SessionTest) TestPinnedNonUSSuffixRefusesInsteadOfARawError() {
	restore := finance.SetQuoteReader(func(context.Context, string, string, string) (finance.Quote, error) {
		return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	cases := []struct {
		name, provider, ticker, isin, market, mic, currency, symbol, detail string
	}{
		{name: "pin-st", provider: "stooq", ticker: "ERIC", isin: "SE0000108656", market: "SE", mic: "XSTO", currency: "SEK", symbol: "ERIC.ST", detail: "the .ST suffix isn't a US exchange"},
		{name: "pin-de", provider: "alpaca", ticker: "SAP", isin: "DE0007164600", market: "DE", mic: "XETR", currency: "EUR", symbol: "SAP.DE", detail: "Xetra, EUR"},
		{name: "pin-f", provider: "stooq", ticker: "SAP", isin: "DE0007164600", market: "DE", mic: "XFRA", currency: "EUR", symbol: "SAP.F", detail: "the .F suffix isn't a US exchange"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.pinNonUS(tc.name, tc.provider, tc.ticker, tc.isin, tc.market, tc.mic, tc.currency)
			client, session := s.sessionClient(tc.name)
			_, err := client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
				Session:   session.GetId(),
				StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
				EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
				Algorithm: &service_pb.Algorithm{},
			})
			sentence := "Couldn't run backtest '" + tc.name + "': " + tc.symbol + " is listed outside the US (" + tc.detail + "). Global markets aren't supported yet. Nothing was run. Delete it with `fbull backtest delete " + tc.name + "`, remove " + tc.symbol + " from the backtest file, then create it again with `fbull backtest create`."
			s.Require().EqualError(err, "rpc error: code = FailedPrecondition desc = "+sentence)
			s.NotContains(err.Error(), "MIC")
			s.NotContains(err.Error(), "provider symbol")
			var executions int
			s.Require().NoError(s.conn.QueryRow(context.Background(), `SELECT count(*) FROM backtest_execution WHERE session = $1`, session.GetId()).Scan(&executions))
			s.Zero(executions)
		})
	}
}

func (s *SessionTest) pinNonUS(name, provider, ticker, isin, market, mic, currency string) {
	s.T().Helper()
	ctx := context.Background()
	_, err := s.conn.Exec(ctx, `
		INSERT INTO market (code, country, currency, calendar, venue_order)
		VALUES ($1, $1, $2, $3, ARRAY[$3])
		ON CONFLICT (code) DO NOTHING`, market, currency, mic)
	s.Require().NoError(err)
	_, err = s.conn.Exec(ctx, `
		INSERT INTO instrument (id, isin, name) VALUES ($1, $1, $2)
		ON CONFLICT (id) DO NOTHING`, isin, ticker)
	s.Require().NoError(err)
	var listingID int64
	s.Require().NoError(s.conn.QueryRow(ctx, `
		INSERT INTO listing (instrument_id, market, mic, currency, valid_from)
		VALUES ($1, $2, $3, $4, '2010-01-01')
		RETURNING id`, isin, market, mic, currency).Scan(&listingID))
	_, err = s.conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		SELECT $1, 'ticker', 'US', $2, '2010-01-01', 'migration', '2010-01-02'
		 WHERE NOT EXISTS (
			SELECT 1 FROM instrument_identifier
			 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
			   AND value = $2 AND superseded_at IS NULL)`, isin, ticker)
	s.Require().NoError(err)
	backtests := repository.Backtest{Conn: s.conn}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name: name, Benchmark: ticker, Provider: provider,
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: ticker, Enabled: true}},
		}},
	})
	s.Require().NoError(err)
	var backtestID string
	s.Require().NoError(s.conn.QueryRow(ctx, `SELECT id FROM backtest WHERE name = $1`, name).Scan(&backtestID))
	_, err = s.conn.Exec(ctx, `
		INSERT INTO backtest_pin (backtest_id, backtest_name, instrument_id, isin, as_of, listing_id)
		VALUES ($1, $2, $3, $3, '2010-01-01', $4)`, backtestID, name, isin, listingID)
	s.Require().NoError(err)
}

func (s *SessionTest) sessionClient(name string) (servicePb.SessionServicerClient, *backtest.Session) {
	s.T().Helper()
	sessions := repository.Session{Conn: s.conn}
	session, err := sessions.Create(context.Background(), name)
	s.Require().NoError(err)
	eng := new(engine.MockEngine)
	eng.On("NewSession", mock.Anything, mock.Anything).Return(new(engine.MockEngineSession), nil)
	grpcServer, _, err := api.NewGRPCSessionServer(session, s.conn, eng)
	s.Require().NoError(err)
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = grpcServer.Serve(listener) }()
	s.T().Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient(listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = conn.Close() })
	return servicePb.NewSessionServicerClient(conn), session
}

func testISIN(symbol string) string {
	switch symbol {
	case "AAPL":
		return "US0378331005"
	case "SPY":
		return "US78462F1030"
	case "VOD.L":
		return "GB00BH4HKS39"
	default:
		return "US0000000001"
	}
}

func (s *SessionTest) seedSymbol(symbol, isin, name string) {
	s.T().Helper()
	ctx := context.Background()
	_, err := s.conn.Exec(ctx, `
		INSERT INTO instrument (id, isin, name) VALUES ($1, $1, $2)
		ON CONFLICT (id) DO NOTHING`, isin, name)
	s.Require().NoError(err)
	_, err = s.conn.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		SELECT $1, 'US', 'USD', '2010-01-01'
		 WHERE NOT EXISTS (SELECT 1 FROM listing WHERE instrument_id = $1)`, isin)
	s.Require().NoError(err)
	_, err = s.conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		SELECT $1, 'ticker', 'US', $2, '2010-01-01', 'migration', '2010-01-02'
		 WHERE NOT EXISTS (
			SELECT 1 FROM instrument_identifier
			 WHERE instrument_id = $1 AND scheme = 'ticker' AND superseded_at IS NULL)`, isin, symbol)
	s.Require().NoError(err)
	// A stored spelling is the one the manifest keeps. An exchange suffix
	// such as VOD.L is not rewritten into a US provider code.
	if !strings.Contains(symbol, ".") {
		return
	}
	_, err = s.conn.Exec(ctx, `
		INSERT INTO provider_symbol (instrument_id, listing_id, provider, symbol, from_date, evidence)
		SELECT l.instrument_id, l.id, p.provider, $2, '2010-01-01', 'migration'
		  FROM listing l
		 CROSS JOIN (VALUES ('yahoo'), ('stooq'), ('alpaca'), ('openfigi')) AS p(provider)
		 WHERE l.instrument_id = $1
		   AND NOT EXISTS (
			SELECT 1 FROM provider_symbol s
			 WHERE s.instrument_id = l.instrument_id AND s.provider = p.provider
			   AND s.from_date = '2010-01-01')`, isin, symbol)
	s.Require().NoError(err)
}

func (s *SessionTest) legacySession(name string, assets ...string) (servicePb.SessionServicerClient, *backtest.Session) {
	s.T().Helper()
	s.seedSymbol("SPY", testISIN("SPY"), "SPDR S&P 500")
	for _, symbol := range assets {
		s.seedSymbol(symbol, testISIN(symbol), symbol)
	}
	items := make([]*backtest.Backtest_Period_Asset, len(assets))
	for i, symbol := range assets {
		items[i] = &backtest.Backtest_Period_Asset{Symbol: symbol, Enabled: true}
	}
	backtests := repository.Backtest{Conn: s.conn}
	_, _, err := backtests.Create(context.Background(), &backtest.Backtest{
		Name: name, Benchmark: "SPY", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
			Assets:    items,
		}},
	})
	s.Require().NoError(err)
	sessions := repository.Session{Conn: s.conn}
	session, err := sessions.Create(context.Background(), name)
	s.Require().NoError(err)
	eng := new(engine.MockEngine)
	eng.On("NewSession", mock.Anything, mock.Anything).Return(new(engine.MockEngineSession), nil)
	grpcServer, _, err := api.NewGRPCSessionServer(session, s.conn, eng)
	s.Require().NoError(err)
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = grpcServer.Serve(listener) }()
	s.T().Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient(listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = conn.Close() })
	return servicePb.NewSessionServicerClient(conn), session
}

func (s *SessionTest) TestLegacyBacktestWithStoredBarsIsRefused() {
	client, session := s.legacySession("uk-2024", "VOD.L")
	_, err := s.conn.Exec(context.Background(), `CREATE TABLE IF NOT EXISTS asset (symbol text PRIMARY KEY)`)
	s.Require().NoError(err)
	_, err = s.conn.Exec(context.Background(), `INSERT INTO asset (symbol) VALUES ('VOD.L') ON CONFLICT DO NOTHING`)
	s.Require().NoError(err)
	_, err = s.conn.Exec(context.Background(), `CREATE TABLE IF NOT EXISTS ohlc (
		symbol text, open numeric, high numeric, low numeric, close numeric,
		volume bigint, time timestamp, provider text)`)
	s.Require().NoError(err)
	_, err = s.conn.Exec(context.Background(), `INSERT INTO ohlc (symbol, open, high, low, close, volume, time, provider)
		VALUES ('VOD.L', 1, 1, 1, 1, 1, '2024-01-02', 'yahoo')`)
	s.Require().NoError(err)
	restore := finance.SetQuoteReader(func(_ context.Context, _, _, symbol string) (finance.Quote, error) {
		if strings.EqualFold(symbol, "VOD.L") {
			return finance.Quote{Exchange: "LSE", Currency: "GBP", Reported: true}, nil
		}
		return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	sentence := "Couldn't run backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. Nothing was run. Delete it with `fbull backtest delete uk-2024`, remove VOD.L from the backtest file, then create it again with `fbull backtest create`."
	want := "rpc error: code = FailedPrecondition desc = " + sentence
	_, err = client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().EqualError(err, want)
	var checked bool
	s.Require().NoError(s.conn.QueryRow(context.Background(), `SELECT markets_checked FROM backtest WHERE name = 'uk-2024'`).Scan(&checked))
	s.False(checked)

	created, err := (&repository.Execution{Conn: s.conn}).Create(context.Background(), &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
	}, nil)
	s.Require().NoError(err)
	stream, err := client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{ExecutionId: created.GetId()})
	s.Require().NoError(err)
	_, err = stream.Recv()
	s.Require().EqualError(err, want)
	stored, err := (&repository.Execution{Conn: s.conn}).Get(context.Background(), created.GetId())
	s.Require().NoError(err)
	s.Equal(backtest.ExecutionStatus_EXECUTION_STATUS_FAILED, stored.GetStatus())
	s.Equal(sentence, stored.GetStatusReason())
}

func (s *SessionTest) TestUncheckedUSBacktestStoresTheDecision() {
	client, session := s.legacySession("us-2024", "AAPL")
	restore := finance.SetQuoteReader(func(context.Context, string, string, string) (finance.Quote, error) {
		return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	_, err := client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().NoError(err)
	var checked bool
	s.Require().NoError(s.conn.QueryRow(context.Background(), `SELECT markets_checked FROM backtest WHERE name = 'us-2024'`).Scan(&checked))
	s.True(checked)
}

func (s *SessionTest) TestUnknownSymbolDoesNotStoreTheDecision() {
	client, session := s.legacySession("us-2024", "NOPE")
	restore := finance.SetQuoteReader(func(_ context.Context, _, _, symbol string) (finance.Quote, error) {
		if strings.EqualFold(symbol, "NOPE") {
			return finance.Quote{}, finance.ErrUnknownSymbol
		}
		return finance.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	_, err := client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().NoError(err)
	var checked bool
	s.Require().NoError(s.conn.QueryRow(context.Background(), `SELECT markets_checked FROM backtest WHERE name = 'us-2024'`).Scan(&checked))
	s.False(checked)
}

func (s *SessionTest) TestCreateExecutionStoresUsedArguments() {
	rsp, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
		Algorithm: &service_pb.Algorithm{
			Functions: []*service_pb.Algorithm_Function{
				{
					Name: "rebalance",
					Parameters: []*service_pb.Algorithm_FunctionParameter{
						{Key: "fastperiod", Value: strp("12"), DefaultValue: strp("10"), ValueType: "int"},
						{Key: "slowperiod", DefaultValue: strp("26"), ValueType: "int"},
						{Key: "signalperiod", ValueType: "int"},
						{Key: "oversold", Value: strp(""), DefaultValue: strp("30"), ValueType: "int"},
					},
				},
				{Name: "screen"},
			},
		},
	})
	s.Require().NoError(err)
	s.Require().NotNil(rsp.GetExecution())

	select {
	case <-s.activity:
	case <-time.After(5 * time.Second):
		s.Require().Fail("timeout waiting for activity")
	}

	want := []*backtest.ExecutionFunction{
		{
			Name: "rebalance",
			Parameters: []*backtest.ExecutionFunction_Parameter{
				{Key: "fastperiod", Value: "12", ValueType: "int"},
				{Key: "slowperiod", Value: "26", ValueType: "int"},
				{Key: "signalperiod", Value: "", ValueType: "int"},
				{Key: "oversold", Value: "", ValueType: "int"},
			},
		},
		{Name: "screen", Parameters: []*backtest.ExecutionFunction_Parameter{}},
	}

	executions := repository.Execution{Conn: s.conn}
	stored, err := executions.GetFunctions(context.Background(), rsp.Execution.Id)
	s.Require().NoError(err)
	s.Len(stored, len(want))
	for i := range want {
		s.True(proto.Equal(want[i], stored[i]))
	}

	reader := api.NewBacktestServer(s.conn, nil, nil)
	got, err := reader.GetExecution(context.Background(), &servicePb.GetExecutionRequest{ExecutionId: rsp.Execution.Id})
	s.Require().NoError(err)
	s.Equal(rsp.Execution.Id, got.GetExecution().GetId())
	s.Equal(s.session.Id, got.GetExecution().GetSession())
	s.Equal("backtest", got.GetExecution().GetBacktest())
	s.Equal(int32(2024), got.GetExecution().GetStartDate().GetYear())
	s.Equal(int32(1), got.GetExecution().GetStartDate().GetMonth())
	s.Equal(int32(2), got.GetExecution().GetStartDate().GetDay())
	s.Equal(int32(2024), got.GetExecution().GetEndDate().GetYear())
	s.Equal(int32(6), got.GetExecution().GetEndDate().GetMonth())
	s.Equal(int32(30), got.GetExecution().GetEndDate().GetDay())
	s.Len(got.GetFunctions(), len(want))
	for i := range want {
		s.True(proto.Equal(want[i], got.GetFunctions()[i]))
	}
	s.Equal("yahoo", got.GetProvider())
}

func strp(v string) *string {
	return &v
}

func (s *SessionTest) TestRunExecution() {
	rsp, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Id:        "execution_123",
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().NoError(err)
	s.Require().NotNil(rsp)
	select {
	case <-s.activity:
	case <-time.After(5 * time.Second):
		s.Require().Fail("timeout waiting for activity")
	}

	executions := repository.Execution{Conn: s.conn}
	e := backtest.Execution{
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
	}
	execution, err := executions.Create(context.Background(), &e, nil)
	s.Require().NoError(err)

	ch := make(chan *servicePb.RunExecutionResponse, 5)
	ch <- &servicePb.RunExecutionResponse{}
	ch <- &servicePb.RunExecutionResponse{}
	ch <- &servicePb.RunExecutionResponse{}
	ch <- &servicePb.RunExecutionResponse{}
	ch <- &servicePb.RunExecutionResponse{}
	close(ch)
	s.mockEngineSession.On("RunBacktest", mock.Anything, mock.Anything, mock.Anything).Return(ch, nil)

	stream, err := s.client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{
		ExecutionId: execution.Id,
	})
	s.Require().NoError(err)
	s.Require().NotNil(stream)

	entries := 0

	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}

		s.Require().NoError(err)

		entries++
	}

	s.Require().Equal(5, entries)
}

func (s *SessionTest) TestRunExecutionCancelMarksAborted() {
	executions := repository.Execution{Conn: s.conn}
	execution, err := executions.Create(context.Background(), &backtest.Execution{
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
	}, nil)
	s.Require().NoError(err)
	s.mockEngineSession.On("RunBacktest", mock.Anything, mock.Anything, mock.Anything).
		Return(nil, context.Canceled).Once()

	stream, err := s.client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{ExecutionId: execution.Id})
	s.Require().NoError(err)
	_, err = stream.Recv()
	s.Require().Error(err)
	stored, err := executions.Get(context.Background(), execution.Id)
	s.Require().NoError(err)
	s.Equal(backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED, stored.GetStatus())
	s.Equal("The backtest run was canceled before it finished, and no result was saved. Run the same command again to start a new run.", stored.GetStatusReason())
}

// Zipline's sentence for a refused run reaches the client unchanged, through
// the server's client-facing interceptor, so fbull prints it as written.
func (s *SessionTest) TestRunExecutionShowsZiplinesRefusalAsWritten() {
	sentences := []string{
		"Couldn't run backtest 'backtest': the benchmark SPY has no prices on 3 trading days: " +
			"2024-02-14, 2024-02-20 to 2024-02-21. Nothing was run. " +
			"Run `fbull backtest create` again to reload its prices, or choose another benchmark.",
		"The price data for backtest 'backtest' can't be read: its version marker is damaged. " +
			"Run `fbull backtest create` again to rebuild it.",
	}
	for index, sentence := range sentences {
		executionID := fmt.Sprintf("refused_%d", index)
		_, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
			Id:        executionID,
			Session:   s.session.Id,
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
			Algorithm: &service_pb.Algorithm{},
		})
		s.Require().NoError(err)
		executions := repository.Execution{Conn: s.conn}
		execution, err := executions.Create(context.Background(), &backtest.Execution{
			Session:   s.session.Id,
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
		}, nil)
		s.Require().NoError(err)
		s.mockEngineSession.On("RunBacktest", mock.Anything, mock.Anything, mock.Anything).
			Return(nil, status.Error(codes.FailedPrecondition, sentence)).Once()

		stream, err := s.client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{ExecutionId: execution.Id})
		s.Require().NoError(err)
		_, err = stream.Recv()
		refused, ok := status.FromError(err)
		s.Require().True(ok)
		s.Equal(codes.FailedPrecondition, refused.Code())
		s.Equal(sentence, refused.Message())
		stored, err := executions.Get(context.Background(), execution.Id)
		s.Require().NoError(err)
		s.Equal(backtest.ExecutionStatus_EXECUTION_STATUS_FAILED, stored.GetStatus())
		s.Equal(sentence, stored.GetStatusReason())
	}
}

// noticingSession is an engine session that reports run notices, as
// the Zipline session does when it left a member out after its last price.
type noticingSession struct {
	*engine.MockEngineSession
	notices []string
}

func (n noticingSession) RunNotices() []string { return n.notices }

// The run's notices are stored on the execution before the stream ends, so
// the summary the CLI reads right after names the members left out.
func (s *SessionTest) TestRunExecutionStoresRunNotices() {
	line := "1 symbol was delisted after its last price on 2024-03-28 and was left out: ABC."
	session := noticingSession{MockEngineSession: new(engine.MockEngineSession), notices: []string{line}}
	ch := make(chan *servicePb.RunExecutionResponse, 1)
	ch <- &servicePb.RunExecutionResponse{}
	close(ch)
	session.On("RunBacktest", mock.Anything, mock.Anything, mock.Anything).Return(ch, nil)
	mockEngine := new(engine.MockEngine)
	mockEngine.On("NewSession", mock.Anything, mock.Anything).Return(session, nil)

	server, _, err := api.NewGRPCSessionServer(s.session, s.conn, mockEngine)
	s.Require().NoError(err)
	listener := bufconn.Listen(1024 * 1024)
	go func() {
		if err := server.Serve(listener); err != nil {
			log.Printf("error serving server: %v", err)
		}
	}()
	defer server.Stop()
	conn, err := grpc.NewClient(listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	s.Require().NoError(err)
	defer conn.Close() //nolint: errcheck
	client := servicePb.NewSessionServicerClient(conn)

	executions := repository.Execution{Conn: s.conn}
	execution, err := executions.Create(context.Background(), &backtest.Execution{
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
	}, nil)
	s.Require().NoError(err)

	stream, err := client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{ExecutionId: execution.Id})
	s.Require().NoError(err)
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		s.Require().NoError(err)
	}

	notices, err := executions.GetNotices(context.Background(), execution.Id)
	s.Require().NoError(err)
	s.Equal([]string{line}, notices)
}

func (s *SessionTest) TestStopServer() {
	rsp, err := s.client.StopServer(context.Background(), &servicePb.StopServerRequest{})
	s.Require().NoError(err)
	s.Require().NotNil(rsp)
	select {
	case _, done := <-s.activity:
		s.Require().False(done)
	default:
		s.Require().Fail("activity channel should be closed")
	}
}

// A run outside the backtest's dates has no universe and no bars, so the
// broker refuses it instead of returning a flat result.
func (s *SessionTest) TestCreateExecutionRejectsDatesOutsideBacktest() {
	cases := []struct {
		name  string
		start *pb.Date
		end   *pb.Date
		want  string
	}{
		{
			name:  "start before first period",
			start: &pb.Date{Year: 2023, Month: 12, Day: 29},
			end:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			want: "Start 2023-12-29 is before backtest 'backtest' begins. " +
				"Pick dates between 2024-01-01 and 2024-12-31, or leave out the dates to run the whole backtest.",
		},
		{
			name:  "end after last period",
			start: &pb.Date{Year: 2024, Month: 1, Day: 2},
			end:   &pb.Date{Year: 2025, Month: 1, Day: 3},
			want: "End 2025-01-03 is after backtest 'backtest' ends. " +
				"Pick dates between 2024-01-01 and 2024-12-31, or leave out the dates to run the whole backtest.",
		},
		{
			name:  "start after end",
			start: &pb.Date{Year: 2024, Month: 6, Day: 28},
			end:   &pb.Date{Year: 2024, Month: 1, Day: 2},
			// Both dates are inside the backtest, so its range adds nothing.
			want: "Start 2024-06-28 is after end 2024-01-02. Pick a start on or before the end.",
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			_, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
				Session:   s.session.Id,
				StartDate: tc.start,
				EndDate:   tc.end,
				Algorithm: &service_pb.Algorithm{},
			})
			s.Require().Error(err)
			st, ok := status.FromError(err)
			s.Require().True(ok)
			s.Equal(codes.InvalidArgument, st.Code(), st.Message())
			s.Equal(tc.want, st.Message())
		})
	}

	var stored int
	err := s.conn.QueryRow(context.Background(), `SELECT count(*) FROM backtest_execution`).Scan(&stored)
	s.Require().NoError(err)
	s.Zero(stored, "a rejected request stores no execution")
}

func (s *SessionTest) TestCreateExecutionAcceptsBacktestBounds() {
	rsp, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().NoError(err)
	s.Equal("2024-01-01", pb.DateToDateString(rsp.GetExecution().GetStartDate()))
	s.Equal("2024-12-31", pb.DateToDateString(rsp.GetExecution().GetEndDate()))
}

// A request without dates runs over the whole backtest.
func (s *SessionTest) TestCreateExecutionWithoutDatesUsesBacktestRange() {
	rsp, err := s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   s.session.Id,
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().NoError(err)
	s.Equal("2024-01-01", pb.DateToDateString(rsp.GetExecution().GetStartDate()))
	s.Equal("2024-12-31", pb.DateToDateString(rsp.GetExecution().GetEndDate()))
}

// A backtest without periods has no data, so the broker refuses the run
// instead of skipping the date check.
func (s *SessionTest) TestCreateExecutionRejectsBacktestWithoutPeriods() {
	_, err := s.conn.Exec(context.Background(), `DELETE FROM backtest_period WHERE backtest_name = $1`, s.backtest.GetName())
	s.Require().NoError(err)

	_, err = s.client.CreateExecution(context.Background(), &servicePb.CreateExecutionRequest{
		Session:   s.session.Id,
		Algorithm: &service_pb.Algorithm{},
	})
	s.Require().Error(err)
	st, ok := status.FromError(err)
	s.Require().True(ok)
	s.Equal(codes.FailedPrecondition, st.Code(), st.Message())
	s.Equal("Backtest 'backtest' has no data to run. Delete it with `fbull backtest delete backtest`, "+
		"then create it again with `fbull backtest create`.", st.Message())

	var stored int
	err = s.conn.QueryRow(context.Background(), `SELECT count(*) FROM backtest_execution`).Scan(&stored)
	s.Require().NoError(err)
	s.Zero(stored, "a rejected request stores no execution")
}

func TestCreateExecutionAuthOnUsesBacktestID(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))
	require.NoError(t, auth.Migrate(ctx, pool))
	admin := insertAccount(t, pool, auth.RoleAdmin, "ada")
	require.NoError(t, repository.MigrateBacktestOwner(ctx, pool, admin.ID, quietCopier{}))

	backtests := repository.Backtest{Conn: pool}
	_, _, err = backtests.CreateOwned(ctx, admin.ID, &backtest.Backtest{
		Name:     "spy",
		Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2024, Month: 12, Day: 31},
		}},
	})
	require.NoError(t, err)
	var backtestID string
	err = pool.QueryRow(ctx, `SELECT id FROM backtest WHERE owner_id = $1 AND name = 'spy'`, admin.ID).Scan(&backtestID)
	require.NoError(t, err)

	sessions := repository.Session{Conn: pool}
	session, err := sessions.CreateForBacktest(ctx, backtestID)
	require.NoError(t, err)
	require.Equal(t, "spy", session.GetBacktest())
	require.NotEqual(t, backtestID, session.GetBacktest())

	client, activity := dialSession(t, session, pool)
	rsp, err := client.CreateExecution(ctx, &servicePb.CreateExecutionRequest{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 3},
		Algorithm: &service_pb.Algorithm{},
	})
	require.NoError(t, err)
	require.NotEmpty(t, rsp.GetExecution().GetId())
	select {
	case <-activity:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for activity")
	}

	missing := &backtest.Session{Id: "missing-session", Backtest: backtestID}
	missingClient, _ := dialSession(t, missing, pool)
	_, err = missingClient.CreateExecution(ctx, &servicePb.CreateExecutionRequest{
		Session:   missing.GetId(),
		Algorithm: &service_pb.Algorithm{},
	})
	st, ok := status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.NotFound, st.Code())
	require.Equal(t, "backtest not found", st.Message())
	require.NotContains(t, st.Message(), "SELECT")
	require.NotContains(t, st.Message(), backtestID)
}

func TestCreateExecutionMarksFailedWhenWorkersDoNotStart(t *testing.T) {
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

	client, _ := dialSession(t, session, pool)
	_, err = client.CreateExecution(ctx, &servicePb.CreateExecutionRequest{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
	})
	sentence := usercopy.ExecutionWorkersNotStarted("backtest")
	st, ok := status.FromError(err)
	require.True(t, ok)
	require.Equal(t, codes.Internal, st.Code())
	require.Equal(t, sentence, st.Message())
	require.NotContains(t, st.Message(), "algorithm is not set")

	executions := repository.Execution{Conn: pool}
	listed, err := executions.ListBySession(ctx, session.GetId())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, backtest.ExecutionStatus_EXECUTION_STATUS_FAILED, listed[0].GetStatus())
	require.Equal(t, sentence, listed[0].GetStatusReason())
}

func (s *SessionTest) TestRunExecutionBacktestLoadFailureMarksFailed() {
	execution := s.runningExecution()
	wrong := proto.Clone(s.session).(*backtest.Session)
	wrong.Backtest = "not-a-backtest"
	engineSession := new(engine.MockEngineSession)
	engineSession.On("RunBacktest", mock.Anything, mock.Anything, mock.Anything).Panic("refused execution was run")
	client := s.dialEngine(wrong, engineSession)

	stream, err := client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{ExecutionId: execution.GetId()})
	s.Require().NoError(err)
	_, err = stream.Recv()
	st, ok := status.FromError(err)
	s.Require().True(ok)
	s.Equal(codes.NotFound, st.Code())
	s.Equal("backtest not found", st.Message())
	stored, err := (&repository.Execution{Conn: s.conn}).Get(context.Background(), execution.GetId())
	s.Require().NoError(err)
	s.Equal(backtest.ExecutionStatus_EXECUTION_STATUS_FAILED, stored.GetStatus())
	s.Equal("backtest not found", stored.GetStatusReason())
	engineSession.AssertNotCalled(s.T(), "RunBacktest", mock.Anything, mock.Anything, mock.Anything)
}

func (s *SessionTest) TestRunExecutionRefusesAFinishedExecution() {
	s.mockEngineSession.On("RunBacktest", mock.Anything, mock.Anything, mock.Anything).Panic("finished execution was run")
	cases := []struct {
		name   string
		status backtest.ExecutionStatus
		reason string
		word   string
		mark   func(repository.Execution, string)
	}{
		{
			name:   "completed",
			status: backtest.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
			word:   "completed",
			mark: func(executions repository.Execution, id string) {
				wrote, err := executions.CompleteIfRunning(context.Background(), id)
				s.Require().NoError(err)
				s.True(wrote)
			},
		},
		{
			name:   "failed",
			status: backtest.ExecutionStatus_EXECUTION_STATUS_FAILED,
			reason: "The backtest run stopped because your algorithm raised ValueError, and no result was saved.",
			word:   "failed",
			mark: func(executions repository.Execution, id string) {
				wrote, err := executions.FailIfRunning(context.Background(), id,
					"The backtest run stopped because your algorithm raised ValueError, and no result was saved.")
				s.Require().NoError(err)
				s.True(wrote)
			},
		},
		{
			name:   "aborted",
			status: backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED,
			reason: "The backtest run was canceled before it finished, and no result was saved. Run the same command again to start a new run.",
			word:   "aborted",
			mark: func(executions repository.Execution, id string) {
				wrote, err := executions.AbortIfRunning(context.Background(), id,
					"The backtest run was canceled before it finished, and no result was saved. Run the same command again to start a new run.")
				s.Require().NoError(err)
				s.True(wrote)
			},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			execution := s.runningExecution()
			executions := repository.Execution{Conn: s.conn}
			tc.mark(executions, execution.GetId())
			before, err := executions.Get(context.Background(), execution.GetId())
			s.Require().NoError(err)

			stream, err := s.client.RunExecution(context.Background(), &servicePb.RunExecutionRequest{ExecutionId: execution.GetId()})
			s.Require().NoError(err)
			_, err = stream.Recv()
			st, ok := status.FromError(err)
			s.Require().True(ok)
			s.Equal(codes.FailedPrecondition, st.Code())
			s.Equal(usercopy.ExecutionAlreadyFinished(execution.GetId(), tc.word), st.Message())

			stored, err := executions.Get(context.Background(), execution.GetId())
			s.Require().NoError(err)
			s.Equal(tc.status, stored.GetStatus())
			s.Equal(tc.reason, stored.GetStatusReason())
			s.Equal(before.GetStatus(), stored.GetStatus())
			s.Equal(before.GetStatusReason(), stored.GetStatusReason())
		})
	}
	s.mockEngineSession.AssertNotCalled(s.T(), "RunBacktest", mock.Anything, mock.Anything, mock.Anything)
}

func (s *SessionTest) runningExecution() *backtest.Execution {
	s.T().Helper()
	executions := repository.Execution{Conn: s.conn}
	execution, err := executions.Create(context.Background(), &backtest.Execution{
		Session:   s.session.Id,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 1, Day: 1},
	}, nil)
	s.Require().NoError(err)
	s.Equal(backtest.ExecutionStatus_EXECUTION_STATUS_RUNNING, execution.GetStatus())
	return execution
}

func (s *SessionTest) dialEngine(session *backtest.Session, engineSession engine.EngineSession) servicePb.SessionServicerClient {
	s.T().Helper()
	eng := new(engine.MockEngine)
	eng.On("NewSession", mock.Anything, mock.Anything).Return(engineSession, nil)
	grpcServer, _, err := api.NewGRPCSessionServer(session, s.conn, eng)
	s.Require().NoError(err)
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = grpcServer.Serve(listener) }()
	s.T().Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})
	conn, err := grpc.NewClient(listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = conn.Close() })
	return servicePb.NewSessionServicerClient(conn)
}

func dialSession(t *testing.T, session *backtest.Session, pool *pgxpool.Pool) (servicePb.SessionServicerClient, <-chan bool) {
	t.Helper()
	eng := new(engine.MockEngine)
	eng.On("NewSession", mock.Anything, mock.Anything).Return(new(engine.MockEngineSession), nil)
	srv, activity, err := api.NewGRPCSessionServer(session, pool, eng)
	require.NoError(t, err)
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = listener.Close()
	})
	conn, err := grpc.NewClient("passthrough:///"+listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return servicePb.NewSessionServicerClient(conn), activity
}
