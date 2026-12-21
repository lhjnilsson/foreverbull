package finance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
)

func TestPlaceManyUsesRecordedHitsAndStopsOnAMiss(t *testing.T) {
	t.Parallel()
	recorded, err := os.ReadFile("../backtest/internal/stream/dependency/testdata/openfigi_ss.json")
	require.NoError(t, err)
	var hits []openfigi.Result
	require.NoError(t, json.Unmarshal(recorded, &hits))
	require.Len(t, hits, 1)
	none, err := os.ReadFile("../backtest/internal/stream/dependency/testdata/openfigi_none.json")
	require.NoError(t, err)
	var misses []openfigi.Result
	require.NoError(t, json.Unmarshal(none, &misses))
	require.Len(t, misses, 1)

	var calls int
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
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
		out := make([]openfigi.Result, len(jobs))
		for i, job := range jobs {
			order = append(order, job.IDValue)
			switch job.IDValue {
			case "SE0000000002":
				out[i] = misses[0]
			case "SE0000000003":
				out[i] = openfigi.Result{Error: strings.Repeat("x", 180) + "TAIL"}
			default:
				out[i] = hits[0]
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	isins := []string{"SE0000000009", "SE0000000002", "SE0000000003", "SE0000000004"}
	got, err := (exchangePlacer{client: client}).PlaceMany(context.Background(), isins)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, isins, order)
	require.Len(t, got, 4)
	require.Equal(t, "XSTO", got[0].Place.MIC)
	require.Equal(t, "SE", got[0].Place.Country)
	require.NoError(t, got[0].Err)
	require.ErrorIs(t, got[1].Err, securitymaster.ErrUnmatched)
	require.Error(t, got[2].Err)
	require.NotContains(t, got[2].Err.Error(), "TAIL")
	require.Contains(t, got[2].Err.Error(), "...")
	require.NoError(t, got[3].Err)
	require.Equal(t, "XSTO", got[3].Place.MIC)
}

func TestPlaceManyChunksAndStopsWhenABatchCannotBePlaced(t *testing.T) {
	t.Parallel()
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var jobs []struct {
			IDValue string `json:"idValue"`
		}
		if err := json.NewDecoder(r.Body).Decode(&jobs); err != nil {
			t.Errorf("jobs: %v", err)
			return
		}
		sizes = append(sizes, len(jobs))
		if len(sizes) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out := make([]openfigi.Result, len(jobs))
		for i := range out {
			out[i] = openfigi.Result{Data: []openfigi.Row{{ExchCode: "SS"}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	isins := make([]string, 15)
	for i := range isins {
		isins[i] = "SE0000000001"
	}
	got, err := (exchangePlacer{client: client}).PlaceMany(context.Background(), isins)
	require.NoError(t, err)
	require.Equal(t, []int{10}, sizes)
	require.Len(t, got, 10)
	for _, item := range got {
		require.ErrorIs(t, item.Err, securitymaster.ErrUnreachable)
	}
}

func TestPlaceManyWithAKeySendsOneBatchOfFifteen(t *testing.T) {
	t.Parallel()
	var sizes []int
	var sawKey bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey = r.Header.Get("X-OPENFIGI-APIKEY") == "k"
		var jobs []struct {
			IDValue string `json:"idValue"`
		}
		if err := json.NewDecoder(r.Body).Decode(&jobs); err != nil {
			t.Errorf("jobs: %v", err)
			return
		}
		sizes = append(sizes, len(jobs))
		out := make([]openfigi.Result, len(jobs))
		for i := range out {
			out[i] = openfigi.Result{Data: []openfigi.Row{{ExchCode: "LN"}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: srv.URL, APIKey: "k"})
	require.NoError(t, err)
	isins := make([]string, 15)
	for i := range isins {
		isins[i] = "GB000000000" + string(rune('0'+i%10))
	}
	// Those ISINs are not unique and not valid. The batch still returns
	// one place per input, in order. LN is London, which maps to GBP.
	got, err := (exchangePlacer{client: client}).PlaceMany(context.Background(), isins)
	require.NoError(t, err)
	require.True(t, sawKey)
	require.Equal(t, []int{15}, sizes)
	require.Len(t, got, 15)
	for _, item := range got {
		require.NoError(t, item.Err)
		require.Equal(t, "XLON", item.Place.MIC)
		require.Equal(t, "GBP", item.Place.Currency)
	}
}

func TestPlaceManyRetries429(t *testing.T) {
	t.Parallel()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode([]openfigi.Result{{Data: []openfigi.Row{{ExchCode: "GY"}}}})
	}))
	t.Cleanup(srv.Close)
	var waited []time.Duration
	client, err := openfigi.NewClient(openfigi.ClientOptions{
		BaseURL: srv.URL,
		Wait: func(_ context.Context, d time.Duration) error {
			waited = append(waited, d)
			return nil
		},
	})
	require.NoError(t, err)
	got, err := (exchangePlacer{client: client}).PlaceMany(context.Background(), []string{"DE0000000001"})
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	require.Equal(t, []time.Duration{2 * time.Second}, waited)
	require.Len(t, got, 1)
	require.NoError(t, got[0].Err)
	require.Equal(t, "XETR", got[0].Place.MIC)
}
