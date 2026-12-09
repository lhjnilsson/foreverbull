package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func onvistaEquityBody(t *testing.T, symbol, isin string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"list": []any{map[string]any{
			"entityType":       "STOCK",
			"entityValue":      "1",
			"isin":             isin,
			"homeSymbol":       symbol,
			"underlyingEntity": map[string]any{"type": "STOCK", "value": "1"},
		}},
	})
	require.NoError(t, err)
	return string(body)
}

func readOnvistaFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/onvista/" + name)
	require.NoError(t, err)
	return body
}

// serveOnvista answers with body and status and records every query, in
// order. The lookup's endpoint is this server, so the test makes no live
// call. query is the last request. searches are every searchValue.
func serveOnvista(t *testing.T, body []byte, status int) (*onvistaLookup, func() map[string][]string, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var query map[string][]string
	var searches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		query = r.URL.Query()
		searches = append(searches, r.URL.Query().Get("searchValue"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	lookup := &onvistaLookup{endpoint: srv.URL + "/api/v1/instruments/query", client: srv.Client(), allowHTTP: true}
	return lookup, func() map[string][]string {
			mu.Lock()
			defer mu.Unlock()
			return query
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), searches...)
		}
}

func TestOnvistaLookupUsesRecordedSearch(t *testing.T) {
	t.Parallel()
	msft := readOnvistaFixture(t, "msft.json")
	// The common share is first in the recorded answer. Serving it last
	// shows the ISIN is the match, not the first hit.
	reordered := moveOnvistaHitLast(t, msft)

	for _, body := range [][]byte{msft, reordered} {
		lookup, query, _ := serveOnvista(t, body, http.StatusOK)
		isin, err := lookup.Lookup(context.Background(), "msft")
		require.NoError(t, err)
		require.Equal(t, "US5949181045", isin)
		require.Equal(t, []string{"msft"}, query()["searchValue"])
		require.Len(t, query(), 1)
	}

	lookup, query, _ := serveOnvista(t, readOnvistaFixture(t, "aapl.json"), http.StatusOK)
	isin, err := lookup.Lookup(context.Background(), "AAPL")
	require.NoError(t, err)
	require.Equal(t, "US0378331005", isin)
	require.Equal(t, []string{"AAPL"}, query()["searchValue"])
}

// brkb.json is the live search for BRK.B. Class B is homeSymbol BRK.B.
// Class A is BRK.A and is in the same list. The common share is first;
// serving it last shows the ISIN is the dotted homeSymbol, not the first
// stock. One request uses the dotted searchValue.
func TestOnvistaLookupBRKB(t *testing.T) {
	t.Parallel()
	body := readOnvistaFixture(t, "brkb.json")
	reordered := moveOnvistaHitLast(t, body)
	for _, recorded := range [][]byte{body, reordered} {
		lookup, _, searches := serveOnvista(t, recorded, http.StatusOK)
		isin, err := lookup.Lookup(context.Background(), "BRK-B")
		require.NoError(t, err)
		require.Equal(t, "US0846707026", isin)
		require.NotEqual(t, "US0846701086", isin)
		require.NotEqual(t, "CA08465W1005", isin)
		require.Equal(t, []string{"BRK.B"}, searches())
	}
}

func TestOnvistaLookupHyphenSpellingsShareOneISIN(t *testing.T) {
	t.Parallel()
	body := []byte(`{"list":[
		{"entityType":"STOCK","entityValue":"1","isin":"US0846707026","homeSymbol":"BRK-B","underlyingEntity":{"type":"STOCK","value":"1"}},
		{"entityType":"STOCK","entityValue":"1","isin":"US0846707026","homeSymbol":"BRK.B","underlyingEntity":{"type":"STOCK","value":"1"}}
	]}`)
	lookup, _, searches := serveOnvista(t, body, http.StatusOK)
	isin, err := lookup.Lookup(context.Background(), "brk-b")
	require.NoError(t, err)
	require.Equal(t, "US0846707026", isin)
	require.Equal(t, []string{"brk.b"}, searches())
}

func TestOnvistaLookupHyphenTwoISINs(t *testing.T) {
	t.Parallel()
	body := []byte(`{"list":[
		{"entityType":"STOCK","entityValue":"1","isin":"US0846707026","homeSymbol":"BRK.B","underlyingEntity":{"type":"STOCK","value":"1"}},
		{"entityType":"STOCK","entityValue":"2","isin":"US0846701086","homeSymbol":"BRK-B","underlyingEntity":{"type":"STOCK","value":"2"}}
	]}`)
	lookup, _, _ := serveOnvista(t, body, http.StatusOK)
	_, err := lookup.Lookup(context.Background(), "BRK-B")
	require.NotErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for BRK-B: 2 ISINs matched (US0846701086, US0846707026)")
}

func TestOnvistaLookupNoStock(t *testing.T) {
	t.Parallel()
	lookup, _, _ := serveOnvista(t, readOnvistaFixture(t, "nomatch.json"), http.StatusOK)
	_, err := lookup.Lookup(context.Background(), "ZZZNOTICKER999")
	require.ErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for ZZZNOTICKER999: no stock with that ticker")
	require.NotContains(t, err.Error(), "searchValue")
}

// ambiguous.json is the recorded Microsoft stock twice, with a second
// ISIN, so two stocks are the ticker. It is not a live search.
func TestOnvistaLookupAmbiguous(t *testing.T) {
	t.Parallel()
	lookup, _, _ := serveOnvista(t, readOnvistaFixture(t, "ambiguous.json"), http.StatusOK)
	_, err := lookup.Lookup(context.Background(), "MSFT")
	require.NotErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for MSFT: 2 ISINs matched (US0000000002, US5949181045)")
	require.NotContains(t, err.Error(), "searchValue")
}

func TestOnvistaLookupSameISINTwice(t *testing.T) {
	t.Parallel()
	body := []byte(`{"list":[
		{"entityType":"STOCK","entityValue":"1","isin":"US5949181045","homeSymbol":"MSFT","underlyingEntity":{"type":"STOCK","value":"1"}},
		{"entityType":"STOCK","entityValue":"1","isin":"US5949181045","homeSymbol":"MSFT","underlyingEntity":{"type":"STOCK","value":"1"}}
	]}`)
	lookup, _, _ := serveOnvista(t, body, http.StatusOK)
	isin, err := lookup.Lookup(context.Background(), "MSFT")
	require.NoError(t, err)
	require.Equal(t, "US5949181045", isin)
}

func TestOnvistaLookupEmptyISINBesideARealOneIsAnError(t *testing.T) {
	t.Parallel()
	body := []byte(`{"list":[
		{"entityType":"STOCK","entityValue":"1","isin":"","homeSymbol":"MSFT","underlyingEntity":{"type":"STOCK","value":"1"}},
		{"entityType":"STOCK","entityValue":"2","isin":"US5949181045","homeSymbol":"MSFT","underlyingEntity":{"type":"STOCK","value":"2"}}
	]}`)
	lookup, _, _ := serveOnvista(t, body, http.StatusOK)
	_, err := lookup.Lookup(context.Background(), "MSFT")
	require.NotErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for MSFT: a stock matched with an empty ISIN")
	require.NotContains(t, err.Error(), "US5949181045")
}

func TestOnvistaLookupInvalidBesideAValidISINFails(t *testing.T) {
	t.Parallel()
	body := []byte(`{"list":[
		{"entityType":"STOCK","entityValue":"1","isin":"garbage","homeSymbol":"MSFT","underlyingEntity":{"type":"STOCK","value":"1"}},
		{"entityType":"STOCK","entityValue":"2","isin":"US5949181045","homeSymbol":"MSFT","underlyingEntity":{"type":"STOCK","value":"2"}}
	]}`)
	lookup, _, _ := serveOnvista(t, body, http.StatusOK)
	_, err := lookup.Lookup(context.Background(), "MSFT")
	require.NotErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for MSFT: the ISIN was invalid")
	require.NotContains(t, err.Error(), "garbage")
	require.NotContains(t, err.Error(), "US5949181045")
}

func TestOnvistaLookupHTTPStatusNamesHost(t *testing.T) {
	t.Parallel()
	const secret = "secret-body-should-not-leak"
	lookup, query, _ := serveOnvista(t, []byte(secret), http.StatusNotFound)
	_, err := lookup.Lookup(context.Background(), "MSFT")
	require.NotErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for MSFT: HTTP 404 Not Found")
	require.NotContains(t, err.Error(), secret)
	require.NotContains(t, err.Error(), "searchValue")
	require.Equal(t, []string{"MSFT"}, query()["searchValue"])
}

func TestOnvistaLookupMalformedJSON(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"{", `{"list":`, `{"list":{}}`, `{"list":null}`, ``} {
		lookup, _, _ := serveOnvista(t, []byte(body), http.StatusOK)
		_, err := lookup.Lookup(context.Background(), "MSFT")
		require.NotErrorIs(t, err, ErrNoISIN)
		require.ErrorContains(t, err, "isin lookup on api.onvista.de for MSFT:")
		require.NotContains(t, err.Error(), "searchValue")
	}
}

func TestOnvistaLookupTimesOut(t *testing.T) {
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
	lookup := &onvistaLookup{
		endpoint:  srv.URL,
		client:    &http.Client{Timeout: 50 * time.Millisecond},
		allowHTTP: true,
	}
	began := time.Now()
	_, err := lookup.Lookup(context.Background(), "AAPL")
	require.Error(t, err)
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout())
	require.ErrorContains(t, err, onvistaHost)
	require.NotContains(t, err.Error(), "searchValue=")
	require.Less(t, time.Since(began), 5*time.Second)
}

func TestOnvistaLookupStopsWhenCtxIsCancelled(t *testing.T) {
	t.Parallel()
	t.Run("already cancelled", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			hits.Add(1)
		}))
		t.Cleanup(srv.Close)
		lookup := &onvistaLookup{endpoint: srv.URL, client: srv.Client()}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := lookup.Lookup(ctx, "AAPL")
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorContains(t, err, onvistaHost)
		require.NotContains(t, err.Error(), "searchValue")
		require.Zero(t, hits.Load())
	})

	t.Run("cancelled while waiting", func(t *testing.T) {
		t.Parallel()
		started := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		lookup := &onvistaLookup{endpoint: srv.URL, client: srv.Client(), allowHTTP: true}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := lookup.Lookup(ctx, "AAPL")
			done <- err
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("lookup did not reach the server")
		}
		cancel()
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, onvistaHost)
			require.NotContains(t, err.Error(), "searchValue=")
		case <-time.After(5 * time.Second):
			t.Fatal("lookup did not stop when the context was cancelled")
		}
	})
}

func TestValidISIN(t *testing.T) {
	t.Parallel()
	for _, isin := range []string{"US5949181045", "US0378331005", "US0846707026"} {
		require.True(t, validISIN(isin), isin)
	}
	for _, isin := range []string{
		"garbage",
		"<script>bad</script>",
		"US5949181046",
		"us5949181045",
		"US594918104",
		"US59491810455",
	} {
		require.False(t, validISIN(isin), isin)
	}
}

func TestOnvistaLookupRejectsAnInvalidISIN(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"garbage",
		"<script>bad</script>",
		"US5949181046",
		"us5949181045",
		"US594918104",
		"US59491810455",
	} {
		t.Run(bad, func(t *testing.T) {
			t.Parallel()
			lookup, _, _ := serveOnvista(t, []byte(onvistaEquityBody(t, "MSFT", bad)), http.StatusOK)
			_, err := lookup.Lookup(context.Background(), "MSFT")
			require.NotErrorIs(t, err, ErrNoISIN)
			require.EqualError(t, err, "isin lookup on api.onvista.de for MSFT: the ISIN was invalid")
			require.NotContains(t, err.Error(), bad)
			require.NotContains(t, err.Error(), "searchValue")
		})
	}
}

func TestOnvistaLookupRefusesARedirect(t *testing.T) {
	t.Parallel()
	var followed atomic.Int32
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"list":[]}`))
	}))
	t.Cleanup(next.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, next.URL+"/landed", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	lookup := &onvistaLookup{endpoint: srv.URL, client: srv.Client(), allowHTTP: true}
	_, err := lookup.Lookup(context.Background(), "MSFT")
	require.NotErrorIs(t, err, ErrNoISIN)
	require.EqualError(t, err, "isin lookup on api.onvista.de for MSFT: HTTP 302 Found")
	require.NotContains(t, err.Error(), "landed")
	require.NotContains(t, err.Error(), "searchValue")
	require.Zero(t, followed.Load())
}

func TestOnvistaLookupRefusesPlainHTTP(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	lookup := &onvistaLookup{
		endpoint: "http://api.onvista.de/api/v1/instruments/query",
		client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			hits.Add(1)
			return nil, errors.New("should not dial")
		})},
	}
	_, err := lookup.Lookup(context.Background(), "MSFT")
	require.EqualError(t, err, "isin lookup on api.onvista.de: URL scheme must be https")
	require.NotContains(t, err.Error(), "searchValue")
	require.NotContains(t, err.Error(), "MSFT")
	require.Zero(t, hits.Load())
}

func TestOnvistaLookupSendsAnHonestUserAgent(t *testing.T) {
	t.Parallel()
	body := onvistaEquityBody(t, "MSFT", "US5949181045")
	var agent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	lookup := &onvistaLookup{endpoint: srv.URL, client: srv.Client(), allowHTTP: true}
	isin, err := lookup.Lookup(context.Background(), "MSFT")
	require.NoError(t, err)
	require.Equal(t, "US5949181045", isin)
	require.Equal(t, onvistaUserAgent, agent)
	require.NotContains(t, agent, "Mozilla")
}

func TestDefaultOnvistaSearchURL(t *testing.T) {
	t.Parallel()
	parsed, err := url.Parse(defaultOnvistaSearchURL)
	require.NoError(t, err)
	require.Equal(t, "https", parsed.Scheme)
	require.Equal(t, onvistaHost, parsed.Host)
	require.Equal(t, "/api/v1/instruments/query", parsed.Path)
	require.Empty(t, parsed.RawQuery)
}

// moveOnvistaHitLast returns body with the first list hit moved to the end.
func moveOnvistaHitLast(t *testing.T, body []byte) []byte {
	t.Helper()
	var envelope struct {
		SearchValue string            `json:"searchValue"`
		List        []json.RawMessage `json:"list"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.GreaterOrEqual(t, len(envelope.List), 2)
	first := envelope.List[0]
	envelope.List = append(envelope.List[1:], first)
	out, err := json.Marshal(envelope)
	require.NoError(t, err)
	return out
}
