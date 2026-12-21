package securitymaster

import (
	"context"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// Down drops the tables and columns Migrate added and puts the previous
// primary keys back. Instrument ids, ISINs, alias windows, members, and
// period symbols stay.
//
// Run and backfill execution manifests, and provider_symbol rows whose
// evidence is manual or broker, are operator data a later Migrate cannot
// rebuild. guardP2Down raises and leaves those rows in place unless the
// session parameter foreverbull.allow_p2_down is true. AllowP2DownEnv set
// to true sets that parameter on this transaction. With the parameter,
// Down copies the rows into the p2_down_* tables and leaves those tables
// in place. Each opted-in run is one p2_down_audit row, and every
// archived row stores that audit_id.
func Down(ctx context.Context, conn postgres.Query) error {
	_, err := inTx(ctx, conn, func(ctx context.Context, q postgres.Query) (Report, error) {
		return Report{}, downIn(ctx, q)
	})
	return err
}

func downIn(ctx context.Context, conn postgres.Query) error {
	if err := refuseOpaqueIDs(ctx, conn); err != nil {
		return err
	}
	// The guard copies protected rows, or raises before any delete. A row
	// that is still present stops the drop that follows.
	if err := guardP2Down(ctx, conn); err != nil {
		return err
	}
	if err := refuseUnarchivedProtected(ctx, conn); err != nil {
		return err
	}
	if err := DropManifest(ctx, conn); err != nil {
		return err
	}
	// Manual and broker provider_symbol rows are already archived, or
	// there were none. Providers this migration added are removed here so
	// the old checks can return. A manual or broker row that is still
	// present stops Down. Rows whose provider is yahoo, stooq, or alpaca
	// and whose evidence is download, snapshot, or migration stay.
	if err := dropBlockingProviderSymbols(ctx, conn); err != nil {
		return err
	}
	if err := RestoreProviderSymbols(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS isin_map_status`); err != nil {
		return fmt.Errorf("down isin_map_status: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS instrument_identifier`); err != nil {
		return fmt.Errorf("down instrument_identifier: %w", err)
	}
	// resolver_observation stays. Main creates it for finance and
	// backtest. Dropping instrument_identifier already removes the
	// foreign key, so this table is not part of the migration.
	// The fetched_at index is added here for the prune. Dropping it
	// returns the table to the indexes it had before Migrate. Finance
	// creates the index again on the next start.
	if _, err := conn.Exec(ctx, `DROP INDEX IF EXISTS resolver_observation_fetched_at_idx`); err != nil {
		return fmt.Errorf("down resolver_observation index: %w", err)
	}
	// backtest_pin exists only in the schema Migrate adds. Down removes
	// that schema, pins included, so a database that has created a
	// backtest can still return to the previous tables. Refusing while
	// pins exist would make Down fail after the first create.
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_pin`); err != nil {
		return fmt.Errorf("down backtest_pin: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS listing`); err != nil {
		return fmt.Errorf("down listing: %w", err)
	}
	if err := dropBacktestMarket(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS exch_code_mic`); err != nil {
		return fmt.Errorf("down exch_code_mic: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS market`); err != nil {
		return fmt.Errorf("down market: %w", err)
	}
	if err := restoreAssetSymbol(ctx, conn); err != nil {
		return err
	}
	if err := restoreUniverse(ctx, conn); err != nil {
		return err
	}
	if err := dropAddedColumn(ctx, conn, "instrument_identity", "instrument_id"); err != nil {
		return err
	}
	if err := dropAddedColumn(ctx, conn, "instrument_identity", "market"); err != nil {
		return err
	}
	if err := dropAddedColumn(ctx, conn, "backtest_period_asset", "instrument_id"); err != nil {
		return err
	}
	for _, column := range []string{"kind", "underlying_id", "terms", "created_at", "created_by"} {
		if err := dropAddedColumn(ctx, conn, "instrument", column); err != nil {
			return err
		}
	}
	_, err := conn.Exec(ctx, `
		DROP FUNCTION IF EXISTS asset_symbol_fill_instrument_id();
		DROP FUNCTION IF EXISTS universe_member_fill_instrument_id()`)
	if err != nil {
		return fmt.Errorf("down triggers: %w", err)
	}
	return noticeP2Down(ctx, conn)
}

func dropBacktestMarket(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "backtest")
	if err != nil || !exists {
		return err
	}
	if _, err = conn.Exec(ctx, `ALTER TABLE backtest DROP CONSTRAINT IF EXISTS backtest_market_fkey`); err != nil {
		return fmt.Errorf("down backtest.market: %w", err)
	}
	return dropAddedColumn(ctx, conn, "backtest", "market")
}

func restoreAssetSymbol(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "asset_symbol")
	if err != nil || !exists {
		return err
	}
	has, err := auth.ColumnExists(ctx, conn, "asset_symbol", "instrument_id")
	if err != nil || !has {
		return err
	}
	if _, err = conn.Exec(ctx, `DROP TRIGGER IF EXISTS asset_symbol_fill_instrument_id ON asset_symbol`); err != nil {
		return fmt.Errorf("down asset_symbol trigger: %w", err)
	}
	definition, ok, err := auth.ConstraintDefinition(ctx, conn, "asset_symbol", "asset_symbol_no_overlap")
	if err != nil {
		return err
	}
	if ok && strings.Contains(definition, "instrument_id") {
		if err = auth.DropConstraint(ctx, conn, "asset_symbol", "asset_symbol_no_overlap"); err != nil {
			return err
		}
		ok = false
	}
	if err = auth.EnsurePrimaryKey(ctx, conn, "asset_symbol", "isin", "from_date"); err != nil {
		return err
	}
	if !ok {
		if _, err = conn.Exec(ctx, `
			ALTER TABLE asset_symbol ADD CONSTRAINT asset_symbol_no_overlap
			EXCLUDE USING gist (
				isin WITH =,
				daterange(from_date, to_date, '[)') WITH &&
			)`); err != nil {
			return fmt.Errorf("down asset_symbol exclusion: %w", err)
		}
	}
	return dropAddedColumn(ctx, conn, "asset_symbol", "instrument_id")
}

func restoreUniverse(ctx context.Context, conn postgres.Query) error {
	exists, err := tableExists(ctx, conn, "universe_member")
	if err != nil || !exists {
		return err
	}
	has, err := auth.ColumnExists(ctx, conn, "universe_member", "instrument_id")
	if err != nil || !has {
		return err
	}
	if _, err = conn.Exec(ctx, `DROP TRIGGER IF EXISTS universe_member_fill_instrument_id ON universe_member`); err != nil {
		return fmt.Errorf("down universe_member trigger: %w", err)
	}
	cols, err := auth.PrimaryKeyColumns(ctx, conn, "universe_member")
	if err != nil {
		return err
	}
	if err = auth.EnsurePrimaryKey(ctx, conn, "universe_member", replaceColumn(cols, "instrument_id", "isin")...); err != nil {
		return err
	}
	definition, ok, err := auth.ConstraintDefinition(ctx, conn, "universe_member", "universe_member_no_overlap")
	if err != nil {
		return err
	}
	if ok && strings.Contains(definition, "instrument_id") {
		if err = auth.DropConstraint(ctx, conn, "universe_member", "universe_member_no_overlap"); err != nil {
			return err
		}
		backtestCol := "backtest_name"
		for _, col := range cols {
			if col == "backtest_id" {
				backtestCol = "backtest_id"
			}
		}
		if _, err = conn.Exec(ctx, fmt.Sprintf(`
			ALTER TABLE universe_member ADD CONSTRAINT universe_member_no_overlap
			EXCLUDE USING gist (
				%s WITH =,
				isin WITH =,
				daterange(from_date, to_date, '[)') WITH &&
			)`, backtestCol)); err != nil {
			return fmt.Errorf("down universe_member exclusion: %w", err)
		}
	}
	return dropAddedColumn(ctx, conn, "universe_member", "instrument_id")
}

func refuseOpaqueIDs(ctx context.Context, conn postgres.Query) error {
	instruments, err := countOpaque(ctx, conn, "instrument", "id")
	if err != nil {
		return err
	}
	symbols, err := countOpaque(ctx, conn, "provider_symbol", "instrument_id")
	if err != nil {
		return err
	}
	if instruments == 0 && symbols == 0 {
		return nil
	}
	return fmt.Errorf("down refused: %d instrument ids start with ins_ and %d provider_symbol rows reference one", instruments, symbols)
}

func countOpaque(ctx context.Context, conn postgres.Query, table, column string) (int, error) {
	exists, err := tableExists(ctx, conn, table)
	if err != nil || !exists {
		return 0, err
	}
	var n int
	err = conn.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s WHERE %s LIKE 'ins!_%%' ESCAPE '!'", table, column)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("down %s: %w", table, err)
	}
	return n, nil
}

func dropAddedColumn(ctx context.Context, conn postgres.Query, table, column string) error {
	exists, err := tableExists(ctx, conn, table)
	if err != nil || !exists {
		return err
	}
	has, err := auth.ColumnExists(ctx, conn, table, column)
	if err != nil || !has {
		return err
	}
	if err = auth.DropColumn(ctx, conn, table, column); err != nil {
		return fmt.Errorf("down %s.%s: %w", table, column, err)
	}
	return nil
}
