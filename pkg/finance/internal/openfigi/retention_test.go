package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestObservationRetentionOutlastsTheFreshnessWindow(t *testing.T) {
	t.Parallel()
	require.Equal(t, 30*24*time.Hour, resolverobservation.ObservationRetention)
	require.Greater(t, resolverobservation.ObservationRetention, identityTTL)
}

func TestOKInsideRetentionIsTheOutageFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	id, calls := resolveStoredOK(t, now, now.Add(-resolverobservation.ObservationRetention+time.Second), http.StatusServiceUnavailable)
	require.NoError(t, id.err)
	require.Equal(t, "AAPL", id.ticker)
	require.Equal(t, 1, calls)
}

func TestOKAtTheRetentionBoundaryIsNotAFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	id, calls := resolveStoredOK(t, now, now.Add(-resolverobservation.ObservationRetention), http.StatusServiceUnavailable)
	require.ErrorIs(t, id.err, ErrUnreachable)
	require.NotEqual(t, "AAPL", id.ticker)
	require.Equal(t, 1, calls)
}

func TestExpiredNoMatchDoesNotTrapARelistedHolding(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode([]Result{{Data: []Row{appleRow()}}})
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	seedNoMatch(t, store, "US0378331005", false, now.Add(-resolverobservation.ObservationRetention-time.Hour))
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	screen := NewScreen(resolver, &fixedChart{
		quoteType: "EQUITY",
		name:      "Apple Inc.",
		listed:    time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC),
	})
	err = screen.ScreenHoldings(context.Background(), "x", []usercopy.HoldingLine{{
		FileSymbol: "AAPL", ISIN: "US0378331005", Company: "APPLE INC", Currency: "USD",
	}})
	require.NoError(t, err)
	require.Positive(t, calls)
	obs, ok, err := store.Newest(context.Background(), ResolverName, RequestKey(listedJob("US0378331005")))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "ok", obs.Status)
}

func TestExpiredNoMatchOfflineIsUnreachable(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	screen := screenWithSeed(t, now, func(store *Memory) {
		expired := now.Add(-resolverobservation.ObservationRetention - time.Hour)
		seedNoMatch(t, store, "US00507V1098", false, expired)
		// An in-window unlisted ok would still say "no longer listed" if the
		// expired listed no_match were treated as a miss.
		seedUnlistedOK(t, store, "US00507V1098", now.Add(-10*24*time.Hour))
	}, http.StatusServiceUnavailable)
	err := screen.ScreenHoldings(context.Background(), "x", []usercopy.HoldingLine{{
		FileSymbol: "ATVI", ISIN: "US00507V1098", Company: "ACTIVISION BLIZZARD INC", Currency: "USD",
	}})
	require.EqualError(t, err, usercopy.IdentityUnreachable("x", "ATVI"))
	require.NotEqual(t, usercopy.NoLongerListed("x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC"), err.Error())
}

func TestNoMatchInsideRetentionStaysDelistedOffline(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	aged := now.Add(-10 * 24 * time.Hour)
	screen := screenWithSeed(t, now, func(store *Memory) {
		seedNoMatch(t, store, "US00507V1098", false, aged)
		seedUnlistedOK(t, store, "US00507V1098", aged)
	}, http.StatusServiceUnavailable)
	err := screen.ScreenHoldings(context.Background(), "x", []usercopy.HoldingLine{{
		FileSymbol: "ATVI", ISIN: "US00507V1098", Company: "ACTIVISION BLIZZARD INC", Currency: "USD",
	}})
	require.EqualError(t, err, usercopy.NoLongerListed("x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC"))
}

func TestExpiredChartIsNotAFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	err := screenStoredChart(t, now, now.Add(-resolverobservation.ObservationRetention-time.Hour))
	require.EqualError(t, err, usercopy.QuoteUnavailable("demo", "AAPL"))
}

func TestChartInsideRetentionIsUsedWhenYahooIsDown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	err := screenStoredChart(t, now, now.Add(-10*24*time.Hour))
	require.NoError(t, err)
}

func TestExpiredCloseIsNotAFallback(t *testing.T) {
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
		Request:    []byte(`{}`),
		Status:     "ok",
		Response:   body,
		FetchedAt:  now.Add(-resolverobservation.ObservationRetention - time.Hour),
	}))
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	var limited atomic.Bool
	limited.Store(true)
	screen := NewScreen(resolver, rateCharts{limited: &limited, close: 326.18})
	err = screen.ScreenHoldings(context.Background(), "oef-dec", []usercopy.HoldingLine{
		lineAt("LIN", isin, "LINDE PLC", asOf, 326.18),
	})
	require.EqualError(t, err, usercopy.CloseNotReturned("oef-dec", "LIN"))
}

type storedLookup struct {
	ticker string
	err    error
}

func resolveStoredOK(t *testing.T, now, fetched time.Time, status int) (storedLookup, int) {
	t.Helper()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	raw, err := json.Marshal(Result{Data: []Row{appleRow()}})
	require.NoError(t, err)
	job := listedJob("US0378331005")
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: RequestKey(job),
		Request:    []byte(`{}`),
		Status:     "ok",
		Response:   raw,
		FetchedAt:  fetched,
	}))
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	id, err := resolver.ResolveISIN(context.Background(), "US0378331005")
	return storedLookup{ticker: id.Ticker, err: err}, calls
}

func screenWithSeed(t *testing.T, now time.Time, seed func(*Memory), status int) *Screen {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	seed(store)
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	return NewScreen(resolver, &fixedChart{})
}

func screenStoredChart(t *testing.T, now, fetched time.Time) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]Result{{Data: []Row{appleRow()}}})
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	raw, err := json.Marshal(ChartMeta{
		QuoteType: "EQUITY", Name: "Apple Inc.",
		ListedOn: time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), chartResolver, Observation{
		RequestKey: "AAPL",
		Request:    []byte(`{"symbol":"AAPL"}`),
		Status:     "ok",
		Response:   raw,
		FetchedAt:  fetched,
	}))
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	screen := NewScreen(resolver, &fixedChart{err: errors.New("yahoo is down")})
	return screen.ScreenTicker(context.Background(), "demo", "AAPL", time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), usercopy.RoleFile)
}

func appleRow() Row {
	return Row{
		FIGI: "BBG000B9XRY4", Name: "APPLE INC", Ticker: "AAPL", ExchCode: "US",
		CompositeFIGI: "BBG000B9XRY4", ShareClassFIGI: "BBG001S5N8V8",
		SecurityType: "Common Stock", SecurityType2: "Common Stock", MarketSector: "Equity",
	}
}

func listedJob(isin string) Job {
	return Job{IDType: "ID_ISIN", IDValue: isin, ExchCode: "US"}
}

func seedNoMatch(t *testing.T, store *Memory, isin string, unlisted bool, at time.Time) {
	t.Helper()
	job := listedJob(isin)
	job.IncludeUnlisted = unlisted
	raw, err := json.Marshal(Result{Warning: "No identifier found."})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: RequestKey(job),
		Request:    []byte(`{}`),
		Status:     "no_match",
		Response:   raw,
		FetchedAt:  at,
	}))
}

func seedUnlistedOK(t *testing.T, store *Memory, isin string, at time.Time) {
	t.Helper()
	job := listedJob(isin)
	job.IncludeUnlisted = true
	raw, err := json.Marshal(Result{Data: []Row{{
		FIGI: "BBG000000009", Name: "ACTIVISION BLIZZARD INC", Ticker: "ATVI", ExchCode: "US",
		CompositeFIGI: "BBG000000009", ShareClassFIGI: "BBG0000000U1",
		SecurityType: "Common Stock", SecurityType2: "Common Stock", MarketSector: "Equity",
	}}})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: RequestKey(job),
		Request:    []byte(`{}`),
		Status:     "ok",
		Response:   raw,
		FetchedAt:  at,
	}))
}
