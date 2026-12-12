package marketdata

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// uriServer answers every request with body and records the raw request
// URI, so an escaped `/` (%2F) is not decoded away as it is in URL.Path.
func uriServer(t *testing.T, body string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	uris := make([]string, 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uris = append(uris, r.RequestURI)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), uris...)
	}
}

// A symbol is one path segment. A `/` or `?` in it must not add a path
// segment or start a query on the Yahoo quote, Yahoo chart or ISIN URL.
func TestYahooEscapesSymbolInEveryURL(t *testing.T) {
	t.Parallel()
	for symbol, escaped := range map[string]string{
		"AB/CD?X=1": "AB%2FCD%3FX=1",
		"Q?Z":       "Q%3FZ",
		"A/B/C":     "A%2FB%2FC",
	} {
		quote := `{"quoteSummary":{"result":[{"quoteType":{"exchange":"NYQ","symbol":"` + symbol +
			`","quoteType":"EQUITY","shortName":"Test","longName":"Test Inc."}}]}}`
		quoteSrv, quoteURIs := uriServer(t, quote)
		chartSrv, chartURIs := uriServer(t, `{"chart":{"result":[{"meta":{"currency":"USD","symbol":"X"},
"timestamp":[1704205800],"indicators":{"quote":[{"open":[1.0],"high":[1.0],"low":[1.0],"close":[1.0],"volume":[1]}]}}]}}`)
		client := &YahooClient{
			crumb: "test", quoteURL: quoteSrv.URL + "/", chartURL: chartSrv.URL + "/", openfigi: acceptEquity{},
		}

		_, err := client.GetAsset(context.Background(), symbol)
		require.NoError(t, err, symbol)
		require.Len(t, quoteURIs(), 1, symbol)
		require.True(t, strings.HasPrefix(quoteURIs()[0], "/"+escaped+"?crumb=test&modules=quoteType"), quoteURIs()[0])

		start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
		end := time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)
		_, err = client.GetOHLC(context.Background(), symbol, start, &end)
		require.NoError(t, err, symbol)
		require.Len(t, chartURIs(), 1, symbol)
		require.True(t, strings.HasPrefix(chartURIs()[0], "/"+escaped+"?crumb=test&period1="), chartURIs()[0])
	}
}

// An index symbol keeps its caret, escaped, on the chart request.
func TestYahooChartEscapesIndexCaret(t *testing.T) {
	t.Parallel()
	chartSrv, chartURIs := uriServer(t, `{"chart":{"result":[{"meta":{"currency":"USD","symbol":"^DJI"},
"timestamp":[1704205800],"indicators":{"quote":[{"open":[1.0],"high":[1.0],"low":[1.0],"close":[1.0],"volume":[1]}]}}]}}`)
	client := &YahooClient{crumb: "test", chartURL: chartSrv.URL + "/"}

	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)
	_, err := client.GetOHLC(context.Background(), "^DJI", start, &end)
	require.NoError(t, err)
	require.Len(t, chartURIs(), 1)
	require.True(t, strings.HasPrefix(chartURIs()[0], "/%5EDJI?crumb=test&period1="), chartURIs()[0])
}

// A quote that never answers fails the lookup instead of hanging it.
func TestYahooQuoteTimesOutOnSlowServer(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	client := &YahooClient{quoteURL: srv.URL + "/", httpClient: &http.Client{Timeout: 50 * time.Millisecond}, openfigi: acceptEquity{}}

	began := time.Now()
	_, err := client.GetAsset(context.Background(), "AAPL")
	require.Error(t, err)
	var netErr net.Error
	require.True(t, errors.As(err, &netErr) && netErr.Timeout(), "want a timeout, got %v", err)
	require.Less(t, time.Since(began), 5*time.Second)
}

// An equity without one US share class fails GetAsset. A failed gate that
// is not that answer fails the lookup too. An ETF is not gated here.
func TestYahooGetAssetFailsWhenEquityHasNoIdentity(t *testing.T) {
	t.Parallel()
	equity := `{"quoteSummary":{"result":[{"quoteType":{"exchange":"NMS","symbol":"META",
"quoteType":"EQUITY","shortName":"Meta","longName":"Meta Platforms, Inc."}}]}}`
	quoteSrv, _ := uriServer(t, equity)

	t.Run("no identity", func(t *testing.T) {
		t.Parallel()
		client := &YahooClient{crumb: "test", quoteURL: quoteSrv.URL + "/", openfigi: refuseEquity{err: ErrNoIdentity}}
		asset, err := client.GetAsset(context.Background(), "META")
		require.Nil(t, asset)
		require.ErrorIs(t, err, ErrNoIdentity)
	})
	t.Run("gate failure is not no identity", func(t *testing.T) {
		t.Parallel()
		client := &YahooClient{crumb: "test", quoteURL: quoteSrv.URL + "/", openfigi: refuseEquity{err: errors.New("openfigi down")}}
		asset, err := client.GetAsset(context.Background(), "META")
		require.Nil(t, asset)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrNoIdentity)
	})
	t.Run("etf is not gated", func(t *testing.T) {
		t.Parallel()
		etfSrv, _ := uriServer(t, `{"quoteSummary":{"result":[{"quoteType":{"exchange":"PCX","symbol":"SPY",
"quoteType":"ETF","shortName":"SPDR","longName":"SPDR S&P 500 ETF Trust"}}]}}`)
		client := &YahooClient{crumb: "test", quoteURL: etfSrv.URL + "/"}
		asset, err := client.GetAsset(context.Background(), "SPY")
		require.NoError(t, err)
		require.Equal(t, "SPY", asset.Symbol)
		require.Empty(t, asset.ISIN)
	})
}

// searchServers fakes Yahoo search and quoteSummary. gate decides which
// equity quotes count as identified.
func searchServers(t *testing.T, quotes []string, gate OpenFIGIGate) *YahooClient {
	t.Helper()
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		parts := make([]string, 0, len(quotes))
		for _, q := range quotes {
			parts = append(parts, `{"symbol":"`+q+`"}`)
		}
		_, _ = w.Write([]byte(`{"quotes":[` + strings.Join(parts, ",") + `]}`))
	}))
	t.Cleanup(search.Close)
	quote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		symbol := strings.TrimPrefix(r.URL.Path, "/")
		_, _ = w.Write([]byte(`{"quoteSummary":{"result":[{"quoteType":{"symbol":"` + symbol +
			`","quoteType":"EQUITY","longName":"` + symbol + ` Inc."}}]}}`))
	}))
	t.Cleanup(quote.Close)
	return &YahooClient{crumb: "test", searchURL: search.URL + "/", quoteURL: quote.URL + "/", openfigi: gate}
}

type suffixGate struct{}

func (suffixGate) Gate(_ context.Context, symbol, _, _ string) error {
	if strings.HasSuffix(symbol, ".DE") {
		return ErrNoIdentity
	}
	return nil
}

func (suffixGate) CurrentTicker(context.Context, string) (string, string, error) {
	return "", "", errOpenFIGIUnused
}

func (suffixGate) WarmTickers(context.Context, []string) error { return nil }

// A quote the identity gate refuses is left out; the other quotes are returned.
func TestYahooSearchAssetSkipsQuoteWithNoIdentity(t *testing.T) {
	t.Parallel()
	client := searchServers(t, []string{"META", "META.DE"}, suffixGate{})

	assets, err := client.SearchAsset(context.Background(), "meta platforms")
	require.NoError(t, err)
	require.Len(t, assets, 1)
	require.Equal(t, "META", assets[0].Symbol)
}

// Any other GetAsset failure fails the whole search.
func TestYahooSearchAssetFailsWhenAQuoteLookupFails(t *testing.T) {
	t.Parallel()
	client := searchServers(t, []string{"META", "META.DE"}, refuseEquity{err: errors.New("openfigi down")})

	assets, err := client.SearchAsset(context.Background(), "meta platforms")
	require.Nil(t, assets)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNoIdentity)
}

// A listed quote comes back with the symbol and the long name.
func TestYahooSearchAssetReturnsSymbolAndName(t *testing.T) {
	t.Parallel()
	client := searchServers(t, []string{"META"}, acceptEquity{})

	assets, err := client.SearchAsset(context.Background(), "META")
	require.NoError(t, err)
	require.Len(t, assets, 1)
	require.Equal(t, "META", assets[0].Symbol)
	require.Equal(t, "META Inc.", assets[0].Name)
	require.Empty(t, assets[0].ISIN)
}

func TestYahooSearchAssetEmptyQuotesListsNothing(t *testing.T) {
	t.Parallel()
	client := searchServers(t, nil, acceptEquity{})

	assets, err := client.SearchAsset(context.Background(), "ZZZZ")
	require.NoError(t, err)
	require.Empty(t, assets)
}

func TestYahooClientDefaultsToSharedClientWithTimeout(t *testing.T) {
	t.Parallel()
	client := &YahooClient{}
	require.Same(t, yahooHTTPClient, client.baseClient())
	require.Equal(t, yahooHTTPTimeout, client.client().Timeout)
	require.Positive(t, client.client().Timeout)
}

// A search query is one q value: `&`, `?`, `#` and a space in it must not add
// parameters or cut the URL short.
func TestYahooSearchEscapesQuery(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var queries []map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"quotes":[]}`))
	}))
	t.Cleanup(srv.Close)
	client := &YahooClient{searchURL: srv.URL + "/v1/finance/search", crumb: "ab/c="}

	q := "A&B=1?C#D E"
	assets, err := client.SearchAsset(context.Background(), q)
	require.NoError(t, err)
	require.Empty(t, assets)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, queries, 1)
	require.Equal(t, []string{q}, queries[0]["q"])
	require.NotContains(t, queries[0], "B")
	require.Equal(t, []string{"US"}, queries[0]["region"])
	require.Equal(t, []string{"ab/c="}, queries[0]["crumb"], "the crumb is its own parameter")
}

func TestYahooRequestURLKeepsEveryParameter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, crumb, param, want string }{
		{"https://y.example/q/AAPL", "", "modules=quoteType", "https://y.example/q/AAPL?modules=quoteType"},
		{"https://y.example/q/AAPL", "ab/c=", "modules=quoteType", "https://y.example/q/AAPL?crumb=ab%2Fc%3D&modules=quoteType"},
		{"https://y.example/s?q=A%26B&region=US", "x", "", "https://y.example/s?q=A%26B&region=US&crumb=x"},
	} {
		var params []string
		if tc.param != "" {
			params = append(params, tc.param)
		}
		got, err := requestURL(tc.raw, tc.crumb, params...)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}

// An unparsable URL fails the request instead of being sent as is, and the
// error names neither the URL nor any of its query values.
func TestYahooRequestURLRefusesAnUnparsableURL(t *testing.T) {
	t.Parallel()
	got, err := requestURL("https://y.example/q/\x7fAAPL?crumb=s3cr3tcrumb", "s3cr3tcrumb", "modules=quoteType")
	require.Empty(t, got)
	require.EqualError(t, err, "invalid request URL: net/url: invalid control character in URL")

	client := &YahooClient{crumb: "s3cr3tcrumb", quoteURL: "https://y.example/q/\x7f?crumb=s3cr3tcrumb&"}
	asset, err := client.GetAsset(context.Background(), "AAPL")
	require.Nil(t, asset)
	require.EqualError(t, err, "error: invalid request URL: net/url: invalid control character in URL")
	for _, leak := range []string{"s3cr3tcrumb", "y.example", "crumb"} {
		require.NotContains(t, err.Error(), leak)
	}
}
