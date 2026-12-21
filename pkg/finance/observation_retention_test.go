package finance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
	"github.com/stretchr/testify/require"
)

func TestPostgresNoMatchPastRetentionDoesNotTrapARelistedHolding(t *testing.T) {
	// Wall clock, same clock the resolver uses. The row is an hour past the
	// window, so a later prune and the lookup agree it has expired.
	now := time.Now().UTC()
	db := resolverObservationDB(t)
	store := openfigi.PG{Conn: db}
	job := openfigi.Job{IDType: "ID_ISIN", IDValue: "US00507V1098", ExchCode: "US"}
	require.NoError(t, store.Insert(context.Background(), openfigi.ResolverName, openfigi.Observation{
		RequestKey: openfigi.RequestKey(job),
		Request:    []byte(`{"idType":"ID_ISIN","idValue":"US00507V1098","exchCode":"US"}`),
		Status:     "no_match",
		Response:   []byte(`{"warning":"No identifier found."}`),
		FetchedAt:  now.Add(-resolverobservation.ObservationRetention - time.Hour),
	}))
	// The row is still stored. The lookup must not treat it as a miss.
	raw, ok, err := store.NewestStatus(context.Background(), openfigi.ResolverName, openfigi.RequestKey(job), "no_match")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "no_match", raw.Status)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	resolver := openfigi.NewResolver(client, store)
	screen := openfigi.NewScreen(resolver, downChart{})
	err = screen.ScreenHoldings(context.Background(), "x", []usercopy.HoldingLine{{
		FileSymbol: "ATVI", ISIN: "US00507V1098", Company: "ACTIVISION BLIZZARD INC", Currency: "USD",
	}})
	require.EqualError(t, err, usercopy.IdentityUnreachable("x", "ATVI"))
	require.NotEqual(t, usercopy.NoLongerListed("x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC"), err.Error())

	deleted, err := resolverobservation.NewPruner(db).Prune(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)
	_, ok, err = store.NewestStatus(context.Background(), openfigi.ResolverName, openfigi.RequestKey(job), "no_match")
	require.NoError(t, err)
	require.False(t, ok)
}

type downChart struct{}

func (downChart) Chart(context.Context, string) (openfigi.ChartMeta, error) {
	return openfigi.ChartMeta{}, http.ErrServerClosed
}

func resolverObservationDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	db, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	for _, stmt := range []string{resolverobservation.Table, resolverobservation.Index, resolverobservation.FetchedAtIndex} {
		_, err = db.Exec(context.Background(), stmt)
		require.NoError(t, err)
	}
	return db
}
