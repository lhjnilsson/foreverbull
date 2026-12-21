package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/stretchr/testify/require"
)

// screenHolding is the one-row form tests used to call on Screen. The
// as-of and the USD unit stay here so production never hard-codes a
// holdings date or reads a test-only price.
func screenHolding(ctx context.Context, screen *Screen, backtest, symbol, isin, company string) error {
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	line := usercopy.HoldingLine{
		FileSymbol: symbol,
		ISIN:       isin,
		Company:    company,
		Currency:   "USD",
		AsOf:       asOf,
	}
	if priced, ok := screen.charts.(interface{ HoldingPrice(string) float64 }); ok {
		line.UnitPrice = priced.HoldingPrice(isin)
	}
	if line.UnitPrice > 0 {
		line.Prices = []usercopy.PriceOn{{AsOf: asOf, Unit: line.UnitPrice, Currency: "USD"}}
	}
	return screen.ScreenHoldings(ctx, backtest, []usercopy.HoldingLine{line})
}

func TestScreenTickerListingDate(t *testing.T) {
	t.Parallel()
	quotes := newChartQuotes(t)
	screen := newFixtureScreen(t, quotes, false)

	start2015 := time.Date(2015, 1, 2, 0, 0, 0, 0, time.UTC)
	err := screen.ScreenTicker(context.Background(), "fb-2015", "FB", start2015, usercopy.RoleFile)
	require.EqualError(t, err, usercopy.ListedAfterWindow("fb-2015", "FB", "2025-06-26", "2015-01-02"))
	require.Contains(t, err.Error(), "FB")
	require.Contains(t, err.Error(), "META")

	err = screen.ScreenTicker(context.Background(), "s-2015", "S", start2015, usercopy.RoleFile)
	require.Error(t, err)
	require.Contains(t, err.Error(), "S")
	require.Contains(t, err.Error(), "2021-06-30")

	err = screen.ScreenTicker(context.Background(), "dow-2015", "DOW", start2015, usercopy.RoleFile)
	require.Error(t, err)
	require.Contains(t, err.Error(), "DOW")
	require.Contains(t, err.Error(), "2019-03-20")

	err = screen.ScreenTicker(context.Background(), "fb-etf", "FB", time.Date(2025, 6, 26, 0, 0, 0, 0, time.UTC), usercopy.RoleFile)
	require.NoError(t, err)

	err = screen.ScreenTicker(context.Background(), "aapl", "AAPL", start2015, usercopy.RoleFile)
	require.NoError(t, err)
	err = screen.ScreenTicker(context.Background(), "spy", "SPY", start2015, usercopy.RoleFile)
	require.NoError(t, err)
}

func TestScreenHoldingResolvesFBToMETAAndDoesNotAskYahooForFB(t *testing.T) {
	t.Parallel()
	quotes := newChartQuotes(t)
	screen := newFixtureScreen(t, quotes, false)
	err := screenHolding(context.Background(), screen, "oef-2015", "FB", "US30303M1027", "FACEBOOK CLASS A  INC")
	require.NoError(t, err)
	require.NotContains(t, quotes.asked, "FB")
	require.Contains(t, quotes.asked, "META")
}

func TestScreenHoldingDelistedThenOffline(t *testing.T) {
	t.Parallel()
	quotes := newChartQuotes(t)
	down := false
	var hits int
	srv := newMappingServer(t, &down, &hits)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	screen := NewScreen(NewResolver(client, &Memory{}), quotes)

	want := usercopy.NoLongerListed("x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	err = screenHolding(context.Background(), screen, "x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	require.EqualError(t, err, want)

	down = true
	err = screenHolding(context.Background(), screen, "x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	require.EqualError(t, err, want)
}

func TestScreenUsesStoredIdentityWhenOpenFIGIIsDown(t *testing.T) {
	t.Parallel()
	quotes := newChartQuotes(t)
	down := false
	srv := newMappingServer(t, &down, nil)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	screen := NewScreen(NewResolver(client, &Memory{}), quotes)

	start := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	down = true
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))

	err = screen.ScreenTicker(context.Background(), "demo", "ZZZZ", start, usercopy.RoleFile)
	require.EqualError(t, err, usercopy.IdentityUnreachable("demo", "ZZZZ"))
}

func TestLaterTickerUsesStoredAnswerWhenOpenFIGIIsDown(t *testing.T) {
	t.Parallel()
	down := false
	srv := newMappingServer(t, &down, nil)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, &Memory{})
	ticker, _, err := resolver.CurrentTicker(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "META", ticker)
	down = true
	ticker, _, err = resolver.CurrentTicker(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "META", ticker)
}

type chartQuotes struct {
	mu     sync.Mutex
	asked  []string
	charts map[string][]byte
}

func newChartQuotes(t *testing.T) *chartQuotes {
	t.Helper()
	charts := map[string][]byte{}
	for _, symbol := range []string{"FB", "META", "S", "DOW", "AAPL", "MSFT", "SPY", "OEF"} {
		body, err := os.ReadFile("testdata/yahoo/" + strings.ToLower(symbol) + ".json")
		require.NoError(t, err)
		charts[symbol] = body
	}
	return &chartQuotes{charts: charts}
}

func (q *chartQuotes) Chart(_ context.Context, symbol string) (ChartMeta, error) {
	q.mu.Lock()
	q.asked = append(q.asked, symbol)
	body := q.charts[symbol]
	q.mu.Unlock()
	var data struct {
		Chart struct {
			Result []struct {
				Meta struct {
					InstrumentType string `json:"instrumentType"`
					LongName       string `json:"longName"`
				} `json:"meta"`
			} `json:"result"`
		} `json:"chart"`
	}
	if err := json.Unmarshal(body, &data); err != nil || len(data.Chart.Result) == 0 {
		return ChartMeta{}, os.ErrNotExist
	}
	meta := data.Chart.Result[0].Meta
	if meta.InstrumentType == "" || meta.LongName == "" {
		return ChartMeta{}, os.ErrNotExist
	}
	listed, err := marketdata.FirstTradeDateFromChart(symbol, body)
	if err != nil {
		return ChartMeta{}, err
	}
	return ChartMeta{QuoteType: meta.InstrumentType, Name: meta.LongName, ListedOn: listed}, nil
}

func TestScreenRejectsATypeOrNameMismatch(t *testing.T) {
	t.Parallel()
	openFIGI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(openFIGI.Close)
	client, err := NewClient(ClientOptions{BaseURL: openFIGI.URL})
	require.NoError(t, err)
	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	quotes := &fixedChart{quoteType: "ETF", name: "Apple Inc.", listed: listed}
	screen := NewScreen(NewResolver(client, &Memory{}), quotes)
	err = screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile)
	require.EqualError(t, err, usercopy.TypeDisagreement("demo", "AAPL", "ETF", "Common Stock", usercopy.RoleFile, "AAPL", "AAPL"))

	nameScreen := NewScreen(NewResolver(client, &Memory{}), &fixedChart{
		quoteType: "EQUITY", name: "Totally Unrelated Holdings", listed: listed,
	})
	err = nameScreen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile)
	require.EqualError(t, err, usercopy.NameDisagreement("demo", "AAPL", "Totally Unrelated Holdings", "APPLE INC", usercopy.RoleFile, "AAPL", "AAPL"))
}

type fixedChart struct {
	quoteType string
	name      string
	listed    time.Time
	err       error
	after     func()
}

func (c *fixedChart) Chart(context.Context, string) (ChartMeta, error) {
	if c.after != nil {
		c.after()
	}
	if c.err != nil {
		return ChartMeta{}, c.err
	}
	return ChartMeta{QuoteType: c.quoteType, Name: c.name, ListedOn: c.listed}, nil
}

func newFixtureScreen(t *testing.T, quotes *chartQuotes, down bool) *Screen {
	t.Helper()
	flag := down
	srv := newMappingServer(t, &flag, nil)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	return NewScreen(NewResolver(client, &Memory{}), quotes)
}

func newMappingServer(t *testing.T, down *bool, hits *int) *httptest.Server {
	t.Helper()
	files := map[string]string{
		"TICKER|AAPL|US":                   "testdata/aapl.json",
		"TICKER|MSFT|US":                   "testdata/msft.json",
		"TICKER|SPY|US":                    "testdata/spy.json",
		"TICKER|FB|US":                     "testdata/fb.json",
		"TICKER|META|US":                   "testdata/meta.json",
		"TICKER|S|US":                      "testdata/s.json",
		"TICKER|DOW|US":                    "testdata/dow.json",
		"TICKER|OEF|US":                    "testdata/oef.json",
		"ID_ISIN|US30303M1027|US":          "testdata/isin_meta.json",
		"ID_ISIN|US00507V1098|US":          "testdata/atvi_listed.json",
		"ID_ISIN|US00507V1098|":            "testdata/atvi_listed.json",
		"ID_ISIN|US00507V1098|US|unlisted": "testdata/atvi_unlisted.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down != nil && *down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if hits != nil {
			*hits++
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		var jobs []struct {
			IDType   string `json:"idType"`
			IDValue  string `json:"idValue"`
			ExchCode string `json:"exchCode"`
			Unlisted bool   `json:"includeUnlistedEquities"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 {
			t.Errorf("mapping body: %s", body)
			return
		}
		key := jobs[0].IDType + "|" + jobs[0].IDValue + "|" + jobs[0].ExchCode
		if jobs[0].Unlisted {
			key += "|unlisted"
		}
		file, ok := files[key]
		if !ok {
			t.Errorf("unexpected mapping %s", key)
			http.Error(w, "unknown job", http.StatusBadRequest)
			return
		}
		_, _ = w.Write(mustRead(t, file))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestScreenNamesAMissingChartField(t *testing.T) {
	t.Parallel()
	openFIGI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(openFIGI.Close)
	client, err := NewClient(ClientOptions{BaseURL: openFIGI.URL})
	require.NoError(t, err)
	quotes := &fixedChart{err: &marketdata.ChartFieldError{Symbol: "AAPL", Field: "longName"}}
	screen := NewScreen(NewResolver(client, &Memory{}), quotes)
	err = screen.ScreenTicker(context.Background(), "demo", "AAPL", time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), usercopy.RoleFile)
	require.EqualError(t, err, usercopy.ChartAnswerMissing("demo", "AAPL", "longName"))
}

func TestStaleChartIsUsedWhenYahooIsDown(t *testing.T) {
	t.Parallel()
	openFIGI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(openFIGI.Close)
	client, err := NewClient(ClientOptions{BaseURL: openFIGI.URL})
	require.NoError(t, err)
	store := &Memory{}
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	var calls int
	charts := &fixedChart{
		quoteType: "EQUITY",
		name:      "Apple Inc.",
		listed:    time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC),
	}
	charts.after = func() { calls++ }
	screen := NewScreen(resolver, charts)
	screen.resolver = resolver
	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	require.Equal(t, 1, calls)
	obs, ok, err := store.NewestOK(context.Background(), chartResolver, "AAPL")
	require.NoError(t, err)
	require.True(t, ok)
	require.Contains(t, string(obs.Response), "Apple Inc.")
	now = now.Add(25 * time.Hour)
	charts.err = errors.New("yahoo is down")
	require.NoError(t, screen.ScreenTicker(context.Background(), "demo", "AAPL", start, usercopy.RoleFile))
	require.Equal(t, 2, calls)
}

func TestScreenHoldingsCapsTheJoinedError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []Job
		if err := json.Unmarshal(body, &jobs); err != nil {
			t.Errorf("jobs: %v", err)
			return
		}
		out := make([]Result, len(jobs))
		for i := range jobs {
			out[i] = Result{Warning: "No identifier found."}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	screen := NewScreen(NewResolver(client, &Memory{}), &fixedChart{})
	for _, tc := range []struct {
		n    int
		tail string
	}{
		{n: 11, tail: "There's 1 more symbol with a problem like the ones above. Fix those, then run `fbull backtest create` again to see it."},
		{n: 12, tail: "There are 2 more symbols with problems like the ones above. Fix those, then run `fbull backtest create` again to see the rest."},
	} {
		t.Run(fmt.Sprintf("%d", tc.n), func(t *testing.T) {
			lines := make([]usercopy.HoldingLine, tc.n)
			for i := range lines {
				lines[i] = usercopy.HoldingLine{
					FileSymbol: fmt.Sprintf("S%02d", i),
					ISIN:       fmt.Sprintf("US%010d", i),
					Company:    "Example",
				}
			}
			err := screen.ScreenHoldings(context.Background(), "many", lines)
			require.Error(t, err)
			parts := strings.Split(err.Error(), "\n")
			require.Len(t, parts, 11)
			require.Equal(t, tc.tail, parts[10])
		})
	}
}

func TestUnreachableListedLookupDoesNotUseACachedUnlistedAnswer(t *testing.T) {
	t.Parallel()
	var down bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			Unlisted bool `json:"includeUnlistedEquities"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 {
			t.Errorf("jobs: %s", body)
			return
		}
		if jobs[0].Unlisted {
			_, _ = w.Write([]byte(`[{"data":[{"figi":"BBG000000009","name":"ACTIVISION BLIZZARD INC","ticker":"ATVI","exchCode":"US","compositeFIGI":"BBG000000009","shareClassFIGI":"BBG0000000U1","securityType2":"Common Stock"}]}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"warning":"No identifier found."}]`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, &Memory{})
	screen := NewScreen(resolver, &fixedChart{})
	// Only the unlisted ok is stored. That is not a delisting: the listed
	// no_match was never saved, so the offline run cannot reuse it.
	_, err = resolver.ResolveUnlisted(context.Background(), "US00507V1098")
	require.NoError(t, err)
	down = true
	err = screenHolding(context.Background(), screen, "x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	require.EqualError(t, err, "Couldn't create backtest 'x': OpenFIGI (api.openfigi.com) didn't respond when foreverbull asked it to identify ATVI. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.")
}

func TestRateLimitedDelistedHoldingReusesTheStoredAnswer(t *testing.T) {
	t.Parallel()
	var limited bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			Unlisted bool `json:"includeUnlistedEquities"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 {
			t.Errorf("jobs: %s", body)
			return
		}
		if jobs[0].Unlisted {
			_, _ = w.Write([]byte(`[{"data":[{"figi":"BBG000000009","name":"ACTIVISION BLIZZARD INC","ticker":"ATVI","exchCode":"US","compositeFIGI":"BBG000000009","shareClassFIGI":"BBG0000000U1","securityType2":"Common Stock"}]}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"warning":"No identifier found."}]`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	screen := NewScreen(NewResolver(client, store), &fixedChart{})
	want := "Couldn't create backtest 'x': the fund held ATVI (US00507V1098, ACTIVISION BLIZZARD INC) in this window, but it's no longer listed and foreverbull has no price history for it. The backtest wasn't saved. Start the backtest after the fund stopped holding ATVI, then run `fbull backtest create` again."
	err = screenHolding(context.Background(), screen, "x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	require.EqualError(t, err, want)
	limited = true
	err = screenHolding(context.Background(), screen, "x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	require.EqualError(t, err, want)
	obs, ok, err := store.Newest(context.Background(), ResolverName, RequestKey(Job{IDType: "ID_ISIN", IDValue: "US00507V1098", ExchCode: "US"}))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "no_match", obs.Status)
}

func TestRateLimitedHoldingWithNothingStored(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	screen := NewScreen(NewResolver(client, &Memory{}), &fixedChart{})
	err = screenHolding(context.Background(), screen, "x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC")
	require.EqualError(t, err, "Couldn't create backtest 'x': OpenFIGI (api.openfigi.com) refused foreverbull's requests because it sent too many, so ATVI couldn't be identified. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again. An OpenFIGI API key raises the limit: put it in `.foreverbull/openfigi-api-key`, then run `fbenv create` or `fbenv update` again with the same options.")
}

func TestLaterTickerUsesStoredAnswerWhenRateLimited(t *testing.T) {
	t.Parallel()
	var limited bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write(mustRead(t, "testdata/isin_meta.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	var buf strings.Builder
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	resolver.log = logTo(&buf)
	ticker, _, err := resolver.CurrentTicker(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "META", ticker)
	now = now.Add(25 * time.Hour)
	limited = true
	ticker, _, err = resolver.CurrentTicker(context.Background(), "US30303M1027")
	require.NoError(t, err)
	require.Equal(t, "META", ticker)
	require.Contains(t, buf.String(), "openfigi rate limited the request; using the stored ticker")
}
