package api

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	service "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy/service"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
)

func TestCreateStrategyAuth(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	editorCtx := auth.WithAccount(ctx, editor)

	t.Run("blank name", func(t *testing.T) {
		_, err := server.CreateStrategy(editorCtx, &servicePb.CreateStrategyRequest{Name: "   "})
		requireStatus(t, err, codes.InvalidArgument, "name is required")
		require.Equal(t, 0, strategyCount(t, pool))
	})

	t.Run("unauthenticated", func(t *testing.T) {
		_, err := server.CreateStrategy(ctx, &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		requireStatus(t, err, codes.Unauthenticated, "unauthorized")
	})

	t.Run("viewer cannot create", func(t *testing.T) {
		viewerID := insertExperimentAccount(t, ctx, pool, auth.RoleViewer, "viewer")
		_, err := server.CreateStrategy(auth.WithAccount(ctx, auth.Account{ID: viewerID, Role: auth.RoleViewer}),
			&servicePb.CreateStrategyRequest{Name: "mean-rev"})
		requireStatus(t, err, codes.PermissionDenied, "forbidden")
		require.Equal(t, 0, strategyCount(t, pool))
	})

	var strategyID string
	t.Run("caller owns the row", func(t *testing.T) {
		description := " mean reversion "
		rsp, err := server.CreateStrategy(editorCtx, &servicePb.CreateStrategyRequest{
			Name:        " mean-rev ",
			Description: &description,
		})
		require.NoError(t, err)
		got := rsp.GetStrategy()
		require.Equal(t, "mean-rev", got.GetName())
		require.Equal(t, "mean reversion", got.GetDescription())
		require.Equal(t, "editor", got.GetOwnerLogin())
		require.NotEmpty(t, got.GetId())
		strategyID = got.GetId()

		var ownerID string
		err = pool.QueryRow(ctx, `SELECT owner_id FROM strategy WHERE id = $1`, strategyID).Scan(&ownerID)
		require.NoError(t, err)
		require.Equal(t, editor.ID, ownerID)
	})

	t.Run("duplicate name", func(t *testing.T) {
		_, err := server.CreateStrategy(editorCtx, &servicePb.CreateStrategyRequest{Name: "mean-rev"})
		requireStatus(t, err, codes.AlreadyExists, "already exists")
		require.Equal(t, 1, strategyCount(t, pool))
	})
}

func TestCreateVersionAuth(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	editorCtx := auth.WithAccount(ctx, editor)

	var serviceID string
	err := pool.QueryRow(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2) RETURNING id`,
		int(service.Service_Status_READY), editor.ID).Scan(&serviceID)
	require.NoError(t, err)

	rsp, err := server.CreateStrategy(editorCtx, &servicePb.CreateStrategyRequest{Name: "mean-rev"})
	require.NoError(t, err)
	strategyID := rsp.GetStrategy().GetId()

	otherID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "other")
	_, err = server.CreateVersion(auth.WithAccount(ctx, auth.Account{ID: otherID, Role: auth.RoleEditor}),
		&servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo:local"})
	requireStatus(t, err, codes.NotFound, "not found")
	require.Equal(t, 0, versionCount(t, pool))

	grantedID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "granted")
	_, err = pool.Exec(ctx, `
		INSERT INTO domain_grant (domain_kind, domain_id, grantee_id, level)
		VALUES ('strategy', $1, $2, 'viewer')`, strategyID, grantedID)
	require.NoError(t, err)
	_, err = server.CreateVersion(auth.WithAccount(ctx, auth.Account{ID: grantedID, Role: auth.RoleEditor}),
		&servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo:local"})
	requireStatus(t, err, codes.PermissionDenied, "forbidden")
	require.Equal(t, 0, versionCount(t, pool))

	_, err = server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
		StrategyName: "missing",
		ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.NotFound, "not found")

	_, err = server.CreateVersion(ctx, &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev",
		ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.Unauthenticated, "unauthorized")

	created, err := server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
		StrategyName: " mean-rev ",
		ServiceImage: " algo:local ",
	})
	require.NoError(t, err)
	got := created.GetVersion()
	require.Equal(t, int32(1), got.GetRev())
	require.Equal(t, "mean-rev", got.GetStrategyName())
	require.Equal(t, "algo:local", got.GetServiceImage())
	require.Equal(t, strategyID, got.GetStrategyId())
	require.NotEmpty(t, got.GetId())

	var storedService string
	err = pool.QueryRow(ctx, `SELECT service_id FROM strategy_version WHERE id = $1`, got.GetId()).Scan(&storedService)
	require.NoError(t, err)
	require.Equal(t, serviceID, storedService)
	require.Equal(t, 1, versionCount(t, pool))
}

func versionCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM strategy_version`).Scan(&n)
	require.NoError(t, err)
	return n
}

func ownedStrategyDB(t *testing.T) (*pgxpool.Pool, auth.Account) {
	t.Helper()
	t.Setenv(environment.AuthEnabled, "true")
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))
	require.NoError(t, auth.Migrate(ctx, pool))
	admin := insertExperimentAccount(t, ctx, pool, auth.RoleAdmin, "admin")
	editorID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "editor")
	require.NoError(t, repository.MigrateStrategyOwner(ctx, pool, admin))
	return pool, auth.Account{ID: editorID, Role: auth.RoleEditor}
}

func strategyCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM strategy`).Scan(&n)
	require.NoError(t, err)
	return n
}

func requireStatus(t *testing.T, err error, code codes.Code, message string) {
	t.Helper()
	require.Error(t, err)
	st, ok := status.FromError(err)
	require.True(t, ok)
	require.Equal(t, code, st.Code())
	require.Equal(t, message, st.Message())
}
