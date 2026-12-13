package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStaleNoMatchBeatsAnOlderOKDuringAnOutage(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	store := &Memory{}
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	job := Job{IDType: "ID_ISIN", IDValue: "US0378331005", ExchCode: "US"}
	okBody, err := json.Marshal(Result{Data: []Row{{
		FIGI: "BBG000B9XRY4", Name: "APPLE INC", Ticker: "AAPL", ExchCode: "US",
		CompositeFIGI: "BBG000B9XRY4", ShareClassFIGI: "BBG001S5N8V8",
		SecurityType: "Common Stock", SecurityType2: "Common Stock", MarketSector: "Equity",
	}}})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: RequestKey(job), Status: "ok", Response: okBody, FetchedAt: now.AddDate(0, 0, -90),
	}))
	miss, err := json.Marshal(Result{Warning: "No identifier found."})
	require.NoError(t, err)
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: RequestKey(job), Status: "no_match", Response: miss, FetchedAt: now.Add(-48 * time.Hour),
	}))
	ticker, _, err := resolver.CurrentTicker(context.Background(), "US0378331005")
	require.ErrorIs(t, err, ErrNoMatch)
	require.NotEqual(t, "AAPL", ticker)
	require.False(t, errors.Is(err, ErrUnreachable))
}
