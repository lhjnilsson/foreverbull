package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/internal/web"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
)

func TestConcurrentStartupStepsFinishOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	pool := newStartupPool(t)
	listed := seedStartupBook(t, ctx, pool, "once", "US0378331005", "AAPL")
	_, err := pool.Exec(ctx, `UPDATE provider_symbol SET listing_id = NULL WHERE instrument_id = $1`, listed.instrument)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_listing_fkey;
		ALTER TABLE provider_symbol DROP CONSTRAINT IF EXISTS provider_symbol_listing_no_overlap`)
	require.NoError(t, err)
	startup.Reset()
	logs := captureStartupLog(t)
	t.Cleanup(func() {
		stopStartupSteps(cancel)
		startup.Reset()
	})

	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			StartDataSteps(ctx, pool)
		}()
	}
	wg.Wait()

	require.NotContains(t, logs.String(), "startup step failed")
	require.Equal(t, 1, manifestCount(t, ctx, pool, listed.execution))
	require.Equal(t, 1, constraintCount(t, ctx, pool, "provider_symbol_listing_fkey"))
	require.Equal(t, 1, constraintCount(t, ctx, pool, "provider_symbol_listing_no_overlap"))
	require.Equal(t, listed.listing, listingID(t, ctx, pool, listed.instrument))
	require.JSONEq(t, `{"ok":true}`, healthBody(t))
}

func TestStartupStepTimesOutOnAHeldTableLockAndRetries(t *testing.T) {
	t.Run("provider symbols", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pool := newStartupPool(t)
		listed := seedListed(t, ctx, pool, "US0378331005", "AAPL", "Apple")
		_, err := pool.Exec(ctx, `
			INSERT INTO provider_symbol (instrument_id, listing_id, provider, symbol, from_date, evidence)
			VALUES ($1, $2, 'yahoo', 'AAPL', '2010-01-01', 'migration')`, listed.instrument, listed.listing)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `UPDATE provider_symbol SET listing_id = NULL WHERE instrument_id = $1`, listed.instrument)
		require.NoError(t, err)
		setShortStartupTiming(t)
		logs := captureStartupLog(t)
		_, tx := lockTable(t, ctx, pool, "provider_symbol")
		t.Cleanup(func() {
			stopStartupSteps(cancel)
			startup.Reset()
		})

		start := time.Now()
		StartDataSteps(ctx, pool)
		require.Less(t, time.Since(start), 4*time.Second)

		var during *int64
		require.NoError(t, tx.QueryRow(ctx, `SELECT listing_id FROM provider_symbol WHERE instrument_id = $1`, listed.instrument).Scan(&during))
		require.Nil(t, during)
		assertStepFailed(t, logs, startup.StepPointProviderSymbols)
		require.NoError(t, tx.Rollback(ctx))

		waitForStep(t, startup.StepPointProviderSymbols)
		requireStartupFinished(t, logs, startup.StepPointProviderSymbols)
		require.Equal(t, listed.listing, listingID(t, ctx, pool, listed.instrument))
	})

	t.Run("manifest backfill", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pool := newStartupPool(t)
		listed := seedStartupBook(t, ctx, pool, "held", "US5949181045", "MSFT")
		require.Equal(t, 0, manifestCount(t, ctx, pool, listed.execution))
		setShortStartupTiming(t)
		logs := captureStartupLog(t)
		_, tx := lockTable(t, ctx, pool, "backtest_execution")
		t.Cleanup(func() {
			stopStartupSteps(cancel)
			startup.Reset()
		})

		start := time.Now()
		StartDataSteps(ctx, pool)
		require.Less(t, time.Since(start), 4*time.Second)

		var n int
		require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM execution_manifest WHERE execution_id = $1`, listed.execution).Scan(&n))
		require.Equal(t, 0, n)
		assertStepFailed(t, logs, startup.StepBackfillManifests)
		require.NoError(t, tx.Rollback(ctx))

		waitForStep(t, startup.StepBackfillManifests)
		requireStartupFinished(t, logs, startup.StepBackfillManifests)
		require.Equal(t, 1, manifestCount(t, ctx, pool, listed.execution))
	})
}

type startupBook struct {
	instrument string
	listing    int64
	execution  string
}

func newStartupPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	startup.Reset()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(context.Background(), pool))
	return pool
}

func seedStartupBook(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name, isin, symbol string) startupBook {
	t.Helper()
	listed := seedListed(t, ctx, pool, isin, symbol, name)
	_, _, err := (&Backtest{Conn: pool}).Create(ctx, &backtest.Backtest{
		Name: name, Benchmark: symbol, Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: symbol, Enabled: true}},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, name)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO provider_symbol (instrument_id, listing_id, provider, symbol, from_date, evidence)
		VALUES ($1, $2, 'yahoo', $3, '2010-01-01', 'migration')`, listed.instrument, listed.listing, symbol)
	require.NoError(t, err)
	var execution string
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO backtest_execution (session, start_date, end_date, provider, status)
		VALUES ($1, '2024-01-02', '2024-06-28', 'yahoo', 'running')
		RETURNING id`, session.GetId()).Scan(&execution))
	return startupBook{instrument: listed.instrument, listing: listed.listing, execution: execution}
}

func setShortStartupTiming(t *testing.T) {
	t.Helper()
	lock, stmt := startup.LockTimeout, startup.StatementTimeout
	initial, max := startup.RetryInitial, startup.RetryMax
	startup.LockTimeout = "1s"
	startup.StatementTimeout = "30s"
	startup.RetryInitial = 2 * time.Second
	startup.RetryMax = 2 * time.Second
	startup.Reset()
	t.Cleanup(func() {
		startup.LockTimeout = lock
		startup.StatementTimeout = stmt
		startup.RetryInitial = initial
		startup.RetryMax = max
	})
}

func lockTable(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) (*pgxpool.Conn, pgx.Tx) {
	t.Helper()
	statement := ""
	switch table {
	case "provider_symbol":
		statement = `LOCK TABLE provider_symbol IN ACCESS EXCLUSIVE MODE`
	case "backtest_execution":
		statement = `LOCK TABLE backtest_execution IN ACCESS EXCLUSIVE MODE`
	default:
		t.Fatalf("unknown table %s", table)
	}
	holder, err := pool.Acquire(ctx)
	require.NoError(t, err)
	tx, err := holder.Begin(ctx)
	if err != nil {
		holder.Release()
		require.NoError(t, err)
	}
	if _, err = tx.Exec(ctx, statement); err != nil {
		_ = tx.Rollback(ctx)
		holder.Release()
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_ = tx.Rollback(context.Background())
		holder.Release()
	})
	return holder, tx
}

// syncLog is a zerolog sink. Startup retries log from several goroutines,
// and bytes.Buffer is not safe for that.
type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncLog) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncLog) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *syncLog) bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.buf.Bytes()...)
}

func captureStartupLog(t *testing.T) *syncLog {
	t.Helper()
	logs := &syncLog{}
	previous := log.Logger
	previousLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	log.Logger = zerolog.New(logs).Level(zerolog.InfoLevel)
	t.Cleanup(func() {
		log.Logger = previous
		zerolog.SetGlobalLevel(previousLevel)
	})
	return logs
}

// stopStartupSteps cancels the retries a test started and waits until they
// have returned, so they cannot log after the test replaces the logger.
func stopStartupSteps(cancel context.CancelFunc) {
	cancel()
	startup.Wait()
}

func assertStepFailed(t *testing.T, logs *syncLog, name string) {
	t.Helper()
	ok, steps, status := readHealth(t)
	require.False(t, ok)
	require.Equal(t, startup.DegradedStatus, status)
	step := findStep(t, steps, name)
	require.Equal(t, startup.StateFailed, step.State)
	entry := requireLogMessage(t, logs, "startup step failed, retrying")
	require.Equal(t, name, entry["step"])
	require.Contains(t, entry["error"], "lock timeout")
}

func requireStartupFinished(t *testing.T, logs *syncLog, name string) {
	t.Helper()
	var matched bool
	for _, entry := range logEntries(t, logs) {
		if entry["message"] != "startup step finished" || entry["step"] != name {
			continue
		}
		matched = true
	}
	require.True(t, matched, "no startup step finished log for %s in %s", name, logs.String())
}

func waitForStep(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		ok, steps, status := readHealth(t)
		if ok && status == "" && len(steps) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	ok, steps, status := readHealth(t)
	t.Fatalf("step %s still not done: ok=%v status=%s steps=%+v", name, ok, status, steps)
}

func TestStartDataStepsReturnWithinStartupProbeWhileSchemaLockIsHeld(t *testing.T) {
	require.Equal(t, 5*time.Second, startup.SchemaLockWaitDefault)
	require.Less(t, 4*startup.SchemaLockWaitDefault, 120*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	pool := newStartupPool(t)
	startup.Reset()
	logs := captureStartupLog(t)
	holder, err := pool.Acquire(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.LockSchema(ctx, holder))
	t.Cleanup(func() {
		stopStartupSteps(cancel)
		_ = stream.UnlockSchema(context.Background(), holder)
		holder.Release()
		startup.Reset()
	})

	start := time.Now()
	StartDataSteps(ctx, pool)
	securitymaster.StartPointProviderSymbols(ctx, pool)
	elapsed := time.Since(start)
	require.Less(t, elapsed, 25*time.Second, "a held schema lock must not consume the 120s startup probe")
	require.Less(t, elapsed, 120*time.Second)

	ok, steps, status := readHealth(t)
	require.False(t, ok)
	require.Equal(t, startup.DegradedStatus, status)
	for _, name := range []string{startup.StepPointProviderSymbols, startup.StepBackfillManifests} {
		step := findStep(t, steps, name)
		require.Equal(t, startup.StateFailed, step.State)
	}
	entry := requireLogMessage(t, logs, "startup step failed, retrying")
	require.NotEmpty(t, entry["step"])
	require.NotEmpty(t, entry["error"])
	stopStartupSteps(cancel)
}

func TestSecondTryDoesNotReopenAFinishedStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pool := newStartupPool(t)
	startup.Reset()
	t.Cleanup(func() {
		stopStartupSteps(cancel)
		startup.Reset()
	})

	var calls int
	startup.Try(ctx, pool, startup.StepPointProviderSymbols, func(ctx context.Context, q postgres.Query) error {
		calls++
		db, ok := q.(*pgxpool.Pool)
		if !ok {
			return errors.New("startup step: postgres pool is missing")
		}
		return startup.Locked(ctx, db, func(ctx context.Context, tx postgres.Query) error {
			var one int
			if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
				return err
			}
			if one != 1 {
				return errors.New("startup probe read a value other than 1")
			}
			return nil
		})
	})
	require.Equal(t, 1, calls)
	require.JSONEq(t, `{"ok":true}`, healthBody(t))

	holder, err := pool.Acquire(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.LockSchema(ctx, holder))
	t.Cleanup(func() {
		_ = stream.UnlockSchema(context.Background(), holder)
		holder.Release()
	})
	same, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(same.Close)

	start := time.Now()
	startup.Try(ctx, same, startup.StepPointProviderSymbols, func(context.Context, postgres.Query) error {
		calls++
		return errors.New("schema lock is held")
	})
	require.Equal(t, 1, calls)
	require.Less(t, time.Since(start), startup.SchemaLockWaitDefault)
	require.JSONEq(t, `{"ok":true}`, healthBody(t))
	require.False(t, startup.Unfinished(startup.StepPointProviderSymbols))
}

func TestEnsureManifestSchemaRunsUnderTheSchemaLock(t *testing.T) {
	ctx := context.Background()
	pool := newStartupPool(t)
	require.NoError(t, securitymaster.DropManifest(ctx, pool))

	holder, err := pool.Acquire(ctx)
	require.NoError(t, err)
	t.Cleanup(holder.Release)
	tx, err := holder.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })

	err = securitymaster.EnsureManifestSchema(ctx, tx)
	require.ErrorContains(t, err, "schema lock is not held")
	require.False(t, manifestTableExists(t, ctx, pool))

	require.NoError(t, securitymaster.EnsureManifestSchema(ctx, pool))
	require.True(t, manifestTableExists(t, ctx, pool))
	require.NoError(t, securitymaster.EnsureManifestSchema(ctx, tx))
}

func manifestTableExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool) bool {
	t.Helper()
	var present bool
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			 WHERE table_schema = current_schema()
			   AND table_name = 'execution_manifest')`).Scan(&present))
	return present
}

func TestStartupStepWaitsForSecurityMigrateLock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		startup.Wait()
		startup.Reset()
	})
	pool := newStartupPool(t)
	startup.Reset()

	holder, err := pool.Acquire(ctx)
	require.NoError(t, err)
	t.Cleanup(holder.Release)
	tx, err := holder.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	require.NoError(t, securitymaster.Lock(ctx, tx))

	done := make(chan error, 1)
	go func() {
		done <- securitymaster.PointProviderSymbols(ctx, pool)
	}()
	waitForSecurityWaiter(t, ctx, pool)

	select {
	case err := <-done:
		t.Fatalf("step finished while the security master lock was held: %v", err)
	default:
	}
	require.NoError(t, tx.Rollback(ctx))

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("step did not finish after the security master lock was released")
	}
}

func waitForSecurityWaiter(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks
			 WHERE locktype = 'advisory' AND NOT granted
			   AND classid = ($1::bigint >> 32)::oid
			   AND objid = ($1::bigint & 4294967295)::oid
			   AND objsubid = 1`, securitymaster.SecurityLockKey).Scan(&waiting)
		require.NoError(t, err)
		if waiting >= 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("startup step did not wait for the security master lock")
}

func healthBody(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	web.NewMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func readHealth(t *testing.T) (bool, []startup.Step, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	web.NewMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		OK     bool           `json:"ok"`
		Status string         `json:"status"`
		Steps  []startup.Step `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body.OK, body.Steps, body.Status
}

func logEntries(t *testing.T, buf *syncLog) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(buf.bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var entry map[string]any
		require.NoError(t, json.Unmarshal(line, &entry), string(line))
		entries = append(entries, entry)
	}
	return entries
}

func requireLogMessage(t *testing.T, buf *syncLog, message string) map[string]any {
	t.Helper()
	for _, entry := range logEntries(t, buf) {
		if entry["message"] == message {
			return entry
		}
	}
	t.Fatalf("no log message %q in %s", message, buf.String())
	return nil
}

func findStep(t *testing.T, steps []startup.Step, name string) startup.Step {
	t.Helper()
	step, found := lookupStep(steps, name)
	require.True(t, found, "health has no step %s in %+v", name, steps)
	return step
}

func lookupStep(steps []startup.Step, name string) (startup.Step, bool) {
	for _, step := range steps {
		if step.Name == name {
			return step, true
		}
	}
	return startup.Step{}, false
}

func manifestCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, execution string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM execution_manifest WHERE execution_id = $1`, execution).Scan(&n))
	return n
}

func constraintCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE conname = $1`, name).Scan(&n))
	return n
}

func listingID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, instrument string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT listing_id FROM provider_symbol WHERE instrument_id = $1`, instrument).Scan(&id))
	return id
}
