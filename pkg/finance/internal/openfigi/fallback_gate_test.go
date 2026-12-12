package openfigi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/stretchr/testify/require"
)

// A stale stored name is not a disagreement with the name Yahoo just
// returned. The source was down, so the gate reports that it could not
// be reached.
func TestStaleFallbackNameMismatchIsUnreachable(t *testing.T) {
	t.Parallel()
	var down bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`[{"data":[{"figi":"BBG000000001","name":"RAYTHEON TECHNOLOGIES CORP","ticker":"RTX","exchCode":"US","compositeFIGI":"BBG000000001","shareClassFIGI":"BBG000000001","securityType":"Common Stock","securityType2":"Common Stock"}]}]`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	require.NoError(t, resolver.Gate(context.Background(), "RTX", "EQUITY", "RAYTHEON TECHNOLOGIES CORP"))
	now = now.Add(25 * time.Hour)
	down = true
	err = resolver.Gate(context.Background(), "RTX", "EQUITY", "RTX Corporation")
	require.ErrorIs(t, err, ErrUnreachable)
	require.NotErrorIs(t, err, marketdata.ErrNoIdentity)
}
