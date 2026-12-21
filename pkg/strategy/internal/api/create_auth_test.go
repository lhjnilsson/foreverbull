package api

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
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
		requireStatus(t, err, codes.InvalidArgument,
			"A strategy needs a name, so nothing was created. "+
				"Run `fbull strategy create <name>` with a name that isn't blank.")
		require.Equal(t, 0, strategyCount(t, pool))
	})

	t.Run("control character and over-long name", func(t *testing.T) {
		_, err := server.CreateStrategy(editorCtx, &servicePb.CreateStrategyRequest{Name: "mean\x00rev"})
		requireStatus(t, err, codes.InvalidArgument,
			"The strategy name has a character that isn't allowed, so nothing was created. "+
				"Use letters, numbers, spaces, and ordinary symbols, then run `fbull strategy create <name>`.")
		_, err = server.CreateStrategy(editorCtx, &servicePb.CreateStrategyRequest{
			Name: strings.Repeat("n", strategyNameMaxRunes+1),
		})
		requireStatus(t, err, codes.InvalidArgument,
			"The strategy name is 257 characters long, over foreverbull's limit of 256, so nothing was created. "+
				"Shorten it to 256 characters or fewer, then run `fbull strategy create <name>`.")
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
		requireStatus(t, err, codes.PermissionDenied,
			"Your account can view strategies but not create them, so nothing was created. "+
				"Ask a foreverbull admin to give your account the editor role.")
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
		requireStatus(t, err, codes.AlreadyExists,
			"There's already a strategy named 'mean-rev', so nothing was created. "+
				"Choose another name, or add a version to it with `fbull strategy version add mean-rev --image <image>`.")
		require.Equal(t, 1, strategyCount(t, pool))
	})
}

func TestCreateVersionAuth(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	editorCtx := auth.WithAccount(ctx, editor)

	t.Run("control character and over-long name or image", func(t *testing.T) {
		_, err := server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
			StrategyName: "mean\x00rev", ServiceImage: "algo:local",
		})
		requireStatus(t, err, codes.InvalidArgument,
			"The strategy name has a character that isn't allowed, so nothing was added. "+
				"Use letters, numbers, spaces, and ordinary symbols, then run `fbull strategy version add <name> --image <image>`.")
		_, err = server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
			StrategyName: strings.Repeat("é", strategyNameMaxRunes+1), ServiceImage: "algo:local",
		})
		requireStatus(t, err, codes.InvalidArgument,
			"The strategy name is 257 characters long, over foreverbull's limit of 256, so nothing was added. "+
				"Shorten it to 256 characters or fewer, then run `fbull strategy version add <name> --image <image>`.")
		_, err = server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev", ServiceImage: "algo\x00:local",
		})
		requireStatus(t, err, codes.InvalidArgument,
			"The service image has a character that isn't allowed, so nothing was added to 'mean-rev'. "+
				"Use the image name from the Services page, then run `fbull strategy version add mean-rev --image <image>`.")
		_, err = server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
			StrategyName: "mean-rev", ServiceImage: strings.Repeat("a", serviceImageMaxRunes+1),
		})
		requireStatus(t, err, codes.InvalidArgument,
			"The service image is 457 characters long, over foreverbull's limit of 456, so nothing was added to 'mean-rev'. "+
				"Use an image of 456 characters or fewer from the Services page, then run `fbull strategy version add mean-rev --image <image>`.")
		require.Equal(t, 0, versionCount(t, pool))
	})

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
	requireStatus(t, err, codes.NotFound, "There's no strategy named 'mean-rev', so nothing was added. "+
		"Create it with `fbull strategy create mean-rev`, then add the version.")
	require.Equal(t, 0, versionCount(t, pool))

	grantedID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "granted")
	_, err = pool.Exec(ctx, `
		INSERT INTO domain_grant (domain_kind, domain_id, grantee_id, level)
		VALUES ('strategy', $1, $2, 'viewer')`, strategyID, grantedID)
	require.NoError(t, err)
	_, err = server.CreateVersion(auth.WithAccount(ctx, auth.Account{ID: grantedID, Role: auth.RoleEditor}),
		&servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "algo:local"})
	requireStatus(t, err, codes.PermissionDenied, "Your account can't add versions to 'mean-rev', so nothing was added. "+
		"Ask the strategy's owner to give your account editor access to it.")
	require.Equal(t, 0, versionCount(t, pool))

	_, err = server.CreateVersion(editorCtx, &servicePb.CreateVersionRequest{
		StrategyName: "missing",
		ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.NotFound, "There's no strategy named 'missing', so nothing was added. "+
		"Create it with `fbull strategy create missing`, then add the version.")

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

func TestMapVersionCreateSentences(t *testing.T) {
	image := "lhjnilsson/my-algo:local"
	strategyMissing := "There's no strategy named 'mean-rev', so nothing was added. " +
		"Create it with `fbull strategy create mean-rev`, then add the version."
	imageMissing := "There's no service with image 'lhjnilsson/my-algo:local', so nothing was added to 'mean-rev'. " +
		"Register the image on the Services page, wait until it shows READY, " +
		"then run `fbull strategy version add mean-rev --image lhjnilsson/my-algo:local` again."
	revConflict := "Another version of 'mean-rev' was added at the same moment, so this one wasn't saved. " +
		"Run `fbull strategy version add mean-rev --image lhjnilsson/my-algo:local` again to add it as the next rev."

	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23503", ConstraintName: versionStrategyIDFK,
	}), codes.NotFound, strategyMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23502", ConstraintName: versionStrategyIDNotNull,
	}), codes.NotFound, strategyMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23502", ColumnName: "strategy_id",
	}), codes.NotFound, strategyMissing)

	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23503", ConstraintName: versionServiceImageFK,
	}), codes.FailedPrecondition, imageMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23503", ConstraintName: versionServiceIDFK,
	}), codes.FailedPrecondition, imageMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23502", ColumnName: "service_image",
	}), codes.FailedPrecondition, imageMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23502", ColumnName: "service_id",
	}), codes.FailedPrecondition, imageMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23502", ConstraintName: versionServiceImageNotNull,
	}), codes.FailedPrecondition, imageMissing)
	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23502", ConstraintName: versionServiceIDNotNull,
	}), codes.FailedPrecondition, imageMissing)

	requireStatus(t, mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23505", ConstraintName: versionStrategyRevKey,
	}), codes.AlreadyExists, revConflict)

	// An unnamed foreign-key error is not a missing image. That guess is
	// what reported a deleted strategy as a missing service image.
	unnamed := mapVersionCreate("mean-rev", image, &pgconn.PgError{Code: "23503"})
	require.Error(t, unnamed)
	require.Equal(t, codes.Internal, status.Code(unnamed))
	require.NotContains(t, unnamed.Error(), imageMissing)
	require.NotContains(t, unnamed.Error(), "service image not found")
	require.NotContains(t, status.Convert(mapVersionCreate("mean-rev", image, &pgconn.PgError{
		Code: "23503", ConstraintName: versionStrategyIDFK,
	})).Message(), "no service with image")
	requireStatus(t, refuseVersionService("mean-rev", image, auth.ErrForbidden),
		codes.PermissionDenied, "Your account can't use the service with image 'lhjnilsson/my-algo:local', so nothing was added to 'mean-rev'. "+
			"Ask the service's owner to give your account viewer access to it.")
	requireStatus(t, refuseVersionStrategy("mean-rev", auth.ErrNameAmbiguous),
		codes.FailedPrecondition, "Several strategies named 'mean-rev' are visible to your account, so nothing was added. "+
			"Run the command again with --strategy-owner <login> to choose one.")
	requireStatus(t, refuseVersionService("mean-rev", image, auth.ErrNameAmbiguous),
		codes.FailedPrecondition, "Several services with image 'lhjnilsson/my-algo:local' are visible to your account, so nothing was added to 'mean-rev'. "+
			"Run the command again with --service-owner <login> to choose one.")
	requireStatus(t, refuseVersionService("mean-rev", image, auth.ErrNotFound),
		codes.FailedPrecondition, "There's no service with image 'lhjnilsson/my-algo:local', so nothing was added to 'mean-rev'. "+
			"Register the image on the Services page, wait until it shows READY, "+
			"then run `fbull strategy version add mean-rev --image lhjnilsson/my-algo:local` again.")
}

func TestCreateVersionHiddenService(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	ownerID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "owner")
	_, err := pool.Exec(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2)`,
		int(service.Service_Status_READY), ownerID)
	require.NoError(t, err)
	var strategyID string
	err = pool.QueryRow(ctx, `INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1) RETURNING id`, ownerID).Scan(&strategyID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO domain_grant (domain_kind, domain_id, grantee_id, level)
		VALUES ('strategy', $1, $2, 'editor')`, strategyID, editor.ID)
	require.NoError(t, err)

	_, err = server.CreateVersion(auth.WithAccount(ctx, editor), &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev",
		ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.FailedPrecondition,
		"There's no service with image 'algo:local', so nothing was added to 'mean-rev'. "+
			"Register the image on the Services page, wait until it shows READY, "+
			"then run `fbull strategy version add mean-rev --image algo:local` again.")
	require.Equal(t, 0, versionCount(t, pool))
}

func TestCreateVersionEditorGrant(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	ownerID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "owner")
	var strategyID string
	err := pool.QueryRow(ctx, `INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1) RETURNING id`, ownerID).Scan(&strategyID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2)`,
		int(service.Service_Status_READY), editor.ID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO domain_grant (domain_kind, domain_id, grantee_id, level)
		VALUES ('strategy', $1, $2, 'editor')`, strategyID, editor.ID)
	require.NoError(t, err)

	rsp, err := server.CreateVersion(auth.WithAccount(ctx, editor), &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev",
		ServiceImage: "algo:local",
	})
	require.NoError(t, err)
	require.Equal(t, int32(1), rsp.GetVersion().GetRev())
	require.Equal(t, strategyID, rsp.GetVersion().GetStrategyId())
}

func TestCreateVersionStrategyOwnerIsNotABypass(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	ownerID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "owner")
	_, err := pool.Exec(ctx, `INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1)`, ownerID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2)`,
		int(service.Service_Status_READY), editor.ID)
	require.NoError(t, err)

	_, err = server.CreateVersion(auth.WithAccount(ctx, editor), &servicePb.CreateVersionRequest{
		StrategyName:  "mean-rev",
		ServiceImage:  "algo:local",
		StrategyOwner: "owner",
	})
	requireStatus(t, err, codes.NotFound, "There's no strategy named 'mean-rev', so nothing was added. "+
		"Create it with `fbull strategy create mean-rev`, then add the version.")
	require.Equal(t, 0, versionCount(t, pool))
}

func TestCreateVersionTwoOwnersKeepTheirOwnRevs(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	otherID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "other")
	_, err := pool.Exec(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2), ('other:local', $1, $3)`,
		int(service.Service_Status_READY), editor.ID, otherID)
	require.NoError(t, err)

	first, err := server.CreateStrategy(auth.WithAccount(ctx, editor), &servicePb.CreateStrategyRequest{Name: "mean-rev"})
	require.NoError(t, err)
	second, err := server.CreateStrategy(auth.WithAccount(ctx, auth.Account{ID: otherID, Role: auth.RoleEditor}),
		&servicePb.CreateStrategyRequest{Name: "mean-rev"})
	require.NoError(t, err)
	require.NotEqual(t, first.GetStrategy().GetId(), second.GetStrategy().GetId())

	left, err := server.CreateVersion(auth.WithAccount(ctx, editor), &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev", ServiceImage: "algo:local",
	})
	require.NoError(t, err)
	right, err := server.CreateVersion(auth.WithAccount(ctx, auth.Account{ID: otherID, Role: auth.RoleEditor}),
		&servicePb.CreateVersionRequest{StrategyName: "mean-rev", ServiceImage: "other:local"})
	require.NoError(t, err)
	require.Equal(t, int32(1), left.GetVersion().GetRev())
	require.Equal(t, int32(1), right.GetVersion().GetRev())
	require.Equal(t, first.GetStrategy().GetId(), left.GetVersion().GetStrategyId())
	require.Equal(t, second.GetStrategy().GetId(), right.GetVersion().GetStrategyId())
}

func TestCreateVersionAmbiguousNames(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	otherID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "other")
	var adminID string
	err := pool.QueryRow(ctx, `SELECT account_id FROM account_password WHERE username = 'admin'`).Scan(&adminID)
	require.NoError(t, err)
	admin := auth.Account{ID: adminID, Role: auth.RoleAdmin}

	_, err = pool.Exec(ctx, `INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1), ('mean-rev', $2)`, editor.ID, otherID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2), ('algo:local', $1, $3)`,
		int(service.Service_Status_READY), editor.ID, otherID)
	require.NoError(t, err)

	_, err = server.CreateVersion(auth.WithAccount(ctx, admin), &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev", ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.FailedPrecondition,
		"Several strategies named 'mean-rev' are visible to your account, so nothing was added. "+
			"Run the command again with --strategy-owner <login> to choose one.")

	_, err = pool.Exec(ctx, `DELETE FROM strategy WHERE name = 'mean-rev' AND owner_id = $1`, otherID)
	require.NoError(t, err)
	_, err = server.CreateVersion(auth.WithAccount(ctx, admin), &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev", ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.FailedPrecondition,
		"Several services with image 'algo:local' are visible to your account, so nothing was added to 'mean-rev'. "+
			"Run the command again with --service-owner <login> to choose one.")
	require.Equal(t, 0, versionCount(t, pool))
}

func TestCreateVersionOwnersChooseTheNamedRows(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	server := &StrategyServer{pgx: pool}
	otherID := insertExperimentAccount(t, ctx, pool, auth.RoleEditor, "other")
	var adminID string
	err := pool.QueryRow(ctx, `SELECT account_id FROM account_password WHERE username = 'admin'`).Scan(&adminID)
	require.NoError(t, err)
	adminCtx := auth.WithAccount(ctx, auth.Account{ID: adminID, Role: auth.RoleAdmin})

	_, err = pool.Exec(ctx, `INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1)`, editor.ID)
	require.NoError(t, err)
	var otherStrategy string
	err = pool.QueryRow(ctx, `
		INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1) RETURNING id`, otherID).Scan(&otherStrategy)
	require.NoError(t, err)
	var editorService string
	err = pool.QueryRow(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2) RETURNING id`,
		int(service.Service_Status_READY), editor.ID).Scan(&editorService)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2)`,
		int(service.Service_Status_READY), otherID)
	require.NoError(t, err)

	_, err = server.CreateVersion(adminCtx, &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev", ServiceImage: "algo:local",
	})
	requireStatus(t, err, codes.FailedPrecondition,
		"Several strategies named 'mean-rev' are visible to your account, so nothing was added. "+
			"Run the command again with --strategy-owner <login> to choose one.")

	_, err = server.CreateVersion(adminCtx, &servicePb.CreateVersionRequest{
		StrategyName: "mean-rev", ServiceImage: "algo:local", StrategyOwner: "editor",
	})
	requireStatus(t, err, codes.FailedPrecondition,
		"Several services with image 'algo:local' are visible to your account, so nothing was added to 'mean-rev'. "+
			"Run the command again with --service-owner <login> to choose one.")
	require.Equal(t, 0, versionCount(t, pool))

	created, err := server.CreateVersion(adminCtx, &servicePb.CreateVersionRequest{
		StrategyName:  "mean-rev",
		ServiceImage:  "algo:local",
		StrategyOwner: "other",
		ServiceOwner:  "editor",
	})
	require.NoError(t, err)
	got := created.GetVersion()
	require.Equal(t, int32(1), got.GetRev())
	require.Equal(t, "mean-rev", got.GetStrategyName())
	require.Equal(t, "algo:local", got.GetServiceImage())
	require.Equal(t, otherStrategy, got.GetStrategyId())
	var storedService string
	err = pool.QueryRow(ctx, `SELECT service_id FROM strategy_version WHERE id = $1`, got.GetId()).Scan(&storedService)
	require.NoError(t, err)
	require.Equal(t, editorService, storedService)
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
