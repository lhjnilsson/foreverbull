package repository

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
)

const startupNotReady = "foreverbull is still finishing startup, so it can't run backtests or read their results yet. Wait a minute, then run the same command again. If you still see this after 5 minutes, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."

func TestRunIsRefusedWithANamedErrorWhileProviderSymbolsAreNotPointed(t *testing.T) {
	ctx := context.Background()
	pool := newStartupPool(t)
	listed := seedStartupBook(t, ctx, pool, "unpointed", "US0378331005", "AAPL")
	before := executionCount(t, ctx, pool)
	_, err := pool.Exec(ctx, `ALTER TABLE provider_symbol DROP COLUMN listing_id CASCADE`)
	require.NoError(t, err)

	var session string
	require.NoError(t, pool.QueryRow(ctx, `SELECT session FROM backtest_execution WHERE id = $1`, listed.execution).Scan(&session))
	_, err = (&Execution{Conn: pool}).Create(ctx, runExecution(session), nil)
	var notReady *NotReadyError
	require.ErrorAs(t, err, &notReady)
	require.Equal(t, startup.StepPointProviderSymbols, notReady.Step)
	require.EqualError(t, err, startupNotReady)
	require.NotContains(t, err.Error(), "listing_id")
	require.Equal(t, before, executionCount(t, ctx, pool))
}

func TestOldExecutionResultIsRefusedWhileBackfillPending(t *testing.T) {
	ctx := context.Background()
	pool := newStartupPool(t)
	t.Cleanup(startup.Reset)
	listed := seedStartupBook(t, ctx, pool, "pending-result", "US5949181045", "MSFT")
	startup.Reset()
	startup.Begin(startup.StepBackfillManifests)

	_, err := ResultManifest(ctx, pool, listed.execution)
	var notReady *NotReadyError
	require.ErrorAs(t, err, &notReady)
	require.Equal(t, startup.StepBackfillManifests, notReady.Step)
	require.EqualError(t, err, startupNotReady)
	require.NotContains(t, err.Error(), "listing_id")
	require.Equal(t, 0, manifestCount(t, ctx, pool, listed.execution))
}

func TestStoredResultIsNotReadyWhileListingIDIsMissing(t *testing.T) {
	ctx := context.Background()
	pool := newStartupPool(t)
	listed := seedStartupBook(t, ctx, pool, "missing-listing", "US0378331005", "AAPL")
	_, err := pool.Exec(ctx, `ALTER TABLE provider_symbol DROP COLUMN listing_id CASCADE`)
	require.NoError(t, err)

	_, err = ResultManifest(ctx, pool, listed.execution)
	var notReady *NotReadyError
	require.ErrorAs(t, err, &notReady)
	require.Equal(t, startup.StepPointProviderSymbols, notReady.Step)
	require.EqualError(t, err, startupNotReady)
	require.NotContains(t, err.Error(), "listing_id")
}

func TestNewRunBuildsItsOwnManifestWhileBackfillPending(t *testing.T) {
	ctx := context.Background()
	pool := newStartupPool(t)
	t.Cleanup(startup.Reset)
	listed := seedStartupBook(t, ctx, pool, "pending-run", "US0378331005", "AAPL")
	startup.Reset()
	startup.Begin(startup.StepBackfillManifests)

	var session string
	require.NoError(t, pool.QueryRow(ctx, `SELECT session FROM backtest_execution WHERE id = $1`, listed.execution).Scan(&session))
	created, err := (&Execution{Conn: pool}).Create(ctx, runExecution(session), nil)
	require.NoError(t, err)

	manifest, found, err := LoadManifest(ctx, pool, created.GetId())
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "run", manifest.Source)
	require.NotEmpty(t, manifest.Sids)
	require.Equal(t, 0, manifestCount(t, ctx, pool, listed.execution))

	_, err = ResultManifest(ctx, pool, created.GetId())
	require.NoError(t, err)
}

func runExecution(session string) *backtest.Execution {
	return &backtest.Execution{
		Session:   session,
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
	}
}

func executionCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM backtest_execution`).Scan(&n))
	return n
}
