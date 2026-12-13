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
	require.Equal(t, report.Text(), again.Text())
	require.Equal(t, hash1, rehearsalHash(t, ctx, pool))

	require.NoError(t, Down(ctx, pool))
	require.Equal(t, before, dumpLegacy(t, ctx, pool))
	var markets int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'market'`).Scan(&markets))
	require.Zero(t, markets)

	restored, err := Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, report.Text(), restored.Text())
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
	sum := sha256.Sum256([]byte(dumpIdentifiers(t, ctx, pool) + dumpLegacy(t, ctx, pool)))
	return fmt.Sprintf("%x", sum[:])
}
