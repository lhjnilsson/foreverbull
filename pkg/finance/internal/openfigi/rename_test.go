package openfigi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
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
	err := screen.ScreenHolding(context.Background(), "oef-2022", "GE", "US3696043013", "GENERAL ELECTRIC")
	require.NoError(t, err)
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
	err := screen.ScreenHolding(context.Background(), "oef-2022", "GE", "US3696043013", "GENERAL ELECTRIC")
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
	listed time.Time
	names  map[string]string
	types  map[string]string
	close  float64
	unit   float64
	isin   string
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
