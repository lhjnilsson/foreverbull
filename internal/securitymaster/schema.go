package securitymaster

import (
	"context"
	"fmt"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
)

const marketTable = `
CREATE TABLE IF NOT EXISTS market (
	code text PRIMARY KEY,
	country text NOT NULL,
	currency text NOT NULL,
	calendar text NOT NULL,
	venue_order text[] NOT NULL,
	default_benchmark text
);
`

const exchCodeTable = `
CREATE TABLE IF NOT EXISTS exch_code_mic (
	exch_code text PRIMARY KEY,
	mic text,
	operating_mic text,
	composite text NOT NULL,
	market text NOT NULL REFERENCES market (code)
);
`

const listingTable = `
CREATE TABLE IF NOT EXISTS listing (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	instrument_id text NOT NULL REFERENCES instrument (id),
	market text NOT NULL REFERENCES market (code),
	mic text,
	currency text NOT NULL,
	price_unit text,
	valid_from date NOT NULL,
	valid_to date,
	CONSTRAINT listing_window CHECK (valid_to IS NULL OR valid_from < valid_to),
	CONSTRAINT listing_price_unit CHECK (
		price_unit IS NULL
		OR (
			currency IS NOT NULL
			AND (
				price_unit = currency
				OR (currency = 'GBP' AND price_unit = 'GBX')
			)
		)
	)
);
`

const pinTable = `
CREATE TABLE IF NOT EXISTS backtest_pin (
	backtest_id text NOT NULL,
	backtest_name text NOT NULL,
	instrument_id text NOT NULL REFERENCES instrument (id),
	isin text NOT NULL,
	as_of date NOT NULL,
	listing_id bigint NOT NULL REFERENCES listing (id),
	PRIMARY KEY (backtest_id, instrument_id, as_of)
);
`

const identifierTable = `
CREATE TABLE IF NOT EXISTS instrument_identifier (
	instrument_id text NOT NULL REFERENCES instrument (id),
	listing_id bigint REFERENCES listing (id),
	scheme text NOT NULL CHECK (scheme IN (
		'figi_share_class', 'figi_composite', 'figi', 'isin', 'sedol',
		'occ', 'dti', 'ticker', 'vendor')),
	namespace text NOT NULL DEFAULT '',
	value text NOT NULL,
	valid_from date NOT NULL,
	valid_to date,
	source text NOT NULL,
	observation_id bigint REFERENCES resolver_observation (id) ON DELETE SET NULL,
	recorded_at timestamptz NOT NULL,
	superseded_at timestamptz,
	CONSTRAINT instrument_identifier_window CHECK (valid_to IS NULL OR valid_from < valid_to),
	CONSTRAINT instrument_identifier_ticker_check CHECK (
		scheme <> 'ticker'
		OR (
			char_length(value) BETWEEN 1 AND 32
			AND value ~ '^[A-Za-z0-9.^=_-]+$'
			AND value ~ '[A-Za-z0-9]'
		)
	)
);
`

func applySchema(ctx context.Context, conn postgres.Query) error {
	if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS btree_gist`); err != nil {
		return fmt.Errorf("btree_gist: %w", err)
	}
	if _, err := conn.Exec(ctx, resolverobservation.Table); err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	if _, err := conn.Exec(ctx, resolverobservation.Index); err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	if _, err := conn.Exec(ctx, resolverobservation.FetchedAtIndex); err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	if _, err := conn.Exec(ctx, marketTable); err != nil {
		return fmt.Errorf("market: %w", err)
	}
	if err := seedUSMarket(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, exchCodeTable); err != nil {
		return fmt.Errorf("exch_code_mic: %w", err)
	}
	if err := seedUSExchanges(ctx, conn); err != nil {
		return err
	}
	if err := widenInstrument(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, listingTable); err != nil {
		return fmt.Errorf("listing: %w", err)
	}
	if err := ensurePinTable(ctx, conn); err != nil {
		return err
	}
	if err := pinBacktestForeignKey(ctx, conn); err != nil {
		return err
	}
	if err := listingExclusion(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, identifierTable); err != nil {
		return fmt.Errorf("instrument_identifier: %w", err)
	}
	// CREATE TABLE IF NOT EXISTS leaves a database that already had the
	// foreign key on NO ACTION. A prune of that row would then fail and
	// stop the broker. SET NULL clears the pointer and keeps the identifier.
	if err := observationIdentifierFK(ctx, conn); err != nil {
		return err
	}
	if err := identifierExclusions(ctx, conn); err != nil {
		return err
	}
	if err := identifierIndex(ctx, conn); err != nil {
		return err
	}
	if err := identifierTickerCheck(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS isin_map_status (
			isin text PRIMARY KEY,
			status text NOT NULL CHECK (status IN (
				'pending', 'ok', 'no_match', 'ambiguous', 'invalid', 'duplicate_figi', 'failed')),
			detail text NOT NULL DEFAULT '',
			recorded_at timestamptz NOT NULL
		)`); err != nil {
		return fmt.Errorf("isin_map_status: %w", err)
	}
	return defaultBenchmarkFK(ctx, conn)
}

func observationIdentifierFK(ctx context.Context, conn postgres.Query) error {
	const name = "instrument_identifier_observation_id_fkey"
	action, err := fkDeleteAction(ctx, conn, "instrument_identifier", name)
	if err != nil {
		return err
	}
	if action == "n" {
		return nil
	}
	if action != "" {
		if _, err = conn.Exec(ctx, `ALTER TABLE instrument_identifier DROP CONSTRAINT `+name); err != nil {
			return fmt.Errorf("instrument_identifier observation: %w", err)
		}
	}
	if _, err = conn.Exec(ctx, `
		ALTER TABLE instrument_identifier
		  ADD CONSTRAINT instrument_identifier_observation_id_fkey
		  FOREIGN KEY (observation_id) REFERENCES resolver_observation (id)
		  ON DELETE SET NULL`); err != nil {
		return fmt.Errorf("instrument_identifier observation: %w", err)
	}
	return nil
}

// fkDeleteAction is pg_constraint.confdeltype: n is ON DELETE SET NULL,
// a is NO ACTION. An empty string means the constraint is not there.
func fkDeleteAction(ctx context.Context, conn postgres.Query, table, name string) (string, error) {
	var action string
	err := conn.QueryRow(ctx, `
		SELECT COALESCE((
			SELECT c.confdeltype::text
			  FROM pg_constraint c
			  JOIN pg_class t ON t.oid = c.conrelid
			  JOIN pg_namespace n ON n.oid = t.relnamespace
			 WHERE n.nspname = current_schema()
			   AND t.relname = $1
			   AND c.conname = $2
		), '')`, table, name).Scan(&action)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", table, name, err)
	}
	return action, nil
}

func defaultBenchmarkFK(ctx context.Context, conn postgres.Query) error {
	exists, err := constraintExists(ctx, conn, "market", "market_default_benchmark_fkey")
	if err != nil || exists {
		return err
	}
	_, err = conn.Exec(ctx, `
		ALTER TABLE market ADD CONSTRAINT market_default_benchmark_fkey
		FOREIGN KEY (default_benchmark) REFERENCES instrument (id)`)
	if err != nil {
		return fmt.Errorf("market default benchmark: %w", err)
	}
	return nil
}

func seedUSMarket(ctx context.Context, conn postgres.Query) error {
	_, err := conn.Exec(ctx, `
		INSERT INTO market (code, country, currency, calendar, venue_order)
		VALUES ('US', 'US', 'USD', 'XNYS', $1)
		ON CONFLICT (code) DO NOTHING`, USVenueOrder())
	if err != nil {
		return fmt.Errorf("market US: %w", err)
	}
	return nil
}

func seedUSExchanges(ctx context.Context, conn postgres.Query) error {
	// Hand-entered from the OpenFIGI exchCode list and checked against ISO 10383.
	// US is the composite and has no MIC. Only the US market is seeded.
	_, err := conn.Exec(ctx, `
		INSERT INTO exch_code_mic (exch_code, mic, operating_mic, composite, market) VALUES
			('US', NULL, NULL, 'US', 'US'),
			('UA', 'XASE', 'XASE', 'US', 'US'),
			('UN', 'XNYS', 'XNYS', 'US', 'US'),
			('UP', 'ARCX', 'ARCX', 'US', 'US'),
			('UQ', 'XNMS', 'XNAS', 'US', 'US'),
			('UR', 'XNCM', 'XNAS', 'US', 'US'),
			('UW', 'XNGS', 'XNAS', 'US', 'US')
		ON CONFLICT (exch_code) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("exch_code_mic US: %w", err)
	}
	return nil
}

func widenInstrument(ctx context.Context, conn postgres.Query) error {
	statements := []string{
		`ALTER TABLE instrument ADD COLUMN IF NOT EXISTS kind text`,
		`ALTER TABLE instrument ADD COLUMN IF NOT EXISTS underlying_id text REFERENCES instrument (id)`,
		`ALTER TABLE instrument ADD COLUMN IF NOT EXISTS terms jsonb`,
		`ALTER TABLE instrument ADD COLUMN IF NOT EXISTS created_at timestamptz`,
		`ALTER TABLE instrument ADD COLUMN IF NOT EXISTS created_by text`,
	}
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("instrument: %w", err)
		}
	}
	if _, err := conn.Exec(ctx, `UPDATE instrument SET kind = 'equity' WHERE kind IS NULL OR kind = ''`); err != nil {
		return fmt.Errorf("instrument kind: %w", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE instrument SET created_at = now() WHERE created_at IS NULL`); err != nil {
		return fmt.Errorf("instrument created_at: %w", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE instrument SET created_by = 'migration' WHERE created_by IS NULL OR created_by = ''`); err != nil {
		return fmt.Errorf("instrument created_by: %w", err)
	}
	for _, statement := range []string{
		`ALTER TABLE instrument ALTER COLUMN kind SET DEFAULT 'equity'`,
		`ALTER TABLE instrument ALTER COLUMN kind SET NOT NULL`,
		`ALTER TABLE instrument ALTER COLUMN created_at SET DEFAULT now()`,
		`ALTER TABLE instrument ALTER COLUMN created_at SET NOT NULL`,
		`ALTER TABLE instrument ALTER COLUMN created_by SET DEFAULT 'migration'`,
		`ALTER TABLE instrument ALTER COLUMN created_by SET NOT NULL`,
	} {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("instrument: %w", err)
		}
	}
	return instrumentKindCheck(ctx, conn)
}

func instrumentKindCheck(ctx context.Context, conn postgres.Query) error {
	exists, err := constraintExists(ctx, conn, "instrument", "instrument_kind_check")
	if err != nil || exists {
		return err
	}
	_, err = conn.Exec(ctx, `
		ALTER TABLE instrument ADD CONSTRAINT instrument_kind_check CHECK (kind IN (
			'equity', 'etf', 'fund', 'index', 'commodity', 'future', 'option', 'fx', 'crypto', 'bond'))`)
	if err != nil {
		return fmt.Errorf("instrument kind check: %w", err)
	}
	return nil
}

func listingExclusion(ctx context.Context, conn postgres.Query) error {
	exists, err := constraintExists(ctx, conn, "listing", "listing_no_overlap")
	if err != nil || exists {
		return err
	}
	// Currency is not part of the key yet.
	_, err = conn.Exec(ctx, `
		ALTER TABLE listing ADD CONSTRAINT listing_no_overlap
		EXCLUDE USING gist (
			instrument_id WITH =,
			(COALESCE(mic, market)) WITH =,
			daterange(valid_from, valid_to, '[)') WITH &&
		)`)
	if err != nil {
		return fmt.Errorf("listing exclusion: %w", err)
	}
	return nil
}

func identifierExclusions(ctx context.Context, conn postgres.Query) error {
	if err := addIdentifierExclusion(ctx, conn, "instrument_identifier_value_excl", `
		EXCLUDE USING gist (
			scheme WITH =,
			namespace WITH =,
			value WITH =,
			daterange(valid_from, valid_to, '[)') WITH &&
		) WHERE (superseded_at IS NULL)`); err != nil {
		return err
	}
	return addIdentifierExclusion(ctx, conn, "instrument_identifier_self_excl", `
		EXCLUDE USING gist (
			instrument_id WITH =,
			scheme WITH =,
			namespace WITH =,
			(COALESCE(listing_id, 0)) WITH =,
			daterange(valid_from, valid_to, '[)') WITH &&
		) WHERE (superseded_at IS NULL)`)
}

func addIdentifierExclusion(ctx context.Context, conn postgres.Query, name, body string) error {
	exists, err := constraintExists(ctx, conn, "instrument_identifier", name)
	if err != nil || exists {
		return err
	}
	_, err = conn.Exec(ctx, `ALTER TABLE instrument_identifier ADD CONSTRAINT `+name+` `+body)
	if err != nil {
		return fmt.Errorf("instrument_identifier %s: %w", name, err)
	}
	return nil
}

func identifierIndex(ctx context.Context, conn postgres.Query) error {
	_, err := conn.Exec(ctx, `
		CREATE INDEX IF NOT EXISTS instrument_identifier_lookup_idx
		ON instrument_identifier (scheme, namespace, value)
		WHERE superseded_at IS NULL`)
	if err != nil {
		return fmt.Errorf("instrument_identifier index: %w", err)
	}
	return nil
}

func identifierTickerCheck(ctx context.Context, conn postgres.Query) error {
	exists, err := constraintExists(ctx, conn, "instrument_identifier", "instrument_identifier_ticker_check")
	if err != nil || exists {
		return err
	}
	// NOT VALID skips existing rows so a legacy bad ticker cannot stop
	// Migrate. Inserts and updates are still checked.
	_, err = conn.Exec(ctx, `
		ALTER TABLE instrument_identifier
		  ADD CONSTRAINT instrument_identifier_ticker_check CHECK (
			scheme <> 'ticker'
			OR (
				char_length(value) BETWEEN 1 AND 32
				AND value ~ '^[A-Za-z0-9.^=_-]+$'
				AND value ~ '[A-Za-z0-9]'
			)
		  ) NOT VALID`)
	if err != nil {
		return fmt.Errorf("instrument_identifier ticker check: %w", err)
	}
	return nil
}

// ensurePinTable creates backtest_pin, or leaves the current shape in
// place. CREATE TABLE IF NOT EXISTS does not change a table that is
// still keyed by backtest name. That shape is a dev database from
// before backtest_id. The rows have no id to copy, so Migrate names
// the table and stops instead of rewriting it.
func ensurePinTable(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "backtest_pin")
	if err != nil {
		return fmt.Errorf("backtest_pin: %w", err)
	}
	if !exists {
		if _, err = conn.Exec(ctx, pinTable); err != nil {
			return fmt.Errorf("backtest_pin: %w", err)
		}
		return nil
	}
	id, err := hasColumn(ctx, conn, "backtest_pin", "backtest_id")
	if err != nil {
		return fmt.Errorf("backtest_pin: %w", err)
	}
	instrument, err := hasColumn(ctx, conn, "backtest_pin", "instrument_id")
	if err != nil {
		return fmt.Errorf("backtest_pin: %w", err)
	}
	if id && instrument {
		return nil
	}
	return fmt.Errorf("backtest_pin is still keyed by backtest name and has no backtest_id; drop backtest_pin and start again")
}

func hasColumn(ctx context.Context, conn postgres.Query, table, column string) (bool, error) {
	var exists bool
	err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			  FROM information_schema.columns
			 WHERE table_schema = current_schema()
			   AND table_name = $1
			   AND column_name = $2
		)`, table, column).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("%s %s: %w", table, column, err)
	}
	return exists, nil
}

// pinBacktestForeignKey ties a pin to the backtest's id. The id is unique
// with auth off and on, so two owners who could share a name stay apart.
// A finance database has no backtest table; the key is added once it does.
// Down drops the pin table with the rest of this schema, pins included.
func pinBacktestForeignKey(ctx context.Context, conn postgres.Query) error {
	var ready bool
	err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			  FROM information_schema.columns
			 WHERE table_schema = current_schema()
			   AND table_name = 'backtest'
			   AND column_name = 'id'
		)`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("backtest_pin: %w", err)
	}
	if !ready {
		return nil
	}
	exists, err := constraintExists(ctx, conn, "backtest_pin", "backtest_pin_backtest_id_fkey")
	if err != nil || exists {
		return err
	}
	if _, err = conn.Exec(ctx, `
		ALTER TABLE backtest_pin
		  ADD CONSTRAINT backtest_pin_backtest_id_fkey
		  FOREIGN KEY (backtest_id) REFERENCES backtest (id) ON DELETE CASCADE`); err != nil {
		return fmt.Errorf("backtest_pin: %w", err)
	}
	return nil
}

func constraintExists(ctx context.Context, conn postgres.Query, table, name string) (bool, error) {
	var exists bool
	err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			  FROM pg_constraint c
			  JOIN pg_class t ON t.oid = c.conrelid
			  JOIN pg_namespace n ON n.oid = t.relnamespace
			 WHERE n.nspname = current_schema()
			   AND t.relname = $1
			   AND c.conname = $2
		)`, table, name).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("%s %s: %w", table, name, err)
	}
	return exists, nil
}

func tableExists(ctx context.Context, conn postgres.Query, table string) (bool, error) {
	return auth.TableExists(ctx, conn, table)
}
