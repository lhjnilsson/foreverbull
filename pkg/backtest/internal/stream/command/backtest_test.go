package command_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/storage"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/engine"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/dependency"
	bs "github.com/lhjnilsson/foreverbull/pkg/backtest/stream"
	financepkg "github.com/lhjnilsson/foreverbull/pkg/finance"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	"github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	financeServicePB "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	aaplISIN = "US0378331005"
	metaISIN = "US30303M1027"
	msftISIN = "US5949181045"
)

type BacktestCommandTest struct {
	suite.Suite

	db         *pgxpool.Pool
	etfscraper *dependency.MockETFScraper
	mdclient   *financeServicePB.MockMarketdataClient

	backtest *backtest.Backtest
	// restore puts back the session clock fixClock replaced.
	restore func()
	// restoreInspect puts back the provider lookup SetupTest replaced.
	restoreInspect func()
	// restoreQuote puts back the listing lookup SetupTest replaced.
	restoreQuote func()
}

func TestBacktest(t *testing.T) {
	suite.Run(t, new(BacktestCommandTest))
}

func (test *BacktestCommandTest) SetupSuite() {
	var err error
	test_helper.SetupEnvironment(test.T(), &test_helper.Containers{
		Postgres: true,
	})

	test.db, err = pgxpool.New(context.Background(), environment.GetPostgresURL())
	test.Require().NoError(err)
	err = repository.Recreate(context.Background(), test.db)
	test.Require().NoError(err)

	test.backtest = &backtest.Backtest{
		Name:      "test-backtest",
		Benchmark: "SPY",
		Provider:  "yahoo",
		Periods: []*backtest.Backtest_Period{
			{
				StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
				EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
			},
			{
				StartDate: &pb.Date{Year: 2023, Month: 1, Day: 1},
				EndDate:   &pb.Date{Year: 2023, Month: 12, Day: 31},
			},
		},
	}
	backtests := repository.Backtest{Conn: test.db}
	_, _, err = backtests.Create(context.TODO(), test.backtest)
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) TearDownSuite() {
}

func (test *BacktestCommandTest) SetupTest() {
	err := repository.Recreate(context.Background(), test.db)
	test.Require().NoError(err)
	backtests := repository.Backtest{Conn: test.db}
	_, _, err = backtests.Create(context.TODO(), test.backtest)
	test.Require().NoError(err)

	test.etfscraper = new(dependency.MockETFScraper)
	test.mdclient = new(financeServicePB.MockMarketdataClient)
	// Joined tickers are resolved by ISIN before a symbol lookup. A holding
	// that is not a share class still gets that call; it must not fail the test.
	test.mdclient.On("GetAsset", mock.Anything, mock.MatchedBy(func(req *financeServicePB.GetAssetRequest) bool {
		return req != nil && req.GetIsin() != ""
	})).Return(&financeServicePB.GetAssetResponse{
		Asset: &finance.Asset{},
	}, nil).Maybe()
	test.resetBars()
	test.fixClock(testClock)
	test.restoreQuote = financepkg.SetQuoteReader(func(context.Context, string, string, string) (financepkg.Quote, error) {
		return financepkg.Quote{}, nil
	})
	restoreMapper := securitymaster.SetMapper(unmatchedMapper{})
	test.T().Cleanup(restoreMapper)
	test.restoreInspect = command.SetSymbolInspector(func(
		context.Context, *pgxpool.Pool, string, string, string, *time.Time, *time.Time,
	) (financepkg.SymbolFacts, error) {
		return financepkg.SymbolFacts{}, nil
	})
}

func (test *BacktestCommandTest) date(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	test.Require().NoError(err)
	return d
}

func (test *BacktestCommandTest) toPtr(s string) *time.Time {
	d := test.date(s)
	return &d
}

func (test *BacktestCommandTest) mockGetAsset(symbol string, err error) {
	call := test.mdclient.On("GetAsset", mock.Anything, &financeServicePB.GetAssetRequest{
		Identifier: &financeServicePB.GetAssetRequest_Symbol{Symbol: symbol},
	})
	if err != nil {
		call.Return(nil, err)
		return
	}
	call.Return(&financeServicePB.GetAssetResponse{
		Asset: &finance.Asset{Symbol: symbol},
	}, nil)
}

func (test *BacktestCommandTest) TearDownTest() {
	test.restoreClock()
	if test.restoreInspect != nil {
		test.restoreInspect()
		test.restoreInspect = nil
	}
	if test.restoreQuote != nil {
		test.restoreQuote()
		test.restoreQuote = nil
	}
}

func (test *BacktestCommandTest) TestCreateBacktestFromBacktest() {
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
		b := backtest.Backtest{
			Name:      "test-backtest-from_backtest",
			Benchmark: "SPY",
			Provider:  "yahoo",
			Periods: []*backtest.Backtest_Period{
				{
					StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
					EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
				},
				{
					StartDate: &pb.Date{Year: 2023, Month: 1, Day: 1},
					EndDate:   &pb.Date{Year: 2023, Month: 12, Day: 31},
				},
			},
		}
		bytes, err := proto.Marshal(&b)
		test.Require().NoError(err)
		payload.Backtest = bytes
	})
	message.On("MustGet", stream.DBDep).Return(test.db)
	allowCalendar(message)

	err := command.CreateBacktestFromBacktest(context.TODO(), message)
	test.Require().NoError(err)

	backtests := repository.Backtest{Conn: test.db}
	backtest, err := backtests.Get(context.TODO(), "test-backtest-from_backtest")
	test.Require().NoError(err)
	test.Require().NotNil(backtest)
}

// A file whose start is before the calendar's first session is refused
// before the backtest row is stored and before any download or ingest.
func (test *BacktestCommandTest) TestCreateFromFileRefusesAStartBeforeTheFirstSession() {
	const sentence = "This backtest starts on 1989-12-31, before the first trading day in foreverbull's market calendar (1990-01-02), so it can't be created. Set the start to 1990-01-02 or later, then create the backtest again."
	start := time.Date(1989, 12, 31, 0, 0, 0, 0, time.UTC)
	first := time.Date(1990, 1, 2, 0, 0, 0, 0, time.UTC)
	test.Equal(sentence, usercopy.BacktestStartsBeforeCalendar(start, first))

	eng := new(engine.MockEngine)
	eng.On("Sessions", mock.Anything, start, start).Return(nil, &engine.CalendarStartError{
		Calendar: "XNYS", Start: start, FirstSession: first,
	})
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
		bytes, err := proto.Marshal(&backtest.Backtest{
			Name:      "early-start",
			Benchmark: "SPY",
			Provider:  "yahoo",
			Periods: []*backtest.Backtest_Period{{
				StartDate: &pb.Date{Year: 1989, Month: 12, Day: 31},
				EndDate:   &pb.Date{Year: 1990, Month: 6, Day: 29},
				Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "AAPL", Enabled: true}},
			}},
		})
		test.Require().NoError(err)
		payload.Backtest = bytes
	})
	message.On("Call", mock.Anything, dependency.GetEngineKey).Return(eng, nil)

	err := command.CreateBacktestFromBacktest(context.TODO(), message)
	test.Require().EqualError(err, sentence)
	test.requireNotStored("early-start")
	message.AssertNotCalled(test.T(), "MustGet", stream.DBDep)
	eng.AssertNotCalled(test.T(), "Ingest", mock.Anything, mock.Anything, mock.Anything)
	eng.AssertNotCalled(test.T(), "DownloadIngestion", mock.Anything, mock.Anything)
}

// An ETF create whose start the calendar refuses stores no backtest, writes
// no instrument rows, and does not download holdings or ingest.
func (test *BacktestCommandTest) TestCreateFromETFRefusesAStartBeforeTheFirstSession() {
	const sentence = "This backtest starts on 2024-01-02, before the first trading day in foreverbull's market calendar (2024-06-28), so it can't be created. Set the start to 2024-06-28 or later, then create the backtest again."
	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	first := time.Date(2024, 6, 28, 0, 0, 0, 0, time.UTC)
	test.Equal(sentence, usercopy.BacktestStartsBeforeCalendar(start, first))

	var instruments, aliases int
	test.Require().NoError(test.db.QueryRow(context.TODO(), `SELECT count(*) FROM instrument`).Scan(&instruments))
	test.Require().NoError(test.db.QueryRow(context.TODO(), `SELECT count(*) FROM asset_symbol`).Scan(&aliases))

	eng := new(engine.MockEngine)
	eng.On("Sessions", mock.Anything, start, start).Return(nil, &engine.CalendarStartError{
		Calendar: "XNYS", Start: start, FirstSession: first,
	})
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromETFCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromETFCommand)
		payload.BacktestName = "early-etf"
		payload.ETFName = "iShares S&P 100"
		payload.StartDate = "2024-01-02"
		payload.EndDate = "2024-06-28"
		payload.Provider = "yahoo"
	})
	message.On("Call", mock.Anything, dependency.GetEngineKey).Return(eng, nil)

	err := command.CreateBacktestFromETF(context.TODO(), message)
	test.Require().EqualError(err, sentence)
	test.requireNotStored("early-etf")
	var instrumentsAfter, aliasesAfter int
	test.Require().NoError(test.db.QueryRow(context.TODO(), `SELECT count(*) FROM instrument`).Scan(&instrumentsAfter))
	test.Require().NoError(test.db.QueryRow(context.TODO(), `SELECT count(*) FROM asset_symbol`).Scan(&aliasesAfter))
	test.Equal(instruments, instrumentsAfter)
	test.Equal(aliases, aliasesAfter)
	message.AssertNotCalled(test.T(), "MustGet", stream.DBDep)
	message.AssertNotCalled(test.T(), "MustGet", dependency.GetETFScraper)
	message.AssertNotCalled(test.T(), "MustGet", dependency.GetMarketdataClient)
	eng.AssertNotCalled(test.T(), "Ingest", mock.Anything, mock.Anything, mock.Anything)
	eng.AssertNotCalled(test.T(), "DownloadIngestion", mock.Anything, mock.Anything)
}

// Two universe files that spell Berkshire class B differently are the same
// universe: BRK.B and BRK-B store as BRKB. A joined BRKB is that name.
func (test *BacktestCommandTest) TestCreateBacktestFromBacktestStoresOneNamePerShareClass() {
	period := func(assets ...*backtest.Backtest_Period_Asset) []*backtest.Backtest_Period {
		return []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2023, Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: 2023, Month: 12, Day: 31},
			Assets:    assets,
		}}
	}
	create := func(b *backtest.Backtest) error {
		message := new(stream.MockMessage)
		message.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
			payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
			bytes, err := proto.Marshal(b)
			test.Require().NoError(err)
			payload.Backtest = bytes
		})
		message.On("MustGet", stream.DBDep).Return(test.db)
		allowCalendar(message)
		return command.CreateBacktestFromBacktest(context.TODO(), message)
	}
	backtests := repository.Backtest{Conn: test.db}
	storedSymbols := func(name string) []string {
		stored, err := backtests.Get(context.TODO(), name)
		test.Require().NoError(err)
		symbols := make([]string, 0)
		for _, p := range stored.GetPeriods() {
			for _, a := range p.GetAssets() {
				symbols = append(symbols, a.GetSymbol())
			}
		}
		slices.Sort(symbols)
		return symbols
	}

	for i, spelling := range []string{"BRK.B", "BRK-B"} {
		name := fmt.Sprintf("share-class-%d", i)
		test.Require().NoError(create(&backtest.Backtest{
			Name:      name,
			Benchmark: "SPY",
			Provider:  "yahoo",
			Periods: period(
				&backtest.Backtest_Period_Asset{Symbol: spelling, Enabled: true},
				&backtest.Backtest_Period_Asset{Symbol: "AAPL", Enabled: true},
			),
		}), spelling)
		test.Equal([]string{"AAPL", "BRKB"}, storedSymbols(name), spelling)
	}
	test.Require().NoError(create(&backtest.Backtest{
		Name: "share-class-joined", Benchmark: "SPY", Provider: "yahoo",
		Periods: period(&backtest.Backtest_Period_Asset{Symbol: "BRKB", Enabled: true}),
	}))
	test.Equal([]string{"BRKB"}, storedSymbols("share-class-joined"))
	// The joined name is not split. Yahoo is asked for BRK-B when the
	// request is separated, and for BRKB when that is the only spelling.
	test.Equal("BRKB", financepkg.YahooSymbol("BRKB"))
	test.Equal("BRK-B", financepkg.YahooSymbol("BRK-B"))

	// Separated spellings in one file are one asset. BRKB stays beside them.
	test.Require().NoError(create(&backtest.Backtest{
		Name:      "share-class-all",
		Benchmark: "BRK.B",
		Provider:  "yahoo",
		Periods: period(
			&backtest.Backtest_Period_Asset{Symbol: "BRK.B", Enabled: true},
			&backtest.Backtest_Period_Asset{Symbol: "BRK-B", Enabled: true},
			&backtest.Backtest_Period_Asset{Symbol: "BRKB", Enabled: true},
		),
	}))
	test.Equal([]string{"BRKB"}, storedSymbols("share-class-all"))
	stored, err := backtests.Get(context.TODO(), "share-class-all")
	test.Require().NoError(err)
	test.Equal("BRKB", stored.GetBenchmark())

	// An exchange suffix is not a share class, and a London listing is not
	// stored. BRK.B in the same file does not make VOD.L a class.
	err = create(&backtest.Backtest{
		Name:      "share-class-exchange",
		Benchmark: "VOD.L",
		Provider:  "yahoo",
		Periods: period(
			&backtest.Backtest_Period_Asset{Symbol: "VOD.L", Enabled: true},
			&backtest.Backtest_Period_Asset{Symbol: "BRK.B", Enabled: true},
		),
	})
	test.Require().EqualError(err, "Couldn't create backtest 'share-class-exchange': the benchmark VOD.L is listed outside the US (London). "+
		"Global markets aren't supported yet. The backtest wasn't saved. "+
		"Set `benchmark` in the backtest file to a US-listed symbol such as SPY, then run `fbull backtest create` again.")
	_, err = backtests.Get(context.TODO(), "share-class-exchange")
	test.Require().ErrorIs(err, pgx.ErrNoRows)

	// Two spellings that disagree on enabled are refused, not guessed.
	err = create(&backtest.Backtest{
		Name:     "share-class-conflict",
		Provider: "yahoo",
		Periods: period(
			&backtest.Backtest_Period_Asset{Symbol: "BRK.B", Enabled: true},
			&backtest.Backtest_Period_Asset{Symbol: "BRK-B", Enabled: false},
		),
	})
	test.Require().ErrorContains(err, "BRKB is listed twice")
}

func (test *BacktestCommandTest) TestCreateFromEWDRefusesOffMarketHoldingsBeforeOpenFIGI() {
	screen := &screenNotAsked{}
	restore := financepkg.SetIdentityScreen(screen)
	test.T().Cleanup(restore)
	body, err := os.ReadFile("../dependency/testdata/ewd_20251210.json")
	test.Require().NoError(err)
	assets, _, err := dependency.ParseRecordedProductData(body, "iShares MSCI Sweden")
	test.Require().NoError(err)
	day := test.date("2025-12-01")
	err = test.createETFBacktestNamed("ewd", "iShares S&P 100", "OEF", "2025-12-01", "2025-12-31",
		map[time.Time][]dependency.Asset{day: assets})
	test.Require().EqualError(err, "Couldn't create backtest 'ewd': the fund holds ALFA, ASSA B, ATCO A, ATCO B, BOL and 13 more stocks, which aren't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.")
	test.Empty(screen.asked)
}

func (test *BacktestCommandTest) TestCreateRefusesAnOffMarketBenchmark() {
	screen := &screenNotAsked{}
	restore := financepkg.SetIdentityScreen(screen)
	test.T().Cleanup(restore)
	_, err := test.db.Exec(context.Background(), `
		INSERT INTO instrument (id, isin, name, kind, created_by)
		VALUES ('ins_ericbench', 'SE0000108656', 'Telefonaktiebolaget LM Ericsson', 'equity', 'test')
		ON CONFLICT (isin) DO NOTHING`)
	test.Require().NoError(err)
	_, err = test.db.Exec(context.Background(), `
		INSERT INTO instrument_identifier (instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		SELECT id, 'ticker', 'SE', 'ERIC', '2020-01-02', 'test', now()
		  FROM instrument WHERE isin = 'SE0000108656'
		   AND NOT EXISTS (
			SELECT 1 FROM instrument_identifier d
			 WHERE d.instrument_id = instrument.id AND d.scheme = 'ticker' AND d.value = 'ERIC' AND d.superseded_at IS NULL)`)
	test.Require().NoError(err)
	_, err = test.db.Exec(context.Background(), `
		INSERT INTO market (code, country, currency, calendar, venue_order)
		VALUES ('SE', 'SE', 'SEK', 'XSTO', ARRAY['XSTO'])
		ON CONFLICT (code) DO NOTHING`)
	test.Require().NoError(err)
	_, err = test.db.Exec(context.Background(), `
		INSERT INTO listing (instrument_id, market, mic, currency, valid_from)
		SELECT id, 'SE', 'XSTO', 'SEK', '2020-01-02' FROM instrument WHERE isin = 'SE0000108656'`)
	test.Require().NoError(err)
	day := test.date("2024-06-28")
	err = test.createETFBacktestNamed("bench", "iShares S&P 100", "ERIC", "2024-06-28", "2024-06-30",
		map[time.Time][]dependency.Asset{day: []dependency.Asset{{Symbol: "AAPL", Name: "Apple", AssetType: "Equity", ISIN: aaplISIN}}})
	test.Require().EqualError(err, "Couldn't create backtest 'bench': the benchmark ERIC isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a benchmark listed in the United States, then run `fbull backtest create` again.")
	test.Empty(screen.asked)
}

// stampHoldingsAsOf copies the download date onto assets that do not
// already carry the file's own as-of. A test that sets HoldingsAsOf
// keeps that day.
func stampHoldingsAsOf(asOf time.Time, assets []dependency.Asset) []dependency.Asset {
	stamped := slices.Clone(assets)
	for i := range stamped {
		if stamped[i].HoldingsAsOf.IsZero() {
			stamped[i].HoldingsAsOf = asOf
		}
	}
	return stamped
}

func (test *BacktestCommandTest) createETFBacktestNamed(name, etf, benchmark, start, end string, listings map[time.Time][]dependency.Asset) error {
	from, to := test.date(start), test.date(end)
	lookback := time.Date(from.Year(), from.Month()-3, 1, 0, 0, 0, 0, time.UTC)
	window := make([]time.Time, 0)
	before := make([]time.Time, 0)
	for asOf := range listings {
		if !asOf.Before(from) && !asOf.After(to) {
			window = append(window, asOf)
		}
		if !asOf.Before(lookback) && !asOf.After(from) {
			before = append(before, asOf)
		}
	}
	slices.SortFunc(window, func(a, b time.Time) int { return a.Compare(b) })
	slices.SortFunc(before, func(a, b time.Time) int { return a.Compare(b) })
	scraper := new(dependency.MockETFScraper)
	scraper.On("ListSnapshotDates", etf, from, to).Return(window, nil)
	scraper.On("ListSnapshotDates", etf, lookback, from).Return(before, nil)
	for asOf, assets := range listings {
		scraper.On("GetSnapshot", etf, asOf).Return(stampHoldingsAsOf(asOf, assets), nil)
	}
	scraper.On("GetBenchmark", etf).Return(benchmark, nil)
	message := etfCreateMessage(test.T(), name, etf, start, end)
	message.On("MustGet", stream.DBDep).Return(test.db)
	message.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	message.On("MustGet", dependency.GetETFScraper).Return(scraper)
	allowCalendar(message)
	return command.CreateBacktestFromETF(context.Background(), message)
}

type countingPlacer struct {
	n     int
	place securitymaster.ExchangePlace
	err   error
}

func (p *countingPlacer) Place(context.Context, string) (securitymaster.ExchangePlace, error) {
	p.n++
	return p.place, p.err
}

func (test *BacktestCommandTest) TestUnknownExchangeOpenFIGINonUSIsOffMarket() {
	placer := &countingPlacer{place: securitymaster.ExchangePlace{MIC: "XSTO", Currency: "SEK", Country: "SE"}}
	restore := securitymaster.SetExchangePlacer(placer)
	test.T().Cleanup(restore)
	screen := &screenNotAsked{}
	restoreScreen := financepkg.SetIdentityScreen(screen)
	test.T().Cleanup(restoreScreen)
	day := test.date("2025-12-01")
	asset := dependency.Asset{
		Symbol: "ABB", Name: "ABB", AssetType: "Equity", ISIN: "SE0000108656",
		Exchange: "Oslo Bors", NeedsPlace: true,
	}
	err := test.createETFBacktestNamed("oslo", "iShares S&P 100", "OEF", "2025-12-01", "2025-12-31",
		map[time.Time][]dependency.Asset{day: {asset}})
	test.Require().EqualError(err, "Couldn't create backtest 'oslo': the fund holds ABB, which isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.")
	test.Equal(1, placer.n)
	test.Empty(screen.asked)
}

func (test *BacktestCommandTest) TestUnknownExchangeOpenFIGIMissIsTheFaultReport() {
	placer := &countingPlacer{err: securitymaster.ErrNoExchange}
	restore := securitymaster.SetExchangePlacer(placer)
	test.T().Cleanup(restore)
	day := test.date("2025-12-10")
	asset := dependency.Asset{
		Symbol: "ABB", Name: "ABB", AssetType: "Equity", ISIN: "SE0000108656",
		Exchange: "Oslo Bors", NeedsPlace: true,
	}
	err := test.createETFBacktestNamed("oslo", "iShares S&P 100", "OEF", "2025-12-10", "2025-12-31",
		map[time.Time][]dependency.Asset{day: {asset}})
	test.Require().EqualError(err, "The iShares S&P 100 holdings list for 2025-12-10 can't be used: row 1 (ABB) is on an exchange foreverbull doesn't recognize (\"Oslo Bors\"). Choose dates that don't include 2025-12-10. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	test.Equal(1, placer.n)
}

func (test *BacktestCommandTest) TestCreateBacktestFromETFMappingFailureLeavesNoInstrument() {
	ctx := context.Background()
	const kept = "US5949181045"
	_, err := securitymaster.SaveEquity(ctx, test.db, kept, "Already", "ishares")
	test.Require().NoError(err)
	restore := securitymaster.SetMapper(outageMapper{})
	test.T().Cleanup(restore)
	day := test.date("2024-06-28")
	err = test.createETFBacktestNamed("map-fail", "iShares S&P 100", "OEF", "2024-06-28", "2024-06-30",
		map[time.Time][]dependency.Asset{day: {
			equityAsset("AAPL", "Apple", aaplISIN),
			equityAsset("MSFT", "Microsoft renamed", kept),
		}})
	test.Require().EqualError(err, "Couldn't create backtest 'map-fail': foreverbull hasn't finished looking up US0378331005 and US5949181045 yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.")
	test.requireNothingStored("map-fail")
	var n int
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM instrument WHERE isin=$1`, aaplISIN).Scan(&n))
	test.Equal(0, n)
	var status string
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin=$1`, aaplISIN).Scan(&status))
	test.Equal("failed", status)
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin=$1`, kept).Scan(&status))
	test.Equal("failed", status)
	var name string
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT name FROM instrument WHERE isin=$1`, kept).Scan(&name))
	test.Equal("Already", name)
}

func (test *BacktestCommandTest) TestCreateBacktestFromETFDuplicateFIGIIsTheRefusal() {
	ctx := context.Background()
	restore := securitymaster.SetMapper(sharedFIGIMapper{})
	test.T().Cleanup(restore)
	day := test.date("2024-06-28")
	err := test.createETFBacktestNamed("dup-figi", "iShares S&P 100", "OEF", "2024-06-28", "2024-06-30",
		map[time.Time][]dependency.Asset{day: {
			equityAsset("AAPL", "Apple", aaplISIN),
			equityAsset("MSFT", "Microsoft", msftISIN),
		}})
	test.Require().EqualError(err, "Couldn't create backtest 'dup-figi': the fund holds US5949181045, an ISIN foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	test.NotContains(err.Error(), "SQLSTATE")
	test.NotContains(err.Error(), "current transaction is aborted")
	var n int
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM instrument WHERE isin=$1 OR isin=$2`, aaplISIN, msftISIN).Scan(&n))
	test.Equal(0, n)
	var status string
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin=$1`, msftISIN).Scan(&status))
	test.Equal("duplicate_figi", status)
}

func (test *BacktestCommandTest) TestCreateBacktestFromETFRefusalKeepsMapStatus() {
	ctx := context.Background()
	const kept = "US5949181045"
	_, err := securitymaster.SaveEquity(ctx, test.db, kept, "Already", "ishares")
	test.Require().NoError(err)
	restore := securitymaster.SetMapper(unmatchedMapper{})
	test.T().Cleanup(restore)
	day := test.date("2024-06-28")
	// The bad check digit refuses the create. The unmatched ISIN's
	// no_match row is already stored, and the new instrument is not.
	const bad = "US0378331006"
	err = test.createETFBacktestNamed("map-status", "iShares S&P 100", "OEF", "2024-06-28", "2024-06-30",
		map[time.Time][]dependency.Asset{day: {
			equityAsset("AAPL", "Apple", aaplISIN),
			equityAsset("MSFT", "Microsoft renamed", kept),
			equityAsset("BAD", "Bad", bad),
		}})
	test.Require().EqualError(err, "Couldn't create backtest 'map-status': the fund holds US0378331006, an ISIN foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	var status string
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin=$1`, aaplISIN).Scan(&status))
	test.Equal("no_match", status)
	var n int
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM instrument WHERE isin=$1`, aaplISIN).Scan(&n))
	test.Equal(0, n)
	var name string
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT name FROM instrument WHERE isin=$1`, kept).Scan(&name))
	test.Equal("Already", name)
}

func (test *BacktestCommandTest) TestCreateBacktestFromETFChangedShareClassFIGIIsTheRefusal() {
	ctx := context.Background()
	id, err := securitymaster.SaveEquity(ctx, test.db, aaplISIN, "Already", "ishares")
	test.Require().NoError(err)
	_, err = test.db.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ($1, 'figi_share_class', '', 'BBG000FIGIAAA', CURRENT_DATE, 'openfigi', now())`, id)
	test.Require().NoError(err)
	restore := securitymaster.SetMapper(changedFIGIMapper{})
	test.T().Cleanup(restore)
	day := test.date("2024-06-28")
	err = test.createETFBacktestNamed("changed-figi", "iShares S&P 100", "OEF", "2024-06-28", "2024-06-30",
		map[time.Time][]dependency.Asset{day: {
			equityAsset("AAPL", "Apple renamed", aaplISIN),
		}})
	test.Require().EqualError(err, "Couldn't create backtest 'changed-figi': the fund holds US0378331005, an ISIN foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	test.NotContains(err.Error(), "SQLSTATE")
	test.NotContains(err.Error(), "no rows")
	var n int
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM instrument WHERE isin=$1`, aaplISIN).Scan(&n))
	test.Equal(1, n)
	var name, figi, status string
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT name FROM instrument WHERE id=$1`, id).Scan(&name))
	test.Equal("Already", name)
	test.Require().NoError(test.db.QueryRow(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE instrument_id=$1 AND scheme='figi_share_class' AND superseded_at IS NULL`, id).Scan(&figi))
	test.Equal("BBG000FIGIAAA", figi)
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin=$1`, aaplISIN).Scan(&status))
	test.Equal("duplicate_figi", status)
}

type sharedFIGIMapper struct{}

func (sharedFIGIMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	return securitymaster.ISINHit{ShareClassFIGI: "BBG000SHARED1", CompositeFIGI: "BBG000SHARED2"}, nil
}

type changedFIGIMapper struct{}

func (changedFIGIMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	return securitymaster.ISINHit{ShareClassFIGI: "BBG000FIGIBBB", CompositeFIGI: "BBG000COMPBBB"}, nil
}

func (test *BacktestCommandTest) TestCreateRefusesAPendingMappingInItsUniverse() {
	_, err := test.db.Exec(context.Background(), `
		INSERT INTO isin_map_status (isin, status, detail, recorded_at)
		VALUES ('US0378331005', 'pending', '', now())`)
	test.Require().NoError(err)
	_, err = test.db.Exec(context.Background(), `
		INSERT INTO isin_map_status (isin, status, detail, recorded_at)
		VALUES ('US5949181045', 'ok', '', now())`)
	test.Require().NoError(err)
	restore := securitymaster.SetMapper(outageMapper{})
	test.T().Cleanup(restore)
	day := test.date("2024-06-28")
	err = test.createETFBacktestNamed("pending", "iShares S&P 100", "OEF", "2024-06-28", "2024-06-30",
		map[time.Time][]dependency.Asset{day: []dependency.Asset{{Symbol: "AAPL", Name: "Apple", AssetType: "Equity", ISIN: aaplISIN}}})
	test.Require().EqualError(err, "Couldn't create backtest 'pending': foreverbull hasn't finished looking up US0378331005 yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.")
}

// The create gate names every unusable or unchecked ISIN in this backtest.
// An ISIN that is not in the holdings is left out. The list is sorted, and
// a sixth ISIN is counted rather than named.
func (test *BacktestCommandTest) TestCreateListsEveryAffectedISIN() {
	one := []dependency.Asset{equityAsset("AAPL", "Apple", aaplISIN)}
	two := []dependency.Asset{
		equityAsset("MSFT", "Microsoft", msftISIN),
		equityAsset("AAPL", "Apple", aaplISIN),
	}
	many := []dependency.Asset{
		equityAsset("TSLA", "Tesla", "US88160R1014"),
		equityAsset("MSFT", "Microsoft", msftISIN),
		equityAsset("META", "Meta", metaISIN),
		equityAsset("AMZN", "Amazon", "US0231351067"),
		equityAsset("AAPL", "Apple", aaplISIN),
		equityAsset("CSPX", "iShares Core S&P 500", "IE00B4BNMY34"),
	}
	const unrelated = "LU1778762911"
	cases := []struct {
		name   string
		status string
		assets []dependency.Asset
		want   string
	}{
		{
			name: "one-bad", status: "invalid", assets: one,
			want: "Couldn't create backtest 'one-bad': the fund holds US0378331005, an ISIN foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		},
		{
			name: "two-bad", status: "invalid", assets: two,
			want: "Couldn't create backtest 'two-bad': the fund holds US0378331005 and US5949181045, ISINs foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		},
		{
			name: "many-bad", status: "duplicate_figi", assets: many,
			want: "Couldn't create backtest 'many-bad': the fund holds IE00B4BNMY34, US0231351067, US0378331005, US30303M1027, US5949181045 and 1 more ISIN, which foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		},
		{
			name: "one-wait", status: "pending", assets: one,
			want: "Couldn't create backtest 'one-wait': foreverbull hasn't finished looking up US0378331005 yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		},
		{
			name: "two-wait", status: "failed", assets: two,
			want: "Couldn't create backtest 'two-wait': foreverbull hasn't finished looking up US0378331005 and US5949181045 yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		},
		{
			name: "many-wait", status: "pending", assets: many,
			want: "Couldn't create backtest 'many-wait': foreverbull hasn't finished looking up IE00B4BNMY34, US0231351067, US0378331005, US30303M1027, US5949181045 and 1 more ISIN yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		},
	}
	for _, tc := range cases {
		test.Run(tc.name, func() {
			if tc.status == "pending" || tc.status == "failed" {
				restore := securitymaster.SetMapper(outageMapper{})
				test.T().Cleanup(restore)
			}
			_, err := test.db.Exec(context.Background(), `DELETE FROM isin_map_status`)
			test.Require().NoError(err)
			test.insertMapStatus(unrelated, tc.status)
			for _, asset := range tc.assets {
				test.insertMapStatus(asset.ISIN, tc.status)
			}
			day := test.date("2024-06-28")
			err = test.createETFBacktestNamed(tc.name, "iShares S&P 100", "OEF", "2024-06-28", "2024-06-30",
				map[time.Time][]dependency.Asset{day: tc.assets})
			test.Require().EqualError(err, tc.want)
			test.NotContains(err.Error(), unrelated)
			test.requireNothingStored(tc.name)
		})
	}
}

func equityAsset(symbol, name, isin string) dependency.Asset {
	return dependency.Asset{Symbol: symbol, Name: name, AssetType: "Equity", ISIN: isin}
}

type unmatchedMapper struct{}

func (unmatchedMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	return securitymaster.ISINHit{}, securitymaster.ErrUnmatched
}

type outageMapper struct{}

func (outageMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	return securitymaster.ISINHit{}, errors.New("openfigi timeout")
}

func (test *BacktestCommandTest) insertMapStatus(isin, status string) {
	test.T().Helper()
	_, err := test.db.Exec(context.Background(), `
		INSERT INTO isin_map_status (isin, status, detail, recorded_at)
		VALUES ($1, $2, '', now())`, isin, status)
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) TestCreateBacktestFromETF() {
	ctx := context.TODO()
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromETFCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromETFCommand)
		payload.BacktestName = "test-backtest-2"
		payload.ETFName = "iShares S&P 100"
		payload.StartDate = "2022-01-01"
		payload.EndDate = "2023-12-31"
		payload.Provider = "yahoo"
	})
	message.On("MustGet", stream.DBDep).Return(test.db)
	message.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	message.On("MustGet", dependency.GetETFScraper).Return(test.etfscraper)
	allowCalendar(message)

	s0 := test.date("2022-12-31")
	s1 := test.date("2023-01-31")
	s2 := test.date("2023-02-28")
	start := test.date("2022-01-01")
	end := test.date("2023-12-31")

	aapl := dependency.Asset{Symbol: "AAPL", Name: "Apple Inc.", Sector: "Technology", AssetType: "Equity", ISIN: aaplISIN}
	fb := dependency.Asset{Symbol: "FB", Name: "Meta Platforms Inc.", Sector: "Communication", AssetType: "Equity", ISIN: metaISIN}
	meta := dependency.Asset{Symbol: "META", Name: "Meta Platforms Inc.", Sector: "Communication", AssetType: "Equity", ISIN: metaISIN}
	msft := dependency.Asset{Symbol: "MSFT", Name: "Microsoft Corp.", Sector: "Technology", AssetType: "Equity", ISIN: msftISIN}
	cash := dependency.Asset{Symbol: "CASH_USD", Name: "USD Cash", Sector: "-", AssetType: "Cash", ISIN: ""}

	// The seed is the last list published on or before the start.
	seed := test.date("2021-12-31")
	test.etfscraper.On("ListSnapshotDates", "iShares S&P 100", start, end).Return([]time.Time{s0, s1, s2}, nil)
	test.etfscraper.On("ListSnapshotDates", "iShares S&P 100", test.date("2021-10-01"), start).Return([]time.Time{seed}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", seed).Return([]dependency.Asset{aapl, fb, cash}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", s0).Return([]dependency.Asset{aapl, fb, cash}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", s1).Return([]dependency.Asset{aapl, meta, msft, cash}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", s2).Return([]dependency.Asset{meta, msft, cash}, nil)
	test.etfscraper.On("GetBenchmark", "iShares S&P 100").Return("OEF", nil)

	test.mockGetAsset("AAPL", nil)
	test.mockGetAsset("FB", nil)
	test.mockGetAsset("META", nil)
	test.mockGetAsset("MSFT", nil)

	err := command.CreateBacktestFromETF(ctx, message)
	test.Require().NoError(err)
	test.etfscraper.AssertNotCalled(test.T(), "GetAssets")
	test.etfscraper.AssertExpectations(test.T())
	test.mdclient.AssertExpectations(test.T())

	backtests := repository.Backtest{Conn: test.db}
	stored, err := backtests.Get(ctx, "test-backtest-2")
	test.Require().NoError(err)
	test.Equal("OEF", stored.Benchmark)
	test.Len(stored.Periods, 2)
	test.Equal(&pb.Date{Year: 2022, Month: 1, Day: 1}, stored.Periods[0].StartDate)
	test.Equal(&pb.Date{Year: 2022, Month: 12, Day: 31}, stored.Periods[0].EndDate)
	test.Equal([]*backtest.Backtest_Period_Asset{
		{Symbol: "FB", Enabled: true},
		{Symbol: "AAPL", Enabled: true},
	}, stored.Periods[0].Assets)
	test.Equal([]*backtest.Backtest_Period_Asset{
		{Symbol: "MSFT", Enabled: true},
		{Symbol: "META", Enabled: true},
		{Symbol: "FB", Enabled: true},
		{Symbol: "AAPL", Enabled: true},
	}, stored.Periods[1].Assets)

	members := repository.UniverseMember{Conn: test.db}
	listed, err := members.List(ctx, "test-backtest-2")
	test.Require().NoError(err)
	// The 2021-12-31 list opens at the backtest start, not at its as-of.
	test.Equal([]repository.MemberInterval{
		{ISIN: aaplISIN, FromDate: start, ToDate: test.toPtr("2023-02-28")},
		{ISIN: metaISIN, FromDate: start, ToDate: nil},
		{ISIN: msftISIN, FromDate: s1, ToDate: nil},
	}, listed)

	at, err := members.At(ctx, "test-backtest-2", start)
	test.Require().NoError(err)
	test.Equal([]string{aaplISIN, metaISIN}, at)
	at, err = members.At(ctx, "test-backtest-2", s0)
	test.Require().NoError(err)
	test.Equal([]string{aaplISIN, metaISIN}, at)
	at, err = members.At(ctx, "test-backtest-2", s1)
	test.Require().NoError(err)
	test.Equal([]string{aaplISIN, metaISIN, msftISIN}, at)

	var instID, instISIN string
	err = test.db.QueryRow(ctx, `SELECT id, isin FROM instrument WHERE isin=$1`, metaISIN).Scan(&instID, &instISIN)
	test.Require().NoError(err)
	test.True(strings.HasPrefix(instID, "ins_"), instID)
	test.NotEqual(metaISIN, instID)
	test.Equal(metaISIN, instISIN)

	var n int64
	err = test.db.QueryRow(ctx, `SELECT COUNT(*) FROM instrument WHERE isin=$1`, metaISIN).Scan(&n)
	test.Require().NoError(err)
	test.Equal(int64(1), n)

	type aliasRow struct {
		Symbol   string
		FromDate time.Time
		ToDate   *time.Time
	}
	rows, err := test.db.Query(ctx, `
		SELECT symbol, from_date, to_date FROM asset_symbol
		 WHERE isin=$1 ORDER BY from_date, symbol`, metaISIN)
	test.Require().NoError(err)
	defer rows.Close()
	got := make([]aliasRow, 0)
	for rows.Next() {
		var row aliasRow
		test.Require().NoError(rows.Scan(&row.Symbol, &row.FromDate, &row.ToDate))
		row.FromDate = time.Date(row.FromDate.Year(), row.FromDate.Month(), row.FromDate.Day(), 0, 0, 0, 0, time.UTC)
		if row.ToDate != nil {
			to := time.Date(row.ToDate.Year(), row.ToDate.Month(), row.ToDate.Day(), 0, 0, 0, 0, time.UTC)
			row.ToDate = &to
		}
		got = append(got, row)
	}
	test.Require().NoError(rows.Err())
	test.Equal([]aliasRow{
		{Symbol: "FB", FromDate: start, ToDate: test.toPtr("2023-01-31")},
		{Symbol: "META", FromDate: s1, ToDate: nil},
	}, got)

	var resolvedFB, resolvedMeta string
	err = test.db.QueryRow(ctx, `
		SELECT i.id FROM asset_symbol s
		  JOIN instrument i ON i.isin = s.isin
		 WHERE s.symbol=$1 AND s.from_date <= $2::date
		   AND (s.to_date IS NULL OR $2::date < s.to_date)`,
		"FB", s0.Format("2006-01-02")).Scan(&resolvedFB)
	test.Require().NoError(err)
	err = test.db.QueryRow(ctx, `
		SELECT i.id FROM asset_symbol s
		  JOIN instrument i ON i.isin = s.isin
		 WHERE s.symbol=$1 AND s.from_date <= $2::date
		   AND (s.to_date IS NULL OR $2::date < s.to_date)`,
		"META", s1.Format("2006-01-02")).Scan(&resolvedMeta)
	test.Require().NoError(err)
	test.Equal(instID, resolvedFB)
	test.Equal(instID, resolvedMeta)

	download := new(stream.MockMessage)
	download.On("MustGet", stream.DBDep).Return(test.db)
	download.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	download.On("ParsePayload", &bs.DownloadFinancialDataCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.DownloadFinancialDataCommand)
		payload.BacktestName = "test-backtest-2"
	})
	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(nil, io.EOF)
	test.mdclient.On("DownloadHistoricalData", mock.Anything, &financeServicePB.DownloadHistoricalDataRequest{
		Symbols:       []string{"OEF", "AAPL", "FB", "META", "MSFT"},
		StartDate:     &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:       &pb.Date{Year: 2023, Month: 12, Day: 31},
		SessionCutoff: &pb.Date{Year: 2026, Month: 10, Day: 30},
		Provider:      supplier.DefaultProvider,
	}).Return(clientStreamMock, nil)

	// Yahoo keeps FB's whole history under META, so FB has no bars of its
	// own. FB and META are one instrument in asset_symbol, so the check
	// reads them together and the create passes.
	test.mapSymbol(aaplISIN, "yahoo", "AAPL", "2021-12-31", "")
	test.mapSymbol(metaISIN, "yahoo", "META", "2021-12-31", "")
	test.mapSymbol(msftISIN, "yahoo", "MSFT", "2021-12-31", "")
	test.coverDays(download, []string{"2022-01-03", "2022-01-04"}, "OEF", "AAPL", "META", "MSFT")

	err = command.DownloadFinancialData(ctx, download)
	test.Require().NoError(err)
	test.mdclient.AssertExpectations(test.T())
}

// A universe member write that fails after the backtest row is inserted rolls
// that row back. Shared instrument rows stay, and the same name can be created again.
func (test *BacktestCommandTest) TestCreateBacktestFromETFRollsBackWhenMemberWriteFails() {
	ctx := context.Background()
	_, err := test.db.Exec(ctx, `
		ALTER TABLE universe_member
		ADD CONSTRAINT universe_member_test_fail CHECK (false)`)
	test.Require().NoError(err)
	test.T().Cleanup(func() {
		_, _ = test.db.Exec(context.Background(),
			`ALTER TABLE universe_member DROP CONSTRAINT IF EXISTS universe_member_test_fail`)
	})

	dec := test.date("2022-12-31")
	jan := test.date("2023-01-31")
	aapl := dependency.Asset{Symbol: "AAPL", Name: "Apple Inc.", AssetType: "Equity", ISIN: aaplISIN}
	listings := map[time.Time][]dependency.Asset{
		dec: {aapl},
		jan: {aapl},
	}
	err = test.createETFBacktest("partial-etf", "2023-01-01", "2023-01-31", listings)
	test.Require().Error(err)
	test.Require().ErrorContains(err, "universe_member")

	backtests := repository.Backtest{Conn: test.db}
	_, err = backtests.Get(ctx, "partial-etf")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
	var n int
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM backtest WHERE name=$1`, "partial-etf").Scan(&n))
	test.Equal(0, n)
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM backtest_period WHERE backtest_name=$1`, "partial-etf").Scan(&n))
	test.Equal(0, n)
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM backtest_period_asset WHERE backtest_name=$1`, "partial-etf").Scan(&n))
	test.Equal(0, n)
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM universe_member WHERE backtest_name=$1`, "partial-etf").Scan(&n))
	test.Equal(0, n)
	test.Require().NoError(test.db.QueryRow(ctx, `SELECT COUNT(*) FROM instrument WHERE isin=$1`, aaplISIN).Scan(&n))
	test.Equal(1, n)

	_, err = test.db.Exec(ctx, `ALTER TABLE universe_member DROP CONSTRAINT universe_member_test_fail`)
	test.Require().NoError(err)

	test.Require().NoError(test.createETFBacktest("partial-etf", "2023-01-01", "2023-01-31", listings))
	stored, err := backtests.Get(ctx, "partial-etf")
	test.Require().NoError(err)
	test.Equal("OEF", stored.GetBenchmark())
	test.NotEmpty(stored.GetPeriods())
	for _, period := range stored.GetPeriods() {
		test.NotEmpty(period.GetAssets())
	}
	listed, err := (&repository.UniverseMember{Conn: test.db}).List(ctx, "partial-etf")
	test.Require().NoError(err)
	test.NotEmpty(listed)
	test.Equal(aaplISIN, listed[0].ISIN)
}

// An ETF universe is never empty on a day of the backtest. iShares lists are
// sampled at month-ends, so the days between the start and the next as-of
// hold the last list published on or before the start. MSFT first appears in
// the 2020-02-29 list and is not a member before it. A rename (FB then META)
// and a drop (AAPL) later in the window do not leave a day without members.
func (test *BacktestCommandTest) TestCreateBacktestFromETFMembersFromStart() {
	aapl := dependency.Asset{Symbol: "AAPL", Name: "Apple Inc.", AssetType: "Equity", ISIN: aaplISIN}
	fb := dependency.Asset{Symbol: "FB", Name: "Meta Platforms Inc.", AssetType: "Equity", ISIN: metaISIN}
	meta := dependency.Asset{Symbol: "META", Name: "Meta Platforms Inc.", AssetType: "Equity", ISIN: metaISIN}
	msft := dependency.Asset{Symbol: "MSFT", Name: "Microsoft Corp.", AssetType: "Equity", ISIN: msftISIN}
	dec := test.date("2019-12-31")
	jan := test.date("2020-01-31")
	feb := test.date("2020-02-29")
	mar := test.date("2020-03-31")
	listings := map[time.Time][]dependency.Asset{
		dec: {aapl, fb},
		jan: {aapl, fb},
		feb: {aapl, meta, msft},
		mar: {meta, msft},
	}

	cases := []struct {
		name  string
		start string
	}{
		{name: "etf-from-year-start", start: "2020-01-01"},
		{name: "etf-from-mid-month", start: "2020-01-15"},
		{name: "etf-from-month-end", start: "2020-01-31"},
	}
	for _, tc := range cases {
		test.Run(tc.name, func() {
			ctx := context.TODO()
			start := test.date(tc.start)
			end := mar
			scraper := new(dependency.MockETFScraper)
			scraper.On("ListSnapshotDates", "iShares S&P 100", start, end).Return([]time.Time{jan, feb, mar}, nil)
			before := []time.Time{dec}
			if !jan.After(start) {
				before = append(before, jan)
			}
			scraper.On("ListSnapshotDates", "iShares S&P 100", test.date("2019-10-01"), start).Return(before, nil)
			for asOf, assets := range listings {
				scraper.On("GetSnapshot", "iShares S&P 100", asOf).Return(assets, nil)
			}
			scraper.On("GetBenchmark", "iShares S&P 100").Return("OEF", nil)
			mdclient := new(financeServicePB.MockMarketdataClient)
			test.mdclient = mdclient
			mdclient.On("GetAsset", mock.Anything, mock.MatchedBy(func(req *financeServicePB.GetAssetRequest) bool {
				return req != nil && req.GetIsin() != ""
			})).Return(&financeServicePB.GetAssetResponse{Asset: &finance.Asset{}}, nil).Maybe()
			for _, symbol := range []string{"AAPL", "FB", "META", "MSFT"} {
				test.mockGetAsset(symbol, nil)
			}
			message := etfCreateMessage(test.T(), tc.name, "iShares S&P 100", tc.start, "2020-03-31")
			message.On("MustGet", stream.DBDep).Return(test.db)
			message.On("MustGet", dependency.GetMarketdataClient).Return(mdclient)
			message.On("MustGet", dependency.GetETFScraper).Return(scraper)

			test.Require().NoError(command.CreateBacktestFromETF(ctx, message))

			members := repository.UniverseMember{Conn: test.db}
			first := []string{aaplISIN, metaISIN}
			for _, day := range []time.Time{start, start.AddDate(0, 0, 1)} {
				at, err := members.At(ctx, tc.name, day)
				test.Require().NoError(err)
				test.Equal(first, at, "members on %s are the first published list", day.Format("2006-01-02"))
			}
			symbols, err := members.SymbolsAt(ctx, tc.name, start)
			test.Require().NoError(err)
			test.Equal([]string{"AAPL", "FB"}, symbols)
			at, err := members.At(ctx, tc.name, feb.AddDate(0, 0, -1))
			test.Require().NoError(err)
			test.Equal(first, at, "MSFT is not a member before the list that adds it")
			at, err = members.At(ctx, tc.name, feb)
			test.Require().NoError(err)
			test.Equal([]string{aaplISIN, metaISIN, msftISIN}, at)

			// The window is one quarter, so the walk is bounded by end.
			empty := make([]string, 0)
			for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
				at, err := members.At(ctx, tc.name, day)
				test.Require().NoError(err)
				if len(at) == 0 {
					empty = append(empty, day.Format("2006-01-02"))
				}
			}
			test.Empty(empty, "days with no members")
		})
	}
}

// createETFBacktest runs CreateBacktestFromETF for name over [start, end]
// against fixture lists keyed by as-of date.
func (test *BacktestCommandTest) createETFBacktest(name, start, end string, listings map[time.Time][]dependency.Asset) error {
	mdclient := new(financeServicePB.MockMarketdataClient)
	mdclient.On("GetAsset", mock.Anything, mock.Anything).Return(&financeServicePB.GetAssetResponse{
		Asset: &finance.Asset{Symbol: "ANY"},
	}, nil)
	return test.createETFBacktestWith(context.TODO(), mdclient, name, start, end, listings)
}

// createETFBacktestWith is createETFBacktest with the caller's marketdata
// client and context.
func (test *BacktestCommandTest) createETFBacktestWith(ctx context.Context, mdclient financeServicePB.MarketdataClient,
	name, start, end string, listings map[time.Time][]dependency.Asset,
) error {
	const etf = "iShares S&P 100"
	from, to := test.date(start), test.date(end)
	lookback := time.Date(from.Year(), from.Month()-3, 1, 0, 0, 0, 0, time.UTC)
	window := make([]time.Time, 0)
	before := make([]time.Time, 0)
	for asOf := range listings {
		if !asOf.Before(from) && !asOf.After(to) {
			window = append(window, asOf)
		}
		if !asOf.Before(lookback) && !asOf.After(from) {
			before = append(before, asOf)
		}
	}
	slices.SortFunc(window, func(a, b time.Time) int { return a.Compare(b) })
	slices.SortFunc(before, func(a, b time.Time) int { return a.Compare(b) })

	scraper := new(dependency.MockETFScraper)
	scraper.On("ListSnapshotDates", etf, from, to).Return(window, nil)
	scraper.On("ListSnapshotDates", etf, lookback, from).Return(before, nil)
	for asOf, assets := range listings {
		scraper.On("GetSnapshot", etf, asOf).Return(stampHoldingsAsOf(asOf, assets), nil)
	}
	scraper.On("GetBenchmark", etf).Return("OEF", nil)

	message := etfCreateMessage(test.T(), name, etf, start, end)
	message.On("MustGet", stream.DBDep).Return(test.db)
	message.On("MustGet", dependency.GetMarketdataClient).Return(mdclient)
	message.On("MustGet", dependency.GetETFScraper).Return(scraper)
	allowCalendar(message)
	return command.CreateBacktestFromETF(ctx, message)
}

// renameListings are month-end S&P 100 lists where FB becomes META in the
// 2021-10-31 list. Same ISIN on both sides.
func (test *BacktestCommandTest) renameListings() map[time.Time][]dependency.Asset {
	aapl := dependency.Asset{Symbol: "AAPL", Name: "Apple Inc.", AssetType: "Equity", ISIN: aaplISIN}
	fb := dependency.Asset{Symbol: "FB", Name: "Facebook Inc.", AssetType: "Equity", ISIN: metaISIN}
	meta := dependency.Asset{Symbol: "META", Name: "Meta Platforms Inc.", AssetType: "Equity", ISIN: metaISIN}
	listings := map[time.Time][]dependency.Asset{}
	for _, asOf := range []string{"2021-05-31", "2021-06-30", "2021-07-31", "2021-08-31", "2021-09-30"} {
		listings[test.date(asOf)] = []dependency.Asset{aapl, fb}
	}
	for _, asOf := range []string{"2021-10-31", "2021-11-30", "2021-12-31"} {
		listings[test.date(asOf)] = []dependency.Asset{aapl, meta}
	}
	return listings
}

func (test *BacktestCommandTest) metaAliases() []repository.AliasInterval {
	instruments := repository.Instrument{Conn: test.db}
	aliases, err := instruments.ListAliases(context.TODO(), metaISIN)
	test.Require().NoError(err)
	return aliases
}

// asset_symbol is shared by every ETF backtest. One that ends before the
// rename leaves FB open-ended; a later one that covers the rename still
// creates, and the alias is FB before the rename and META from it.
func (test *BacktestCommandTest) TestCreateBacktestFromETFAfterBacktestThatEndsBeforeRename() {
	listings := test.renameListings()
	rename := test.date("2021-10-31")

	test.Require().NoError(test.createETFBacktest("before-rename", "2021-07-01", "2021-09-30", listings))
	test.Equal([]repository.AliasInterval{
		{ISIN: metaISIN, Symbol: "FB", FromDate: test.date("2021-07-01"), ToDate: nil},
	}, test.metaAliases())

	test.Require().NoError(test.createETFBacktest("over-rename", "2021-09-01", "2021-12-31", listings))
	test.Equal([]repository.AliasInterval{
		{ISIN: metaISIN, Symbol: "FB", FromDate: test.date("2021-07-01"), ToDate: &rename},
		{ISIN: metaISIN, Symbol: "META", FromDate: rename, ToDate: nil},
	}, test.metaAliases())

	members := repository.UniverseMember{Conn: test.db}
	for _, tc := range []struct {
		name string
		day  string
		want []string
	}{
		{name: "before-rename", day: "2021-09-30", want: []string{"AAPL", "FB"}},
		{name: "over-rename", day: "2021-10-30", want: []string{"AAPL", "FB"}},
		{name: "over-rename", day: "2021-10-31", want: []string{"AAPL", "META"}},
	} {
		symbols, err := members.SymbolsAt(context.TODO(), tc.name, test.date(tc.day))
		test.Require().NoError(err)
		test.Equal(tc.want, symbols, "%s on %s", tc.name, tc.day)
	}
}

// Reverse order: the backtest over the rename is created first. An older
// backtest that sees FB open-ended still creates, and its FB ends where META
// starts instead of reopening the alias.
func (test *BacktestCommandTest) TestCreateBacktestFromETFBeforeRenameAfterBacktestOverIt() {
	listings := test.renameListings()
	rename := test.date("2021-10-31")

	test.Require().NoError(test.createETFBacktest("over-rename", "2021-09-01", "2021-12-31", listings))
	test.Require().NoError(test.createETFBacktest("before-rename", "2021-07-01", "2021-09-30", listings))
	test.Equal([]repository.AliasInterval{
		{ISIN: metaISIN, Symbol: "FB", FromDate: test.date("2021-07-01"), ToDate: &rename},
		{ISIN: metaISIN, Symbol: "META", FromDate: rename, ToDate: nil},
	}, test.metaAliases())
}

// Published lists that name two tickers for one ISIN on the same day are a
// real conflict, and the second create is refused.
func (test *BacktestCommandTest) TestCreateBacktestFromETFRefusesConflictingTicker() {
	listings := test.renameListings()
	test.Require().NoError(test.createETFBacktest("over-rename", "2021-09-01", "2021-12-31", listings))

	other := dependency.Asset{Symbol: "FBX", Name: "Facebook Inc.", AssetType: "Equity", ISIN: metaISIN}
	aapl := dependency.Asset{Symbol: "AAPL", Name: "Apple Inc.", AssetType: "Equity", ISIN: aaplISIN}
	conflicting := map[time.Time][]dependency.Asset{
		test.date("2021-10-31"): {aapl, other},
		test.date("2021-11-30"): {aapl, other},
	}
	err := test.createETFBacktest("conflict", "2021-10-31", "2021-11-30", conflicting)
	test.Require().ErrorIs(err, repository.ErrAliasConflict)
	test.Require().ErrorContains(err, "asset_symbol_no_overlap")

	rename := test.date("2021-10-31")
	test.Equal([]repository.AliasInterval{
		{ISIN: metaISIN, Symbol: "FB", FromDate: test.date("2021-09-01"), ToDate: &rename},
		{ISIN: metaISIN, Symbol: "META", FromDate: rename, ToDate: nil},
	}, test.metaAliases())
}

func (test *BacktestCommandTest) TestDownloadFinancialData() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{
				Symbol:  "AAPL",
				Enabled: true,
			},
		},
	})
	test.Require().NoError(err)
	msg := new(stream.MockMessage)
	msg.On("MustGet", stream.DBDep).Return(test.db)
	msg.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	msg.On("ParsePayload", &bs.DownloadFinancialDataCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.DownloadFinancialDataCommand)
		payload.BacktestName = "test-backtest"
	})

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(nil, io.EOF)

	test.mdclient.On("DownloadHistoricalData", mock.Anything, &financeServicePB.DownloadHistoricalDataRequest{
		Symbols:       []string{"SPY", "AAPL"},
		StartDate:     &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:       &pb.Date{Year: 2023, Month: 12, Day: 31},
		SessionCutoff: &pb.Date{Year: 2026, Month: 10, Day: 30},
		Provider:      supplier.DefaultProvider,
	}).Return(clientStreamMock, nil)

	test.coverDays(msg, []string{"2022-01-03", "2022-01-04"}, "SPY", "AAPL")

	err = command.DownloadFinancialData(context.TODO(), msg)
	test.Require().NoError(err)
	test.mdclient.AssertExpectations(test.T())
}

func (test *BacktestCommandTest) TestDownloadFinancialDataStopsOnBlockedProvider() {
	const blocked = "Stooq blocked the download for AAPL (it returned a bot-check page instead of data). Retry with --provider yahoo."
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{
				Symbol:  "AAPL",
				Enabled: true,
			},
		},
	})
	test.Require().NoError(err)
	msg := new(stream.MockMessage)
	msg.On("MustGet", stream.DBDep).Return(test.db)
	msg.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	msg.On("ParsePayload", &bs.DownloadFinancialDataCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.DownloadFinancialDataCommand)
		payload.BacktestName = "test-backtest"
	})

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(nil, status.Error(codes.FailedPrecondition, blocked))
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)
	useEngine(msg, weekdayEngine())

	err = command.DownloadFinancialData(context.TODO(), msg)
	test.Require().EqualError(err, blocked)

	// The CREATING step stored the backtest; a block deletes it again so the
	// retry with the other provider is not refused as a duplicate name.
	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)

	retry := new(stream.MockMessage)
	retry.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
		bytes, err := proto.Marshal(test.backtest)
		test.Require().NoError(err)
		payload.Backtest = bytes
	})
	retry.On("MustGet", stream.DBDep).Return(test.db)
	allowCalendar(retry)
	test.Require().NoError(command.CreateBacktestFromBacktest(context.TODO(), retry))

	b, err := backtests.Get(context.TODO(), "test-backtest")
	test.Require().NoError(err)
	test.Equal("test-backtest", b.Name)
}

func (test *BacktestCommandTest) downloadMessage(name string) *stream.MockMessage {
	msg := new(stream.MockMessage)
	msg.On("MustGet", stream.DBDep).Return(test.db)
	msg.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	msg.On("ParsePayload", &bs.DownloadFinancialDataCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.DownloadFinancialDataCommand)
		payload.BacktestName = name
	})
	useEngine(msg, weekdayEngine())
	return msg
}

func (test *BacktestCommandTest) createAgain() {
	retry := new(stream.MockMessage)
	retry.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
		bytes, err := proto.Marshal(test.backtest)
		test.Require().NoError(err)
		payload.Backtest = bytes
	})
	retry.On("MustGet", stream.DBDep).Return(test.db)
	allowCalendar(retry)
	test.Require().NoError(command.CreateBacktestFromBacktest(context.TODO(), retry))
}

// allowCalendar makes a create's calendar read succeed, so the start check
// does not refuse a date inside the calendar.
func allowCalendar(msg *stream.MockMessage) {
	eng := new(engine.MockEngine)
	eng.On("Sessions", mock.Anything, mock.Anything, mock.Anything).
		Return([]time.Time{time.Date(2022, 1, 3, 0, 0, 0, 0, time.UTC)}, nil)
	msg.On("Call", mock.Anything, dependency.GetEngineKey).Return(eng, nil)
}

func (test *BacktestCommandTest) TestDownloadFinancialDataStreamErrorRemovesBacktest() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "AAPL", Enabled: true},
			{Symbol: "MSFT", Enabled: true},
		},
	})
	test.Require().NoError(err)

	// AAPL is OK, then the stream breaks. We can't tell which bars were
	// stored, so the whole backtest goes. A STATUS_ERROR is a different
	// path (no price data) and fails before a later stream error.
	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "AAPL",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_OK,
	}, nil).Once()
	clientStreamMock.On("Recv", mock.Anything).Return(nil, status.Error(codes.Unavailable, "connection refused"))
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("test-backtest"))
	test.Require().EqualError(err, "Downloading prices failed: connection refused. Nothing was changed. Run the same create again.")

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
	var periods, assets int
	test.Require().NoError(test.db.QueryRow(context.TODO(),
		`SELECT count(*) FROM backtest_period WHERE backtest_name=$1`, "test-backtest").Scan(&periods))
	test.Require().NoError(test.db.QueryRow(context.TODO(),
		`SELECT count(*) FROM backtest_period_asset WHERE backtest_name=$1`, "test-backtest").Scan(&assets))
	test.Zero(periods)
	test.Zero(assets)

	// Create again under the same name.
	test.createAgain()
	b, err := backtests.Get(context.TODO(), "test-backtest")
	test.Require().NoError(err)
	test.Equal("test-backtest", b.Name)
}

func (test *BacktestCommandTest) TestDownloadFinancialDataConnectionErrorRemovesBacktest() {
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).
		Return(nil, status.Error(codes.Unavailable, "Finance service unreachable"))

	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("test-backtest"))
	test.Require().EqualError(err, "Downloading prices failed: finance service unreachable. Nothing was changed. Run the same create again.")

	backtests := repository.Backtest{Conn: test.db}
	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)

	test.createAgain()
	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) TestDownloadFinancialDataRemovesBacktestWhenSymbolHasNoPriceData() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "FB", Enabled: true},
		},
	})
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "FB",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "no price data for FB",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	// Periods on the fixture span 2022-01-01 .. 2023-12-31.
	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("test-backtest"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'test-backtest': yahoo has no prices for FB between 2022-01-01 and 2023-12-31. "+
			"The backtest wasn't saved. Check the symbol and dates, or try another provider with --provider, "+
			"then run `fbull backtest create` again.")

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

const laterTickerSentence = "Prices for VOD come from VOD.L, the company's later ticker, " +
	"which is listed outside the US (London, GBP). Global markets aren't supported yet."

func (test *BacktestCommandTest) vodBacktest() {
	test.T().Helper()
	item, ok := proto.Clone(test.backtest).(*backtest.Backtest)
	test.Require().True(ok)
	item.Name = "vod-2020"
	item.Provider = "yahoo"
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.TODO(), item)
	test.Require().NoError(err)
	err = backtests.UpdatePeriod(context.TODO(), "vod-2020", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "VOD", Enabled: true}},
	})
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) laterTickerStream() {
	test.T().Helper()
	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "VOD",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  laterTickerSentence,
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)
}

func (test *BacktestCommandTest) TestDownloadShowsARefusedLaterTicker() {
	test.vodBacktest()
	test.laterTickerStream()
	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("vod-2020"))
	test.Require().EqualError(err, "Couldn't load data for backtest 'vod-2020': "+laterTickerSentence+
		" The backtest wasn't saved. Remove VOD, then run `fbull backtest create` again.")
	_, err = (&repository.Backtest{Conn: test.db}).Get(context.TODO(), "vod-2020")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

func (test *BacktestCommandTest) TestDownloadShowsARefusedLaterTickerWhenTheBacktestStays() {
	test.vodBacktest()
	test.refuseBacktestDelete()
	test.laterTickerStream()
	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("vod-2020"))
	test.Require().EqualError(err, "Couldn't load data for backtest 'vod-2020': "+laterTickerSentence+
		" The backtest was partly saved and couldn't be removed. Run `fbull backtest delete vod-2020` first. "+
		"Remove VOD, then run `fbull backtest create` again.")
	_, err = (&repository.Backtest{Conn: test.db}).Get(context.TODO(), "vod-2020")
	test.Require().NoError(err)
}

// The no-bars sentence names the backtest's own provider, not the default.
func (test *BacktestCommandTest) TestDownloadFinancialDataNoPriceDataNamesProvider() {
	stooq, ok := proto.Clone(test.backtest).(*backtest.Backtest)
	test.Require().True(ok)
	stooq.Name = "stooq-backtest"
	stooq.Provider = "stooq"
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.TODO(), stooq)
	test.Require().NoError(err)
	err = backtests.UpdatePeriod(context.TODO(), "stooq-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "FB", Enabled: true},
		},
	})
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "FB",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "no price data for FB",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("stooq-backtest"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'stooq-backtest': stooq has no prices for FB between 2022-01-01 and 2023-12-31. "+
			"The backtest wasn't saved. Check the symbol and dates, or try another provider with --provider, "+
			"then run `fbull backtest create` again.")
}

// The exact no-price sentence, with the period, backtest and symbol from
// real values: no "try again later" and no other options.
func (test *BacktestCommandTest) TestDownloadFinancialDataNoPriceDataExactSentence() {
	oef, ok := proto.Clone(test.backtest).(*backtest.Backtest)
	test.Require().True(ok)
	oef.Name = "oef-2024q1"
	oef.Periods = []*backtest.Backtest_Period{{
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 3, Day: 28},
		Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "XYZ", Enabled: true}},
	}}
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.TODO(), oef)
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "XYZ",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "no price data for XYZ",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("oef-2024q1"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'oef-2024q1': yahoo has no prices for XYZ between 2024-01-02 and 2024-03-28. "+
			"The backtest wasn't saved. Check the symbol and dates, or try another provider with --provider, "+
			"then run `fbull backtest create` again.")
	test.NotContains(err.Error(), "later")
	test.NotContains(err.Error(), "--skip-missing")

	_, err = backtests.Get(context.TODO(), "oef-2024q1")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

// An asked equity the provider has no ISIN for gets its own sentence: a
// retry can't help, so it doesn't say "try again". The finance text is not
// shown. The ISIN lookup is always Yahoo, so the sentence names yahoo even
// for stooq bars and doesn't suggest another --provider.
func (test *BacktestCommandTest) TestDownloadFinancialDataNoISINExactSentence() {
	oef, ok := proto.Clone(test.backtest).(*backtest.Backtest)
	test.Require().True(ok)
	oef.Name = "oef-2024q1"
	oef.Provider = "stooq"
	oef.Periods = []*backtest.Backtest_Period{{
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 3, Day: 28},
		Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "XYZ", Enabled: true}},
	}}
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.TODO(), oef)
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "XYZ",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "no identity for XYZ",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("oef-2024q1"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'oef-2024q1': yahoo doesn't identify XYZ well enough to follow ticker changes, "+
			"so it can't be used. The backtest wasn't saved. Remove XYZ, then run `fbull backtest create` again.")
	test.NotContains(err.Error(), "no ISIN")
	test.NotContains(err.Error(), "--provider")
	test.NotContains(err.Error(), "stooq")
	test.NotContains(err.Error(), "Try again")

	_, err = backtests.Get(context.TODO(), "oef-2024q1")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

// A bar the finance storage refused is named as a refusal, not hidden behind
// the generic download sentence or reported as an order rejection.
func (test *BacktestCommandTest) TestDownloadFinancialDataNamesStorageRefusal() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "XYZ", Enabled: true},
		},
	})
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "XYZ",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "yahoo sent an invalid price for XYZ on 2022-05-02 (0, negative or not a number)",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("test-backtest"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'test-backtest': yahoo sent an invalid price for XYZ on 2022-05-02 "+
			"(0, negative or not a number). The backtest wasn't saved. Try another provider with --provider, "+
			"or report it at https://github.com/lhjnilsson/foreverbull/issues.")
	test.Require().NotContains(err.Error(), "order rejected")

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

// A refused out-of-range volume gets its own sentence and the same
// provider-fault next step as a refused price.
func (test *BacktestCommandTest) TestDownloadFinancialDataNamesVolumeRefusal() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "XYZ", Enabled: true},
		},
	})
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "XYZ",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "yahoo sent an invalid volume for XYZ on 2026-05-02 (out of range)",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("test-backtest"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'test-backtest': yahoo sent an invalid volume for XYZ on 2026-05-02 "+
			"(out of range). The backtest wasn't saved. Try another provider with --provider, "+
			"or report it at https://github.com/lhjnilsson/foreverbull/issues.")

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

// A GetAsset / store style STATUS_ERROR must fail create like the no-bars
// case: remove the backtest and return the user-facing sentence. Raw error
// text (gRPC, stack traces) must not appear in that sentence.
func (test *BacktestCommandTest) TestDownloadFinancialDataRemovesBacktestWhenOtherSymbolErrors() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "AAPL", Enabled: true},
			{Symbol: "MSFT", Enabled: true},
		},
	})
	test.Require().NoError(err)

	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "AAPL",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "rpc error: code = Internal desc = asset lookup failed",
	}, nil).Once()
	// Main still continues after a non-no-bars STATUS_ERROR; EOF lets that
	// path finish so the assertion is EqualError rather than a mock panic.
	clientStreamMock.On("Recv", mock.Anything).Return(nil, io.EOF).Maybe()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err = command.DownloadFinancialData(context.TODO(), test.downloadMessage("test-backtest"))
	test.Require().EqualError(err,
		"Couldn't load data for backtest 'test-backtest': the price download failed for AAPL. The backtest wasn't saved. "+
			"Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.")
	test.Require().NotContains(err.Error(), "rpc error")
	test.Require().NotContains(err.Error(), "Internal")
	test.Require().NotContains(err.Error(), "asset lookup")

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

const invalidTickerCopy = "Couldn't load data for backtest 'oef-2024q1': symbol 7 of 99 isn't a valid ticker. " +
	"Use 1 to 32 letters, digits, or . ^ = _ -. The backtest wasn't saved. " +
	"Fix that symbol and run `fbull backtest create` again."

// createOEF stores backtest oef-2024q1 whose download request has the SPY
// benchmark plus assetCount assets.
func (test *BacktestCommandTest) createOEF(assetCount int) {
	b := proto.Clone(test.backtest).(*backtest.Backtest)
	b.Name = "oef-2024q1"
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.TODO(), b)
	test.Require().NoError(err)
	assets := make([]*backtest.Backtest_Period_Asset, 0, assetCount)
	for i := range assetCount {
		assets = append(assets, &backtest.Backtest_Period_Asset{Symbol: fmt.Sprintf("S%02d", i+1), Enabled: true})
	}
	test.Require().NoError(backtests.UpdatePeriod(context.TODO(), b.Name, &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets:    assets,
	}))
}

// The finance service refuses symbol 7 of the 99 this create sent. Create
// names the position and the count, never the symbol, and drops the
// "Downloading prices failed" wrapper. The refusal can arrive on the call or
// on the first Recv of the stream.
func (test *BacktestCommandTest) TestDownloadFinancialDataNamesInvalidTickerByPosition() {
	refusal := status.Error(codes.InvalidArgument,
		"symbol 7 of 99 isn't a valid ticker (use 1 to 32 letters, digits, or . ^ = _ -)")
	for name, onCall := range map[string]bool{"on call": true, "on recv": false} {
		test.Run(name, func() {
			test.SetupTest()
			test.createOEF(98)
			var sent int
			call := test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				sent = len(args.Get(1).(*financeServicePB.DownloadHistoricalDataRequest).GetSymbols())
			})
			if onCall {
				call.Return(nil, refusal)
			} else {
				clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
				clientStreamMock.On("Recv", mock.Anything).Return(nil, refusal)
				call.Return(clientStreamMock, nil)
			}

			err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("oef-2024q1"))

			test.Equal(99, sent)
			test.Require().EqualError(err, invalidTickerCopy)
			backtests := repository.Backtest{Conn: test.db}
			_, err = backtests.Get(context.TODO(), "oef-2024q1")
			test.Require().ErrorIs(err, pgx.ErrNoRows)
		})
	}
}

// A refusal that doesn't fit this request (another count) is not shown as an
// invalid ticker.
func (test *BacktestCommandTest) TestDownloadFinancialDataIgnoresInvalidTickerForAnotherCount() {
	test.createOEF(98)
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(nil,
		status.Error(codes.InvalidArgument, "symbol 7 of 98 isn't a valid ticker (use 1 to 32 letters, digits, or . ^ = _ -)"))

	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("oef-2024q1"))

	test.Require().Error(err)
	test.NotContains(err.Error(), "Fix that symbol")
	test.NotContains(err.Error(), "symbol 7 of 99")
}

const shopTORemoved = "Couldn't create backtest 'stooq-shop': SHOP.TO is listed outside the US (the .TO suffix isn't a US exchange). " +
	"Global markets aren't supported yet. The backtest wasn't saved. " +
	"Remove SHOP.TO, then run `fbull backtest create` again."

const shopTOKept = "Couldn't create backtest 'stooq-shop': SHOP.TO is listed outside the US (the .TO suffix isn't a US exchange). " +
	"Global markets aren't supported yet. The backtest was partly saved and couldn't be removed. " +
	"Run `fbull backtest delete stooq-shop` first. " +
	"Remove SHOP.TO, then run `fbull backtest create` again."

// prepareStooqShopDownload stores stooq-shop with SHOP.TO and answers the
// download with Stooq's refusal.
func (test *BacktestCommandTest) prepareStooqShopDownload() {
	stooq, ok := proto.Clone(test.backtest).(*backtest.Backtest)
	test.Require().True(ok)
	stooq.Name = "stooq-shop"
	stooq.Provider = "stooq"
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.TODO(), stooq)
	test.Require().NoError(err)
	err = backtests.UpdatePeriod(context.TODO(), "stooq-shop", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets: []*backtest.Backtest_Period_Asset{
			{Symbol: "SHOP.TO", Enabled: true},
		},
	})
	test.Require().NoError(err)
}

// An unsupported Stooq exchange suffix fails create with the refusal and
// create's own step, and the backtest is removed.
func (test *BacktestCommandTest) TestDownloadFinancialDataShowsStooqExchangeRefusal() {
	test.prepareStooqShopDownload()

	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("stooq-shop"))

	test.Require().EqualError(err, shopTORemoved)
	_, err = (&repository.Backtest{Conn: test.db}).Get(context.TODO(), "stooq-shop")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
	test.mdclient.AssertNotCalled(test.T(), "DownloadHistoricalData", mock.Anything, mock.Anything)
}

// When that backtest could not be removed, the same refusal says to delete
// it first. The name is still taken.
func (test *BacktestCommandTest) TestDownloadFinancialDataKeepsStooqExchangeRefusalWhenRemovalFails() {
	test.refuseBacktestDelete()
	test.prepareStooqShopDownload()

	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("stooq-shop"))

	test.Require().EqualError(err, shopTOKept)
	test.NotContains(err.Error(), "refused")
	stored, err := (&repository.Backtest{Conn: test.db}).Get(context.TODO(), "stooq-shop")
	test.Require().NoError(err)
	test.Equal("stooq-shop", stored.Name)
}

// A ticker with more than one instrument names the provider and the ticker,
// and points at the exchange suffix instead of a retry.
func (test *BacktestCommandTest) TestDownloadFinancialDataNamesAmbiguousSymbol() {
	test.createOEF(98)
	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "SYM",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "yahoo has more than one instrument for SYM",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("oef-2024q1"))

	test.Require().EqualError(err,
		"Couldn't load data for backtest 'oef-2024q1': yahoo has more than one instrument for SYM. "+
			"The backtest wasn't saved. Use the exact ticker with its exchange suffix (for example VOD.L), "+
			"or use another provider with --provider.")
	backtests := repository.Backtest{Conn: test.db}
	_, err = backtests.Get(context.TODO(), "oef-2024q1")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
}

// The ambiguous sentence about another ticker than the response's symbol is
// not shown; create falls back to the generic download sentence.
func (test *BacktestCommandTest) TestDownloadFinancialDataIgnoresAmbiguousSentenceForAnotherSymbol() {
	test.createOEF(98)
	clientStreamMock := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStreamMock.On("Recv", mock.Anything).Return(&financeServicePB.DownloadHistoricalDataResponse{
		Symbol: "SYM",
		Status: financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR,
		Error:  "yahoo has more than one instrument for OTHER",
	}, nil).Once()
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStreamMock, nil)

	err := command.DownloadFinancialData(context.TODO(), test.downloadMessage("oef-2024q1"))

	test.Require().EqualError(err,
		"Couldn't load data for backtest 'oef-2024q1': the price download failed for SYM. The backtest wasn't saved. "+
			"Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.")
}

func (test *BacktestCommandTest) ingestMessage(name string, ziplineEngine engine.Engine) *stream.MockMessage {
	test.recordClosedEndIfMissing(name)
	return test.ingestMessageRaw(name, ziplineEngine)
}

func (test *BacktestCommandTest) ingestionObjectID(name string) string {
	test.T().Helper()
	var id string
	err := test.db.QueryRow(context.Background(), `SELECT id FROM backtest WHERE name = $1`, name).Scan(&id)
	test.Require().NoError(err)
	test.Require().NotEmpty(id)
	return id
}

func (test *BacktestCommandTest) ingestMessageRaw(name string, ziplineEngine engine.Engine) *stream.MockMessage {
	store := new(storage.MockStorage)
	store.On("DeleteObject", mock.Anything, storage.IngestionsBucket, test.ingestionObjectID(name)).Return(nil).Maybe()
	msg := new(stream.MockMessage)
	msg.On("MustGet", stream.DBDep).Return(test.db)
	msg.On("MustGet", stream.StorageDep).Return(store)
	msg.On("Call", mock.Anything, dependency.GetEngineKey).Return(ziplineEngine, nil)
	msg.On("ParsePayload", &bs.IngestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.IngestCommand)
		payload.BacktestName = name
	})
	return msg
}

// recordClosedEndIfMissing stores the backtest's last period end as the
// cut-off when a test ingests without running the download. A cut-off the
// download already recorded is left as it is.
func (test *BacktestCommandTest) recordClosedEndIfMissing(name string) {
	var closed *time.Time
	err := test.db.QueryRow(context.Background(), `SELECT closed_end FROM backtest WHERE name = $1`, name).Scan(&closed)
	test.Require().NoError(err)
	if closed != nil {
		return
	}
	_, err = test.db.Exec(context.Background(), `
		UPDATE backtest SET closed_end = (
			SELECT max(end_date) FROM backtest_period WHERE backtest_name = $1
		) WHERE name = $1`, name)
	test.Require().NoError(err)
}

// An ingest error reported by the data service removes the backtest, its
// periods and its assets, so the same create works again without a delete.
// The step message is the user-facing copy and carries no password.
// A notice does not fail the ingest. The handler completes with it so the
// CLI shows it, and the backtest stays.
func (test *BacktestCommandTest) TestIngestWritesUnderTheBacktestID() {
	id := test.ingestionObjectID("test-backtest")
	var got string
	ziplineEngine := new(engine.MockEngine)
	ziplineEngine.On("Ingest", mock.Anything, mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		got = args.Get(2).(*storage.Object).Name
	}).Return(nil, nil)

	err := command.Ingest(context.TODO(), test.ingestMessage("test-backtest", ziplineEngine))
	test.Require().NoError(err)
	test.Equal(id, got)
}

func (test *BacktestCommandTest) TestIngestNoticeKeepsBacktest() {
	backtests := repository.Backtest{Conn: test.db}
	line := "Example notice for AAPL on 2022-03-02."
	ziplineEngine := new(engine.MockEngine)
	ziplineEngine.On("Ingest", mock.Anything, mock.Anything, mock.Anything).Return([]string{line}, nil)

	err := command.Ingest(context.TODO(), test.ingestMessage("test-backtest", ziplineEngine))
	var notice *stream.Notice
	test.Require().ErrorAs(err, &notice)
	test.Equal([]string{line}, notice.Lines)

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) TestIngestErrorRemovesBacktest() {
	backtests := repository.Backtest{Conn: test.db}
	err := backtests.UpdatePeriod(context.TODO(), "test-backtest", &backtest.Backtest_Period{
		StartDate: &pb.Date{Year: 2022, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2022, Month: 12, Day: 31},
		Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "AAPL", Enabled: true}},
	})
	test.Require().NoError(err)

	ziplineEngine := new(engine.MockEngine)
	ziplineEngine.On("Ingest", mock.Anything, mock.Anything, mock.Anything).Return(nil, fmt.Errorf("error ingesting: %w",
		status.Error(codes.FailedPrecondition, "the data service is missing its database driver (psycopg)"+
			"\nDetails: ModuleNotFoundError: No module named 'psycopg' (postgresql://foreverbull:s3cr3t@postgres/x)")))

	err = command.Ingest(context.TODO(), test.ingestMessage("test-backtest", ziplineEngine))
	test.Require().EqualError(err, "Couldn't load data for backtest 'test-backtest': the data service is missing "+
		"its database driver (psycopg). This is a bug in the Foreverbull install, not in your strategy or settings. "+
		"Nothing was saved, so run `fbull backtest create` again once it's fixed."+
		"\nDetails: ModuleNotFoundError: No module named 'psycopg' (postgresql://foreverbull:***@postgres/x)")
	test.NotContains(err.Error(), "s3cr3t")

	_, err = backtests.Get(context.TODO(), "test-backtest")
	test.Require().ErrorIs(err, pgx.ErrNoRows)
	var periods, assets int
	test.Require().NoError(test.db.QueryRow(context.TODO(),
		`SELECT count(*) FROM backtest_period WHERE backtest_name=$1`, "test-backtest").Scan(&periods))
	test.Require().NoError(test.db.QueryRow(context.TODO(),
		`SELECT count(*) FROM backtest_period_asset WHERE backtest_name=$1`, "test-backtest").Scan(&assets))
	test.Zero(periods)
	test.Zero(assets)

	test.createAgain()
	b, err := backtests.Get(context.TODO(), "test-backtest")
	test.Require().NoError(err)
	test.Equal("test-backtest", b.Name)
}

func civilToday() string {
	year, month, day := time.Now().Date()
	return fmt.Sprintf("%04d-%02d-%02d", year, int(month), day)
}

func etfCreateMessage(t *testing.T, name, etf, start, end string) *stream.MockMessage {
	t.Helper()
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromETFCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromETFCommand)
		payload.BacktestName = name
		payload.ETFName = etf
		payload.StartDate = start
		payload.EndDate = end
		payload.Provider = "yahoo"
	})
	allowCalendar(message)
	return message
}

func TestCreateRefusesAMissingProvider(t *testing.T) {
	for _, provider := range []string{"", "  "} {
		message := new(stream.MockMessage)
		message.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
			payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
			bytes, err := proto.Marshal(&backtest.Backtest{Name: "spy", Provider: provider})
			require.NoError(t, err)
			payload.Backtest = bytes
		})
		err := command.CreateBacktestFromBacktest(context.Background(), message)
		require.ErrorIs(t, err, repository.ErrProviderMissing)
		require.EqualError(t, err, usercopy.BacktestProviderMissing)
		message.AssertNotCalled(t, "MustGet", mock.Anything)
	}

	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromETFCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromETFCommand)
		payload.BacktestName = "spy"
		payload.ETFName = "iShares S&P 100"
		payload.StartDate = "2020-01-01"
		payload.EndDate = "2020-12-31"
	})
	err := command.CreateBacktestFromETF(context.Background(), message)
	require.ErrorIs(t, err, repository.ErrProviderMissing)
	require.EqualError(t, err, usercopy.BacktestProviderMissing)
	message.AssertNotCalled(t, "MustGet", mock.Anything)
}

func TestCreateBacktestFromETFRejectsInvalidInput(t *testing.T) {
	today := civilToday()
	cases := []struct {
		name  string
		etf   string
		start string
		end   string
		want  string
	}{
		{"", "iShares S&P 100", "2020-01-01", "2020-12-31", "Enter a name for the backtest."},
		{"   ", "iShares S&P 100", "2020-01-01", "2020-12-31", "Enter a name for the backtest."},
		{"demo", "not-a-fund", "2020-01-01", "2020-12-31", "Unknown ETF 'not-a-fund'. Known funds: iShares S&P 100."},
		{"demo", "iShares S&P 100", "not-a-date", "2020-12-31", "'not-a-date' is not a date. Use YYYY-MM-DD, for example 2024-01-31."},
		{"demo", "iShares S&P 100", "20200101", "2020-12-31", "'20200101' is not a date. Use YYYY-MM-DD, for example 2024-01-31."},
		{"demo", "iShares S&P 100", "2020-02-31", "2020-03-31", "'2020-02-31' is not a date. Use YYYY-MM-DD, for example 2024-01-31."},
		{"demo", "iShares S&P 100", "1999-01-01", "2020-12-31", "iShares S&P 100 started on 2000-10-23. Choose a start date on or after that day."},
		{"demo", "iShares S&P 100", "2999-01-01", "2999-12-31", "2999-01-01 is after today (" + today + ")."},
		{"demo", "iShares S&P 100", "2020-06-01", "2020-01-01", "End date 2020-01-01 is before start date 2020-06-01."},
		{"demo", "iShares S&P 100", "2020-01-01", "not-a-date", "'not-a-date' is not a date. Use YYYY-MM-DD, for example 2024-01-31."},
		{"demo", "iShares S&P 100", "2020-01-01", "2999-01-01", "End date 2999-01-01 is after today (" + today + ")."},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			message := etfCreateMessage(t, tc.name, tc.etf, tc.start, tc.end)
			err := command.CreateBacktestFromETF(context.Background(), message)
			require.EqualError(t, err, tc.want)
			require.NotContains(t, err.Error(), "json")
			require.NotContains(t, err.Error(), "parsing time")
			message.AssertNumberOfCalls(t, "MustGet", 0)
		})
	}
}

func TestCreateBacktestFromETFLongRangeIsNotInvalid(t *testing.T) {
	message := etfCreateMessage(t, "sp100", "iShares S&P 100", "2020-01-01", "2025-12-31")
	scraper := new(dependency.MockETFScraper)
	message.On("MustGet", dependency.GetETFScraper).Return(scraper)
	start := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2025, time.December, 31, 0, 0, 0, 0, time.UTC)
	scraper.On("ListSnapshotDates", "iShares S&P 100", start, end).Return(nil, errors.New("sentinel"))

	err := command.CreateBacktestFromETF(context.Background(), message)
	require.ErrorContains(t, err, "sentinel")
	require.NotContains(t, err.Error(), "is not a date")
	require.NotContains(t, err.Error(), "after today")
	require.NotContains(t, err.Error(), "started on")
	require.NotContains(t, err.Error(), "Unknown ETF")
	message.AssertNotCalled(t, "MustGet", stream.DBDep)
	scraper.AssertExpectations(t)
}
