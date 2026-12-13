package command_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"

	"github.com/jackc/pgx/v5"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/dependency"
	bs "github.com/lhjnilsson/foreverbull/pkg/backtest/stream"
	financepkg "github.com/lhjnilsson/foreverbull/pkg/finance"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/proto"
)

func (test *BacktestCommandTest) quoteLondon() func() {
	return financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
		switch strings.ToUpper(symbol) {
		case "VOD.L", "^FTSE":
			return financepkg.Quote{Exchange: "LSE", Currency: "GBP", Reported: true}, nil
		case "BMW.DE":
			return financepkg.Quote{Exchange: "GER", Currency: "EUR", Reported: true}, nil
		case "XYZ":
			return financepkg.Quote{Exchange: "NMS", Currency: "CAD", Reported: true}, nil
		default:
			return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
		}
	})
}

func (test *BacktestCommandTest) createFile(b *backtest.Backtest) error {
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
		bytes, err := proto.Marshal(b)
		test.Require().NoError(err)
		payload.Backtest = bytes
	})
	message.On("MustGet", stream.DBDep).Return(test.db)
	allowCalendar(message)
	return command.CreateBacktestFromBacktest(context.Background(), message)
}

func (test *BacktestCommandTest) periodAssets(symbols ...string) []*backtest.Backtest_Period {
	assets := make([]*backtest.Backtest_Period_Asset, len(symbols))
	for i, symbol := range symbols {
		assets[i] = &backtest.Backtest_Period_Asset{Symbol: symbol, Enabled: true}
	}
	return []*backtest.Backtest_Period{{
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 1},
		EndDate:   &pb.Date{Year: 2024, Month: 3, Day: 31},
		Assets:    assets,
	}}
}

func (test *BacktestCommandTest) assertNothingStored(name string) {
	test.T().Helper()
	_, err := (&repository.Backtest{Conn: test.db}).Get(context.Background(), name)
	test.Require().ErrorIs(err, pgx.ErrNoRows)
	var assets, bars int
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM asset`).Scan(&assets))
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM ohlc`).Scan(&bars))
	test.Zero(assets)
	test.Zero(bars)
}

type screenNotAsked struct {
	asked []string
}

func (s *screenNotAsked) ScreenHolding(context.Context, string, string, string, string) error {
	return errors.New("the identity screen ran")
}

func (s *screenNotAsked) ScreenHoldings(context.Context, string, []usercopy.HoldingLine) error {
	return errors.New("the identity screen ran")
}

func (s *screenNotAsked) ScreenTicker(_ context.Context, _, symbol string, _ time.Time, _ usercopy.Role) error {
	s.asked = append(s.asked, symbol)
	return errors.New("the identity screen ran")
}

func (s *screenNotAsked) ScreenTickers(_ context.Context, _ string, symbols []string, _ time.Time, _ usercopy.Role) error {
	s.asked = append(s.asked, symbols...)
	return errors.New("the identity screen ran")
}

func (s *screenNotAsked) CurrentTicker(context.Context, string) (string, error) {
	return "", errors.New("the identity screen ran")
}

// quietScreen passes the holdings check. CurrentTicker is the answer
// tickersForMarkets has to turn into a sentence.
type quietScreen struct {
	ticker string
	err    error
}

func (quietScreen) ScreenHolding(context.Context, string, string, string, string) error { return nil }
func (quietScreen) ScreenHoldings(context.Context, string, []usercopy.HoldingLine) error {
	return nil
}
func (quietScreen) ScreenTicker(context.Context, string, string, time.Time, usercopy.Role) error {
	return nil
}
func (quietScreen) ScreenTickers(context.Context, string, []string, time.Time, usercopy.Role) error {
	return nil
}
func (s quietScreen) CurrentTicker(context.Context, string) (string, error) {
	return s.ticker, s.err
}

func (test *BacktestCommandTest) TestTwoBacktestsKeepDifferentPins() {
	undo := financepkg.SetIdentityScreen(quietScreen{ticker: "AAPL"})
	defer undo()
	restore := financepkg.SetQuoteReader(func(context.Context, string, string, string) (financepkg.Quote, error) {
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	nyse := dependency.Asset{Symbol: "AAPL", Name: "Apple", AssetType: "Equity", ISIN: aaplISIN, MIC: "XNYS", Currency: "USD"}
	nasdaq := dependency.Asset{Symbol: "AAPL", Name: "Apple", AssetType: "Equity", ISIN: aaplISIN, MIC: "XNAS", Currency: "USD"}
	err := test.createETFBacktestNamed("pin-nyse", "iShares S&P 100", "OEF", "2017-06-30", "2017-06-30",
		map[time.Time][]dependency.Asset{test.date("2017-06-30"): {nyse}})
	test.Require().NoError(err)
	err = test.createETFBacktestNamed("pin-nasdaq", "iShares S&P 100", "OEF", "2023-06-30", "2023-06-30",
		map[time.Time][]dependency.Asset{test.date("2023-06-30"): {nasdaq}})
	test.Require().NoError(err)
	var nysePin, nasdaqPin int64
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT listing_id FROM backtest_pin WHERE backtest_name = 'pin-nyse' AND isin = $1`, aaplISIN).Scan(&nysePin))
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT listing_id FROM backtest_pin WHERE backtest_name = 'pin-nasdaq' AND isin = $1`, aaplISIN).Scan(&nasdaqPin))
	test.NotEqual(nysePin, nasdaqPin)
	var listingID *int64
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT listing_id FROM instrument_identifier
		 WHERE scheme = 'isin' AND value = $1 AND superseded_at IS NULL`, aaplISIN).Scan(&listingID))
	test.Nil(listingID)
}

func (test *BacktestCommandTest) TestVenueMoveIsDatedAndOrderIndependent() {
	undo := financepkg.SetIdentityScreen(quietScreen{ticker: "PEP"})
	defer undo()
	restore := financepkg.SetQuoteReader(func(context.Context, string, string, string) (financepkg.Quote, error) {
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	const pep = "US7134481081"
	nyse := dependency.Asset{Symbol: "PEP", Name: "PepsiCo", AssetType: "Equity", ISIN: pep, MIC: "XNYS", Currency: "USD"}
	nasdaq := dependency.Asset{Symbol: "PEP", Name: "PepsiCo", AssetType: "Equity", ISIN: pep, MIC: "XNAS", Currency: "USD"}
	forward := map[time.Time][]dependency.Asset{}
	for year := 2017; year <= 2023; year++ {
		for month := time.January; month <= time.December; month++ {
			if year == 2017 && month < time.June || year == 2023 && month > time.June {
				continue
			}
			day := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC)
			asset := nyse
			if year >= 2023 {
				asset = nasdaq
			}
			forward[day] = []dependency.Asset{asset}
		}
	}
	err := test.createETFBacktestNamed("pep-forward", "iShares S&P 100", "OEF", "2017-06-30", "2023-06-30", forward)
	test.Require().NoError(err)
	first := test.listingWindows(pep)
	_, err = test.db.Exec(context.Background(), `DELETE FROM backtest_pin`)
	test.Require().NoError(err)
	_, err = test.db.Exec(context.Background(), `DELETE FROM listing`)
	test.Require().NoError(err)
	lateOnly := map[time.Time][]dependency.Asset{test.date("2023-06-30"): {nasdaq}}
	err = test.createETFBacktestNamed("pep-late", "iShares S&P 100", "OEF", "2023-06-30", "2023-06-30", lateOnly)
	test.Require().NoError(err)
	err = test.createETFBacktestNamed("pep-both", "iShares S&P 100", "OEF", "2017-06-30", "2023-06-30", forward)
	test.Require().NoError(err)
	test.Equal(first, test.listingWindows(pep))
}

type shareClassMapper struct{}

func (shareClassMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	return securitymaster.ISINHit{ShareClassFIGI: "BBG000AMD001", CompositeFIGI: "BBG000AMD002"}, nil
}

func (test *BacktestCommandTest) TestLaterWindowKeepsTheFirstPinsWhenAMDOverlaps() {
	undo := financepkg.SetIdentityScreen(quietScreen{ticker: "AMD"})
	defer undo()
	restore := financepkg.SetQuoteReader(func(context.Context, string, string, string) (financepkg.Quote, error) {
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	restoreMapper := securitymaster.SetMapper(shareClassMapper{})
	defer restoreMapper()
	ctx := context.Background()
	err := securitymaster.ResolveForCreate(ctx, test.db, shareClassMapper{}, "amd-later", []string{"US0079031078"})
	test.Require().EqualError(err, usercopy.InstrumentNotStored("amd-later", "US0079031078"))
	test.NotContains(err.Error(), "no rows")

	amd := dependency.Asset{Symbol: "AMD", Name: "Advanced Micro Devices", AssetType: "Equity", ISIN: "US0079031078", MIC: "XNAS", Currency: "USD"}
	err = test.createETFBacktestNamed("amd-early", "iShares S&P 100", "OEF", "2022-05-31", "2022-07-31",
		map[time.Time][]dependency.Asset{
			test.date("2022-05-31"): {amd},
			test.date("2022-07-29"): {amd},
		})
	test.Require().NoError(err)
	first := test.backtestPins("amd-early")
	test.NotEmpty(first)
	err = test.createETFBacktestNamed("amd-later", "iShares S&P 100", "OEF", "2024-06-28", "2024-06-28",
		map[time.Time][]dependency.Asset{test.date("2024-06-28"): {amd}})
	test.Require().NoError(err)
	test.Equal(first, test.backtestPins("amd-early"))
}

func (test *BacktestCommandTest) backtestPins(name string) string {
	test.T().Helper()
	rows, err := test.db.Query(context.Background(), `
		SELECT instrument_id || '|' || isin || '|' || as_of::text || '|' || listing_id::text
		  FROM backtest_pin WHERE backtest_name = $1 ORDER BY 1`, name)
	test.Require().NoError(err)
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var line string
		test.Require().NoError(rows.Scan(&line))
		b.WriteString(line)
		b.WriteByte('\n')
	}
	test.Require().NoError(rows.Err())
	return b.String()
}

func (test *BacktestCommandTest) TestListingWindowsDoNotDependOnOrder() {
	undo := financepkg.SetIdentityScreen(quietScreen{ticker: "AAPL"})
	defer undo()
	restore := financepkg.SetQuoteReader(func(context.Context, string, string, string) (financepkg.Quote, error) {
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	holding := dependency.Asset{Symbol: "AAPL", Name: "Apple", AssetType: "Equity", ISIN: aaplISIN, MIC: "XNYS", Currency: "USD"}
	early := map[time.Time][]dependency.Asset{
		test.date("2015-05-31"): {holding},
		test.date("2015-07-31"): {holding},
	}
	middle := map[time.Time][]dependency.Asset{test.date("2018-06-29"): {holding}}
	late := map[time.Time][]dependency.Asset{
		test.date("2022-05-31"): {holding},
		test.date("2022-07-29"): {holding},
	}
	test.Require().NoError(test.createETFBacktestNamed("oef-2015", "iShares S&P 100", "OEF", "2015-05-31", "2015-08-31", early))
	test.Require().NoError(test.createETFBacktestNamed("oef-2018", "iShares S&P 100", "OEF", "2018-06-29", "2018-07-31", middle))
	test.Require().NoError(test.createETFBacktestNamed("oef-2022", "iShares S&P 100", "OEF", "2022-05-31", "2022-08-31", late))
	forward := test.listingWindows(aaplISIN)
	var overlap int
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT count(*) FROM listing a
		  JOIN listing b ON a.instrument_id = b.instrument_id
		   AND a.mic IS NOT DISTINCT FROM b.mic AND a.id < b.id
		   AND daterange(a.valid_from, a.valid_to, '[)') && daterange(b.valid_from, b.valid_to, '[)')`).Scan(&overlap))
	test.Zero(overlap)
	test.clearListings()
	test.Require().NoError(test.createETFBacktestNamed("oef-2022b", "iShares S&P 100", "OEF", "2022-05-31", "2022-08-31", late))
	test.Require().NoError(test.createETFBacktestNamed("oef-2018b", "iShares S&P 100", "OEF", "2018-06-29", "2018-07-31", middle))
	test.Require().NoError(test.createETFBacktestNamed("oef-2015b", "iShares S&P 100", "OEF", "2015-05-31", "2015-08-31", early))
	test.Equal(forward, test.listingWindows(aaplISIN))
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT count(*) FROM listing a
		  JOIN listing b ON a.instrument_id = b.instrument_id
		   AND a.mic IS NOT DISTINCT FROM b.mic AND a.id < b.id
		   AND daterange(a.valid_from, a.valid_to, '[)') && daterange(b.valid_from, b.valid_to, '[)')`).Scan(&overlap))
	test.Zero(overlap)
}

func (test *BacktestCommandTest) TestFailedCreateLeavesNoPinsAndDeleteRemovesThem() {
	undo := financepkg.SetIdentityScreen(quietScreen{ticker: "AAPL"})
	defer undo()
	restore := financepkg.SetQuoteReader(func(context.Context, string, string, string) (financepkg.Quote, error) {
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	swedish := dependency.Asset{Symbol: "ERIC", Name: "Ericsson", AssetType: "Equity", ISIN: "SE0000108656", MIC: "XSTO", Currency: "SEK"}
	err := test.createETFBacktestNamed("left-out", "iShares S&P 100", "OEF", "2022-05-31", "2022-05-31",
		map[time.Time][]dependency.Asset{test.date("2022-05-31"): {swedish}})
	test.Require().Error(err)
	var n int
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM backtest_pin`).Scan(&n))
	test.Zero(n)
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM backtest WHERE name = 'left-out'`).Scan(&n))
	test.Zero(n)

	holding := dependency.Asset{Symbol: "AAPL", Name: "Apple", AssetType: "Equity", ISIN: aaplISIN, MIC: "XNYS", Currency: "USD"}
	window := map[time.Time][]dependency.Asset{test.date("2022-05-31"): {holding}}
	test.Require().NoError(test.createETFBacktestNamed("pinned", "iShares S&P 100", "OEF", "2022-05-31", "2022-05-31", window))
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM backtest_pin WHERE backtest_name = 'pinned'`).Scan(&n))
	test.Equal(1, n)
	test.Require().NoError((&repository.Backtest{Conn: test.db}).Delete(context.Background(), "pinned"))
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM backtest_pin`).Scan(&n))
	test.Zero(n)
	test.Require().NoError(test.createETFBacktestNamed("pinned", "iShares S&P 100", "OEF", "2022-06-30", "2022-06-30",
		map[time.Time][]dependency.Asset{test.date("2022-06-30"): {holding}}))
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM backtest_pin`).Scan(&n))
	test.Equal(1, n)
	var on string
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT as_of::text FROM backtest_pin`).Scan(&on))
	test.Equal("2022-06-30", on)

	var key string
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT conname FROM pg_constraint
		 WHERE conrelid = 'backtest'::regclass AND contype = 'p'`).Scan(&key))
	test.Equal("backtest_pkey", key)
	err = test.createETFBacktestNamed("pinned", "iShares S&P 100", "OEF", "2022-06-30", "2022-06-30",
		map[time.Time][]dependency.Asset{test.date("2022-06-30"): {holding}})
	test.Require().ErrorIs(err, repository.ErrBacktestNameTaken)
}

func (test *BacktestCommandTest) clearListings() {
	test.T().Helper()
	_, err := test.db.Exec(context.Background(), `DELETE FROM backtest_pin`)
	test.Require().NoError(err)
	_, err = test.db.Exec(context.Background(), `DELETE FROM listing`)
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) listingWindows(isin string) []string {
	test.T().Helper()
	rows, err := test.db.Query(context.Background(), `
		SELECT l.mic, l.valid_from::text, COALESCE(l.valid_to::text, '')
		  FROM listing l
		  JOIN instrument i ON i.id = l.instrument_id
		 WHERE i.isin = $1
		 ORDER BY l.valid_from, l.mic`, isin)
	test.Require().NoError(err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var mic, from, to string
		test.Require().NoError(rows.Scan(&mic, &from, &to))
		out = append(out, mic+" "+from+" "+to)
	}
	test.Require().NoError(rows.Err())
	return out
}

func (test *BacktestCommandTest) TestCreateIncludingWBAStoresNothing() {
	undo := financepkg.SetIdentityScreen(wbaScreen{})
	defer undo()
	err := test.createOneHolding("wba", "WBA", "US9314271084")
	test.Require().EqualError(err, usercopy.NoLongerListed("wba", "WBA", "US9314271084", "WALGREEN BOOTS ALLIANCE INC"))
	test.Require().Contains(err.Error(), "WBA")
	test.Require().Contains(err.Error(), "US9314271084")
	test.assertNothingStored("wba")
}

type wbaScreen struct{ quietScreen }

func (wbaScreen) ScreenHoldings(context.Context, string, []usercopy.HoldingLine) error {
	return errors.New(usercopy.NoLongerListed("wba", "WBA", "US9314271084", "WALGREEN BOOTS ALLIANCE INC"))
}

func (test *BacktestCommandTest) TestCreateHidesAnUpstreamTickerFailure() {
	undo := financepkg.SetIdentityScreen(quietScreen{
		err: errors.New("api.openfigi.com: something went wrong upstream"),
	})
	defer undo()
	err := test.createOneHolding("raw-ticker", "AAPL", "US0378331005")
	test.Require().EqualError(err, usercopy.IdentityRequestRejected("raw-ticker", "AAPL"))
	test.NotContains(err.Error(), "something went wrong")
	test.assertNothingStored("raw-ticker")
}

func (test *BacktestCommandTest) TestCreateRejectsACurrentTickerItCannotAskFor() {
	undo := financepkg.SetIdentityScreen(quietScreen{ticker: "META\nX"})
	defer undo()
	err := test.createOneHolding("slash-ticker", "AAPL", "US0378331005")
	test.Require().EqualError(err, usercopy.NoIdentity("slash-ticker", "AAPL", usercopy.RoleHolding, "AAPL", ""))
	test.NotContains(err.Error(), "META\nX")
	test.NotContains(err.Error(), "openfigi returned")
	test.assertNothingStored("slash-ticker")
}

func (test *BacktestCommandTest) TestCreateAsksYahooForTheOpenFIGIShareClass() {
	for _, tc := range []struct {
		open, yahoo, isin string
	}{
		{open: "BRK/B", yahoo: "BRK-B", isin: "US0846707026"},
		{open: "BF/B", yahoo: "BF-B", isin: "US1156372096"},
	} {
		test.Run(tc.yahoo, func() {
			test.etfscraper = new(dependency.MockETFScraper)
			var asked []string
			restore := financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
				asked = append(asked, strings.ToUpper(symbol))
				return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
			})
			defer restore()
			undo := financepkg.SetIdentityScreen(quietScreen{ticker: tc.open})
			defer undo()
			err := test.createOneHolding("class-"+tc.yahoo, "BRKB", tc.isin)
			test.Require().NoError(err)
			test.Contains(asked, tc.yahoo)
			test.NotContains(asked, tc.open)
		})
	}
}

func (test *BacktestCommandTest) createOneHolding(name, symbol, isin string) error {
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromETFCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromETFCommand)
		payload.BacktestName = name
		payload.ETFName = "iShares S&P 100"
		payload.StartDate = "2024-01-01"
		payload.EndDate = "2024-03-31"
		payload.Provider = "yahoo"
	})
	message.On("MustGet", stream.DBDep).Return(test.db)
	message.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	message.On("MustGet", dependency.GetETFScraper).Return(test.etfscraper)
	allowCalendar(message)
	start := test.date("2024-01-01")
	end := test.date("2024-03-31")
	seed := test.date("2023-12-31")
	holding := dependency.Asset{Symbol: symbol, Name: "Example", AssetType: "Equity", ISIN: isin}
	seedHolding := holding
	seedHolding.HoldingsAsOf = seed
	startHolding := holding
	startHolding.HoldingsAsOf = start
	test.etfscraper.On("ListSnapshotDates", "iShares S&P 100", start, end).Return([]time.Time{start}, nil)
	test.etfscraper.On("ListSnapshotDates", "iShares S&P 100", test.date("2023-10-01"), start).Return([]time.Time{seed}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", seed).Return([]dependency.Asset{seedHolding}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", start).Return([]dependency.Asset{startHolding}, nil)
	test.etfscraper.On("GetBenchmark", "iShares S&P 100").Return("SPY", nil)
	return command.CreateBacktestFromETF(context.Background(), message)
}

func (test *BacktestCommandTest) TestCreateRefusesWhenTheFirstPeriodHasNoStart() {
	var asked []string
	restore := financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
		asked = append(asked, symbol)
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	err := test.createFile(&backtest.Backtest{
		Name: "late-start", Benchmark: "SPY", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{
			{
				EndDate: &pb.Date{Year: 2024, Month: 3, Day: 31},
				Assets:  []*backtest.Backtest_Period_Asset{{Symbol: "AAPL", Enabled: true}},
			},
			{
				StartDate: &pb.Date{Year: 2024, Month: 4, Day: 1},
				EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 30},
				Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "AAPL", Enabled: true}},
			},
		},
	})
	test.Require().EqualError(err, "Couldn't create backtest 'late-start': it has no start date, so foreverbull can't check the symbols. The backtest wasn't saved. Check that the backtest file has at least one period and that each period has a `start_date`, then run `fbull backtest create` again.")
	test.Empty(asked)
	test.assertNothingStored("late-start")
}

func (test *BacktestCommandTest) TestCreateRefusesABacktestWithNoStartDate() {
	err := test.createFile(&backtest.Backtest{
		Name: "no-start", Benchmark: "SPY", Provider: "yahoo",
	})
	test.Require().EqualError(err, "Couldn't create backtest 'no-start': it has no start date, so foreverbull can't check the symbols. The backtest wasn't saved. Check that the backtest file has at least one period and that each period has a `start_date`, then run `fbull backtest create` again.")
	test.assertNothingStored("no-start")
}

func (test *BacktestCommandTest) TestCreateRefusesALondonListingBeforeTheIdentityScreen() {
	restore := test.quoteLondon()
	defer restore()
	screen := &screenNotAsked{}
	undo := financepkg.SetIdentityScreen(screen)
	defer undo()
	err := test.createFile(&backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("VOD.L"),
	})
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. The backtest wasn't saved. Remove VOD.L, then run `fbull backtest create` again.")
	test.Empty(screen.asked)
	test.assertNothingStored("uk-2024")
}

func (test *BacktestCommandTest) TestCreateRefusesALondonListing() {
	restore := test.quoteLondon()
	defer restore()
	err := test.createFile(&backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("VOD.L"),
	})
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. The backtest wasn't saved. Remove VOD.L, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
}

func (test *BacktestCommandTest) TestCreateRefusesEverySymbol() {
	restore := test.quoteLondon()
	defer restore()
	err := test.createFile(&backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("XYZ", "VOD.L"),
	})
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': 2 symbols aren't US-listed in USD: VOD.L (London, GBP), XYZ (yahoo prices it in CAD). Global markets aren't supported yet. The backtest wasn't saved. Remove them, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
}

func (test *BacktestCommandTest) TestCreateRefusesTheBenchmark() {
	restore := test.quoteLondon()
	defer restore()
	err := test.createFile(&backtest.Backtest{
		Name: "uk-2024", Benchmark: "^FTSE", Provider: "yahoo",
		Periods: test.periodAssets("AAPL"),
	})
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': the benchmark ^FTSE is listed outside the US (London, GBP). Global markets aren't supported yet. The backtest wasn't saved. Set `benchmark` in the backtest file to a US-listed symbol such as SPY, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
}

func (test *BacktestCommandTest) TestCreateRefusesACurrencyWithoutASuffix() {
	restore := test.quoteLondon()
	defer restore()
	err := test.createFile(&backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("XYZ"),
	})
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': yahoo prices XYZ in CAD, not USD. Global markets aren't supported yet. The backtest wasn't saved. Remove XYZ, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
}

func (test *BacktestCommandTest) TestCreateBacktestFromETFRefusesALondonListing() {
	restore := test.quoteLondon()
	defer restore()
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromETFCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromETFCommand)
		payload.BacktestName = "uk-2024"
		payload.ETFName = "iShares S&P 100"
		payload.StartDate = "2024-01-01"
		payload.EndDate = "2024-03-31"
		payload.Provider = "yahoo"
	})
	message.On("MustGet", stream.DBDep).Return(test.db)
	message.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	message.On("MustGet", dependency.GetETFScraper).Return(test.etfscraper)
	allowCalendar(message)

	start := test.date("2024-01-01")
	end := test.date("2024-03-31")
	seed := test.date("2023-12-31")
	vod := dependency.Asset{Symbol: "VOD.L", Name: "Vodafone", Sector: "Telecom", AssetType: "Equity", ISIN: "GB00BH4HKS39"}
	test.etfscraper.On("ListSnapshotDates", "iShares S&P 100", start, end).Return([]time.Time{start}, nil)
	test.etfscraper.On("ListSnapshotDates", "iShares S&P 100", test.date("2023-10-01"), start).Return([]time.Time{seed}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", seed).Return([]dependency.Asset{vod}, nil)
	test.etfscraper.On("GetSnapshot", "iShares S&P 100", start).Return([]dependency.Asset{vod}, nil)
	test.etfscraper.On("GetBenchmark", "iShares S&P 100").Return("SPY", nil)

	err := command.CreateBacktestFromETF(context.Background(), message)
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. The backtest wasn't saved. Remove VOD.L, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
	test.mdclient.AssertNotCalled(test.T(), "GetAsset", mock.Anything, mock.Anything)
}

func (test *BacktestCommandTest) TestDownloadRefusesABacktestWithNoStartDate() {
	var asked []string
	restore := financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
		asked = append(asked, symbol)
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	// A period start is NOT NULL in the database, so the stored shape of
	// "no start" is a backtest row with no periods. The loop over every
	// period is covered by TestPeriodsAllHaveStart.
	_, err := test.db.Exec(context.Background(),
		`INSERT INTO backtest (name, benchmark, provider) VALUES ('no-start', 'SPY', 'yahoo')`)
	test.Require().NoError(err)
	err = command.DownloadFinancialData(context.Background(), test.downloadMessage("no-start"))
	test.Require().EqualError(err, "Couldn't create backtest 'no-start': it has no start date, so foreverbull can't check the symbols. The backtest wasn't saved. Check that the backtest file has at least one period and that each period has a `start_date`, then run `fbull backtest create` again.")
	test.Empty(asked)
	test.mdclient.AssertNotCalled(test.T(), "DownloadHistoricalData", mock.Anything, mock.Anything)
	test.mdclient.AssertNotCalled(test.T(), "GetAsset", mock.Anything, mock.Anything)
	var assets, bars int
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM asset`).Scan(&assets))
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT count(*) FROM ohlc`).Scan(&bars))
	test.Zero(assets)
	test.Zero(bars)
}

func (test *BacktestCommandTest) TestDownloadAndIngestRefuseALondonListing() {
	restore := test.quoteLondon()
	defer restore()
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.Background(), &backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("VOD.L"),
	})
	test.Require().NoError(err)

	download := new(stream.MockMessage)
	download.On("MustGet", stream.DBDep).Return(test.db)
	download.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	download.On("ParsePayload", &bs.DownloadFinancialDataCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.DownloadFinancialDataCommand)
		payload.BacktestName = "uk-2024"
	})
	err = command.DownloadFinancialData(context.Background(), download)
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. The backtest wasn't saved. Remove VOD.L, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
	test.mdclient.AssertNotCalled(test.T(), "DownloadHistoricalData", mock.Anything, mock.Anything)

	_, _, err = backtests.Create(context.Background(), &backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("VOD.L"),
	})
	test.Require().NoError(err)
	ingest := new(stream.MockMessage)
	ingest.On("MustGet", stream.DBDep).Return(test.db)
	ingest.On("ParsePayload", &bs.IngestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.IngestCommand)
		payload.BacktestName = "uk-2024"
	})
	err = command.Ingest(context.Background(), ingest)
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': VOD.L is listed outside the US (London, GBP). Global markets aren't supported yet. The backtest wasn't saved. Remove VOD.L, then run `fbull backtest create` again.")
	test.assertNothingStored("uk-2024")
}

func (test *BacktestCommandTest) TestCreateLookupFailureDeletesAStoredBacktest() {
	restore := financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
		if symbol == "XYZ" {
			return financepkg.Quote{}, context.DeadlineExceeded
		}
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	backtests := repository.Backtest{Conn: test.db}
	_, _, err := backtests.Create(context.Background(), &backtest.Backtest{
		Name: "uk-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("XYZ"),
	})
	test.Require().NoError(err)
	test.refuseBacktestDelete()
	download := new(stream.MockMessage)
	download.On("MustGet", stream.DBDep).Return(test.db)
	download.On("MustGet", dependency.GetMarketdataClient).Return(test.mdclient)
	download.On("ParsePayload", &bs.DownloadFinancialDataCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.DownloadFinancialDataCommand)
		payload.BacktestName = "uk-2024"
	})
	err = command.DownloadFinancialData(context.Background(), download)
	test.Require().EqualError(err, "Couldn't create backtest 'uk-2024': yahoo didn't respond when checking where XYZ is listed. The backtest was partly saved and couldn't be removed. Run `fbull backtest delete uk-2024` first. Wait a few minutes, then run `fbull backtest create` again.")
	_, err = backtests.Get(context.Background(), "uk-2024")
	test.Require().NoError(err)
}

func (test *BacktestCommandTest) TestCreateAcceptsAnUnknownSymbol() {
	restore := financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
		if symbol == "NOPE" {
			return financepkg.Quote{}, errUnknownListing()
		}
		return financepkg.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	defer restore()
	err := test.createFile(&backtest.Backtest{
		Name: "us-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("NOPE"),
	})
	test.Require().NoError(err)
	stored, err := (&repository.Backtest{Conn: test.db}).Get(context.Background(), "us-2024")
	test.Require().NoError(err)
	test.Equal("NOPE", stored.GetPeriods()[0].GetAssets()[0].GetSymbol())
	var checked bool
	test.Require().NoError(test.db.QueryRow(context.Background(), `SELECT markets_checked FROM backtest WHERE name = 'us-2024'`).Scan(&checked))
	test.False(checked)
}

func errUnknownListing() error {
	return fmt.Errorf("yahoo has no quote for NOPE: %w", financepkg.ErrUnknownSymbol)
}

func (test *BacktestCommandTest) TestCreateStillStoresAUSBacktest() {
	err := test.createFile(&backtest.Backtest{
		Name: "us-2024", Benchmark: "SPY", Provider: "yahoo",
		Periods: test.periodAssets("AAPL"),
	})
	test.Require().NoError(err)
	stored, err := (&repository.Backtest{Conn: test.db}).Get(context.Background(), "us-2024")
	test.Require().NoError(err)
	test.Equal("SPY", stored.GetBenchmark())
	test.Equal("AAPL", stored.GetPeriods()[0].GetAssets()[0].GetSymbol())
}
