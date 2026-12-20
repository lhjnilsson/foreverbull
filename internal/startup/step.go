package startup

import (
	"context"
	"errors"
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
	id    databaseID
	at    time.Time
}

// databaseID names one Postgres database. A finished startup step stays
// done only when the server address, port, database name, and oid all
// match. The name alone is not an identity: another server can use it,
// and a database that was dropped and created again keeps the name and
// gets a new oid.
type databaseID struct {
	host string
	port uint16
	name string
	oid  uint32
}

func (id databaseID) complete() bool {
	return id.host != "" && id.port != 0 && id.name != "" && id.oid != 0
}

func sameDatabase(recorded, current databaseID) bool {
	return recorded.complete() && recorded == current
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
	id, err := databaseIdentity(ctx, pool)
	if err != nil {
		// A finished step names its database. An attempt that cannot
		// read an identity must not clear that, and must not run.
		if knownDone(name) {
			log.Error().Str("step", name).Err(err).Msg("startup step could not read its database")
			return
		}
		if !finish(name, databaseID{}, started, false) {
			return
		}
		log.Error().Str("step", name).Err(err).Msg("startup step failed, retrying")
		if ctx.Err() != nil {
			return
		}
		schedule(ctx, pool, name, fn)
		return
	}
	// Pending until this attempt records a result, so health is not ok
	// while the step is still running. A step that already finished on
	// this database is left done: finance runs this after backtest.
	if !begin(name, id) {
		return
	}
	err = fn(ctx, pool)
	if err == nil {
		finish(name, id, started, true)
		return
	}
	if !finish(name, id, started, false) {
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
// It does not carry a database identity, so it does not match a step
// that already finished on a known database.
func Begin(name string) bool {
	return begin(name, databaseID{})
}

// begin records name as pending for id. A finished step stays done only
// when id is that same database. A different server, port, name, or oid
// still runs: tests rebuild a fresh database in the same process.
func begin(name string, id databaseID) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	if cur, ok := status[name]; ok && cur.state == stateDone && sameDatabase(cur.id, id) {
		return false
	}
	status[name] = stepState{state: StatePending, id: id, at: time.Now()}
	return true
}

// databaseIdentity reads the server address, port, database name, and oid.
// A missing pool or a missing value is an error. Nothing is filled in.
func databaseIdentity(ctx context.Context, pool *pgxpool.Pool) (databaseID, error) {
	if pool == nil {
		return databaseID{}, errors.New("startup step: postgres pool is missing")
	}
	var id databaseID
	var port int32
	err := pool.QueryRow(ctx, `
		SELECT d.datname, d.oid, host(inet_server_addr()), inet_server_port()
		  FROM pg_database d
		 WHERE d.datname = current_database()`).Scan(&id.name, &id.oid, &id.host, &port)
	if err != nil {
		return databaseID{}, fmt.Errorf("startup step: read database identity: %w", err)
	}
	if id.host == "" || id.name == "" || id.oid == 0 || port <= 0 || port > 65535 {
		return databaseID{}, errors.New("startup step: database identity is incomplete")
	}
	id.port = uint16(port)
	return id, nil
}

func knownDone(name string) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	cur, ok := status[name]
	return ok && cur.state == stateDone && cur.id.complete()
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
	finish(name, databaseID{}, time.Now(), err == nil)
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
func finish(name string, id databaseID, started time.Time, done bool) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	cur, ok := status[name]
	if !done && ok && cur.state == stateDone && cur.at.After(started) && (sameDatabase(cur.id, id) || !id.complete()) {
		return false
	}
	state := stateDone
	if !done {
		state = StateFailed
	}
	status[name] = stepState{state: state, id: id, at: time.Now()}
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
		id, err := databaseIdentity(ctx, pool)
		if err != nil {
			if knownDone(name) {
				log.Error().Str("step", name).Err(err).Msg("startup step could not read its database")
				return
			}
			if !finish(name, databaseID{}, started, false) {
				return
			}
			log.Error().Str("step", name).Err(err).Msg("startup step failed, retrying")
			delay = nextDelay(delay)
			continue
		}
		err = fn(ctx, pool)
		if err == nil {
			log.Info().Str("step", name).Msg("startup step finished")
			finish(name, id, started, true)
			return
		}
		if ctx.Err() != nil {
			return
		}
		if !finish(name, id, started, false) {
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
