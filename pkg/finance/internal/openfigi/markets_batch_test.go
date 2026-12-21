package openfigi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMapISINsMarketsChunksAtTheOpenFIGIJobCap(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sizes []int
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jobs := decodeMarketJobs(t, r)
		mu.Lock()
		sizes = append(sizes, len(jobs))
		for _, job := range jobs {
			order = append(order, job.IDValue)
		}
		mu.Unlock()
		writeMarketHits(w, len(jobs))
	}))
	t.Cleanup(srv.Close)

	isins := seqISINs(15)
	plain, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	got, err := plain.MapISINsMarkets(context.Background(), isins)
	require.NoError(t, err)
	require.Equal(t, []int{jobsWithoutKey, 5}, sizes)
	require.Equal(t, isins, order)
	require.Len(t, got, len(isins))
	for i := range got {
		require.Equal(t, isins[i], got[i].ISIN)
		require.NoError(t, got[i].Err)
		require.Equal(t, "SS", got[i].Rows[0].ExchCode)
	}

	mu.Lock()
	sizes, order = nil, nil
	mu.Unlock()
	keyed, err := NewClient(ClientOptions{BaseURL: srv.URL, APIKey: "k"})
	require.NoError(t, err)
	_, err = keyed.MapISINsMarkets(context.Background(), isins)
	require.NoError(t, err)
	require.Equal(t, []int{15}, sizes)

	mu.Lock()
	sizes = nil
	mu.Unlock()
	_, err = keyed.MapISINsMarkets(context.Background(), seqISINs(jobsWithKey+1))
	require.NoError(t, err)
	require.Equal(t, []int{jobsWithKey, 1}, sizes)
}

func TestMapISINsMarketsMixesHitsMissesAndClipsErrors(t *testing.T) {
	t.Parallel()
	const secret = "super-secret-figi-key"
	long := strings.Repeat("e", 200) + "SECRET-TAIL"
	var key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("X-OPENFIGI-APIKEY")
		jobs := decodeMarketJobs(t, r)
		if got := jobValues(jobs); len(got) != 3 || got[0] != "SE0000000001" || got[1] != "SE0000000002" || got[2] != "SE0000000003" {
			t.Errorf("jobs = %v", got)
			return
		}
		out := []Result{
			{Data: []Row{{ExchCode: "SS", Ticker: "ABB"}}},
			{Warning: "No identifier found."},
			{Error: long},
		}
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Errorf("encode: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL, APIKey: secret})
	require.NoError(t, err)
	var logs strings.Builder
	client.log = logTo(&logs)
	got, err := client.MapISINsMarkets(context.Background(), []string{"SE0000000001", "SE0000000002", "SE0000000003"})
	require.NoError(t, err)
	require.Equal(t, secret, key)
	require.NotContains(t, logs.String(), secret)
	require.Len(t, got, 3)
	require.NoError(t, got[0].Err)
	require.Equal(t, "SS", got[0].Rows[0].ExchCode)
	require.ErrorIs(t, got[1].Err, ErrNoMatch)
	require.EqualError(t, got[2].Err, "api.openfigi.com: "+strings.Repeat("e", 160)+"...")
	require.NotContains(t, got[2].Err.Error(), "SECRET-TAIL")
	require.NotContains(t, got[2].Err.Error(), secret)
}

func TestMapISINsMarketsRetries429ThenKeepsOrder(t *testing.T) {
	t.Parallel()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "4")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		jobs := decodeMarketJobs(t, r)
		writeMarketHits(w, len(jobs))
	}))
	t.Cleanup(srv.Close)
	var waited []time.Duration
	client, err := NewClient(ClientOptions{
		BaseURL: srv.URL,
		Wait: func(_ context.Context, d time.Duration) error {
			waited = append(waited, d)
			return nil
		},
	})
	require.NoError(t, err)
	isins := []string{"SE0000000003", "SE0000000001", "SE0000000002"}
	got, err := client.MapISINsMarkets(context.Background(), isins)
	require.NoError(t, err)
	require.Equal(t, []time.Duration{4 * time.Second}, waited)
	require.Equal(t, 2, calls)
	require.Len(t, got, 3)
	for i := range isins {
		require.Equal(t, isins[i], got[i].ISIN)
		require.NoError(t, got[i].Err)
	}
}

func TestMapISINsMarketsStopsAfterAnOutage(t *testing.T) {
	t.Parallel()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	pace := &paceCounter{}
	client, err := NewClient(ClientOptions{BaseURL: srv.URL, Pace: pace})
	require.NoError(t, err)
	got, err := client.MapISINsMarkets(context.Background(), seqISINs(15))
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, pace.n)
	require.Len(t, got, 15)
	for _, item := range got {
		require.ErrorIs(t, item.Err, ErrUnreachable)
		require.Empty(t, item.Rows)
	}
}

func TestMapISINsMarketsPacesEachBatch(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jobs := decodeMarketJobs(t, r)
		if len(jobs) > jobsWithoutKey {
			t.Errorf("batch of %d is over the cap %d", len(jobs), jobsWithoutKey)
			return
		}
		writeMarketHits(w, len(jobs))
	}))
	t.Cleanup(srv.Close)
	pace := &paceCounter{}
	client, err := NewClient(ClientOptions{BaseURL: srv.URL, Pace: pace})
	require.NoError(t, err)
	_, err = client.MapISINsMarkets(context.Background(), seqISINs(15))
	require.NoError(t, err)
	require.Equal(t, 2, pace.n)
}

type paceCounter struct{ n int }

func (p *paceCounter) Wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.n++
	return nil
}

type marketJob struct {
	IDValue string `json:"idValue"`
}

func decodeMarketJobs(t *testing.T, r *http.Request) []marketJob {
	t.Helper()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	require.NoError(t, err)
	var jobs []marketJob
	require.NoError(t, json.Unmarshal(body, &jobs))
	require.NotEmpty(t, jobs)
	return jobs
}

func jobValues(jobs []marketJob) []string {
	out := make([]string, len(jobs))
	for i := range jobs {
		out[i] = jobs[i].IDValue
	}
	return out
}

func writeMarketHits(w http.ResponseWriter, n int) {
	out := make([]Result, n)
	for i := range out {
		out[i] = Result{Data: []Row{{ExchCode: "SS", Ticker: "ABB"}}}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func seqISINs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "SE" + strings.Repeat("0", 9-len(itoa(i))) + itoa(i) + "1"
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [8]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
