package startup

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/stream"
)

const (
	// LockTimeoutDefault is how long a startup data step waits for a table
	// lock. A held lock fails the step so broker startup can continue.
	LockTimeoutDefault = "5s"

	// StatementTimeoutDefault bounds the step's SQL once the lock is held.
	// It stays under the broker's 120s startup probe so a stuck statement
	// ends and the process can come up.
	StatementTimeoutDefault = "60s"

	retryInitialDefault = time.Second
	retryMaxDefault     = 30 * time.Second

	// SchemaLockWaitDefault is how long one startup data step waits for
	// the schema lock. Several steps at this bound stay under the 120s
	// startup probe. Schema migrations keep their own longer wait.
	SchemaLockWaitDefault = 5 * time.Second
)

// Health step names. They stay stable so a status reader can name the step
// that has not finished.
const (
	StepPointProviderSymbols = "point_provider_symbols"
	StepBackfillManifests    = "backfill_manifests"

	// DegradedStatus is the health status while a startup data step has not finished.
	DegradedStatus = "degraded"

	// StatePending is a step whose first attempt has not recorded a result.
	StatePending = "pending"
	// StateFailed is a step whose latest attempt failed. The cause is logged.
	StateFailed = "failed"
)

// LockTimeout and StatementTimeout are Postgres interval strings, read when
// a step starts. Tests shorten them. RetryInitial doubles up to RetryMax.
var (
	LockTimeout      = LockTimeoutDefault
	StatementTimeout = StatementTimeoutDefault
	SchemaLockWait   = SchemaLockWaitDefault
	RetryInitial     = retryInitialDefault
	RetryMax         = retryMaxDefault
)

// Step is one startup data step /api/health has not finished. State is
// pending or failed. The database error stays in the server log.
type Step struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type stepState struct {
	state string
	db    string
	at    time.Time
}

var (
	statusMu sync.Mutex
	status   = map[string]stepState{}
	retrying = map[string]struct{}{}
	retries  sync.WaitGroup
)

// Locked runs fn under the stream schema advisory lock, on the connection
// that holds it, inside one transaction. The wait is SchemaLockWait, so a
// held lock fails this attempt instead of sitting through the startup
// probe. set_config is local to the transaction. fn then takes the
// security-master lock: Migrate and Down take only that lock, and this
// function already holds the schema lock, so the order cannot deadlock.
func Locked(ctx context.Context, pool *pgxpool.Pool, fn func(context.Context, postgres.Query) error) error {
	return stream.WithSchemaLockFor(ctx, pool, SchemaLockWait, func(c *pgxpool.Conn) error {
		return pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx,
				`SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)`,
				LockTimeout, StatementTimeout); err != nil {
				return fmt.Errorf("set startup timeouts: %w", err)
			}
			return fn(ctx, tx)
		})
	})
}

// Try runs one startup data step. A failure is logged, recorded for
// /api/health, and retried in the background until it succeeds or ctx is
// canceled. The caller still starts the broker. A failure from an attempt
// that overlapped a later success does not undo that success.
func Try(ctx context.Context, pool *pgxpool.Pool, name string, fn func(context.Context, postgres.Query) error) {
	started := time.Now()
	db := databaseName(pool)
	// Pending until this attempt records a result, so health is not ok
	// while the step is still running. A step that already finished on
	// this database is left done: finance runs this after backtest.
	if !begin(name, db) {
		return
	}
	err := fn(ctx, pool)
	if err == nil {
		finish(name, db, started, true)
		return
	}
	if !finish(name, db, started, false) {
		return
	}
	log.Error().Str("step", name).Err(err).Msg("startup step failed, retrying")
	if ctx.Err() != nil {
		return
	}
	schedule(ctx, pool, name, fn)
}

// Snapshot is the startup steps /api/health reports. ok is false while any
// recorded step has not succeeded. Finished steps are omitted. An empty
// process has no steps.
func Snapshot() (ok bool, steps []Step) {
	statusMu.Lock()
	defer statusMu.Unlock()
	if len(status) == 0 {
		return true, nil
	}
	names := make([]string, 0, len(status))
	for name := range status {
		names = append(names, name)
	}
	sort.Strings(names)
	ok = true
	for _, name := range names {
		state := status[name]
		if state.state == stateDone {
			continue
		}
		ok = false
		steps = append(steps, Step{Name: name, State: state.state})
	}
	return ok, steps
}

// Begin records name as pending, before its attempt has a result.
// It does not reopen a step that is already done, and reports false then.
func Begin(name string) bool {
	return begin(name, "")
}

// begin is Begin for one database. A finished step on that database stays
// done. A different database still runs: tests rebuild a fresh database
// in the same process.
func begin(name, db string) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	if cur, ok := status[name]; ok && cur.state == stateDone && cur.db == db {
		return false
	}
	status[name] = stepState{state: StatePending, db: db, at: time.Now()}
	return true
}

func databaseName(pool *pgxpool.Pool) string {
	if pool == nil || pool.Config() == nil || pool.Config().ConnConfig == nil {
		return ""
	}
	return pool.Config().ConnConfig.Database
}

// Unfinished reports that name was started and has not succeeded.
// A step that has not been started is finished as far as callers that
// have not registered it are concerned.
func Unfinished(name string) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	state, ok := status[name]
	if !ok {
		return false
	}
	return state.state != stateDone
}

// Report records a step result. A nil error is success. Tests use it.
func Report(name string, err error) {
	finish(name, "", time.Now(), err == nil)
}

// Reset clears recorded steps. It does not stop a retry; cancel that
// context and Wait.
func Reset() {
	statusMu.Lock()
	defer statusMu.Unlock()
	status = map[string]stepState{}
}

// Wait blocks until background retries have returned.
func Wait() {
	retries.Wait()
}

const stateDone = "done"

// finish records the attempt that began at started. A failure is ignored
// when a success was recorded after that attempt began, so an overlapping
// caller cannot put a finished step back to not done.
func finish(name, db string, started time.Time, done bool) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	cur, ok := status[name]
	if !done && ok && cur.state == stateDone && cur.db == db && cur.at.After(started) {
		return false
	}
	state := stateDone
	if !done {
		state = StateFailed
	}
	if db == "" && ok {
		db = cur.db
	}
	status[name] = stepState{state: state, db: db, at: time.Now()}
	return true
}

func schedule(ctx context.Context, pool *pgxpool.Pool, name string, fn func(context.Context, postgres.Query) error) {
	statusMu.Lock()
	if _, ok := retrying[name]; ok {
		statusMu.Unlock()
		return
	}
	retrying[name] = struct{}{}
	retries.Add(1)
	statusMu.Unlock()
	go func() {
		defer retries.Done()
		defer func() {
			statusMu.Lock()
			delete(retrying, name)
			statusMu.Unlock()
		}()
		retry(ctx, pool, name, fn)
	}()
}

// retry runs until the step succeeds or ctx is canceled. The wait starts at
// RetryInitial and doubles up to RetryMax, so a stuck lock does not spin.
func retry(ctx context.Context, pool *pgxpool.Pool, name string, fn func(context.Context, postgres.Query) error) {
	delay := RetryInitial
	for {
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		started := time.Now()
		db := databaseName(pool)
		err := fn(ctx, pool)
		if err == nil {
			log.Info().Str("step", name).Msg("startup step finished")
			finish(name, db, started, true)
			return
		}
		if ctx.Err() != nil {
			return
		}
		if !finish(name, db, started, false) {
			return
		}
		log.Error().Str("step", name).Err(err).Msg("startup step failed, retrying")
		delay = nextDelay(delay)
	}
}

func nextDelay(current time.Duration) time.Duration {
	next := current * 2
	if next <= 0 || next > RetryMax {
		next = RetryMax
	}
	// A fifth of the wait, so two brokers do not retry on the same tick.
	// The result stays at or under RetryMax.
	span := next / 5
	if span <= 0 || next == RetryMax {
		return next
	}
	jitter := time.Duration(rand.Int64N(int64(span)))
	if next+jitter > RetryMax {
		return RetryMax
	}
	return next + jitter
}
