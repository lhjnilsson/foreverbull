package securitymaster

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// SecurityLockKey is the advisory lock Migrate and Down hold.
const SecurityLockKey int64 = 834271901

type securityLockKeyType struct{}

// WithSecurityLockHook runs hook after the advisory lock is held and before
// the migration body. Production calls do not set it.
func WithSecurityLockHook(ctx context.Context, hook func(context.Context, postgres.Query)) context.Context {
	return context.WithValue(ctx, securityLockKeyType{}, hook)
}

// Lock takes SecurityLockKey on the current transaction. Migrate and Down
// take only this lock. A startup step holds the schema lock first, then
// calls Lock, so the order cannot deadlock with Migrate or Down.
func Lock(ctx context.Context, q postgres.Query) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, SecurityLockKey)
	return err
}

func securityLockHook(ctx context.Context) func(context.Context, postgres.Query) {
	hook, _ := ctx.Value(securityLockKeyType{}).(func(context.Context, postgres.Query))
	return hook
}

// Migrate adds the security-master tables and fills them from the ISIN-keyed
// rows. Legacy instrument ids stay as they are. It does not call OpenFIGI.
// MapISINs does that pass, and a nil mapper is an error there.
// Calling it twice does not insert a second copy of a row.
func Migrate(ctx context.Context, conn postgres.Query) (Report, error) {
	started := time.Now()
	report, err := inTx(ctx, conn, migrateIn)
	report.Elapsed = time.Since(started)
	return report, err
}

func migrateIn(ctx context.Context, conn postgres.Query) (Report, error) {
	var report Report
	orphans, err := orphanSymbols(ctx, conn)
	if err != nil {
		return report, err
	}
	if len(orphans) > 0 {
		return report, fmt.Errorf("asset_symbol rows have no instrument: %s", capList(orphans))
	}
	if err := applySchema(ctx, conn); err != nil {
		return report, err
	}
	if err := backfill(ctx, conn, &report); err != nil {
		return report, err
	}
	if err := pointProviderSymbols(ctx, conn); err != nil {
		return report, err
	}
	return report, nil
}

func orphanSymbols(ctx context.Context, conn postgres.Query) ([]string, error) {
	symbols, err := tableExists(ctx, conn, "asset_symbol")
	if err != nil || !symbols {
		return nil, err
	}
	instruments, err := tableExists(ctx, conn, "instrument")
	if err != nil || !instruments {
		return nil, err
	}
	return textList(ctx, conn, `
		SELECT DISTINCT s.isin FROM asset_symbol s
		 WHERE NOT EXISTS (SELECT 1 FROM instrument i WHERE i.isin = s.isin)
		 ORDER BY s.isin`)
}

type txBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func inTx(ctx context.Context, conn postgres.Query, fn func(context.Context, postgres.Query) (Report, error)) (Report, error) {
	begin, ok := conn.(txBeginner)
	if !ok {
		return fn(ctx, conn)
	}
	var report Report
	err := pgx.BeginFunc(ctx, begin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return err
		}
		// Only this lock. A startup step that also holds the schema lock
		// takes that one first, so the two cannot deadlock.
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		if hook := securityLockHook(ctx); hook != nil {
			hook(ctx, tx)
		}
		var err error
		report, err = fn(ctx, tx)
		return err
	})
	return report, err
}

// Drop removes the new tables so a test can rebuild the database.
// It does not restore the previous keys; Down does that.
func Drop(ctx context.Context, conn postgres.Query) error {
	if err := DropManifest(ctx, conn); err != nil {
		return err
	}
	if err := dropListingPointer(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE IF EXISTS backtest DROP CONSTRAINT IF EXISTS backtest_market_fkey`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE IF EXISTS backtest_period_asset DROP CONSTRAINT IF EXISTS backtest_period_asset_instrument_id_fkey`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS isin_map_status`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS instrument_identifier`); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_pin`); err != nil {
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
