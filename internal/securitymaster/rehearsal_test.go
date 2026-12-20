package securitymaster

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

// TestRehearsalMigratesAPopulatedDatabase checks Migrate against a database
// shaped like main: two funds, overlapping aliases, a delisted symbol, and
// no orphan asset_symbol rows.
func TestRehearsalMigratesAPopulatedDatabase(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	require.NoError(t, execScript(ctx, pool, legacyRows))
	require.NoError(t, execScript(ctx, pool, `
		INSERT INTO instrument (id, isin, name) VALUES
			('US5949181045', 'US5949181045', 'Microsoft'),
			('US0231351067', 'US0231351067', 'Amazon');
		INSERT INTO asset_symbol (isin, symbol, from_date, to_date) VALUES
			('US5949181045', 'MSFT', '2018-01-02', '2021-06-01'),
			('US5949181045', 'MSFT', '2021-06-01', NULL),
			('US0231351067', 'AMZN', '2018-01-02', '2020-06-01');
		INSERT INTO backtest (name, benchmark) VALUES ('second', 'MSFT');
		INSERT INTO backtest_period (backtest_name, start_date, end_date) VALUES
			('second', '2021-01-04', '2021-06-30');
		INSERT INTO backtest_period_asset (backtest_name, start_date, end_date, symbol) VALUES
			('second', '2021-01-04', '2021-06-30', 'MSFT'),
			('second', '2021-01-04', '2021-06-30', 'GONE');
		INSERT INTO universe_member (backtest_name, isin, from_date, to_date) VALUES
			('second', 'US5949181045', '2021-01-04', NULL)`))

	before := dumpLegacy(t, ctx, pool)
	countsBefore := mapCount(t, ctx, pool, "instrument", "asset_symbol", "universe_member")

	var locks []string
	ctx = WithSecurityLockHook(ctx, func(ctx context.Context, q postgres.Query) {
		var timeout string
		if err := q.QueryRow(ctx, `SHOW lock_timeout`).Scan(&timeout); err == nil {
			locks = append(locks, "lock_timeout="+timeout)
		}
		rows, err := q.Query(ctx, `SELECT mode FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory'`)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var mode string
			if err := rows.Scan(&mode); err == nil {
				locks = append(locks, "advisory="+mode)
			}
		}
	})

	start := time.Now()
	report, err := Migrate(ctx, pool)
	elapsed := time.Since(start)
	require.NoError(t, err)

	require.Equal(t, countsBefore, mapCount(t, ctx, pool, "instrument", "asset_symbol", "universe_member"))
	require.Equal(t, before, dumpLegacy(t, ctx, pool))

	var instruments, identified int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM instrument`).Scan(&instruments))
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument i
		 WHERE (SELECT count(*) FROM instrument_identifier d
		         WHERE d.instrument_id = i.id AND d.scheme = 'isin'
		           AND d.namespace = '' AND d.superseded_at IS NULL) = 1`).Scan(&identified))
	require.Equal(t, instruments, identified)

	var nullSymbols, nullMembers, nullListings, nullPeriods int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM asset_symbol WHERE instrument_id IS NULL`).Scan(&nullSymbols))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM universe_member WHERE instrument_id IS NULL`).Scan(&nullMembers))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM listing WHERE instrument_id IS NULL`).Scan(&nullListings))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM backtest_period_asset WHERE instrument_id IS NULL`).Scan(&nullPeriods))
	require.Zero(t, nullSymbols)
	require.Zero(t, nullMembers)
	require.Zero(t, nullListings)
	require.Equal(t, len(report.NullPeriodSymbols), nullPeriods)

	hash1 := rehearsalHash(t, ctx, pool)
	again, err := Migrate(ctx, pool)
	require.NoError(t, err)
	require.Contains(t, report.Text(), "elapsed: ")
	require.Contains(t, again.Text(), "elapsed: ")
	require.Equal(t, withoutElapsed(report.Text()), withoutElapsed(again.Text()))
	require.Equal(t, hash1, rehearsalHash(t, ctx, pool))

	require.NoError(t, Down(ctx, pool))
	require.Equal(t, before, dumpLegacy(t, ctx, pool))
	var markets int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'market'`).Scan(&markets))
	require.Zero(t, markets)

	restored, err := Migrate(ctx, pool)
	require.NoError(t, err)
	require.Contains(t, restored.Text(), "elapsed: ")
	require.Equal(t, withoutElapsed(report.Text()), withoutElapsed(restored.Text()))
	require.Equal(t, hash1, rehearsalHash(t, ctx, pool))

	t.Logf("rehearsal elapsed: %s", elapsed.Round(time.Millisecond))
	t.Logf("rehearsal locks: %s", strings.Join(locks, "; "))
	t.Logf("rehearsal report:\n%s", report.Text())
}

func mapCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tables ...string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range tables {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		out[table] = n
	}
	return out
}

func rehearsalHash(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	body := dumpIdentifiers(t, ctx, pool) + dumpLegacy(t, ctx, pool) + dumpListings(t, ctx, pool) + dumpPins(t, ctx, pool)
	sum := sha256.Sum256([]byte(body))
	return fmt.Sprintf("%x", sum[:])
}

func dumpListings(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	return mustText(t, ctx, pool, `
		SELECT id::text || '|' || instrument_id || '|' || market || '|' || COALESCE(mic, '') || '|' || currency
		       || '|' || COALESCE(price_unit, '') || '|' || valid_from::text || '|' || COALESCE(valid_to::text, '')
		  FROM listing
		 ORDER BY id`)
}

func dumpPins(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	return mustText(t, ctx, pool, `
		SELECT backtest_id || '|' || backtest_name || '|' || instrument_id || '|' || isin || '|' || as_of::text || '|' || listing_id::text
		  FROM backtest_pin
		 ORDER BY backtest_id, instrument_id, as_of`)
}

// withoutP2DownArchive drops the backup tables Down leaves behind, so a
// schema round trip can still compare the restored tables.
func withoutP2DownArchive(snapshot string) string {
	var kept []string
	for _, line := range strings.Split(snapshot, "\n") {
		name, _, _ := strings.Cut(line, "|")
		if strings.HasPrefix(name, "p2_down_") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func schemaSnapshot(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	return strings.Join([]string{
		mustText(t, ctx, pool, `
			SELECT table_name || '|' || column_name || '|' || data_type || '|' || udt_name || '|' || is_nullable || '|' || COALESCE(column_default, '')
			  FROM information_schema.columns
			 WHERE table_schema = 'public'
			 ORDER BY table_name, ordinal_position, column_name`),
		mustText(t, ctx, pool, `
			SELECT table_name || '|' || constraint_name || '|' || constraint_type
			  FROM information_schema.table_constraints
			 WHERE table_schema = 'public'
			 ORDER BY table_name, constraint_name, constraint_type`),
		mustText(t, ctx, pool, `
			SELECT tablename || '|' || indexname || '|' || indexdef
			  FROM pg_indexes
			 WHERE schemaname = 'public'
			 ORDER BY tablename, indexname`),
	}, "\n")
}

func rehearsalOrphans(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	queries := []string{
		`SELECT count(*) FROM asset_symbol a WHERE a.instrument_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM instrument i WHERE i.id = a.instrument_id)`,
		`SELECT count(*) FROM universe_member m WHERE m.instrument_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM instrument i WHERE i.id = m.instrument_id)`,
		`SELECT count(*) FROM listing l WHERE NOT EXISTS (SELECT 1 FROM instrument i WHERE i.id = l.instrument_id)`,
		`SELECT count(*) FROM instrument_identifier d WHERE NOT EXISTS (SELECT 1 FROM instrument i WHERE i.id = d.instrument_id)`,
		`SELECT count(*) FROM backtest_period_asset p WHERE p.instrument_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM instrument i WHERE i.id = p.instrument_id)`,
		`SELECT count(*) FROM backtest_pin p WHERE NOT EXISTS (SELECT 1 FROM instrument i WHERE i.id = p.instrument_id)`,
		`SELECT count(*) FROM backtest_pin p WHERE NOT EXISTS (SELECT 1 FROM listing l WHERE l.id = p.listing_id)`,
		`SELECT count(*) FROM backtest_pin p WHERE NOT EXISTS (SELECT 1 FROM backtest b WHERE b.name = p.backtest_name)`,
	}
	for _, query := range queries {
		var n int
		require.NoError(t, pool.QueryRow(ctx, query).Scan(&n), query)
		require.Zero(t, n, query)
	}
}

func TestRehearsalRoundTripWithManifestIsSchemaOnly(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	require.NoError(t, execScript(ctx, pool, legacyRows))
	require.NoError(t, execScript(ctx, pool, `
		CREATE TABLE provider_symbol (
			instrument_id text NOT NULL REFERENCES instrument (id),
			provider text NOT NULL,
			symbol text NOT NULL,
			from_date date NOT NULL,
			to_date date,
			evidence text NOT NULL,
			PRIMARY KEY (instrument_id, provider, from_date),
			CONSTRAINT provider_symbol_provider_check CHECK (provider IN ('yahoo', 'stooq', 'alpaca')),
			CONSTRAINT provider_symbol_evidence_check CHECK (evidence IN ('download', 'snapshot', 'migration'))
		);
		CREATE TABLE backtest_execution (
			id text PRIMARY KEY,
			provider text NOT NULL,
			start_date date NOT NULL
		);
		INSERT INTO provider_symbol (instrument_id, provider, symbol, from_date, evidence)
		VALUES ('US0378331005', 'yahoo', 'AAPL', '2020-01-02', 'download');
		INSERT INTO backtest_execution (id, provider, start_date) VALUES ('exec-1', 'yahoo', '2024-01-02');
	`))
	beforeSchema := schemaSnapshot(t, ctx, pool)
	beforeSymbols := mustText(t, ctx, pool, `SELECT provider || '|' || symbol || '|' || evidence FROM provider_symbol ORDER BY 1`)

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, EnsureManifestSchema(ctx, pool))
	var listing int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM listing WHERE instrument_id = 'US0378331005' ORDER BY id LIMIT 1`).Scan(&listing))
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest (execution_id, recorded_at, manifest_source)
		VALUES ('exec-1', '2024-01-02', 'run')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_sid (execution_id, sid, instrument_id, listing_id)
		VALUES ('exec-1', 0, 'US0378331005', $1)`, listing)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO provider_symbol (instrument_id, provider, symbol, from_date, evidence, listing_id)
		VALUES ('US0378331005', 'openfigi', 'AAPL', '2020-01-02', 'broker', $1)`, listing)
	require.NoError(t, err)

	// The run manifest and the broker provider_symbol row are protected.
	// Down archives them when the operator opts in, then restores the schema.
	t.Setenv(AllowP2DownEnv, "true")
	require.NoError(t, Down(ctx, pool))
	require.Equal(t, beforeSchema, withoutP2DownArchive(schemaSnapshot(t, ctx, pool)))
	require.Equal(t, beforeSymbols, mustText(t, ctx, pool, `SELECT provider || '|' || symbol || '|' || evidence FROM provider_symbol ORDER BY 1`))
	require.False(t, tableExistsTest(t, ctx, pool, "execution_manifest"))

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO instrument (id, isin, name) VALUES ('ins_opaque', 'US0000000099', 'Opaque')`)
	require.NoError(t, err)
	err = Down(ctx, pool)
	require.ErrorContains(t, err, "down refused")
	require.True(t, tableExistsTest(t, ctx, pool, "listing"))
}

func TestRehearsalRoundTripWithPinsIsSchemaOnly(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	require.NoError(t, execScript(ctx, pool, legacyRows))
	require.NoError(t, execScript(ctx, pool, `
		INSERT INTO backtest (name, benchmark) VALUES ('second', 'AAPL')`))

	beforeSchema := schemaSnapshot(t, ctx, pool)
	beforeLegacy := dumpLegacy(t, ctx, pool)
	beforeObservations := dumpObservations(t, ctx, pool)

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	first := rehearsalHash(t, ctx, pool)

	var apple, other string
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM instrument WHERE isin = 'US0378331005'`).Scan(&apple))
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM instrument WHERE isin = 'US0000000002'`).Scan(&other))
	var appleListing, otherListing int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM listing WHERE instrument_id = $1 ORDER BY id LIMIT 1`, apple).Scan(&appleListing))
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM listing WHERE instrument_id = $1 ORDER BY id LIMIT 1`, other).Scan(&otherListing))
	_, err = pool.Exec(ctx, `
		INSERT INTO backtest_pin (backtest_id, backtest_name, instrument_id, isin, as_of, listing_id)
		VALUES
			('demo', 'demo', $1, 'US0378331005', '2021-01-04', $3),
			('demo', 'demo', $1, 'US0378331005', '2021-06-30', $3),
			('second', 'second', $2, 'US0000000002', '2021-01-04', $4),
			('second', 'second', $2, 'US0000000002', '2021-06-30', $4)`,
		apple, other, appleListing, otherListing)
	require.NoError(t, err)
	rehearsalOrphans(t, ctx, pool)

	withPins := rehearsalHash(t, ctx, pool)
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, withPins, rehearsalHash(t, ctx, pool))

	require.NoError(t, Down(ctx, pool))
	require.Equal(t, beforeSchema, schemaSnapshot(t, ctx, pool))
	require.Equal(t, beforeLegacy, dumpLegacy(t, ctx, pool))
	require.Equal(t, beforeObservations, dumpObservations(t, ctx, pool))

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, first, rehearsalHash(t, ctx, pool))
	require.Equal(t, beforeObservations, dumpObservations(t, ctx, pool))
	rehearsalOrphans(t, ctx, pool)
}

func dumpObservations(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	return mustText(t, ctx, pool, `
		SELECT resolver || '|' || request_key || '|' || status || '|' || request::text || '|' || COALESCE(response::text, '') || '|' || (fetched_at AT TIME ZONE 'UTC')::text
		  FROM resolver_observation
		 ORDER BY resolver, request_key, fetched_at`)
}
