package finance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
)

func TestRecordedOpenFIGIPlacesASwedishListing(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	body, err := os.ReadFile("../backtest/internal/stream/dependency/testdata/openfigi_ss.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	place, err := (exchangePlacer{client: client}).Place(context.Background(), "SE0000108656")
	require.NoError(t, err)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, "XSTO", place.MIC)
	require.Equal(t, "SE", place.Country)
	got := usercopy.OffMarketHoldings("ewd", "the United States", "USD", []string{"ABB"})
	require.Equal(t, "Couldn't create backtest 'ewd': the fund holds ABB, which isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.", got)
}

func TestRecordedOpenFIGINoMatchIsUndeterminable(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("../backtest/internal/stream/dependency/testdata/openfigi_none.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	_, err = (exchangePlacer{client: client}).Place(context.Background(), "US9999999991")
	require.ErrorIs(t, err, securitymaster.ErrUnmatched)
	asOf := time.Date(2025, 12, 10, 0, 0, 0, 0, time.UTC)
	got := usercopy.HoldingsListUnusable("iShares MSCI Sweden", asOf, []usercopy.HoldingsFault{{
		Row: 1, Label: "ABB", Kind: usercopy.HoldingsUnknownExchange, Exchange: "Oslo Bors",
	}})
	require.Equal(t, "The iShares MSCI Sweden holdings list for 2025-12-10 can't be used: row 1 (ABB) is on an exchange foreverbull doesn't recognize (\"Oslo Bors\"). Choose dates that don't include 2025-12-10. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)
}
