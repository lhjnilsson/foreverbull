package openfigi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

// A per-job {"error"} is HTTP 200. Treating it as a miss makes create say
// the holding is no longer listed, or that OpenFIGI has no US listing.
func TestLinkOpenFIGIErrorIsTheRequestRejectedRefusal(t *testing.T) {
	t.Parallel()
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	const jobError = "Invalid idValue."
	dd := rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock")
	cases := []struct {
		name string
		key  string
		hold recordedHolding
	}{
		{
			name: "venue",
			key:  "ID_ISIN|US26614N1028|",
			hold: recordedHolding{
				symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
				yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
				us:       Result{Warning: "No identifier found."},
				venues:   Result{Error: jobError},
				ticker:   dd,
				unlisted: dd,
				unit:     100, close: 100,
			},
		},
		{
			name: "ticker",
			key:  "TICKER|DD|US",
			hold: recordedHolding{
				symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
				yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
				us:       Result{Warning: "No identifier found."},
				venues:   dd,
				ticker:   Result{Error: jobError},
				unlisted: Result{Warning: "No identifier found."},
				unit:     100, close: 100,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			screen := recordedScreen(t, tc.hold, listed)
			err := screenHolding(context.Background(), screen, "oef-2022", tc.hold.symbol, tc.hold.isin, tc.hold.company)
			require.EqualError(t, err, usercopy.IdentityRequestRejected("oef-2022", "DD"))
			require.NotContains(t, err.Error(), jobError)
			obs, ok, storeErr := screen.resolver.store.Newest(context.Background(), ResolverName, tc.key)
			require.NoError(t, storeErr)
			require.True(t, ok)
			require.Equal(t, "error", obs.Status)
			_, ok, storeErr = screen.resolver.store.Newest(context.Background(), ResolverName, "ID_ISIN|"+tc.hold.isin+"|US|unlisted")
			require.NoError(t, storeErr)
			require.False(t, ok)
			_, ok, storeErr = screen.resolver.store.Newest(context.Background(), nameLinkResolver, tc.hold.isin)
			require.NoError(t, storeErr)
			require.False(t, ok)
		})
	}
}

// A 502 on the link's venue or ticker lookup is an outage. Create says
// OpenFIGI didn't respond, and the unlisted check does not run.
func TestLinkOpenFIGIOutageIsTheUnreachableRefusal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		failKey string
	}{
		{name: "venue", failKey: "ID_ISIN|US26614N1028|"},
		{name: "ticker", failKey: "TICKER|DD|US"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			screen, seen := linkOutageScreen(t, tc.failKey)
			err := screenHolding(context.Background(), screen, "oef-2022", "DD", "US26614N1028", "DUPONT DE NEMOURS INC")
			require.EqualError(t, err, usercopy.IdentityUnreachable("oef-2022", "DD"))
			require.NotContains(t, seen(), "ID_ISIN|US26614N1028|US|unlisted")
			if tc.name == "venue" {
				require.NotContains(t, seen(), "TICKER|DD|US")
			}
		})
	}
}

func linkOutageScreen(t *testing.T, failKey string) (*Screen, func() []string) {
	t.Helper()
	dd := rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock")
	answers := map[string]Result{
		"ID_ISIN|US26614N1028|US":          {Warning: "No identifier found."},
		"ID_ISIN|US26614N1028|":            dd,
		"TICKER|DD|US":                     dd,
		"ID_ISIN|US26614N1028|US|unlisted": dd,
	}
	var mu sync.Mutex
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			IDType   string `json:"idType"`
			IDValue  string `json:"idValue"`
			ExchCode string `json:"exchCode"`
			Unlisted bool   `json:"includeUnlistedEquities"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 {
			t.Errorf("jobs: %s", body)
			return
		}
		key := jobs[0].IDType + "|" + jobs[0].IDValue + "|" + jobs[0].ExchCode
		if jobs[0].Unlisted {
			key += "|unlisted"
		}
		mu.Lock()
		keys = append(keys, key)
		mu.Unlock()
		if key == failKey {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		result, ok := answers[key]
		if !ok {
			t.Errorf("unexpected mapping %s", key)
			http.Error(w, "unknown job", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]Result{result})
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	screen := NewScreen(NewResolver(client, &Memory{}), &symbolCharts{
		listed: time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC),
		names:  map[string]string{"DD": "DuPont de Nemours, Inc."},
		types:  map[string]string{"DD": "EQUITY"},
		close:  100,
		unit:   100,
	})
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), keys...)
	}
	return screen, seen
}
