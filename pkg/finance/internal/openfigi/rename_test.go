package openfigi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/stretchr/testify/require"
)

// Recorded 2026-12-13. US3696043013 and ticker GE are share class
// BBG001S5PVD5. Yahoo's chart name is GE Aerospace.
func TestScreenHoldingAcceptsAGERenameOnTheSameShareClass(t *testing.T) {
	t.Parallel()
	const share = "BBG001S5PVD5"
	row := rowResult("GE", "GENERAL ELECTRIC", share, "BBG000BK6MB5", "Common Stock", "Common Stock")
	screen := recordedScreen(t, recordedHolding{
		symbol: "GE", isin: "US3696043013", company: "GENERAL ELECTRIC",
		yahooName: "GE Aerospace", yahooType: "EQUITY",
		us: row, ticker: row, unit: 100, close: 101,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screenHolding(context.Background(), screen, "oef-2022", "GE", "US3696043013", "GENERAL ELECTRIC")
	require.NoError(t, err)
}

func TestRenameRefusesAPriceOutsideTwoPercent(t *testing.T) {
	t.Parallel()
	screen := recordedScreen(t, recordedHolding{
		symbol: "GE", isin: "US3696043013", company: "GENERAL ELECTRIC",
		yahooName: "GE Aerospace", yahooType: "EQUITY",
		us:   rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock"),
		unit: 100, close: 80,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screenHolding(context.Background(), screen, "oef-2022", "GE", "US3696043013", "GENERAL ELECTRIC")
	require.EqualError(t, err, usercopy.NameDisagreement("oef-2022", "GE", "GE Aerospace", "GENERAL ELECTRIC", usercopy.RoleHolding, "GE", "GE"))
}

func TestRenameRefusesAMissingClose(t *testing.T) {
	t.Parallel()
	screen := recordedScreen(t, recordedHolding{
		symbol: "GE", isin: "US3696043013", company: "GENERAL ELECTRIC",
		yahooName: "GE Aerospace", yahooType: "EQUITY",
		us:   rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock"),
		unit: 100, close: 0,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screenHolding(context.Background(), screen, "oef-2022", "GE", "US3696043013", "GENERAL ELECTRIC")
	require.EqualError(t, err, usercopy.CloseOutsideLookback("oef-2022", "GE", time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)))
}

func TestRenameRefusesWhenALaterDateDiverges(t *testing.T) {
	t.Parallel()
	screen := recordedScreen(t, recordedHolding{
		symbol: "GE", isin: "US3696043013", company: "GENERAL ELECTRIC",
		yahooName: "GE Aerospace", yahooType: "EQUITY",
		us:   rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock"),
		unit: 100, close: 100,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	charts := screen.charts.(*symbolCharts)
	charts.byDate = map[string]float64{"2022-05-31": 100, "2022-06-30": 40}
	first := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	second := time.Date(2022, 6, 30, 0, 0, 0, 0, time.UTC)
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{{
		FileSymbol: "GE", ISIN: "US3696043013", Company: "GENERAL ELECTRIC", Currency: "USD",
		Prices: []usercopy.PriceOn{
			{AsOf: first, Unit: 100, Currency: "USD"},
			{AsOf: second, Unit: 100, Currency: "USD"},
		},
	}})
	require.EqualError(t, err, usercopy.NameDisagreement("oef-2022", "GE", "GE Aerospace", "GENERAL ELECTRIC", usercopy.RoleHolding, "GE", "GE"))
}

func TestGERenameUsesProductionCloseOn(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	close := 48.78
	unit := close * (1281.0 / 1000.0) * (1253.0 / 1000.0)
	body := fmt.Sprintf(`{"chart":{"result":[{
		"meta":{"currency":"USD","symbol":"GE","instrumentType":"EQUITY","longName":"GE Aerospace","firstTradeDate":315532800},
		"timestamp":[%d],
		"indicators":{"quote":[{"close":[%g]}],"adjclose":[{"adjclose":[1]}]},
		"events":{"splits":{
			"1672790400":{"date":1672790400,"numerator":1281,"denominator":1000,"splitRatio":"1281:1000"},
			"1712016000":{"date":1712016000,"numerator":1253,"denominator":1000,"splitRatio":"1253:1000"}
		}}
	}]}}`, asOf.Unix(), close)
	var askedSplit bool
	chartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("events") == "split" {
			askedSplit = true
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(chartSrv.Close)
	row := rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock")
	screen := recordedScreen(t, recordedHolding{
		symbol: "GE", isin: "US3696043013", company: "GENERAL ELECTRIC",
		yahooName: "GE Aerospace", yahooType: "EQUITY",
		us: row, unit: unit, close: unit,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	screen.charts = liveCharts{client: marketdata.ChartClient(chartSrv.URL + "/")}
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{{
		FileSymbol: "GE", ISIN: "US3696043013", Company: "GENERAL ELECTRIC", Currency: "USD",
		Prices: []usercopy.PriceOn{{AsOf: asOf, Unit: unit, Currency: "USD"}},
	}})
	require.NoError(t, err)
	require.True(t, askedSplit, "CloseOn must request the split events")

	plain := fmt.Sprintf(`{"chart":{"result":[{
		"meta":{"currency":"USD","symbol":"GE","instrumentType":"EQUITY","longName":"GE Aerospace","firstTradeDate":315532800},
		"timestamp":[%d],
		"indicators":{"quote":[{"close":[%g]}]}
	}]}}`, asOf.Unix(), close)
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(plain))
	}))
	t.Cleanup(plainSrv.Close)
	// The first call stored the split-adjusted close. The second call
	// has to read the chart that has no splits.
	screen.resolver.store = &Memory{}
	screen.charts = liveCharts{client: marketdata.ChartClient(plainSrv.URL + "/")}
	err = screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{{
		FileSymbol: "GE", ISIN: "US3696043013", Company: "GENERAL ELECTRIC", Currency: "USD",
		Prices: []usercopy.PriceOn{{AsOf: asOf, Unit: unit, Currency: "USD"}},
	}})
	require.EqualError(t, err, usercopy.NameDisagreement("oef-2022", "GE", "GE Aerospace", "GENERAL ELECTRIC", usercopy.RoleHolding, "GE", "GE"))
}

type liveCharts struct {
	client *marketdata.YahooClient
}

func (c liveCharts) Chart(ctx context.Context, symbol string) (ChartMeta, error) {
	kind, name, listed, err := c.client.ChartIdentity(ctx, symbol)
	if err != nil {
		return ChartMeta{}, err
	}
	return ChartMeta{QuoteType: kind, Name: name, ListedOn: listed}, nil
}

func (c liveCharts) CloseOn(ctx context.Context, symbol string, on time.Time) (float64, error) {
	return c.client.CloseOn(ctx, symbol, on)
}

func (c liveCharts) ClosesOn(ctx context.Context, symbol string, dates []time.Time) ([]float64, error) {
	return c.client.ClosesOn(ctx, symbol, dates)
}

func TestRenameWithADifferentShareClassStaysANameMiss(t *testing.T) {
	t.Parallel()
	screen := recordedScreen(t, recordedHolding{
		symbol: "GE", isin: "US3696043013", company: "GENERAL ELECTRIC",
		yahooName: "GE Aerospace", yahooType: "EQUITY",
		us:     rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock"),
		ticker: rowResult("GE", "SOME OTHER CO", "BBG0000THER1", "BBG0000THER1", "Common Stock", "Common Stock"),
		unit:   100, close: 40,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screenHolding(context.Background(), screen, "oef-2022", "GE", "US3696043013", "GENERAL ELECTRIC")
	require.EqualError(t, err, usercopy.NameDisagreement("oef-2022", "GE", "GE Aerospace", "GENERAL ELECTRIC", usercopy.RoleHolding, "GE", "GE"))
}

type recordedHolding struct {
	symbol, isin, company string
	yahooName, yahooType  string
	us, venues, ticker    Result
	unlisted              Result
	unit, close           float64
}

func recordedScreen(t *testing.T, tc recordedHolding, listed time.Time) *Screen {
	t.Helper()
	answers := map[string]Result{
		"ID_ISIN|" + tc.isin + "|US":          tc.us,
		"ID_ISIN|" + tc.isin + "|":            tc.venues,
		"TICKER|" + tc.symbol + "|US":         tc.ticker,
		"ID_ISIN|" + tc.isin + "|US|unlisted": tc.unlisted,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			IDType   string `json:"idType"`
			IDValue  string `json:"idValue"`
			ExchCode string `json:"exchCode"`
			Unlisted bool   `json:"includeUnlistedEquities"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 {
			t.Errorf("jobs: %s", body)
			return
		}
		key := jobs[0].IDType + "|" + jobs[0].IDValue + "|" + jobs[0].ExchCode
		if jobs[0].Unlisted {
			key += "|unlisted"
		}
		result, ok := answers[key]
		if !ok {
			t.Errorf("unexpected mapping %s", key)
			http.Error(w, "unknown job", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]Result{result})
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	quotes := &symbolCharts{
		listed: listed, names: map[string]string{tc.symbol: tc.yahooName},
		types: map[string]string{tc.symbol: tc.yahooType}, close: tc.close, unit: tc.unit,
	}
	return NewScreen(NewResolver(client, &Memory{}), quotes)
}

func rowResult(ticker, name, share, composite, securityType, securityType2 string) Result {
	return Result{Data: []Row{{
		FIGI:           composite,
		Name:           name,
		Ticker:         ticker,
		ExchCode:       "US",
		CompositeFIGI:  composite,
		ShareClassFIGI: share,
		SecurityType:   securityType,
		SecurityType2:  securityType2,
		MarketSector:   "Equity",
	}}}
}

type symbolCharts struct {
	listed   time.Time
	names    map[string]string
	types    map[string]string
	close    float64
	unit     float64
	isin     string
	byDate   map[string]float64
	closeErr error
}

func (c *symbolCharts) Chart(_ context.Context, symbol string) (ChartMeta, error) {
	name, typ := c.names[symbol], c.types[symbol]
	if name == "" && len(c.names) == 1 {
		for symbol, value := range c.names {
			name = value
			typ = c.types[symbol]
		}
	}
	return ChartMeta{QuoteType: typ, Name: name, ListedOn: c.listed, Close: c.close, ISIN: c.isin}, nil
}

func (c *symbolCharts) HoldingPrice(string) float64 {
	return c.unit
}

func (c *symbolCharts) CloseOn(_ context.Context, symbol string, on time.Time) (float64, error) {
	if c.closeErr != nil {
		return 0, c.closeErr
	}
	if c.byDate != nil {
		value, ok := c.byDate[on.UTC().Format(time.DateOnly)]
		if !ok {
			return 0, fmt.Errorf("yahoo chart for %s has no close on or before %s", symbol, on.UTC().Format(time.DateOnly))
		}
		return value, nil
	}
	if c.close <= 0 {
		return 0, fmt.Errorf("yahoo chart for %s has no close on or before %s", symbol, on.UTC().Format(time.DateOnly))
	}
	return c.close, nil
}
