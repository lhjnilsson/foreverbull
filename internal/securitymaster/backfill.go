package securitymaster

import (
	"context"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

func backfill(ctx context.Context, conn postgres.Query, report *Report) error {
	if err := backfillAssetSymbols(ctx, conn); err != nil {
		return err
	}
	if err := backfillUniverse(ctx, conn); err != nil {
		return err
	}
	if err := backfillIdentityColumn(ctx, conn); err != nil {
		return err
	}
	if err := backfillListings(ctx, conn); err != nil {
		return err
	}
	if err := backfillBacktestMarket(ctx, conn); err != nil {
		return err
	}
	if err := backfillPeriodAssets(ctx, conn, report); err != nil {
		return err
	}
	undated, err := backfillIdentifiers(ctx, conn)
	if err != nil {
		return err
	}
	report.UndatedISINs = append(report.UndatedISINs, undated...)
	return nil
}

const fillInstrumentID = `
CREATE OR REPLACE FUNCTION asset_symbol_fill_instrument_id() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
	IF NEW.instrument_id IS NULL THEN
		SELECT id INTO NEW.instrument_id FROM instrument WHERE isin = NEW.isin;
		IF NEW.instrument_id IS NULL THEN
			RAISE EXCEPTION 'asset_symbol isin % has no instrument', NEW.isin;
		END IF;
	END IF;
	RETURN NEW;
END;
$$;
`

func backfillAssetSymbols(ctx context.Context, conn postgres.Query) error {
	if _, err := conn.Exec(ctx, `
		ALTER TABLE asset_symbol ADD COLUMN IF NOT EXISTS instrument_id text REFERENCES instrument (id)`); err != nil {
		return fmt.Errorf("asset_symbol instrument_id: %w", err)
	}
	if _, err := conn.Exec(ctx, fillInstrumentID); err != nil {
		return fmt.Errorf("asset_symbol trigger: %w", err)
	}
	if _, err := conn.Exec(ctx, `
		DROP TRIGGER IF EXISTS asset_symbol_fill_instrument_id ON asset_symbol;
		CREATE TRIGGER asset_symbol_fill_instrument_id
		BEFORE INSERT OR UPDATE OF isin ON asset_symbol
		FOR EACH ROW EXECUTE FUNCTION asset_symbol_fill_instrument_id()`); err != nil {
		return fmt.Errorf("asset_symbol trigger: %w", err)
	}
	if _, err := conn.Exec(ctx, `
		UPDATE asset_symbol s
		   SET instrument_id = i.id
		  FROM instrument i
		 WHERE s.instrument_id IS NULL AND i.isin = s.isin`); err != nil {
		return fmt.Errorf("asset_symbol backfill: %w", err)
	}
	missing, err := textList(ctx, conn, `
		SELECT isin || ' ' || symbol || ' ' || from_date::text
		  FROM asset_symbol WHERE instrument_id IS NULL ORDER BY isin, from_date`)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("asset_symbol rows have no instrument: %s", strings.Join(missing, ", "))
	}
	if err = auth.EnsureNotNull(ctx, conn, "asset_symbol", "instrument_id"); err != nil {
		return err
	}
	if err = auth.EnsurePrimaryKey(ctx, conn, "asset_symbol", "instrument_id", "from_date"); err != nil {
		return err
	}
	return replaceAssetSymbolExclusion(ctx, conn)
}

func replaceAssetSymbolExclusion(ctx context.Context, conn postgres.Query) error {
	definition, ok, err := auth.ConstraintDefinition(ctx, conn, "asset_symbol", "asset_symbol_no_overlap")
	if err != nil {
		return err
	}
	if ok && strings.Contains(definition, "instrument_id") {
		return nil
	}
	if ok {
		if err = auth.DropConstraint(ctx, conn, "asset_symbol", "asset_symbol_no_overlap"); err != nil {
			return err
		}
	}
	_, err = conn.Exec(ctx, `
		ALTER TABLE asset_symbol ADD CONSTRAINT asset_symbol_no_overlap
		EXCLUDE USING gist (
			instrument_id WITH =,
			daterange(from_date, to_date, '[)') WITH &&
		)`)
	if err != nil {
		return fmt.Errorf("asset_symbol exclusion: %w", err)
	}
	return nil
}

const fillMemberID = `
CREATE OR REPLACE FUNCTION universe_member_fill_instrument_id() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
	IF NEW.instrument_id IS NULL THEN
		SELECT id INTO NEW.instrument_id FROM instrument WHERE isin = NEW.isin;
		IF NEW.instrument_id IS NULL THEN
			RAISE EXCEPTION 'universe_member isin % has no instrument', NEW.isin;
		END IF;
	END IF;
	RETURN NEW;
END;
$$;
`

func backfillUniverse(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "universe_member")
	if err != nil || !exists {
		return err
	}
	if _, err = conn.Exec(ctx, `
		ALTER TABLE universe_member ADD COLUMN IF NOT EXISTS instrument_id text REFERENCES instrument (id)`); err != nil {
		return fmt.Errorf("universe_member instrument_id: %w", err)
	}
	if _, err = conn.Exec(ctx, fillMemberID); err != nil {
		return fmt.Errorf("universe_member trigger: %w", err)
	}
	if _, err = conn.Exec(ctx, `
		DROP TRIGGER IF EXISTS universe_member_fill_instrument_id ON universe_member;
		CREATE TRIGGER universe_member_fill_instrument_id
		BEFORE INSERT OR UPDATE OF isin ON universe_member
		FOR EACH ROW EXECUTE FUNCTION universe_member_fill_instrument_id()`); err != nil {
		return fmt.Errorf("universe_member trigger: %w", err)
	}
	if _, err = conn.Exec(ctx, `
		UPDATE universe_member m
		   SET instrument_id = i.id
		  FROM instrument i
		 WHERE m.instrument_id IS NULL AND i.isin = m.isin`); err != nil {
		return fmt.Errorf("universe_member backfill: %w", err)
	}
	missing, err := textList(ctx, conn, `
		SELECT isin || ' ' || from_date::text FROM universe_member
		 WHERE instrument_id IS NULL ORDER BY isin, from_date`)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("universe_member rows have no instrument: %s", strings.Join(missing, ", "))
	}
	if err = auth.EnsureNotNull(ctx, conn, "universe_member", "instrument_id"); err != nil {
		return err
	}
	cols, err := auth.PrimaryKeyColumns(ctx, conn, "universe_member")
	if err != nil {
		return err
	}
	moved := replaceColumn(cols, "isin", "instrument_id")
	if err = auth.EnsurePrimaryKey(ctx, conn, "universe_member", moved...); err != nil {
		return err
	}
	return replaceUniverseExclusion(ctx, conn, moved)
}

func replaceColumn(cols []string, from, to string) []string {
	out := append([]string(nil), cols...)
	for i, col := range out {
		if col == from {
			out[i] = to
		}
	}
	return out
}

func replaceUniverseExclusion(ctx context.Context, conn postgres.Query, pk []string) error {
	backtestCol := "backtest_name"
	for _, col := range pk {
		if col == "backtest_id" {
			backtestCol = "backtest_id"
		}
	}
	definition, ok, err := auth.ConstraintDefinition(ctx, conn, "universe_member", "universe_member_no_overlap")
	if err != nil {
		return err
	}
	if ok && strings.Contains(definition, "instrument_id") && strings.Contains(definition, backtestCol) {
		return nil
	}
	if ok {
		if err = auth.DropConstraint(ctx, conn, "universe_member", "universe_member_no_overlap"); err != nil {
			return err
		}
	}
	_, err = conn.Exec(ctx, fmt.Sprintf(`
		ALTER TABLE universe_member ADD CONSTRAINT universe_member_no_overlap
		EXCLUDE USING gist (
			%s WITH =,
			instrument_id WITH =,
			daterange(from_date, to_date, '[)') WITH &&
		)`, backtestCol))
	if err != nil {
		return fmt.Errorf("universe_member exclusion: %w", err)
	}
	return nil
}

func backfillIdentityColumn(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "instrument_identity")
	if err != nil || !exists {
		return err
	}
	if _, err = conn.Exec(ctx, `
		ALTER TABLE instrument_identity ADD COLUMN IF NOT EXISTS instrument_id text REFERENCES instrument (id)`); err != nil {
		return fmt.Errorf("instrument_identity instrument_id: %w", err)
	}
	if _, err = conn.Exec(ctx, `
		ALTER TABLE instrument_identity ADD COLUMN IF NOT EXISTS market text`); err != nil {
		return fmt.Errorf("instrument_identity market: %w", err)
	}
	_, err = conn.Exec(ctx, `
		UPDATE instrument_identity ident
		   SET instrument_id = i.id,
		       market = CASE WHEN ident.market IS NULL AND COALESCE(ident.currency, 'USD') = 'USD' THEN 'US' ELSE ident.market END
		  FROM instrument i
		 WHERE ident.instrument_id IS NULL AND i.isin = ident.isin`)
	if err != nil {
		return fmt.Errorf("instrument_identity backfill: %w", err)
	}
	return nil
}

func backfillListings(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "instrument_identity")
	if err != nil {
		return err
	}
	if exists {
		_, err = conn.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, mic, currency, price_unit, valid_from, valid_to)
		SELECT ident.instrument_id, 'US', ident.mic, COALESCE(ident.currency, 'USD'), ident.price_unit,
		       ident.valid_from, ident.valid_to
		  FROM instrument_identity ident
		 WHERE ident.instrument_id IS NOT NULL
		   AND COALESCE(ident.currency, 'USD') = 'USD'
		   AND NOT EXISTS (
			SELECT 1 FROM listing l
			 WHERE l.instrument_id = ident.instrument_id
			   AND l.market = 'US'
			   AND l.mic IS NOT DISTINCT FROM ident.mic
			   AND l.valid_from = ident.valid_from
		   )`)
		if err != nil {
			return fmt.Errorf("listing copy: %w", err)
		}
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, mic, currency, valid_from)
		SELECT i.id, 'US', NULL, 'USD',
		       COALESCE((SELECT min(from_date) FROM asset_symbol s WHERE s.instrument_id = i.id), CURRENT_DATE)
		  FROM instrument i
		 WHERE NOT EXISTS (SELECT 1 FROM listing l WHERE l.instrument_id = i.id)`)
	if err != nil {
		return fmt.Errorf("listing composite: %w", err)
	}
	return nil
}

func backfillBacktestMarket(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "backtest")
	if err != nil || !exists {
		return err
	}
	if _, err = conn.Exec(ctx, `ALTER TABLE backtest ADD COLUMN IF NOT EXISTS market text NOT NULL DEFAULT 'US'`); err != nil {
		return fmt.Errorf("backtest.market: %w", err)
	}
	ok, err := constraintExists(ctx, conn, "backtest", "backtest_market_fkey")
	if err != nil || ok {
		return err
	}
	_, err = conn.Exec(ctx, `
		ALTER TABLE backtest ADD CONSTRAINT backtest_market_fkey
		FOREIGN KEY (market) REFERENCES market (code)`)
	if err != nil {
		return fmt.Errorf("backtest.market: %w", err)
	}
	return nil
}

func backfillPeriodAssets(ctx context.Context, conn postgres.Query, report *Report) error {
	exists, err := tableExists(ctx, conn, "backtest_period_asset")
	if err != nil || !exists {
		return err
	}
	if _, err = conn.Exec(ctx, `
		ALTER TABLE backtest_period_asset ADD COLUMN IF NOT EXISTS instrument_id text REFERENCES instrument (id)`); err != nil {
		return fmt.Errorf("backtest_period_asset instrument_id: %w", err)
	}
	key, err := periodKey(ctx, conn)
	if err != nil {
		return err
	}
	if err = assignPeriodInstruments(ctx, conn, key); err != nil {
		return err
	}
	rows, err := nullPeriodSymbols(ctx, conn, key)
	if err != nil {
		return err
	}
	report.NullPeriodSymbols = append(report.NullPeriodSymbols, rows...)
	return nil
}

func periodKey(ctx context.Context, conn postgres.Query) (string, error) {
	hasName, err := auth.ColumnExists(ctx, conn, "backtest_period_asset", "backtest_name")
	if err != nil {
		return "", err
	}
	if hasName {
		return "backtest_name", nil
	}
	return "backtest_id", nil
}

func assignPeriodInstruments(ctx context.Context, conn postgres.Query, key string) error {
	_, err := conn.Exec(ctx, fmt.Sprintf(`
		UPDATE backtest_period_asset a
		   SET instrument_id = picked.instrument_id
		  FROM (
			SELECT a2.%[1]s AS backtest_key, a2.start_date, a2.end_date, a2.symbol,
			       min(s.instrument_id) AS instrument_id
			  FROM backtest_period_asset a2
			  JOIN asset_symbol s
			    ON s.symbol = a2.symbol
			   AND s.from_date <= a2.start_date
			   AND (s.to_date IS NULL OR a2.start_date < s.to_date)
			 GROUP BY a2.%[1]s, a2.start_date, a2.end_date, a2.symbol
			HAVING count(DISTINCT s.instrument_id) = 1
		  ) picked
		 WHERE a.%[1]s = picked.backtest_key
		   AND a.start_date = picked.start_date
		   AND a.end_date = picked.end_date
		   AND a.symbol = picked.symbol
		   AND a.instrument_id IS NULL`, key))
	if err != nil {
		return fmt.Errorf("backtest_period_asset backfill: %w", err)
	}
	return nil
}

func nullPeriodSymbols(ctx context.Context, conn postgres.Query, key string) ([]PeriodSymbol, error) {
	join := "b.name = a.backtest_name"
	nameExpr := "b.name"
	if key == "backtest_id" {
		join = "b.id = a.backtest_id"
		nameExpr = "COALESCE(b.name, a.backtest_id)"
	}
	rows, err := conn.Query(ctx, fmt.Sprintf(`
		SELECT %[1]s, a.symbol, a.start_date::text, a.end_date::text
		  FROM backtest_period_asset a
		  JOIN backtest b ON %[2]s
		 WHERE a.instrument_id IS NULL
		 ORDER BY 1, 2, 3`, nameExpr, join))
	if err != nil {
		return nil, fmt.Errorf("period symbols: %w", err)
	}
	defer rows.Close()
	var out []PeriodSymbol
	for rows.Next() {
		var row PeriodSymbol
		if err = rows.Scan(&row.Backtest, &row.Symbol, &row.Start, &row.End); err != nil {
			return nil, fmt.Errorf("period symbols: %w", err)
		}
		out = append(out, row)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("period symbols: %w", err)
	}
	return out, nil
}

func backfillIdentifiers(ctx context.Context, conn postgres.Query) ([]string, error) {
	undated, err := textList(ctx, conn, `
		SELECT isin FROM instrument i
		 WHERE isin IS NOT NULL AND isin <> ''
		   AND NOT EXISTS (SELECT 1 FROM asset_symbol s WHERE s.instrument_id = i.id)
		 ORDER BY isin`)
	if err != nil {
		return nil, err
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		SELECT i.id, 'isin', '', i.isin,
		       COALESCE((SELECT min(from_date) FROM asset_symbol s WHERE s.instrument_id = i.id), CURRENT_DATE),
		       'migration', now()
		  FROM instrument i
		 WHERE i.isin IS NOT NULL AND i.isin <> ''
		   AND NOT EXISTS (
			SELECT 1 FROM instrument_identifier d
			 WHERE d.instrument_id = i.id AND d.scheme = 'isin' AND d.namespace = ''
			   AND d.superseded_at IS NULL
		   )`)
	if err != nil {
		return nil, fmt.Errorf("isin identifiers: %w", err)
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, valid_to, source, recorded_at)
		SELECT s.instrument_id, 'ticker', 'US', s.symbol, s.from_date, s.to_date, 'migration', now()
		  FROM asset_symbol s
		 WHERE NOT EXISTS (
			SELECT 1 FROM instrument_identifier d
			 WHERE d.scheme = 'ticker' AND d.namespace = 'US' AND d.value = s.symbol
			   AND d.superseded_at IS NULL
			   AND daterange(d.valid_from, d.valid_to, '[)') && daterange(s.from_date, s.to_date, '[)')
		   )`)
	if err != nil {
		return nil, fmt.Errorf("ticker identifiers: %w", err)
	}
	return undated, nil
}

func textList(ctx context.Context, conn postgres.Query, query string) ([]string, error) {
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
