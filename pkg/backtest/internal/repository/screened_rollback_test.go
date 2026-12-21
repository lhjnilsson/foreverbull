package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
)

func TestScreenedTickerRollsBackWhenCreateFailsAfterIt(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	listed := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	var seen int
	createCtx := WithAfterCreate(ctx, func(ctx context.Context, tx pgx.Tx, _ string) error {
		err := securitymaster.RecordScreenedTickers(ctx, tx, []securitymaster.ScreenedTicker{{
			Symbol:         "AAPL",
			Name:           "Apple",
			ShareClassFIGI: "BBG001S5N8V8",
			CompositeFIGI:  "BBG000B9XRY4",
			ListedOn:       listed,
		}})
		if err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM instrument WHERE created_by = 'openfigi'`).Scan(&seen); err != nil {
			return err
		}
		return errors.New("forced failure after screening")
	})
	_, _, err = (&Backtest{Conn: pool}).Create(createCtx, &backtest.Backtest{
		Name: "screened", Benchmark: "AAPL", Provider: "yahoo",
	})
	require.ErrorContains(t, err, "forced failure after screening")
	require.Equal(t, 1, seen)

	var instruments, identifiers, listings, backtests int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM instrument`).Scan(&instruments))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM instrument_identifier`).Scan(&identifiers))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM listing`).Scan(&listings))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM backtest WHERE name = 'screened'`).Scan(&backtests))
	require.Zero(t, instruments)
	require.Zero(t, identifiers)
	require.Zero(t, listings)
	require.Zero(t, backtests)
}
