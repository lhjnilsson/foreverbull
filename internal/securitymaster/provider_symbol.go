package securitymaster

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/internal/stream"
)

const manifestSchema = `
CREATE TABLE IF NOT EXISTS execution_manifest (
	execution_id text PRIMARY KEY REFERENCES backtest_execution (id) ON DELETE CASCADE,
	recorded_at timestamptz NOT NULL,
	manifest_source text NOT NULL CHECK (manifest_source IN ('run', 'backfill'))
);

CREATE TABLE IF NOT EXISTS execution_manifest_sid (
	execution_id text NOT NULL REFERENCES execution_manifest (execution_id) ON DELETE CASCADE,
	sid integer NOT NULL CHECK (sid >= 0),
	instrument_id text NOT NULL REFERENCES instrument (id),
	listing_id bigint NOT NULL REFERENCES listing (id),
	PRIMARY KEY (execution_id, sid),
	UNIQUE (execution_id, instrument_id)
);

CREATE TABLE IF NOT EXISTS execution_manifest_window (
	execution_id text NOT NULL,
	sid integer NOT NULL,
	kind text NOT NULL CHECK (kind IN ('ticker', 'provider')),
	provider text NOT NULL DEFAULT '',
	symbol text NOT NULL,
	valid_from date NOT NULL,
	valid_to date,
	PRIMARY KEY (execution_id, sid, kind, provider, valid_from),
	FOREIGN KEY (execution_id, sid)
		REFERENCES execution_manifest_sid (execution_id, sid) ON DELETE CASCADE,
	CONSTRAINT execution_manifest_window_bounds CHECK (valid_to IS NULL OR valid_from < valid_to),
	CONSTRAINT execution_manifest_window_kind CHECK (
		(kind = 'ticker' AND provider = '')
		OR (kind = 'provider' AND provider <> '')
	)
);
`

// manifestBackfillTableName is the one-row record that the startup
// manifest backfill has finished. Result reads use this row, not the
// memory of the process that ran the step.
const manifestBackfillTableName = "manifest_backfill"

const manifestBackfillDDL = `
CREATE TABLE IF NOT EXISTS ` + manifestBackfillTableName + ` (
	id boolean PRIMARY KEY DEFAULT true CHECK (id),
	finished_at timestamptz NOT NULL
)`

// EnsureManifestSchema creates the per-execution manifest tables and the
// table that records manifest-backfill completion. backtest_execution,
// instrument, and listing must already exist. Calling it twice is safe.
// The completion table is created even when the three manifest tables
// already exist.
//
// A pool takes the startup schema lock, then creates the tables. A query
// that is not a pool creates them only when that session already holds
// the lock. A partial set of the three manifest tables is an error.
func EnsureManifestSchema(ctx context.Context, conn postgres.Query) error {
	if err := ensureManifestTables(ctx, conn); err != nil {
		return err
	}
	return ensureManifestBackfillTable(ctx, conn)
}

func ensureManifestTables(ctx context.Context, conn postgres.Query) error {
	ready, err := manifestSchemaReady(ctx, conn)
	if err != nil {
		return err
	}
	if ready {
		return nil
	}
	if pool, ok := conn.(*pgxpool.Pool); ok {
		return startup.Locked(ctx, pool, func(ctx context.Context, q postgres.Query) error {
			return createManifestSchema(ctx, q)
		})
	}
	held, err := stream.SessionHoldsSchemaLock(ctx, conn)
	if err != nil {
		return err
	}
	if !held {
		return errors.New("execution manifest: schema lock is not held")
	}
	return createManifestSchema(ctx, conn)
}

// ensureManifestBackfillTable creates the completion table. An existing
// database already has the three manifest tables, so this still runs
// after ensureManifestTables finds them ready.
func ensureManifestBackfillTable(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, manifestBackfillTableName)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	create := func(ctx context.Context, q postgres.Query) error {
		if _, err := q.Exec(ctx, manifestBackfillDDL); err != nil {
			return fmt.Errorf("manifest backfill: %w", err)
		}
		return nil
	}
	if pool, ok := conn.(*pgxpool.Pool); ok {
		return startup.Locked(ctx, pool, func(ctx context.Context, q postgres.Query) error {
			return create(ctx, q)
		})
	}
	held, err := stream.SessionHoldsSchemaLock(ctx, conn)
	if err != nil {
		return err
	}
	if !held {
		return errors.New("manifest backfill: schema lock is not held")
	}
	return create(ctx, conn)
}

// RecordManifestBackfill stores that the startup manifest backfill
// finished. Call it in the same transaction as the manifest rows, so a
// failure rolls those rows back with it. A second call keeps the first
// finish time.
func RecordManifestBackfill(ctx context.Context, conn postgres.Query) error {
	_, err := conn.Exec(ctx, `
		INSERT INTO `+manifestBackfillTableName+` (id, finished_at)
		VALUES (true, now())
		ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("manifest backfill: %w", err)
	}
	return nil
}

// ManifestBackfillFinished reads the stored completion of the startup
// manifest backfill. Finished is true only when that row is stored.
// A missing table has no row. A failed read is an error, and finished
// is false with it; the caller must return the error.
func ManifestBackfillFinished(ctx context.Context, conn postgres.Query) (bool, error) {
	exists, err := tableExists(ctx, conn, manifestBackfillTableName)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}
	var finished bool
	err = conn.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM `+manifestBackfillTableName+`)`).Scan(&finished)
	if err != nil {
		return false, fmt.Errorf("manifest backfill: %w", err)
	}
	return finished, nil
}

func createManifestSchema(ctx context.Context, conn postgres.Query) error {
	ready, err := manifestSchemaReady(ctx, conn)
	if err != nil {
		return err
	}
	if ready {
		return nil
	}
	executions, err := tableExists(ctx, conn, "backtest_execution")
	if err != nil {
		return err
	}
	if !executions {
		return fmt.Errorf("execution manifest: backtest_execution is missing")
	}
	if _, err := conn.Exec(ctx, manifestSchema); err != nil {
		return fmt.Errorf("execution manifest: %w", err)
	}
	ready, err = manifestSchemaReady(ctx, conn)
	if err != nil {
		return err
	}
	if !ready {
		return fmt.Errorf("execution manifest: tables were not created")
	}
	return nil
}

// manifestSchemaReady is true when all three manifest tables exist.
// Zero tables is not ready. One or two is an unexpected schema.
func manifestSchemaReady(ctx context.Context, conn postgres.Query) (bool, error) {
	var n int
	err := conn.QueryRow(ctx, `
		SELECT count(*)
		  FROM information_schema.tables
		 WHERE table_schema = current_schema()
		   AND table_type = 'BASE TABLE'
		   AND table_name IN (
			'execution_manifest',
			'execution_manifest_sid',
			'execution_manifest_window')`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("execution manifest: %w", err)
	}
	switch n {
	case 0:
		return false, nil
	case 3:
		return true, nil
	default:
		return false, fmt.Errorf("execution manifest: %d of 3 tables exist", n)
	}
}

// ProviderSymbolsPointed reports whether every provider_symbol row names a
// listing. A missing listing_id column is not pointed: the startup step
// has not added it. A null listing_id is not pointed either. The column
// existing is not the pointed state. A missing provider_symbol table is
// an error.
func ProviderSymbolsPointed(ctx context.Context, conn postgres.Query) (bool, error) {
	exists, err := tableExists(ctx, conn, "provider_symbol")
	if err != nil {
		return false, err
	}
	if !exists {
		return false, errors.New("provider_symbol is missing")
	}
	column, err := auth.ColumnExists(ctx, conn, "provider_symbol", "listing_id")
	if err != nil {
		return false, err
	}
	if !column {
		return false, nil
	}
	var unpointed bool
	err = conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM provider_symbol WHERE listing_id IS NULL)`).Scan(&unpointed)
	if err != nil {
		return false, fmt.Errorf("provider_symbol listing: %w", err)
	}
	return !unpointed, nil
}

// DropManifest removes the manifest tables. It does nothing when they
// were never created. Down calls it after protected rows are archived or
// were absent. Drop uses it to reset a test database.
func DropManifest(ctx context.Context, conn postgres.Query) error {
	for _, table := range []string{
		manifestBackfillTableName,
		"execution_manifest_window",
		"execution_manifest_sid",
		"execution_manifest",
	} {
		if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return fmt.Errorf("drop %s: %w", table, err)
		}
	}
	return nil
}

// PointProviderSymbols adds listing_id and the broker providers, then fills
// listing_id from the instrument's single US listing. A row that has no
// single US listing fails the call, and the fill is not kept.
//
// A pool runs the fill under the schema advisory lock, with lock_timeout
// and statement_timeout. Migrate calls pointProviderSymbols directly and
// still fails the migration when this work fails.
func PointProviderSymbols(ctx context.Context, conn postgres.Query) error {
	pool, ok := conn.(*pgxpool.Pool)
	if !ok {
		return pointProviderSymbols(ctx, conn)
	}
	return startup.Locked(ctx, pool, func(ctx context.Context, q postgres.Query) error {
		if err := Lock(ctx, q); err != nil {
			return err
		}
		return pointProviderSymbols(ctx, q)
	})
}

// StartPointProviderSymbols is the broker startup fill. Finance calls it
// after the schema migrations. A failure does not stop the broker.
func StartPointProviderSymbols(ctx context.Context, pool *pgxpool.Pool) {
	startup.Try(ctx, pool, startup.StepPointProviderSymbols, PointProviderSymbols)
}

func pointProviderSymbols(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "provider_symbol")
	if err != nil || !exists {
		return err
	}
	listings, err := tableExists(ctx, conn, "listing")
	if err != nil {
		return err
	}
	if !listings {
		return fmt.Errorf("provider_symbol: listing is missing")
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE provider_symbol ADD COLUMN IF NOT EXISTS listing_id bigint`); err != nil {
		return fmt.Errorf("provider_symbol listing: %w", err)
	}
	if err := providerListingFK(ctx, conn); err != nil {
		return err
	}
	if err := replaceProviderChecks(ctx, conn); err != nil {
		return err
	}
	if err := providerListingExclusion(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `
		UPDATE provider_symbol p
		   SET listing_id = picked.id
		  FROM (
			SELECT instrument_id, min(id) AS id
			  FROM listing
			 WHERE market = 'US' AND currency = 'USD'
			 GROUP BY instrument_id
			HAVING count(*) = 1
		  ) picked
		 WHERE p.listing_id IS NULL
		   AND p.instrument_id = picked.instrument_id`); err != nil {
		return fmt.Errorf("provider_symbol listing: %w", err)
	}
	missing, err := textList(ctx, conn, `
		SELECT DISTINCT instrument_id FROM provider_symbol
		 WHERE listing_id IS NULL
		 ORDER BY instrument_id`)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("provider_symbol: no single US listing for %s", strings.Join(missing, ", "))
	}
	return nil
}

func providerListingFK(ctx context.Context, conn postgres.Query) error {
	exists, err := constraintExists(ctx, conn, "provider_symbol", "provider_symbol_listing_fkey")
	if err != nil || exists {
		return err
	}
	_, err = conn.Exec(ctx, `
		ALTER TABLE provider_symbol
		  ADD CONSTRAINT provider_symbol_listing_fkey
		  FOREIGN KEY (listing_id) REFERENCES listing (id)`)
	if err != nil {
		return fmt.Errorf("provider_symbol listing: %w", err)
	}
	return nil
}

func replaceProviderChecks(ctx context.Context, conn postgres.Query) error {
	statements := []string{
		`ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_provider_check`,
		`ALTER TABLE provider_symbol ADD CONSTRAINT provider_symbol_provider_check
		  CHECK (provider IN ('yahoo', 'stooq', 'alpaca', 'saxo', 'ibkr', 'ig', 'openfigi'))`,
		`ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_evidence_check`,
		`ALTER TABLE provider_symbol ADD CONSTRAINT provider_symbol_evidence_check
		  CHECK (evidence IN ('download', 'snapshot', 'migration', 'manual', 'broker'))`,
	}
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("provider_symbol checks: %w", err)
		}
	}
	return nil
}

func providerListingExclusion(ctx context.Context, conn postgres.Query) error {
	exists, err := constraintExists(ctx, conn, "provider_symbol", "provider_symbol_listing_no_overlap")
	if err != nil || exists {
		return err
	}
	_, err = conn.Exec(ctx, `
		ALTER TABLE provider_symbol
		  ADD CONSTRAINT provider_symbol_listing_no_overlap
		  EXCLUDE USING gist (
			listing_id WITH =,
			provider WITH =,
			daterange(from_date, to_date, '[)') WITH &&
		  ) WHERE (listing_id IS NOT NULL)`)
	if err != nil {
		return fmt.Errorf("provider_symbol listing overlap: %w", err)
	}
	return nil
}

func dropListingPointer(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "provider_symbol")
	if err != nil || !exists {
		return err
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE provider_symbol DROP COLUMN IF EXISTS listing_id CASCADE`); err != nil {
		return fmt.Errorf("provider_symbol listing: %w", err)
	}
	return nil
}

// dropBlockingProviderSymbols removes rows the previous provider_symbol
// checks cannot hold. Down then restores those checks. Manual and broker
// rows are archived by the Down guard before this runs. One that is still
// here stops Down. Rows whose provider is yahoo, stooq, or alpaca and
// whose evidence is download, snapshot, or migration stay.
func dropBlockingProviderSymbols(ctx context.Context, conn postgres.Query) error {
	n, err := countManualBrokerSymbols(ctx, conn)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("provider_symbol: %d manual or broker rows are still present", n)
	}
	exists, err := tableExists(ctx, conn, "provider_symbol")
	if err != nil || !exists {
		return err
	}
	if _, err = conn.Exec(ctx, `
		DELETE FROM provider_symbol
		 WHERE provider NOT IN ('yahoo', 'stooq', 'alpaca')
		    OR evidence NOT IN ('download', 'snapshot', 'migration')`); err != nil {
		return fmt.Errorf("provider_symbol: %w", err)
	}
	return nil
}

// RestoreProviderSymbols drops the listing pointer and the providers added
// with it. A row that uses one of those providers, or evidence manual or
// broker, is named and nothing is changed.
func RestoreProviderSymbols(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "provider_symbol")
	if err != nil || !exists {
		return err
	}
	blocked, err := textList(ctx, conn, `
		SELECT DISTINCT provider || ' ' || evidence
		  FROM provider_symbol
		 WHERE provider NOT IN ('yahoo', 'stooq', 'alpaca')
		    OR evidence NOT IN ('download', 'snapshot', 'migration')
		 ORDER BY 1`)
	if err != nil {
		return err
	}
	if len(blocked) > 0 {
		return fmt.Errorf("provider_symbol: cannot restore the previous checks with %s", strings.Join(blocked, ", "))
	}
	statements := []string{
		`ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_listing_no_overlap`,
		`ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_listing_fkey`,
		`ALTER TABLE provider_symbol DROP COLUMN IF EXISTS listing_id`,
		`ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_provider_check`,
		`ALTER TABLE provider_symbol ADD CONSTRAINT provider_symbol_provider_check
		  CHECK (provider IN ('yahoo', 'stooq', 'alpaca'))`,
		`ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_evidence_check`,
		`ALTER TABLE provider_symbol ADD CONSTRAINT provider_symbol_evidence_check
		  CHECK (evidence IN ('download', 'snapshot', 'migration'))`,
	}
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("provider_symbol restore: %w", err)
		}
	}
	return nil
}
