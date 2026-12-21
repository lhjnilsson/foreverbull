package openfigi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/stretchr/testify/require"
)

func TestRetryAfterAboveTheCapReusesTheStoredOKRow(t *testing.T) {
	t.Parallel()
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "300")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	store := &Memory{}
	key := RequestKey(Job{IDType: "ID_ISIN", IDValue: "US0378331005", ExchCode: "US"})
	require.NoError(t, store.Insert(context.Background(), ResolverName, Observation{
		RequestKey: key,
		Status:     "ok",
		Response:   mustRead(t, "testdata/isin_aapl.json"),
		FetchedAt:  now.Add(-resolverobservation.ObservationRetention + time.Hour),
	}))
	// The stored file is a one-element array. identityFromObservation expects one result.
	store.rows[0].obs.Response = storedResult(t)
	resolver := NewResolver(client, store)
	resolver.now = func() time.Time { return now }
	for range 2 {
		id, err := resolver.ResolveISIN(context.Background(), "US0378331005")
		require.NoError(t, err)
		require.Equal(t, "BBG001S5N8V8", id.ShareClassFIGI)
	}
	require.Equal(t, 2, calls)
	for _, row := range store.rows {
		require.NotEqual(t, "error", row.obs.Status)
	}
}

func storedResult(t *testing.T) []byte {
	t.Helper()
	var list []json.RawMessage
	require.NoError(t, json.Unmarshal(mustRead(t, "testdata/isin_aapl.json"), &list))
	require.Len(t, list, 1)
	return list[0]
}
