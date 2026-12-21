package resolverobservation

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/stretchr/testify/require"
)

func TestPruneRequiresAStore(t *testing.T) {
	t.Parallel()
	_, err := NewPruner(nil).Prune(context.Background())
	require.EqualError(t, err, "resolver_observation: store is not configured")
}

func TestPruneIntervalMatchesTheHourlySweep(t *testing.T) {
	require.Equal(t, time.Hour, pruneInterval)
	require.Equal(t, 100_000, pruneBatch*pruneBatches)
}

func TestPruneDeletesObservationsPastRetention(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	db := observationDB(t)
	pruner := NewPruner(db)
	pruner.now = func() time.Time { return now }
	pruner.batch = 2
	cutoff := now.Add(-ObservationRetention)
	insertObservation(t, db, "openfigi:v3/mapping", "old-a", "no_match", cutoff.Add(-time.Hour))
	insertObservation(t, db, "openfigi:v3/mapping", "old-b", "ok", cutoff)
	insertObservation(t, db, "yahoo:chart", "kept", "ok", cutoff.Add(time.Second))
	insertObservation(t, db, "openfigi:v3/mapping", "kept-too", "ambiguous", now.Add(-time.Hour))

	deleted, err := pruner.Prune(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted)
	require.Equal(t, []string{"kept", "kept-too"}, observationKeys(t, db))
}

func TestPruneDeletesAtMostItsBatchesPerRun(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	db := observationDB(t)
	pruner := NewPruner(db)
	pruner.now = func() time.Time { return now }
	pruner.batch = 2
	pruner.batches = 2
	expired := now.Add(-ObservationRetention - time.Hour)
	for i := range 7 {
		insertObservation(t, db, "openfigi:v3/mapping", fmt.Sprintf("old-%d", i), "error", expired)
	}

	deleted, err := pruner.Prune(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(4), deleted)
	require.Len(t, observationKeys(t, db), 3)

	deleted, err = pruner.Prune(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(3), deleted)
	require.Empty(t, observationKeys(t, db))
}

func TestPruneRunKeepsPruningEveryInterval(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	db := observationDB(t)
	pruner := NewPruner(db)
	pruner.now = func() time.Time { return now }
	pruner.interval = 50 * time.Millisecond
	insertObservation(t, db, "openfigi:v3/mapping", "first", "no_match", now.Add(-ObservationRetention-time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pruner.Run(ctx) }()

	require.Eventually(t, func() bool { return len(observationKeys(t, db)) == 0 },
		5*time.Second, 20*time.Millisecond, "the first prune runs at once")
	insertObservation(t, db, "openfigi:v3/mapping", "later", "no_match", now.Add(-ObservationRetention-time.Hour))
	require.Eventually(t, func() bool { return len(observationKeys(t, db)) == 0 },
		5*time.Second, 20*time.Millisecond, "the next prune runs after the interval")

	cancel()
	require.NoError(t, <-done, "stopping is not a failure")
}

func TestPruneRunKeepsGoingAfterALaterFailure(t *testing.T) {
	var calls int
	store := &scriptExec{failCall: 2}
	pruner := NewPruner(store)
	pruner.interval = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pruner.Run(ctx) }()

	require.Eventually(t, func() bool {
		calls = store.calls()
		return calls >= 3
	}, 5*time.Second, 10*time.Millisecond, "the prune after the failure must run")
	cancel()
	require.NoError(t, <-done)
	require.GreaterOrEqual(t, store.calls(), 3)
}

func TestPruneRunReturnsTheFailure(t *testing.T) {
	db := observationDB(t)
	pruner := NewPruner(db)
	_, err := db.Exec(context.Background(), `DROP TABLE resolver_observation`)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- pruner.Run(context.Background()) }()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "resolver_observation")
	case <-time.After(10 * time.Second):
		t.Fatal("a failed prune must end Run with its error")
	}
}

// scriptExec counts delete statements. failCall is the one that errors.
// The first prune is one statement. A later failure is the next one.
type scriptExec struct {
	mu       sync.Mutex
	failCall int
	n        int
}

func (s *scriptExec) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func (s *scriptExec) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	if s.n == s.failCall {
		return pgconn.CommandTag{}, errors.New("db is down")
	}
	return pgconn.NewCommandTag("DELETE 0"), nil
}

func (s *scriptExec) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("not a delete")
}

func (s *scriptExec) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return nil
}

func observationDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	db, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	for _, stmt := range []string{Table, Index, FetchedAtIndex} {
		_, err = db.Exec(context.Background(), stmt)
		require.NoError(t, err)
	}
	return db
}

func insertObservation(t *testing.T, db *pgxpool.Pool, resolver, key, status string, at time.Time) {
	t.Helper()
	_, err := db.Exec(context.Background(), `
		INSERT INTO resolver_observation (resolver, request_key, request, status, response, fetched_at)
		VALUES ($1, $2, '{}'::jsonb, $3, '{"warning":"No identifier found."}'::jsonb, $4)`,
		resolver, key, status, at)
	require.NoError(t, err)
}

func observationKeys(t *testing.T, db *pgxpool.Pool) []string {
	t.Helper()
	rows, err := db.Query(context.Background(), `
		SELECT request_key FROM resolver_observation ORDER BY request_key`)
	require.NoError(t, err)
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		require.NoError(t, rows.Scan(&key))
		keys = append(keys, key)
	}
	require.NoError(t, rows.Err())
	return keys
}
