package repository

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
)

// maxManifestSids and maxManifestWindows bound one execution's stored
// manifest. The price-download cap is 10,000 symbols; these sit above a
// real backtest and stop an unbounded sid or window list.
const (
	maxManifestSids    = 20_000
	maxManifestWindows = 500_000
)

// ManifestTooLargeError is a manifest over the sid or window cap. Nothing
// is stored.
type ManifestTooLargeError struct {
	Sids    int
	Windows int
}

func (e *ManifestTooLargeError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("manifest has %d sids and %d windows, over the limit of %d sids and %d windows",
		e.Sids, e.Windows, maxManifestSids, maxManifestWindows)
}

func checkManifestSize(manifest Manifest) error {
	windows := 0
	for _, sid := range manifest.Sids {
		windows += len(sid.Windows)
	}
	if len(manifest.Sids) > maxManifestSids || windows > maxManifestWindows {
		return &ManifestTooLargeError{Sids: len(manifest.Sids), Windows: windows}
	}
	return nil
}

// Manifest is one execution's sid map and the windows it was allowed to see.
type Manifest struct {
	ExecutionID string
	RecordedAt  time.Time
	Source      string
	Sids        []ManifestSid
}

// ManifestSid is one bundle sid.
type ManifestSid struct {
	SID          int
	InstrumentID string
	ListingID    int64
	Windows      []ManifestWindow
}

// ManifestWindow is a half-open [From, To) ticker or provider symbol.
// Provider is empty for a ticker window.
type ManifestWindow struct {
	Kind     string
	Provider string
	Symbol   string
	From     time.Time
	To       *time.Time
}

// PositionRef is one stored order, transaction, or position.
// A pre-P2 row has Symbol and SID and an empty InstrumentID.
type PositionRef struct {
	SID          int
	Symbol       string
	InstrumentID string
	ListingID    int64
	SymbolOnDay  string
}

// BackfillManifests writes manifest_source=backfill for executions that
// have none. An execution whose symbols do not resolve is skipped and
// logged, with its id and the symbols in the cause. The broker still starts.
// The manifests that did resolve are stored. Completion is stored in that
// same transaction, so another broker can see that this step finished.
//
// A pool takes the schema lock first, then the security-master lock, with
// lock_timeout and statement_timeout. Migrate holds only the second, so
// the order cannot deadlock.
func BackfillManifests(ctx context.Context, conn postgres.Query) error {
	if pool, ok := conn.(*pgxpool.Pool); ok {
		return startup.Locked(ctx, pool, func(ctx context.Context, q postgres.Query) error {
			if err := securitymaster.Lock(ctx, q); err != nil {
				return err
			}
			return backfillManifests(ctx, q)
		})
	}
	held, err := stream.SessionHoldsSchemaLock(ctx, conn)
	if err != nil {
		return err
	}
	if !held {
		return errors.New("backfill manifests: schema lock is not held")
	}
	if err := securitymaster.Lock(ctx, conn); err != nil {
		return err
	}
	return backfillManifests(ctx, conn)
}

func backfillManifests(ctx context.Context, conn postgres.Query) error {
	if err := securitymaster.EnsureManifestSchema(ctx, conn); err != nil {
		return err
	}
	ids, err := executionIDsWithoutManifest(ctx, conn)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	planned := make([]Manifest, 0, len(ids))
	for _, id := range ids {
		manifest, err := planManifest(ctx, conn, id, "backfill", now)
		if err != nil {
			var notReady *NotReadyError
			if errors.As(err, &notReady) {
				return err
			}
			log.Error().Str("execution_id", id).Err(err).Msg("backfill skipped an execution whose symbols did not resolve")
			continue
		}
		planned = append(planned, manifest)
	}
	if err := insertManifests(ctx, conn, planned); err != nil {
		return err
	}
	// Same transaction as the rows above. A failed record rolls them back,
	// so a later read cannot see manifests whose completion was not stored.
	return securitymaster.RecordManifestBackfill(ctx, conn)
}

func insertManifests(ctx context.Context, conn postgres.Query, manifests []Manifest) error {
	write := func(ctx context.Context, q postgres.Query) error {
		for _, manifest := range manifests {
			if err := insertManifest(ctx, q, manifest); err != nil {
				return err
			}
		}
		return nil
	}
	begin, ok := conn.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return write(ctx, conn)
	}
	return pgx.BeginFunc(ctx, begin, func(tx pgx.Tx) error {
		return write(ctx, tx)
	})
}

// EnsureRunManifest writes manifest_source=run. A later execution of the
// same backtest copies the earlier manifest, including its recorded_at,
// and does not read identifiers again.
func EnsureRunManifest(ctx context.Context, conn postgres.Query, executionID string) error {
	if err := securitymaster.EnsureManifestSchema(ctx, conn); err != nil {
		return err
	}
	got, found, err := LoadManifest(ctx, conn, executionID)
	if err != nil {
		return err
	}
	if found && got.ExecutionID == executionID {
		return nil
	}
	previous, found, err := previousManifest(ctx, conn, executionID)
	if err != nil {
		return err
	}
	if found {
		return copyManifest(ctx, conn, executionID, previous, nil)
	}
	return buildManifest(ctx, conn, executionID, "run", time.Now().UTC())
}

// CopyManifest writes toID from from, with the same listing and windows.
// sidByInstrument renumbers sids. Nil keeps the sids from has.
// Every instrument is required, and an instrument that is not in from
// is refused. Identifiers are not read.
func CopyManifest(ctx context.Context, conn postgres.Query, toID string, from Manifest, sidByInstrument map[string]int) error {
	return copyManifest(ctx, conn, toID, from, sidByInstrument)
}

// NotReadyError is a run or a result asked for before the startup step
// named by Step has finished. Error is the sentence for that step.
// A missing step is a programmer error.
type NotReadyError struct {
	Step string
}

func (e *NotReadyError) Error() string {
	switch e.Step {
	case startup.StepPointProviderSymbols:
		return usercopy.SymbolsNotPointed()
	case startup.StepBackfillManifests:
		return usercopy.ManifestNotStored()
	default:
		panic("not-ready error has no startup step")
	}
}

// NoManifestError is an execution whose manifest was not stored, after
// startup backfill has finished.
type NoManifestError struct {
	ExecutionID string
}

func (e *NoManifestError) Error() string {
	return fmt.Sprintf("execution %s has no manifest, so its result was not stored", e.ExecutionID)
}

// ResultManifest is the manifest a stored result is read with.
// A manifest that is already stored is returned as it is. An execution
// with none is NotReadyError while a provider symbol has no listing, or
// while Postgres has no stored manifest-backfill completion. Nothing is
// written. A failed read of that completion is returned, so a result is
// not treated as ready.
func ResultManifest(ctx context.Context, conn postgres.Query, executionID string) (Manifest, error) {
	manifest, found, err := LoadManifest(ctx, conn, executionID)
	if err != nil {
		return Manifest{}, err
	}
	if found && len(manifest.Sids) > 0 {
		return manifest, nil
	}
	pointed, err := securitymaster.ProviderSymbolsPointed(ctx, conn)
	if err != nil {
		return Manifest{}, err
	}
	if !pointed {
		return Manifest{}, &NotReadyError{Step: startup.StepPointProviderSymbols}
	}
	finished, err := securitymaster.ManifestBackfillFinished(ctx, conn)
	if err != nil {
		return Manifest{}, err
	}
	if !finished {
		return Manifest{}, &NotReadyError{Step: startup.StepBackfillManifests}
	}
	return Manifest{}, &NoManifestError{ExecutionID: executionID}
}

// LoadManifest reads one execution's manifest. found is false when the
// execution has none.
func LoadManifest(ctx context.Context, conn postgres.Query, executionID string) (Manifest, bool, error) {
	var manifest Manifest
	err := conn.QueryRow(ctx, `
		SELECT execution_id, recorded_at, manifest_source
		  FROM execution_manifest WHERE execution_id = $1`, executionID).Scan(
		&manifest.ExecutionID, &manifest.RecordedAt, &manifest.Source)
	if err != nil {
		if err == pgx.ErrNoRows {
			return Manifest{}, false, nil
		}
		return Manifest{}, false, fmt.Errorf("execution manifest %s: %w", executionID, err)
	}
	sids, err := loadSids(ctx, conn, executionID)
	if err != nil {
		return Manifest{}, false, err
	}
	manifest.Sids = sids
	return manifest, true, nil
}

// ApplyManifest fills instrument_id, listing_id, and symbol_on_day from
// the manifest. Symbol is left as stored. A sid the manifest does not
// have, or a day no ticker window covers, fails the call and names every
// such position. Nothing is written.
//
// This is a helper. Reading a result does not call it. A result stored
// before these fields existed keeps the columns it was written with, and
// a caller that wants them filled passes the rows here.
func ApplyManifest(manifest Manifest, day time.Time, positions []PositionRef) ([]PositionRef, error) {
	day = utcDate(day)
	out := make([]PositionRef, len(positions))
	var causes []string
	for i, position := range positions {
		out[i] = position
		sid, ok := sidByNumber(manifest, position.SID)
		if !ok {
			causes = append(causes, fmt.Sprintf("sid %d has no manifest row", position.SID))
			continue
		}
		if position.InstrumentID != "" && position.InstrumentID != sid.InstrumentID {
			causes = append(causes, fmt.Sprintf("sid %d instrument %s does not match manifest %s",
				position.SID, position.InstrumentID, sid.InstrumentID))
			continue
		}
		onDay, err := tickerOn(sid, day)
		if err != nil {
			causes = append(causes, err.Error())
			continue
		}
		if !windowHasSymbol(sid, position.Symbol) {
			causes = append(causes, fmt.Sprintf("sid %d symbol %s is not in the manifest", position.SID, position.Symbol))
			continue
		}
		out[i].InstrumentID = sid.InstrumentID
		out[i].ListingID = sid.ListingID
		out[i].SymbolOnDay = onDay
	}
	if len(causes) > 0 {
		sort.Strings(causes)
		return nil, fmt.Errorf("manifest %s: %s", manifest.ExecutionID, strings.Join(causes, "; "))
	}
	return out, nil
}

func executionIDsWithoutManifest(ctx context.Context, conn postgres.Query) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT e.id FROM backtest_execution e
		 WHERE NOT EXISTS (
			SELECT 1 FROM execution_manifest m WHERE m.execution_id = e.id)
		 ORDER BY e.id`)
	if err != nil {
		return nil, fmt.Errorf("execution manifest: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("execution manifest: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("execution manifest: %w", err)
	}
	return ids, nil
}

func previousManifest(ctx context.Context, conn postgres.Query, executionID string) (Manifest, bool, error) {
	info, err := loadExecution(ctx, conn, executionID)
	if err != nil {
		return Manifest{}, false, err
	}
	var previous string
	err = conn.QueryRow(ctx, `
		SELECT m.execution_id
		  FROM execution_manifest m
		  JOIN backtest_execution e ON e.id = m.execution_id
		  JOIN session s ON s.id = e.session
		  JOIN backtest_execution cur ON cur.id = $1
		  JOIN session cur_s ON cur_s.id = cur.session
		 WHERE m.execution_id <> $1
		   AND `+info.sameBacktest+`
		 ORDER BY m.recorded_at, m.execution_id
		 LIMIT 1`, executionID).Scan(&previous)
	if err != nil {
		if err == pgx.ErrNoRows {
			return Manifest{}, false, nil
		}
		return Manifest{}, false, fmt.Errorf("execution manifest %s: %w", executionID, err)
	}
	return LoadManifest(ctx, conn, previous)
}

type execInfo struct {
	id           string
	backtestName string
	backtestID   string
	provider     string
	start        time.Time
	sameBacktest string
}

func loadExecution(ctx context.Context, conn postgres.Query, executionID string) (execInfo, error) {
	join, idExpr, same, err := backtestJoin(ctx, conn)
	if err != nil {
		return execInfo{}, err
	}
	var info execInfo
	err = conn.QueryRow(ctx, fmt.Sprintf(`
		SELECT e.id, b.name, %s, e.provider, e.start_date
		  FROM backtest_execution e
		  JOIN session s ON s.id = e.session
		  %s
		 WHERE e.id = $1`, idExpr, join), executionID).Scan(
		&info.id, &info.backtestName, &info.backtestID, &info.provider, &info.start)
	if err != nil {
		return execInfo{}, fmt.Errorf("execution %s: %w", executionID, err)
	}
	info.sameBacktest = same
	return info, nil
}

func backtestJoin(ctx context.Context, conn postgres.Query) (join, idExpr, same string, err error) {
	hasName, err := auth.ColumnExists(ctx, conn, "session", "backtest")
	if err != nil {
		return "", "", "", err
	}
	hasSessionID, err := auth.ColumnExists(ctx, conn, "session", "backtest_id")
	if err != nil {
		return "", "", "", err
	}
	hasBacktestID, err := auth.ColumnExists(ctx, conn, "backtest", "id")
	if err != nil {
		return "", "", "", err
	}
	switch {
	case environment.GetAuthEnabled() && hasSessionID:
		join = `JOIN backtest b ON b.id = s.backtest_id`
		same = `s.backtest_id = cur_s.backtest_id`
	case hasName:
		join = `JOIN backtest b ON b.name = s.backtest`
		same = `s.backtest = cur_s.backtest`
	case hasSessionID:
		join = `JOIN backtest b ON b.id = s.backtest_id`
		same = `s.backtest_id = cur_s.backtest_id`
	default:
		return "", "", "", fmt.Errorf("execution manifest: session has no backtest")
	}
	idExpr = `b.name`
	if hasBacktestID {
		idExpr = `b.id::text`
	}
	return join, idExpr, same, nil
}
