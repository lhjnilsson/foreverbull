package repository

import (
	"context"
	"fmt"
	"log"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/startup"
)

func Recreate(ctx context.Context, conn *pgxpool.Pool) error { //nolint: cyclop
	if err := securitymaster.Drop(ctx, conn); err != nil {
		return fmt.Errorf("security master: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_symbol_event;`); err != nil {
		return fmt.Errorf("failed to drop table backtest_symbol_event: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS universe_member;`); err != nil {
		return fmt.Errorf("failed to drop table universe_member: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP VIEW IF EXISTS instrument_ohlc;`); err != nil {
		return fmt.Errorf("failed to drop view instrument_ohlc: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS provider_symbol;`); err != nil {
		return fmt.Errorf("failed to drop table provider_symbol: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS resolver_observation;`); err != nil {
		return fmt.Errorf("failed to drop table resolver_observation: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS instrument_identity;`); err != nil {
		return fmt.Errorf("failed to drop table instrument_identity: %w", err)
	}
	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS asset_symbol;`); err != nil {
		return fmt.Errorf("failed to drop table asset_symbol: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS instrument;`); err != nil {
		return fmt.Errorf("failed to drop table instrument: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_execution_period;`); err != nil {
		return fmt.Errorf("failed to drop table backtest_execution_period: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_execution;`); err != nil {
		return fmt.Errorf("failed to drop table execution: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS session;`); err != nil {
		return fmt.Errorf("failed to drop table session: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_period_asset;`); err != nil {
		return fmt.Errorf("failed to drop table backtest_period_asset: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest_period;`); err != nil {
		return fmt.Errorf("failed to drop table backtest_period: %w", err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE IF EXISTS backtest;`); err != nil {
		return fmt.Errorf("failed to drop table backtest: %w", err)
	}

	if _, err := conn.Exec(context.Background(), `CREATE EXTENSION IF NOT EXISTS "uuid-ossp";`); err != nil {
		return fmt.Errorf("failed to create extension uuid-ossp: %w", err)
	}

	if _, err := conn.Exec(context.Background(), `CREATE EXTENSION IF NOT EXISTS btree_gist`); err != nil {
		return fmt.Errorf("failed to create extension btree_gist: %w", err)
	}

	if _, err := conn.Exec(ctx, BacktestTable); err != nil {
		return fmt.Errorf("failed to create table backtest: %w", err)
	}

	if err := migrateBacktestPriceSource(ctx, conn); err != nil {
		return err
	}

	if err := MigrateBacktestProvider(ctx, conn); err != nil {
		return err
	}

	if err := MigrateAutoCloseOnUniverseDrop(ctx, conn); err != nil {
		return err
	}

	if err := MigrateTickerResolutions(ctx, conn); err != nil {
		return err
	}

	if err := MigrateClosedEnd(ctx, conn); err != nil {
		return err
	}

	if err := MigrateMarketsChecked(ctx, conn); err != nil {
		return err
	}

	// Name stays the primary key. The id is the ingestion object key in both
	// auth modes, so a re-create does not read an object left under the name.
	if err := auth.EnsureSurrogateID(ctx, conn, "backtest"); err != nil {
		return err
	}
	if err := MigrateCreateMessageID(ctx, conn); err != nil {
		return err
	}

	if err := createSymbolEvents(ctx, conn); err != nil {
		return err
	}

	if err := createIdentityTables(ctx, conn); err != nil {
		return err
	}

	return createRunTables(ctx, conn)
}

func migrateBacktestPriceSource(ctx context.Context, conn *pgxpool.Pool) error {
	if _, err := conn.Exec(ctx, `ALTER TABLE backtest ADD COLUMN IF NOT EXISTS provider text NOT NULL DEFAULT 'yahoo'`); err != nil {
		return fmt.Errorf("failed to add backtest.provider: %w", err)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE backtest ADD COLUMN IF NOT EXISTS profile text NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("failed to add backtest.profile: %w", err)
	}
	return nil
}

func createIdentityTables(ctx context.Context, conn *pgxpool.Pool) error {
	if _, err := conn.Exec(ctx, InstrumentTable); err != nil {
		return fmt.Errorf("failed to create table instrument: %w", err)
	}
	if _, err := conn.Exec(ctx, AssetSymbolTable); err != nil {
		return fmt.Errorf("failed to create table asset_symbol: %w", err)
	}
	if err := MigrateAssetSymbol(ctx, conn); err != nil {
		return err
	}
	if err := MigrateInstrumentIdentity(ctx, conn); err != nil {
		return err
	}
	if err := MigrateResolverObservation(ctx, conn); err != nil {
		return err
	}
	if err := MigrateProviderSymbol(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, UniverseMemberTable); err != nil {
		return fmt.Errorf("failed to create table universe_member: %w", err)
	}
	if err := MigrateUniverseMember(ctx, conn); err != nil {
		return err
	}
	report, err := securitymaster.Migrate(ctx, conn)
	if text := report.Text(); text != "" {
		log.Printf("security master: %s", text)
	}
	return err
}

func CreateTables(ctx context.Context, conn *pgxpool.Pool) error {
	if _, err := conn.Exec(context.Background(), `CREATE EXTENSION IF NOT EXISTS "uuid-ossp";`); err != nil {
		return fmt.Errorf("failed to create extension uuid-ossp: %w", err)
	}

	if _, err := conn.Exec(context.Background(), `CREATE EXTENSION IF NOT EXISTS btree_gist`); err != nil {
		return fmt.Errorf("failed to create extension btree_gist: %w", err)
	}

	if _, err := conn.Exec(ctx, BacktestTable); err != nil {
		return fmt.Errorf("failed to create table backtest: %w", err)
	}

	if err := migrateBacktestPriceSource(ctx, conn); err != nil {
		return err
	}

	if err := MigrateBacktestProvider(ctx, conn); err != nil {
		return err
	}

	if err := MigrateAutoCloseOnUniverseDrop(ctx, conn); err != nil {
		return err
	}

	if err := MigrateTickerResolutions(ctx, conn); err != nil {
		return err
	}

	if err := MigrateClosedEnd(ctx, conn); err != nil {
		return err
	}

	if err := MigrateMarketsChecked(ctx, conn); err != nil {
		return err
	}

	// Name stays the primary key. The id is the ingestion object key in both
	// auth modes, so a re-create does not read an object left under the name.
	if err := auth.EnsureSurrogateID(ctx, conn, "backtest"); err != nil {
		return err
	}
	if err := MigrateCreateMessageID(ctx, conn); err != nil {
		return err
	}

	if err := createSymbolEvents(ctx, conn); err != nil {
		return err
	}

	if err := createIdentityTables(ctx, conn); err != nil {
		return err
	}

	return createRunTables(ctx, conn)
}

func createRunTables(ctx context.Context, conn *pgxpool.Pool) error {
	if _, err := conn.Exec(ctx, SessionTable); err != nil {
		return fmt.Errorf("failed to create table session: %w", err)
	}
	if err := MigrateSessionBacktest(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, ExecutionTable); err != nil {
		return fmt.Errorf("failed to create table execution: %w", err)
	}
	if err := MigrateExecutionProvider(ctx, conn); err != nil {
		return err
	}
	if err := MigrateExecutionPeriod(ctx, conn); err != nil {
		return err
	}
	if err := MigrateExecutionStatus(ctx, conn); err != nil {
		return err
	}
	// Manifest tables are created once here, under the schema lock.
	// Execution create writes a manifest and does not run this DDL.
	if err := securitymaster.EnsureManifestSchema(ctx, conn); err != nil {
		return err
	}
	// The migrations above fail startup. These two steps do not.
	StartDataSteps(ctx, conn)
	return nil
}

// StartDataSteps runs the startup data steps. A failure is logged, shown
// on /api/health, and retried. It does not stop the broker.
func StartDataSteps(ctx context.Context, conn *pgxpool.Pool) {
	startup.Try(ctx, conn, startup.StepPointProviderSymbols, securitymaster.PointProviderSymbols)
	startup.Try(ctx, conn, startup.StepBackfillManifests, BackfillManifests)
}
