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
