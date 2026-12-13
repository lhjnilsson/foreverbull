package securitymaster

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

func TestDownRefusesAnOpaqueIDAndChangesNothing(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO instrument (id, isin, name) VALUES ('ins_test', 'US5949181045', 'Microsoft')`)
	require.NoError(t, err)
	err = Down(ctx, pool)
	require.EqualError(t, err, "down refused: 1 instrument ids start with ins_ and 0 provider_symbol rows reference one")
	var markets int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM market`).Scan(&markets))
	require.Equal(t, 1, markets)
}

func resetSecurityDB(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	require.NoError(t, Drop(ctx, pool))
	_, err := pool.Exec(ctx, `DROP TABLE IF EXISTS universe_member, backtest_period_asset, backtest_period, backtest, asset_symbol, instrument, provider_symbol CASCADE`)
	require.NoError(t, err)
}

func TestMigrateNamesOrphanAssetSymbols(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	_, err = pool.Exec(ctx, `
		CREATE TABLE instrument (id text PRIMARY KEY, isin text UNIQUE, name text);
		CREATE TABLE asset_symbol (
			isin text NOT NULL,
			symbol text NOT NULL,
			from_date date NOT NULL,
			to_date date,
			PRIMARY KEY (isin, from_date)
		);
		INSERT INTO asset_symbol (isin, symbol, from_date) VALUES ('US0378331005', 'AAPL', '2020-01-02')`)
	require.NoError(t, err)
	_, err = Migrate(ctx, pool)
	require.EqualError(t, err, "asset_symbol rows have no instrument: US0378331005")
	var markets int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM market`).Scan(&markets)
	require.Error(t, err)
}
