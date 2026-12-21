package securitymaster

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

func TestApplySchemaRefusesANameKeyedPin(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, err = pool.Exec(ctx, `
		CREATE TABLE instrument (
			id text PRIMARY KEY,
			isin text UNIQUE,
			name text
		);
		CREATE TABLE backtest_pin (
			backtest_name text NOT NULL,
			isin text NOT NULL,
			as_of date NOT NULL,
			listing_id bigint NOT NULL,
			PRIMARY KEY (backtest_name, isin, as_of)
		);
		INSERT INTO backtest_pin (backtest_name, isin, as_of, listing_id)
		VALUES ('demo', 'US0378331005', '2024-01-02', 1)`)
	require.NoError(t, err)

	err = applySchema(ctx, pool)
	require.EqualError(t, err, "backtest_pin is still keyed by backtest name and has no backtest_id; drop backtest_pin and start again")

	var name, isin string
	require.NoError(t, pool.QueryRow(ctx, `SELECT backtest_name, isin FROM backtest_pin`).Scan(&name, &isin))
	require.Equal(t, "demo", name)
	require.Equal(t, "US0378331005", isin)
}

func TestSchemaSeedsTheUSMarket(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, err = pool.Exec(ctx, `
		CREATE TABLE instrument (
			id text PRIMARY KEY,
			isin text UNIQUE,
			name text
		)`)
	require.NoError(t, err)
	err = applySchema(ctx, pool)
	require.NoError(t, err)

	var currency, calendar string
	require.NoError(t, pool.QueryRow(ctx, `SELECT currency, calendar FROM market WHERE code = 'US'`).Scan(&currency, &calendar))
	require.Equal(t, "USD", currency)
	require.Equal(t, "XNYS", calendar)

	rows, err := pool.Query(ctx, `SELECT exch_code, COALESCE(mic, '') FROM exch_code_mic ORDER BY exch_code`)
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var code, mic string
		require.NoError(t, rows.Scan(&code, &mic))
		got[code] = mic
	}
	require.NoError(t, rows.Err())
	require.Equal(t, map[string]string{
		"UA": "XASE",
		"UN": "XNYS",
		"UP": "ARCX",
		"UQ": "XNMS",
		"UR": "XNCM",
		"US": "",
		"UW": "XNGS",
	}, got)

	require.NoError(t, Down(ctx, pool))
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'market'`).Scan(&n))
	require.Zero(t, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'instrument' AND column_name = 'kind'`).Scan(&n))
	require.Zero(t, n)
}
