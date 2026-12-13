package securitymaster

import (
	"context"
	"fmt"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// Migrate creates the security-master tables and the US market row.
// It does not call OpenFIGI. MapISINs does that pass, and a nil mapper
// is an error there. Calling it twice does not insert a second copy.
func Migrate(ctx context.Context, conn postgres.Query) (Report, error) {
	var report Report
	if err := applySchema(ctx, conn); err != nil {
		return report, err
	}
	return report, nil
}

// Down drops the tables and instrument columns Migrate added.
func Down(ctx context.Context, conn postgres.Query) error {
	if err := Drop(ctx, conn); err != nil {
		return err
	}
	for _, column := range []string{"kind", "underlying_id", "terms", "created_at", "created_by"} {
		if err := dropAddedColumn(ctx, conn, "instrument", column); err != nil {
			return err
		}
	}
	return nil
}

// Drop removes the new tables so a test can rebuild the database.
func Drop(ctx context.Context, conn postgres.Query) error {
	if _, err := conn.Exec(ctx, `ALTER TABLE IF EXISTS backtest DROP CONSTRAINT IF EXISTS backtest_market_fkey`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE IF EXISTS backtest_period_asset DROP CONSTRAINT IF EXISTS backtest_period_asset_instrument_id_fkey`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS instrument_identifier`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS listing`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS exch_code_mic`); err != nil {
		return err
	}
	_, err := conn.Exec(ctx, `DROP TABLE IF EXISTS market`)
	return err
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
