package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/stretchr/testify/require"
)

func TestGateRefreshesAStaleName(t *testing.T) {
	t.Parallel()
	var name string
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`[{"data":[{"figi":"BBG000000001","name":"` + name + `","ticker":"RTX","exchCode":"US","compositeFIGI":"BBG000000001","shareClassFIGI":"BBG000000001","securityType":"Common Stock","securityType2":"Common Stock"}]}]`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	name = "RAYTHEON TECHNOLOGIES CORP"
	require.NoError(t, resolver.Gate(context.Background(), "RTX", "EQUITY", "RAYTHEON TECHNOLOGIES CORP"))
	require.Equal(t, 1, calls)
	now = now.Add(25 * time.Hour)
	name = "RTX CORPORATION"
	require.NoError(t, resolver.Gate(context.Background(), "RTX", "EQUITY", "RTX Corporation"))
	require.Equal(t, 2, calls)
}

func TestStaleChartFailsWhenTheTickerWasReused(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"data":[{"figi":"BBG000000009","name":"META PLATFORMS INC","ticker":"FB","exchCode":"US","compositeFIGI":"BBG000000009","shareClassFIGI":"BBG000000009","securityType":"Common Stock","securityType2":"Common Stock"}]}]`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	charts := &fixedChart{
		quoteType: "EQUITY",
		name:      "META PLATFORMS INC",
		listed:    time.Date(2012, 5, 18, 0, 0, 0, 0, time.UTC),
	}
	screen := NewScreen(resolver, charts)
	require.NoError(t, screen.ScreenTicker(context.Background(), "fb-2015", "FB", time.Date(2015, 1, 2, 0, 0, 0, 0, time.UTC), usercopy.RoleFile))
	now = now.Add(25 * time.Hour)
	charts.listed = time.Date(2025, 6, 26, 0, 0, 0, 0, time.UTC)
	charts.name = "META PLATFORMS INC"
	charts.quoteType = "EQUITY"
	err = screen.ScreenTicker(context.Background(), "fb-2015", "FB", time.Date(2015, 1, 2, 0, 0, 0, 0, time.UTC), usercopy.RoleFile)
	require.EqualError(t, err, usercopy.ListedAfterWindow("fb-2015", "FB", "2025-06-26", "2015-01-02"))
}

func TestStoredAnswersAreUsedWhenBothSourcesAreDown(t *testing.T) {
	t.Parallel()
	var down bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	var buf strings.Builder
	resolver.log = logTo(&buf)
	charts := &fixedChart{quoteType: "EQUITY", name: "Apple Inc.", listed: time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)}
	screen := NewScreen(resolver, charts)
	screen.log = resolver.log
	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	now = now.Add(48 * time.Hour)
	down = true
	charts.err = errors.New("yahoo is down")
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	require.Contains(t, buf.String(), "openfigi is unreachable; using the stored ticker")
	require.Contains(t, buf.String(), "yahoo chart is unreachable; using the stored chart")
}

func TestIdentityTTLBoundary(t *testing.T) {
	t.Parallel()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 1, 2, 15, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	_, err = resolver.ResolveTicker(context.Background(), "AAPL")
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	now = now.Add(24*time.Hour - time.Second)
	_, err = resolver.ResolveTicker(context.Background(), "AAPL")
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	now = now.Add(2 * time.Second)
	_, err = resolver.ResolveTicker(context.Background(), "AAPL")
	require.NoError(t, err)
	require.Equal(t, 2, calls)
}

func TestTickerLookupsAreBatched(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			IDValue string `json:"idValue"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil {
			t.Errorf("jobs: %v", err)
			return
		}
		mu.Lock()
		sizes = append(sizes, len(jobs))
		mu.Unlock()
		out := make([]Result, len(jobs))
		for i := range jobs {
			figi := "BBG000000001"
			out[i] = Result{Data: []Row{{
				FIGI: figi, Name: "STUB COMPANY", Ticker: jobs[i].IDValue, ExchCode: "US",
				CompositeFIGI: figi, ShareClassFIGI: figi,
				SecurityType: "Common Stock", SecurityType2: "Common Stock",
			}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	tickers := make([]string, 15)
	for i := range tickers {
		tickers[i] = string(rune('A'+i/26)) + string(rune('A'+i%26))
	}
	got := NewResolver(client, &Memory{}).ResolveTickers(context.Background(), tickers)
	require.Equal(t, []int{10, 5}, sizes)
	for i := range got {
		require.NoError(t, got[i].Err)
	}
}

func TestWarmTickersPostsTwoBatches(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			IDValue string `json:"idValue"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil {
			t.Errorf("jobs: %v", err)
			return
		}
		mu.Lock()
		sizes = append(sizes, len(jobs))
		mu.Unlock()
		out := make([]Result, len(jobs))
		for i := range jobs {
			figi := "BBG000000001"
			out[i] = Result{Data: []Row{{
				FIGI: figi, Name: "STUB COMPANY", Ticker: jobs[i].IDValue, ExchCode: "US",
				CompositeFIGI: figi, ShareClassFIGI: figi,
				SecurityType: "Common Stock", SecurityType2: "Common Stock",
			}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	tickers := make([]string, 15)
	for i := range tickers {
		tickers[i] = string(rune('A'+i/26)) + string(rune('A'+i%26))
	}
	require.NoError(t, NewResolver(client, &Memory{}).WarmTickers(context.Background(), tickers))
	require.Equal(t, []int{10, 5}, sizes)
}

func TestChartStaleOK(t *testing.T) {
	t.Parallel()
	require.False(t, chartStaleOK(&marketdata.StatusError{Code: http.StatusNotFound}))
	require.True(t, chartStaleOK(&marketdata.StatusError{Code: http.StatusTooManyRequests}))
	require.True(t, chartStaleOK(&marketdata.StatusError{Code: http.StatusBadGateway}))
	require.True(t, chartStaleOK(errors.New("yahoo is down")))
	require.False(t, chartStaleOK(&marketdata.ChartFieldError{Symbol: "AAPL", Field: "longName"}))
}

func TestFailedChartIsNotStored(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	charts := &fixedChart{err: &marketdata.StatusError{Code: http.StatusBadGateway, Status: "502 Bad Gateway"}}
	screen := NewScreen(NewResolver(client, store), charts)
	err = screen.ScreenTicker(context.Background(), "demo", "AAPL", time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), usercopy.RoleFile)
	require.Error(t, err)
	_, ok, err := store.Newest(context.Background(), chartResolver, "AAPL")
	require.NoError(t, err)
	require.False(t, ok, "a failed chart is not stored")
}

func TestChartTTLBoundary(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 1, 2, 15, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	charts := &countingChart{fixedChart: fixedChart{
		quoteType: "EQUITY", name: "Apple Inc.", listed: time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC),
	}}
	screen := NewScreen(resolver, charts)
	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	require.Equal(t, 1, charts.calls)
	now = now.Add(24*time.Hour - time.Second)
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	require.Equal(t, 1, charts.calls)
	now = now.Add(time.Second)
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	require.Equal(t, 2, charts.calls)
}

type countingChart struct {
	fixedChart
	calls int
}

func (c *countingChart) Chart(ctx context.Context, symbol string) (ChartMeta, error) {
	c.calls++
	return c.fixedChart.Chart(ctx, symbol)
}

func TestISINKeepsTheFIGIWhenTheTickerChanges(t *testing.T) {
	t.Parallel()
	ticker := "FB"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"data":[{"figi":"BBG000000009","name":"META PLATFORMS INC","ticker":"` + ticker + `","exchCode":"US","compositeFIGI":"BBG000000009","shareClassFIGI":"BBG000000009","securityType":"Common Stock","securityType2":"Common Stock"}]}]`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	id, err := resolver.ResolveISIN(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "FB", id.Ticker)
	require.Equal(t, "BBG000000009", id.ShareClassFIGI)
	now = now.Add(25 * time.Hour)
	ticker = "META"
	id, err = resolver.ResolveISIN(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "META", id.Ticker)
	require.Equal(t, "BBG000000009", id.ShareClassFIGI)
}

func TestNewerNoMatchWinsWhenOpenFIGIIsDown(t *testing.T) {
	t.Parallel()
	var down bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write(mustRead(t, "testdata/isin_meta.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	store := &Memory{}
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	id, err := resolver.ResolveISIN(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "META", id.Ticker)
	job := Job{IDType: "ID_ISIN", IDValue: "US30303M1027", ExchCode: "US"}
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: RequestKey(job),
		Request:    []byte(`{}`),
		Status:     "no_match",
		Response:   []byte(`{"warning":"No identifier found."}`),
		FetchedAt:  now.Add(time.Hour),
	}))
	now = now.Add(time.Hour)
	down = true
	_, err = resolver.ResolveISIN(context.Background(), "US30303M1027")
	require.ErrorIs(t, err, ErrNoMatch)
}
