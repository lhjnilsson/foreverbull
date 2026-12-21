package openfigi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type staticPin struct {
	id Identity
}

func (s staticPin) ManualIdentity(context.Context, string) (Identity, bool, error) {
	return s.id, true, nil
}

func TestManualPinWinsOverOpenFIGI(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "openfigi should not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientOptions{BaseURL: server.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, &Memory{})
	resolver.UseManual(staticPin{id: Identity{
		ShareClassFIGI: "BBG001S90346",
		CompositeFIGI:  "BBG000B9XRY4",
		Ticker:         "BRK-B",
		Name:           "Berkshire",
	}})

	got, err := resolver.ResolveTicker(context.Background(), "BRK-B")
	require.NoError(t, err)
	require.Equal(t, "BBG001S90346", got.ShareClassFIGI)
	require.Equal(t, "BBG000B9XRY4", got.CompositeFIGI)
	require.Equal(t, "BRK-B", got.Ticker)
	require.Equal(t, 0, calls)
}

type listingPin struct {
	isin string
	id   Identity
}

func (listingPin) ManualIdentity(context.Context, string) (Identity, bool, error) {
	return Identity{}, false, nil
}

func (p listingPin) ManualForListing(_ context.Context, isin string) (Identity, bool, error) {
	if isin == p.isin {
		return p.id, true, nil
	}
	return Identity{}, false, nil
}

func TestManualPinAppliesToAnISINHolding(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "openfigi should not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientOptions{BaseURL: server.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, &Memory{})
	resolver.UseManual(listingPin{
		isin: "US0378331005",
		id: Identity{
			ShareClassFIGI: "BBG001S5N8V8",
			CompositeFIGI:  "BBG000B9XRY4",
			Ticker:         "AAPL",
			Name:           "Apple",
		},
	})

	got, err := resolver.ResolveISIN(context.Background(), "US0378331005")
	require.NoError(t, err)
	require.Equal(t, "BBG001S5N8V8", got.ShareClassFIGI)
	require.Equal(t, "AAPL", got.Ticker)
	require.Equal(t, 0, calls)

	_, err = resolver.ResolveISIN(context.Background(), "US5949181045")
	require.Error(t, err)
	require.Equal(t, 1, calls)
}
