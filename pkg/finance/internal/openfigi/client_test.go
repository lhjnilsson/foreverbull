package openfigi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClientRefusesOnvistaAndBusinessInsider(t *testing.T) {
	t.Parallel()
	dialed := false
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		dialed = true
		return nil, io.EOF
	})
	for _, raw := range []string{
		"https://markets.businessinsider.com/ajax/markets-insider/search/",
		"https://www.onvista.de/suche",
		"http://api.openfigi.com/v3/mapping",
	} {
		_, err := NewClient(ClientOptions{BaseURL: raw, HTTP: &http.Client{Transport: transport}})
		require.Error(t, err, raw)
		require.NotContains(t, err.Error(), "secret")
	}
	require.False(t, dialed)
}

func TestClientSendsNoKeyUnlessConfigured(t *testing.T) {
	t.Parallel()
	const secret = "super-secret-figi-key"
	var mu sync.Mutex
	var keys []string
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get("X-OPENFIGI-APIKEY"))
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(srv.Close)

	without, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	_, err = without.Map(context.Background(), []Job{{IDType: "TICKER", IDValue: "AAPL", ExchCode: "US"}})
	require.NoError(t, err)

	with, err := NewClient(ClientOptions{BaseURL: srv.URL, APIKey: secret})
	require.NoError(t, err)
	buf := &strings.Builder{}
	with.log = logTo(buf)
	_, err = with.Map(context.Background(), []Job{{IDType: "TICKER", IDValue: "AAPL", ExchCode: "US"}})
	require.NoError(t, err)
	require.Contains(t, buf.String(), "openfigi mapping")
	require.NotContains(t, buf.String(), secret)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"", secret}, keys)
	require.Equal(t, []string{userAgent, userAgent}, agents)
}

func TestClientHonoursRetryAfter(t *testing.T) {
	t.Parallel()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write(mustRead(t, "testdata/aapl.json"))
	}))
	t.Cleanup(srv.Close)
	var waited []time.Duration
	client, err := NewClient(ClientOptions{
		BaseURL: srv.URL,
		Wait: func(context.Context, time.Duration) error {
			return nil
		},
	})
	require.NoError(t, err)
	client.wait = func(_ context.Context, d time.Duration) error {
		waited = append(waited, d)
		return nil
	}
	results, err := client.Map(context.Background(), []Job{{IDType: "TICKER", IDValue: "AAPL", ExchCode: "US"}})
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, []time.Duration{7 * time.Second}, waited)
	require.Equal(t, 2, calls)
}

func TestClientBatchesTenWithoutAKeyAndOneHundredWithOne(t *testing.T) {
	t.Parallel()
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var jobs []Job
		if err := json.NewDecoder(r.Body).Decode(&jobs); err != nil {
			t.Errorf("decode jobs: %v", err)
			return
		}
		sizes = append(sizes, len(jobs))
		out := make([]Result, len(jobs))
		for i := range out {
			out[i] = Result{Warning: "No identifier found."}
		}
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Errorf("encode results: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	jobs := make([]Job, 15)
	for i := range jobs {
		jobs[i] = Job{IDType: "TICKER", IDValue: "AAPL", ExchCode: "US"}
	}
	plain, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	_, err = plain.Map(context.Background(), jobs)
	require.NoError(t, err)
	require.Equal(t, []int{10, 5}, sizes)

	sizes = nil
	keyed, err := NewClient(ClientOptions{BaseURL: srv.URL, APIKey: "k"})
	require.NoError(t, err)
	_, err = keyed.Map(context.Background(), jobs)
	require.NoError(t, err)
	require.Equal(t, []int{15}, sizes)
}

func TestRecordedMappings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		file, ticker, share, composite string
	}{
		{"testdata/aapl.json", "AAPL", "BBG001S5N8V8", "BBG000B9XRY4"},
		{"testdata/brk_b.json", "BRK/B", "BBG001S90346", "BBG000DWG505"},
		{"testdata/goog.json", "GOOG", "BBG009S3NB21", "BBG009S3NB30"},
		{"testdata/googl.json", "GOOGL", "BBG009S39JY5", "BBG009S39JX6"},
		{"testdata/spy.json", "SPY", "BBG001S72SM3", "BBG000BDTBL9"},
	}
	for _, tc := range cases {
		id := identityFromFile(t, tc.file)
		require.Equal(t, tc.ticker, id.Ticker, tc.file)
		require.Equal(t, tc.share, id.ShareClassFIGI, tc.file)
		require.Equal(t, tc.composite, id.CompositeFIGI, tc.file)
	}
	goog := identityFromFile(t, "testdata/goog.json")
	googl := identityFromFile(t, "testdata/googl.json")
	require.NotEqual(t, goog.ShareClassFIGI, googl.ShareClassFIGI)
	meta := identityFromFile(t, "testdata/isin_meta.json")
	require.Equal(t, "META", meta.Ticker)
	require.Equal(t, "BBG000MM2P62", meta.CompositeFIGI)
	require.Equal(t, "BBG001SQCQC5", meta.ShareClassFIGI)
}

func TestBRKDashIsAskedAsBRKSlash(t *testing.T) {
	t.Parallel()
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		_, _ = w.Write(mustRead(t, "testdata/brk_b.json"))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, &Memory{})
	id, err := resolver.ResolveTicker(context.Background(), "BRK-B")
	require.NoError(t, err)
	require.Equal(t, "BBG001S90346", id.ShareClassFIGI)
	require.Contains(t, string(body), "BRK/B")
	require.NotContains(t, string(body), "BRK-B")
}

func TestRedirectDoesNotSendTheAPIKey(t *testing.T) {
	t.Parallel()
	for _, code := range []int{
		http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect,
	} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			var secondKey string
			second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				secondKey = r.Header.Get(headerAPIKey)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[{"data":[]}]`))
			}))
			t.Cleanup(second.Close)
			var sawKey bool
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(headerAPIKey) == "" {
					t.Errorf("first host did not receive the key")
					return
				}
				sawKey = true
				http.Redirect(w, r, second.URL, code)
			}))
			t.Cleanup(first.Close)
			client, err := NewClient(ClientOptions{
				BaseURL: first.URL,
				APIKey:  "secret-key",
				HTTP:    first.Client(),
			})
			require.NoError(t, err)
			_, err = client.Map(context.Background(), []Job{{IDType: "TICKER", IDValue: "AAPL", ExchCode: "US"}})
			require.ErrorIs(t, err, ErrRejected)
			require.True(t, sawKey)
			require.Empty(t, secondKey)
		})
	}
}

func TestKeylessISINLookupBatchesTenJobs(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var requests int
	var largest int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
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
		mu.Lock()
		if len(jobs) > largest {
			largest = len(jobs)
		}
		mu.Unlock()
		out := make([]Result, len(jobs))
		for i := range jobs {
			figi := "BBG0000000" + strings.Repeat("0", 2)
			out[i] = Result{Data: []Row{{
				FIGI: figi, Name: "STUB COMPANY", Ticker: "STUB", ExchCode: "US",
				CompositeFIGI: figi, ShareClassFIGI: figi + "S",
				SecurityType: "Common Stock", SecurityType2: "Common Stock",
			}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	isins := make([]string, 25)
	for i := range isins {
		isins[i] = fmt.Sprintf("US%010d", i)
	}
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	got := NewResolver(client, &Memory{}).ResolveISINs(context.Background(), isins)
	mu.Lock()
	gotRequests, gotLargest := requests, largest
	mu.Unlock()
	require.Equal(t, 3, gotRequests)
	require.LessOrEqual(t, gotLargest, 10)
	for _, item := range got {
		require.NoError(t, item.Err)
	}

	mu.Lock()
	requests = 0
	largest = 0
	mu.Unlock()
	keyed, err := NewClient(ClientOptions{BaseURL: srv.URL, APIKey: "test-key"})
	require.NoError(t, err)
	got = NewResolver(keyed, &Memory{}).ResolveISINs(context.Background(), isins[:15])
	mu.Lock()
	gotRequests, gotLargest = requests, largest
	mu.Unlock()
	require.Equal(t, 1, gotRequests)
	require.LessOrEqual(t, gotLargest, 100)
	for _, item := range got {
		require.NoError(t, item.Err)
	}
}

func TestAFailedLaterBatchKeepsTheFirst(t *testing.T) {
	t.Parallel()
	var requests int
	var fail bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if fail {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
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
		if requests > 1 {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		out := make([]Result, len(jobs))
		for i := range jobs {
			figi := fmt.Sprintf("BBG%09d", i+1)
			out[i] = Result{Data: []Row{{
				FIGI: figi, Name: "STUB COMPANY", Ticker: "STUB", ExchCode: "US",
				CompositeFIGI: figi, ShareClassFIGI: figi + "S",
				SecurityType: "Common Stock", SecurityType2: "Common Stock",
			}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	isins := make([]string, 15)
	for i := range isins {
		isins[i] = fmt.Sprintf("US%010d", i)
	}
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	got := NewResolver(client, store).ResolveISINs(context.Background(), isins)
	require.Equal(t, 2, requests)
	for i := 0; i < 10; i++ {
		require.NoError(t, got[i].Err)
	}
	for i := 10; i < 15; i++ {
		require.ErrorIs(t, got[i].Err, ErrUnreachable)
	}
	requests = 0
	fail = true
	again := NewResolver(client, store).ResolveISINs(context.Background(), isins)
	require.Equal(t, 1, requests)
	for i := 0; i < 10; i++ {
		require.NoError(t, again[i].Err)
		require.Equal(t, "STUB", again[i].ID.Ticker)
	}
	for i := 10; i < 15; i++ {
		require.Error(t, again[i].Err)
	}
}

func identityFromFile(t *testing.T, path string) Identity {
	t.Helper()
	var results []Result
	require.NoError(t, json.Unmarshal(mustRead(t, path), &results))
	require.Len(t, results, 1)
	_, id, err := classify(results[0])
	require.NoError(t, err)
	return id
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	return body
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
