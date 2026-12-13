package finance

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
)

func passDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	_, err = pool.Exec(context.Background(), `
		INSERT INTO instrument (id, isin, name) VALUES ('US0378331005', 'US0378331005', 'Apple')`)
	require.NoError(t, err)
	return pool
}

type gateMapper struct {
	started chan struct{}
}

func (m gateMapper) MapISIN(ctx context.Context, _ string) (securitymaster.ISINHit, error) {
	select {
	case <-m.started:
	default:
		close(m.started)
	}
	<-ctx.Done()
	return securitymaster.ISINHit{}, ctx.Err()
}

func TestStartupPassStopsWhenTheContextIsCancelled(t *testing.T) {
	pool := passDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		runSecurityMaster(ctx, pool, gateMapper{started: started})
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass did not reach OpenFIGI")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("cancelling the pass did not stop it")
	}
}

func TestStartupPassObeysItsDeadline(t *testing.T) {
	pool := passDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	runSecurityMaster(ctx, pool, gateMapper{started: make(chan struct{})})
}

type outageMapper struct{ asked int }

func (m *outageMapper) MapBatch(_ context.Context, isins []string) ([]securitymaster.BatchHit, error) {
	m.asked = len(isins)
	if len(isins) == 0 {
		return nil, nil
	}
	return []securitymaster.BatchHit{{ISIN: isins[0], Err: context.DeadlineExceeded}}, nil
}

func (m *outageMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	m.asked++
	return securitymaster.ISINHit{}, context.DeadlineExceeded
}

func TestStartupPassLogsAnOutageAndDoesNotExit(t *testing.T) {
	pool := passDB(t)
	_, err := pool.Exec(context.Background(), `
		INSERT INTO instrument (id, isin, name) VALUES ('US5949181045', 'US5949181045', 'Microsoft')`)
	require.NoError(t, err)
	var exited bool
	previous := exitProcess
	exitProcess = func(int) { exited = true }
	t.Cleanup(func() { exitProcess = previous })
	mapper := &outageMapper{}
	runSecurityMaster(context.Background(), pool, mapper)
	require.False(t, exited)
	require.Equal(t, 2, mapper.asked)
	var failed int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM isin_map_status WHERE status = 'failed'`).Scan(&failed))
	require.Equal(t, 2, failed)
}

func TestStartupPassExitsOnARejectedKey(t *testing.T) {
	pool := passDB(t)
	var code int
	previous := exitProcess
	exitProcess = func(c int) { code = c }
	t.Cleanup(func() { exitProcess = previous })
	runSecurityMaster(context.Background(), pool, keyMapper{})
	require.Equal(t, 1, code)
}

type keyMapper struct{}

func (keyMapper) MapISIN(context.Context, string) (securitymaster.ISINHit, error) {
	return securitymaster.ISINHit{}, securitymaster.ErrKeyRejected
}
