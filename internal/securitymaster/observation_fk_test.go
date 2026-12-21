package securitymaster

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

func TestPruneClearsTheIdentifierObservationInsteadOfFailing(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, isin, name) VALUES ('US0378331005', 'US0378331005', 'Apple');
		INSERT INTO asset_symbol (isin, symbol, from_date) VALUES ('US0378331005', 'AAPL', '2020-01-02');
		CREATE TABLE instrument_identifier (
			instrument_id text NOT NULL REFERENCES instrument (id),
			listing_id bigint,
			scheme text NOT NULL CHECK (scheme IN (
				'figi_share_class', 'figi_composite', 'figi', 'isin', 'sedol',
				'occ', 'dti', 'ticker', 'vendor')),
			namespace text NOT NULL DEFAULT '',
			value text NOT NULL,
			valid_from date NOT NULL,
			valid_to date,
			source text NOT NULL,
			observation_id bigint REFERENCES resolver_observation (id),
			recorded_at timestamptz NOT NULL,
			superseded_at timestamptz,
			CONSTRAINT instrument_identifier_window CHECK (valid_to IS NULL OR valid_from < valid_to)
		)`)
	require.NoError(t, err)
	var obsID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO resolver_observation (resolver, request_key, request, status, response, fetched_at)
		VALUES ('openfigi:v3/mapping', 'ID_ISIN|US0378331005|US', '{}'::jsonb, 'ok', '{}'::jsonb, '2020-01-02 00:00:00+00')
		RETURNING id`).Scan(&obsID))
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, observation_id, recorded_at)
		VALUES ('US0378331005', 'figi_share_class', '', 'BBG001S5N8V8', '2020-01-02', 'openfigi', $1, now())`, obsID)
	require.NoError(t, err)
	require.Equal(t, "a", fkAction(t, ctx, pool), "the stored foreign key is still NO ACTION")

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, "n", fkAction(t, ctx, pool))
	require.True(t, indexExists(t, ctx, pool, "resolver_observation_fetched_at_idx"))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, "n", fkAction(t, ctx, pool))

	deleted, err := resolverobservation.NewPruner(pool).Prune(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)

	var observations int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM resolver_observation WHERE id = $1`, obsID).Scan(&observations))
	require.Zero(t, observations)
	var identifiers int
	var observationID *int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*), max(observation_id)
		  FROM instrument_identifier
		 WHERE scheme = 'figi_share_class' AND value = 'BBG001S5N8V8'`).Scan(&identifiers, &observationID))
	require.Equal(t, 1, identifiers)
	require.Nil(t, observationID)
}

func fkAction(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	action, err := fkDeleteAction(ctx, pool, "instrument_identifier", "instrument_identifier_observation_id_fkey")
	require.NoError(t, err)
	return action
}

func indexExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_indexes
			 WHERE schemaname = current_schema() AND indexname = $1
		)`, name).Scan(&exists))
	return exists
}
