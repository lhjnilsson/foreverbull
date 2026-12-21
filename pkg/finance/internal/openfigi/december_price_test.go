package openfigi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/stretchr/testify/require"
)

// Recorded 2026-12-13. The 2022-12-30 iShares unit prices agree with
// Yahoo's close times the split ratios dated after that session.
func TestDecemberPricesAgreeForGELinAndHON(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 12, 30, 0, 0, 0, 0, time.UTC)
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	session := time.Date(2022, 12, 30, 9, 30, 0, 0, ny).Unix()
	geClose := 52.20258331298828
	linClose := 326.17999267578125
	honClose := 211.82933044433594
	geUnit := geClose * (1281.0 / 1000.0) * (1253.0 / 1000.0)
	honUnit := honClose * (1061.0 / 1000.0) * (1907.0 / 2000.0)
	require.InDelta(t, 83.79, geUnit, 83.79*0.02)
	require.InDelta(t, 326.18, linClose, 326.18*0.02)
	require.InDelta(t, 214.3, honUnit, 214.3*0.02)

	charts := map[string]decemberChart{
		"GE": {
			name: "GE Aerospace", close: geClose, session: session,
			splits: []decemberSplit{
				{on: time.Date(2023, 1, 4, 0, 0, 0, 0, time.UTC), num: 1281, den: 1000},
				{on: time.Date(2024, 4, 2, 0, 0, 0, 0, time.UTC), num: 1253, den: 1000},
			},
		},
		"LIN": {name: "Linde plc", close: linClose, session: session},
		"HON": {
			name: "Honeywell International Inc.", close: honClose, session: session,
			splits: []decemberSplit{
				{on: time.Date(2025, 10, 30, 0, 0, 0, 0, time.UTC), num: 1061, den: 1000},
				{on: time.Date(2026, 6, 29, 0, 0, 0, 0, time.UTC), num: 1907, den: 2000},
			},
		},
	}
	var logged []string
	chartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Path[1:]
		q := r.URL.Query()
		logged = append(logged, fmt.Sprintf("%s period1=%s period2=%s interval=%s events=%s status=200",
			symbol, q.Get("period1"), q.Get("period2"), q.Get("interval"), q.Get("events")))
		chart, ok := charts[symbol]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if q.Get("events") == "split" {
			period1, convErr := strconv.ParseInt(q.Get("period1"), 10, 64)
			if convErr != nil || period1 != asOf.AddDate(0, 0, -14).Unix() || q.Get("interval") != "1d" {
				t.Errorf("close request %s", r.URL.RawQuery)
			}
			_, _ = w.Write(chart.closeBody())
			return
		}
		_, _ = w.Write(chart.identityBody())
	}))
	t.Cleanup(chartSrv.Close)

	answers := map[string]Result{
		"ID_ISIN|US3696043013|US": rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock"),
		"ID_ISIN|IE00BZ12WP82|US": {Warning: "No identifier found."},
		"ID_ISIN|IE00BZ12WP82|":   rowResult("99952EUR", "LINDE PLC/OLD", "BBG00GVR8YR8", "BBG025PBLKY9", "Common Stock", "Common Stock"),
		"TICKER|LIN|US":           rowResult("LIN", "LINDE PLC", "BBG01FND0CH6", "BBG01FND0CC1", "Common Stock", "Common Stock"),
		"ID_ISIN|US4385161066|US": {Warning: "No identifier found."},
		"ID_ISIN|US4385161066|":   rowResult("HON1", "HONEYWELL INTERNATIONAL INC", "BBG001S5X1N1", "BBG025PBNWD4", "Common Stock", "Common Stock"),
		"TICKER|HON|US":           rowResult("HON", "HONEYWELL INTERNATIONAL INC", "BBG001S5X1N1", "BBG000H556T9", "Common Stock", "Common Stock"),
	}
	figiSrv := mappingServer(t, answers)
	client, err := NewClient(ClientOptions{BaseURL: figiSrv.URL})
	require.NoError(t, err)
	screen := NewScreen(NewResolver(client, &Memory{}), liveCharts{client: marketdata.ChartClient(chartSrv.URL + "/")})
	err = screen.ScreenHoldings(context.Background(), "oef-dec", []usercopy.HoldingLine{
		lineAt("GE", "US3696043013", "GENERAL ELECTRIC", asOf, 83.79),
		lineAt("LIN", "IE00BZ12WP82", "LINDE PLC", asOf, 326.18),
		lineAt("HON", "US4385161066", "HONEYWELL INTERNATIONAL INC", asOf, 214.3),
	})
	for _, row := range logged {
		t.Log(row)
	}
	require.NoError(t, err)
}

// A 429 on the close request is not a name mismatch and not a delisting.
// The failed check stores nothing, so an earlier ok link is still the one
// a later create reads.
func TestPriceCheckRateLimitStoresNothing(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 12, 30, 0, 0, 0, 0, time.UTC)
	const isin = "IE00BZ12WP82"
	var limited atomic.Bool
	limited.Store(true)
	answers := map[string]Result{
		"ID_ISIN|" + isin + "|US": {Warning: "No identifier found."},
		"ID_ISIN|" + isin + "|":   rowResult("99952EUR", "LINDE PLC/OLD", "BBG00GVR8YR8", "BBG025PBLKY9", "Common Stock", "Common Stock"),
		"TICKER|LIN|US":           rowResult("LIN", "LINDE PLC", "BBG01FND0CH6", "BBG01FND0CC1", "Common Stock", "Common Stock"),
	}
	figiSrv := mappingServer(t, answers)
	client, err := NewClient(ClientOptions{BaseURL: figiSrv.URL})
	require.NoError(t, err)
	store := &Memory{}
	resolver := NewResolver(client, store)
	require.NoError(t, resolver.recordLink(context.Background(), isin, "LIN", Identity{
		Ticker: "LIN", Name: "LINDE PLC", ShareClassFIGI: "BBG01FND0CH6",
		CompositeFIGI: "BBG01FND0CC1", SecurityType: "Common Stock", SecurityType2: "Common Stock",
	}, "BBG00GVR8YR8", "name", nil, true))
	seeded, ok, err := store.Newest(context.Background(), nameLinkResolver, normalizeISIN(isin))
	require.NoError(t, err)
	require.True(t, ok)
	screen := NewScreen(resolver, rateCharts{limited: &limited, close: 326.18})
	line := lineAt("LIN", isin, "LINDE PLC", asOf, 326.18)
	err = screen.ScreenHoldings(context.Background(), "oef-dec", []usercopy.HoldingLine{line})
	require.EqualError(t, err, usercopy.CloseNotReturned("oef-dec", "LIN"))
	latest, ok, err := store.Newest(context.Background(), nameLinkResolver, normalizeISIN(isin))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "ok", latest.Status)
	require.True(t, latest.FetchedAt.Equal(seeded.FetchedAt))
	_, ok, err = store.Newest(context.Background(), chartResolver, closeKey("LIN", asOf))
	require.NoError(t, err)
	require.False(t, ok, "a 429 with no cached close stores nothing")

	limited.Store(false)
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-dec", []usercopy.HoldingLine{line}))
}

// A 429 uses a stale cached close inside ObservationRetention and logs
// that. The named refusal is only when that symbol and date have no
// stored close still inside the window.
func TestStaleCachedCloseIsUsedWhenYahooIsRateLimited(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 12, 30, 0, 0, 0, 0, time.UTC)
	const isin = "IE00BZ12WP82"
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	answers := map[string]Result{
		"ID_ISIN|" + isin + "|US": {Warning: "No identifier found."},
		"ID_ISIN|" + isin + "|":   rowResult("99952EUR", "LINDE PLC/OLD", "BBG00GVR8YR8", "BBG025PBLKY9", "Common Stock", "Common Stock"),
		"TICKER|LIN|US":           rowResult("LIN", "LINDE PLC", "BBG01FND0CH6", "BBG01FND0CC1", "Common Stock", "Common Stock"),
	}
	figiSrv := mappingServer(t, answers)
	client, err := NewClient(ClientOptions{BaseURL: figiSrv.URL})
	require.NoError(t, err)
	store := &Memory{}
	body, err := json.Marshal(storedClose{Close: 326.18, AsOf: asOf.Format(time.DateOnly)})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), chartResolver, Observation{
		RequestKey: closeKey("LIN", asOf),
		Status:     "ok",
		Response:   body,
		FetchedAt:  now.Add(-48 * time.Hour),
	}))
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	var logs bytes.Buffer
	var limited atomic.Bool
	limited.Store(true)
	screen := NewScreen(resolver, rateCharts{limited: &limited, close: 326.18})
	screen.log = logTo(&logs)
	err = screen.ScreenHoldings(context.Background(), "oef-dec", []usercopy.HoldingLine{
		lineAt("LIN", isin, "LINDE PLC", asOf, 326.18),
	})
	require.NoError(t, err)
	require.Contains(t, logs.String(), "stale stored close")
	latest, ok, err := store.Newest(context.Background(), chartResolver, closeKey("LIN", asOf))
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, latest.FetchedAt.Equal(now.Add(-48*time.Hour)))
}

type decemberSplit struct {
	on       time.Time
	num, den float64
}

type decemberChart struct {
	name    string
	close   float64
	session int64
	splits  []decemberSplit
}

func (c decemberChart) identityBody() []byte {
	return []byte(fmt.Sprintf(`{"chart":{"result":[{"meta":{"instrumentType":"EQUITY","longName":%q,"firstTradeDate":315532800}}]}}`, c.name))
}

func (c decemberChart) closeBody() []byte {
	splits := map[string]map[string]any{}
	for _, split := range c.splits {
		key := strconv.FormatInt(split.on.Unix(), 10)
		splits[key] = map[string]any{
			"date": split.on.Unix(), "numerator": split.num, "denominator": split.den,
			"splitRatio": fmt.Sprintf("%g:%g", split.num, split.den),
		}
	}
	body, err := json.Marshal(map[string]any{
		"chart": map[string]any{
			"result": []any{map[string]any{
				"timestamp": []int64{c.session},
				"indicators": map[string]any{
					"quote":    []any{map[string]any{"close": []float64{c.close}}},
					"adjclose": []any{map[string]any{"adjclose": []float64{1}}},
				},
				"events": map[string]any{"splits": splits},
			}},
		},
	})
	if err != nil {
		panic(err)
	}
	return body
}

// rateCharts reports a 429 from CloseOn without using Yahoo's process-wide
// limiter. Chart still answers, so the name check can run.
type rateCharts struct {
	limited *atomic.Bool
	close   float64
}

func (c rateCharts) Chart(context.Context, string) (ChartMeta, error) {
	return ChartMeta{
		QuoteType: "EQUITY", Name: "Linde plc",
		ListedOn: time.Date(1980, 1, 2, 0, 0, 0, 0, time.UTC),
	}, nil
}

func (c rateCharts) CloseOn(_ context.Context, symbol string, _ time.Time) (float64, error) {
	if c.limited != nil && c.limited.Load() {
		return 0, &marketdata.StatusError{
			Lookup: "chart", Symbol: symbol, Code: http.StatusTooManyRequests, Status: "429 Too Many Requests",
		}
	}
	return c.close, nil
}

func lineAt(symbol, isin, company string, asOf time.Time, unit float64) usercopy.HoldingLine {
	return usercopy.HoldingLine{
		FileSymbol: symbol, ISIN: isin, Company: company, Currency: "USD",
		Prices: []usercopy.PriceOn{{AsOf: asOf, Unit: unit, Currency: "USD"}},
	}
}

func mappingServer(t *testing.T, answers map[string]Result) *httptest.Server {
	t.Helper()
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
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) == 0 {
			t.Errorf("jobs: %s", body)
			return
		}
		out := make([]Result, len(jobs))
		for i, job := range jobs {
			key := job.IDType + "|" + job.IDValue + "|" + job.ExchCode
			if job.Unlisted {
				key += "|unlisted"
			}
			result, ok := answers[key]
			if !ok {
				t.Errorf("unexpected mapping %s", key)
				http.Error(w, "unknown job", http.StatusBadRequest)
				return
			}
			out[i] = result
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}
