package marketdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChartIdentityReadsTypeNameAndListingDate(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("../../openfigi/testdata/yahoo/fb.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("crumb") != "" {
			t.Errorf("chart request sent a crumb")
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	client := &YahooClient{chartURL: srv.URL + "/", httpClient: srv.Client()}
	kind, name, listed, err := client.ChartIdentity(context.Background(), "FB")
	require.NoError(t, err)
	require.Equal(t, "ETF", kind)
	require.Equal(t, "ProShares S&P 500 Dynamic Daily Buffer ETF", name)
	require.Equal(t, time.Date(2025, 6, 26, 0, 0, 0, 0, time.UTC), listed.UTC().Truncate(24*time.Hour))
}

func TestChartIdentityAsksYahooForBFDashB(t *testing.T) {
	t.Parallel()
	var path string
	body := []byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"BF-B","firstTradeDate":1234567890,"instrumentType":"EQUITY","longName":"Brown-Forman Corporation"}}],"error":null}}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	client := &YahooClient{chartURL: srv.URL + "/", httpClient: srv.Client()}
	_, _, _, err := client.ChartIdentity(context.Background(), "BF.B")
	require.NoError(t, err)
	require.Contains(t, path, "BF-B")
	require.NotContains(t, path, "BF.B")
}

func TestChartIdentityNamesAMissingLongName(t *testing.T) {
	t.Parallel()
	body := []byte(`{"chart":{"result":[{"meta":{"instrumentType":"EQUITY","firstTradeDate":345479400}}],"error":null}}`)
	_, _, _, err := ChartIdentityFromChart("AAPL", body)
	var missing *ChartFieldError
	require.ErrorAs(t, err, &missing)
	require.Equal(t, "longName", missing.Field)

	body = []byte(`{"chart":{"result":[{"meta":{"instrumentType":"EQUITY","longName":"Apple Inc."}}],"error":null}}`)
	_, _, _, err = ChartIdentityFromChart("AAPL", body)
	require.ErrorAs(t, err, &missing)
	require.Equal(t, "firstTradeDate", missing.Field)
}
