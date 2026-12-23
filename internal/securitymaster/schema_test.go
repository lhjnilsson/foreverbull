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

func TestTickerCheckAppliesTwiceAndRefusesALongTicker(t *testing.T) {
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
	require.NoError(t, applySchema(ctx, pool))
	require.NoError(t, applySchema(ctx, pool))

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_long', 'Long', 'equity', now(), 'test')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_long', 'ticker', 'US', 'ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567', CURRENT_DATE, 'test', now())`)
	require.ErrorContains(t, err, "instrument_identifier_ticker_check")
}

func TestMigrateKeepsALegacyBadTickerAndRefusesANewOne(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `ALTER TABLE instrument_identifier DROP CONSTRAINT instrument_identifier_ticker_check`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_bad', 'Bad', 'equity', now(), 'test'),
		       ('ins_new', 'New', 'equity', now(), 'test')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_bad', 'ticker', 'US', '.', CURRENT_DATE, 'legacy', now())`)
	require.NoError(t, err)

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	var kept string
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE instrument_id = 'ins_bad' AND scheme = 'ticker'`).Scan(&kept))
	require.Equal(t, ".", kept)

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_new', 'ticker', 'US', '..', CURRENT_DATE, 'test', now())`)
	require.ErrorContains(t, err, "instrument_identifier_ticker_check")

	_, err = pool.Exec(ctx, `
		UPDATE instrument_identifier SET value = '---'
		 WHERE instrument_id = 'ins_bad' AND scheme = 'ticker'`)
	require.ErrorContains(t, err, "instrument_identifier_ticker_check")
}
