package backtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
)

// GetResult reads the shared pool and leaves it open for the next call.
func TestGetResultLeavesTheSharedPoolOpen(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))

	client := servicePb.NewMockEngineSessionClient(t)
	session := &ZipelineSession{client: client, pool: pool}
	_, err = session.GetResult(ctx, "missing-execution")
	require.Error(t, err)
	require.NoError(t, pool.Ping(ctx))
	client.AssertNotCalled(t, "GetResult", mock.Anything, mock.Anything)

	_, err = session.GetResult(ctx, "missing-execution")
	require.Error(t, err)
	require.NoError(t, pool.Ping(ctx))
}
