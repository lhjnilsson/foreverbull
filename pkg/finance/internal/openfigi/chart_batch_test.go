package openfigi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/stretchr/testify/require"
)

func TestColdCreateFetchesOneChartPerSymbol(t *testing.T) {
	t.Parallel()
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	charts := &recordedCharts{
		names: map[string]string{"GE": "GE Aerospace", "HON": "Zebra Industrial"},
		bodies: map[string][]byte{
			"GE":  batchCloseBody(t, early, 10, late, 30),
			"HON": plainCloseBody(t, early, 11, late, 12),
		},
	}
	store := &Memory{}
	screen := newBatchScreen(t, store, time.Time{}, geAndHon(), charts)
	lines := []usercopy.HoldingLine{
		batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90),
		batchLine("HON", "US4385161066", "OLD HONEYWELL NAME", early, 11, late, 12),
	}
	before := time.Now().UTC().AddDate(0, 0, 1).Unix()
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", lines))
	after := time.Now().UTC().AddDate(0, 0, 1).Unix()
	hits := charts.closeHits()
	require.Len(t, hits, 2)
	bySymbol := map[string]closeHit{}
	for _, hit := range hits {
		_, seen := bySymbol[hit.symbol]
		require.False(t, seen, hit.symbol)
		bySymbol[hit.symbol] = hit
		require.Equal(t, early.AddDate(0, 0, -14).Unix(), hit.period1)
		require.Greater(t, hit.period2, late.AddDate(0, 0, 2).Unix())
		require.GreaterOrEqual(t, hit.period2, before)
		require.LessOrEqual(t, hit.period2, after)
	}
	require.Contains(t, bySymbol, "GE")
	require.Contains(t, bySymbol, "HON")
	requireStoredClose(t, store, "GE", early, 60)
	requireStoredClose(t, store, "GE", late, 90)
	requireStoredClose(t, store, "HON", early, 11)
	requireStoredClose(t, store, "HON", late, 12)

	charts.mu.Lock()
	charts.poison = true
	charts.mu.Unlock()
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", lines))
	require.Len(t, charts.closeHits(), 2)
}

func TestChartFetchStartsAtTheEarliestDateStillNeeded(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	charts := &recordedCharts{
		names:  map[string]string{"GE": "GE Aerospace"},
		bodies: map[string][]byte{"GE": lateOnlyCloseBody(t, late, 30)},
	}
	store := &Memory{}
	seedClose(t, store, "GE", early, 60, now)
	screen := newBatchScreen(t, store, now, geOnly(), charts)
	line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90)
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line}))
	hits := charts.closeHits()
	require.Len(t, hits, 1)
	require.Equal(t, "GE", hits[0].symbol)
	require.Equal(t, late.AddDate(0, 0, -14).Unix(), hits[0].period1)
	require.Greater(t, hits[0].period2, late.AddDate(0, 0, 2).Unix())
	_, fetched, ok := readStoredClose(t, store, "GE", early)
	require.True(t, ok)
	require.True(t, fetched.Equal(now))
	requireStoredClose(t, store, "GE", late, 90)
	_, lateAt, ok := readStoredClose(t, store, "GE", late)
	require.True(t, ok)
	require.True(t, lateAt.Equal(now))
}

func TestChartRetentionRefreshesAtTheTTLBoundary(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)
	clock := start
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	charts := &recordedCharts{
		names:  map[string]string{"GE": "GE Aerospace"},
		bodies: map[string][]byte{"GE": batchCloseBody(t, early, 10, late, 30)},
	}
	store := &Memory{}
	screen := newBatchScreen(t, store, time.Time{}, geOnly(), charts)
	screen.resolver.now = func() time.Time { return clock }
	line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90)
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line}))
	require.Len(t, charts.closeHits(), 1)

	clock = start.Add(identityTTL - time.Second)
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line}))
	require.Len(t, charts.closeHits(), 1)
	_, fetched, ok := readStoredClose(t, store, "GE", early)
	require.True(t, ok)
	require.True(t, fetched.Equal(start))

	clock = start.Add(identityTTL)
	require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line}))
	require.Len(t, charts.closeHits(), 2)
	_, fetched, ok = readStoredClose(t, store, "GE", late)
	require.True(t, ok)
	require.True(t, fetched.Equal(clock))
}

func TestStaleClosesAreKeptWhenTheChartFails(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	for _, code := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			charts := &statusCharts{code: code}
			store := &Memory{}
			seedClose(t, store, "GE", early, 60, now.Add(-48*time.Hour))
			seedClose(t, store, "GE", late, 90, now.Add(-48*time.Hour))
			var logs bytes.Buffer
			screen := screenWithCharts(t, store, now, geOnly(), charts)
			screen.log = logTo(&logs)
			line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90)
			require.NoError(t, screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line}))
			require.Equal(t, 1, charts.calls)
			require.Equal(t, []time.Time{early, late}, charts.dates)
			require.Contains(t, logs.String(), "stale stored close")
			_, fetched, ok := readStoredClose(t, store, "GE", early)
			require.True(t, ok)
			require.True(t, fetched.Equal(now.Add(-48*time.Hour)))
			_, fetched, ok = readStoredClose(t, store, "GE", late)
			require.True(t, ok)
			require.True(t, fetched.Equal(now.Add(-48*time.Hour)))
		})
	}
}

func TestARateLimitWithoutEveryCloseFailsAndStoresNothingNew(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	charts := &statusCharts{code: http.StatusTooManyRequests}
	store := &Memory{}
	seedClose(t, store, "GE", early, 60, now.Add(-48*time.Hour))
	screen := screenWithCharts(t, store, now, geOnly(), charts)
	line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90)
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line})
	require.EqualError(t, err, usercopy.CloseNotReturned("oef-2022", "GE"))
	require.Equal(t, 1, charts.calls)
	require.Equal(t, []time.Time{early, late}, charts.dates)
	_, fetched, ok := readStoredClose(t, store, "GE", early)
	require.True(t, ok)
	require.True(t, fetched.Equal(now.Add(-48*time.Hour)))
	_, _, ok = readStoredClose(t, store, "GE", late)
	require.False(t, ok)
}

// A 429 still uses a stale close inside ObservationRetention. A close
// at that 30-day boundary is not a fallback, so the batched chart
// cannot fill every date and stores nothing.
func TestExpiredCachedCloseIsNotAStaleFallbackInTheBatchedChart(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	inWindow := now.Add(-48 * time.Hour)
	expired := now.Add(-resolverobservation.ObservationRetention)
	charts := &statusCharts{code: http.StatusTooManyRequests}
	store := &Memory{}
	seedClose(t, store, "GE", early, 60, inWindow)
	seedClose(t, store, "GE", late, 90, expired)
	screen := screenWithCharts(t, store, now, geOnly(), charts)
	line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90)
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line})
	require.EqualError(t, err, usercopy.CloseNotReturned("oef-2022", "GE"))
	require.Equal(t, 1, charts.calls)
	require.Equal(t, []time.Time{early, late}, charts.dates)
	_, fetched, ok := readStoredClose(t, store, "GE", early)
	require.True(t, ok)
	require.True(t, fetched.Equal(inWindow))
	_, fetched, ok = readStoredClose(t, store, "GE", late)
	require.True(t, ok)
	require.True(t, fetched.Equal(expired))
	require.Equal(t, 2, storedCloseRows(store, "GE", early, late))
}

func TestAMissingCloseStoresNothingFromTheChart(t *testing.T) {
	t.Parallel()
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	charts := &recordedCharts{
		names:  map[string]string{"GE": "GE Aerospace"},
		bodies: map[string][]byte{"GE": lateOnlyCloseBody(t, late, 30)},
	}
	store := &Memory{}
	screen := newBatchScreen(t, store, time.Time{}, geOnly(), charts)
	line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", early, 60, late, 90)
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line})
	require.EqualError(t, err, usercopy.CloseOutsideLookback("oef-2022", "GE", early))
	require.Len(t, charts.closeHits(), 1)
	_, _, ok := readStoredClose(t, store, "GE", early)
	require.False(t, ok)
	_, _, ok = readStoredClose(t, store, "GE", late)
	require.False(t, ok)
}

func TestMissingClosesAreLoggedForEveryDate(t *testing.T) {
	t.Parallel()
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	charts := &recordedCharts{
		names:  map[string]string{"GE": "GE Aerospace"},
		bodies: map[string][]byte{"GE": batchCloseBody(t, early, 0, late, 0)},
	}
	store := &Memory{}
	var logs bytes.Buffer
	screen := newBatchScreen(t, store, time.Time{}, geOnly(), charts)
	screen.log = logTo(&logs)
	// Ask late first. The sentence still names the oldest date.
	line := batchLine("GE", "US3696043013", "GENERAL ELECTRIC", late, 90, early, 60)
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line})
	require.EqualError(t, err, usercopy.CloseOutsideLookback("oef-2022", "GE", early))
	require.Contains(t, logs.String(), "yahoo chart has no close within the lookback for these holdings dates")
	require.Contains(t, logs.String(), "2022-05-31")
	require.Contains(t, logs.String(), "2024-05-15")
	_, _, ok := readStoredClose(t, store, "GE", early)
	require.False(t, ok)
	_, _, ok = readStoredClose(t, store, "GE", late)
	require.False(t, ok)
}

func TestAnUnreadableChartDoesNotUseAStaleClose(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	charts := &recordedCharts{
		names:  map[string]string{"GE": "GE Aerospace"},
		bodies: map[string][]byte{"GE": bytes.Repeat([]byte("x"), 9<<20)},
	}
	store := &Memory{}
	seedClose(t, store, "GE", early, 60, now.Add(-48*time.Hour))
	screen := newBatchScreen(t, store, now, geOnly(), charts)
	line := usercopy.HoldingLine{
		FileSymbol: "GE", ISIN: "US3696043013", Company: "GENERAL ELECTRIC", Currency: "USD",
		Prices: []usercopy.PriceOn{{AsOf: early, Unit: 60, Currency: "USD"}},
	}
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{line})
	require.EqualError(t, err, usercopy.CloseNotReturned("oef-2022", "GE"))
	_, fetched, ok := readStoredClose(t, store, "GE", early)
	require.True(t, ok)
	require.True(t, fetched.Equal(now.Add(-48*time.Hour)))
}

type closeHit struct {
	symbol           string
	period1, period2 int64
}

type recordedCharts struct {
	mu     sync.Mutex
	names  map[string]string
	bodies map[string][]byte
	hits   []closeHit
	poison bool
}

func (c *recordedCharts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	symbol := strings.TrimPrefix(r.URL.Path, "/")
	if r.URL.Query().Get("events") != "split" {
		name := c.names[symbol]
		_, _ = w.Write([]byte(`{"chart":{"result":[{"meta":{"instrumentType":"EQUITY","longName":"` + name + `","firstTradeDate":315532800}}]}}`))
		return
	}
	period1, err1 := strconv.ParseInt(r.URL.Query().Get("period1"), 10, 64)
	period2, err2 := strconv.ParseInt(r.URL.Query().Get("period2"), 10, 64)
	if err1 != nil || err2 != nil {
		http.Error(w, "period", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.hits = append(c.hits, closeHit{symbol: symbol, period1: period1, period2: period2})
	poison := c.poison
	body := c.bodies[symbol]
	c.mu.Unlock()
	if poison {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if body == nil {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

func (c *recordedCharts) closeHits() []closeHit {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]closeHit, len(c.hits))
	copy(out, c.hits)
	return out
}

func newBatchScreen(t *testing.T, store *Memory, now time.Time, answers map[string]Result, charts *recordedCharts) *Screen {
	t.Helper()
	srv := httptest.NewServer(charts)
	t.Cleanup(srv.Close)
	return screenWithCharts(t, store, now, answers, liveCharts{client: marketdata.ChartClient(srv.URL + "/")})
}

func screenWithCharts(t *testing.T, store *Memory, now time.Time, answers map[string]Result, charts Charts) *Screen {
	t.Helper()
	figi := mappingServer(t, answers)
	client, err := NewClient(ClientOptions{BaseURL: figi.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, store)
	if !now.IsZero() {
		resolver.now = func() time.Time { return now }
	}
	return NewScreen(resolver, charts)
}

// statusCharts is the chart client once the HTTP transport has finished.
// A 429 is one ClosesOn for every date, not one request per date. The
// transport's own retries stay in the Yahoo client tests.
type statusCharts struct {
	code  int
	calls int
	dates []time.Time
}

func (c *statusCharts) Chart(context.Context, string) (ChartMeta, error) {
	return ChartMeta{
		QuoteType: "EQUITY", Name: "GE Aerospace",
		ListedOn: time.Date(1980, 1, 2, 0, 0, 0, 0, time.UTC),
	}, nil
}

func (c *statusCharts) ClosesOn(_ context.Context, symbol string, dates []time.Time) ([]float64, error) {
	c.calls++
	c.dates = append([]time.Time(nil), dates...)
	return nil, &marketdata.StatusError{
		Lookup: "chart", Symbol: symbol, Code: c.code, Status: http.StatusText(c.code),
	}
}

func geOnly() map[string]Result {
	return map[string]Result{
		"ID_ISIN|US3696043013|US": rowResult("GE", "GENERAL ELECTRIC", "BBG001S5PVD5", "BBG000BK6MB5", "Common Stock", "Common Stock"),
	}
}

func geAndHon() map[string]Result {
	answers := geOnly()
	answers["ID_ISIN|US4385161066|US"] = rowResult("HON", "OLD HONEYWELL NAME", "BBG001S5X1N1", "BBG000H556T9", "Common Stock", "Common Stock")
	return answers
}

func batchLine(symbol, isin, company string, early time.Time, earlyUnit float64, late time.Time, lateUnit float64) usercopy.HoldingLine {
	return usercopy.HoldingLine{
		FileSymbol: symbol, ISIN: isin, Company: company, Currency: "USD",
		Prices: []usercopy.PriceOn{
			{AsOf: early, Unit: earlyUnit, Currency: "USD"},
			{AsOf: late, Unit: lateUnit, Currency: "USD"},
		},
	}
}

func batchCloseBody(t *testing.T, early time.Time, earlyClose float64, late time.Time, lateClose float64) []byte {
	t.Helper()
	between := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC)
	after := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	return closeBody(t, []closeBar{{early, earlyClose}, {late, lateClose}}, []closeSplit{
		{early, 4, 1}, {between, 2, 1}, {after, 3, 1},
	})
}

func plainCloseBody(t *testing.T, early time.Time, earlyClose float64, late time.Time, lateClose float64) []byte {
	t.Helper()
	return closeBody(t, []closeBar{{early, earlyClose}, {late, lateClose}}, nil)
}

func lateOnlyCloseBody(t *testing.T, late time.Time, close float64) []byte {
	t.Helper()
	after := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	return closeBody(t, []closeBar{{late, close}}, []closeSplit{{after, 3, 1}})
}

type closeBar struct {
	on    time.Time
	close float64
}

type closeSplit struct {
	on       time.Time
	num, den float64
}

func closeBody(t *testing.T, bars []closeBar, splits []closeSplit) []byte {
	t.Helper()
	stamps := make([]int64, len(bars))
	closes := make([]any, len(bars))
	for i, bar := range bars {
		stamps[i] = bar.on.Unix()
		if bar.close > 0 {
			closes[i] = bar.close
		}
	}
	splitMap := map[string]any{}
	for _, split := range splits {
		splitMap[strconv.FormatInt(split.on.Unix(), 10)] = map[string]any{
			"date": split.on.Unix(), "numerator": split.num, "denominator": split.den,
			"splitRatio": strconv.FormatFloat(split.num, 'f', -1, 64) + ":" + strconv.FormatFloat(split.den, 'f', -1, 64),
		}
	}
	body, err := json.Marshal(map[string]any{
		"chart": map[string]any{
			"result": []any{map[string]any{
				"timestamp":  stamps,
				"indicators": map[string]any{"quote": []any{map[string]any{"close": closes}}},
				"events":     map[string]any{"splits": splitMap},
			}},
		},
	})
	require.NoError(t, err)
	return body
}

func seedClose(t *testing.T, store *Memory, symbol string, on time.Time, close float64, at time.Time) {
	t.Helper()
	body, err := json.Marshal(storedClose{Close: close, AsOf: on.UTC().Format(time.DateOnly)})
	require.NoError(t, err)
	request, err := json.Marshal(map[string]string{
		"symbol": symbol, "as_of": on.UTC().Format(time.DateOnly),
	})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), chartResolver, Observation{
		RequestKey: closeKey(symbol, on),
		Request:    request,
		Status:     "ok",
		Response:   body,
		FetchedAt:  at,
	}))
}

func readStoredClose(t *testing.T, store *Memory, symbol string, on time.Time) (storedClose, time.Time, bool) {
	t.Helper()
	obs, ok, err := store.NewestOK(context.Background(), chartResolver, closeKey(symbol, on))
	require.NoError(t, err)
	if !ok {
		return storedClose{}, time.Time{}, false
	}
	var row storedClose
	require.NoError(t, json.Unmarshal(obs.Response, &row))
	return row, obs.FetchedAt, true
}

func requireStoredClose(t *testing.T, store *Memory, symbol string, on time.Time, close float64) {
	t.Helper()
	row, _, ok := readStoredClose(t, store, symbol, on)
	require.True(t, ok)
	require.Equal(t, on.UTC().Format(time.DateOnly), row.AsOf)
	require.InDelta(t, close, row.Close, 1e-9)
}

func storedCloseRows(store *Memory, symbol string, dates ...time.Time) int {
	keys := make(map[string]struct{}, len(dates))
	for _, on := range dates {
		keys[closeKey(symbol, on)] = struct{}{}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	n := 0
	for _, row := range store.rows {
		if row.resolver != chartResolver {
			continue
		}
		if _, ok := keys[row.obs.RequestKey]; ok {
			n++
		}
	}
	return n
}
