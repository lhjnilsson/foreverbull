package api

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	service "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
)

func TestVersionInsertAuthOffConstraints(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "false")
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))

	_, err = pool.Exec(ctx, `INSERT INTO service (image) VALUES ('algo:local')`)
	require.NoError(t, err)
	strategies := repository.Strategy{Conn: pool}
	created, err := strategies.Create(ctx, "mean-rev", nil)
	require.NoError(t, err)
	versions := repository.Version{Conn: pool}

	_, err = pool.Exec(ctx, `DELETE FROM strategy WHERE id = $1`, created.GetId())
	require.NoError(t, err)
	_, deletedErr := versions.Create(ctx, "mean-rev", "algo:local", nil)
	requireStrategyGone(t, deletedErr)
	requireStatus(t, mapVersionCreate("mean-rev", "algo:local", deletedErr),
		codes.NotFound, "There's no strategy named 'mean-rev', so nothing was added. "+
			"Create it with `fbull strategy create mean-rev`, then add the version.")

	created, err = strategies.Create(ctx, "mean-rev", nil)
	require.NoError(t, err)

	_, missingImage := versions.Create(ctx, "mean-rev", "missing:image", nil)
	requireConstraint(t, missingImage, versionServiceImageFK)
	requireStatus(t, mapVersionCreate("mean-rev", "missing:image", missingImage),
		codes.FailedPrecondition, "There's no service with image 'missing:image', so nothing was added to 'mean-rev'. "+
			"Register the image on the Services page, wait until it shows READY, "+
			"then run `fbull strategy version add mean-rev --image missing:image` again.")

	_, goneID := pool.Exec(ctx,
		`INSERT INTO strategy_version (strategy_id, rev, service_image) VALUES ('gone', 1, 'algo:local')`)
	requireConstraint(t, goneID, versionStrategyIDFK)
	requireStatus(t, mapVersionCreate("mean-rev", "algo:local", goneID),
		codes.NotFound, "There's no strategy named 'mean-rev', so nothing was added. "+
			"Create it with `fbull strategy create mean-rev`, then add the version.")
	require.NotContains(t, mapVersionCreate("mean-rev", "algo:local", goneID).Error(), "no service with image")

	_, err = versions.Create(ctx, "mean-rev", "algo:local", nil)
	require.NoError(t, err)
	_, revErr := pool.Exec(ctx,
		`INSERT INTO strategy_version (strategy_id, rev, service_image) VALUES ($1, 1, 'algo:local')`,
		created.GetId())
	requireConstraint(t, revErr, versionStrategyRevKey)
	requireStatus(t, mapVersionCreate("mean-rev", "algo:local", revErr),
		codes.AlreadyExists, "Another version of 'mean-rev' was added at the same moment, so this one wasn't saved. "+
			"Run `fbull strategy version add mean-rev --image algo:local` again to add it as the next rev.")
}

func TestVersionInsertAuthOnConstraints(t *testing.T) {
	pool, editor := ownedStrategyDB(t)
	ctx := context.Background()
	var strategyID, serviceID string
	err := pool.QueryRow(ctx, `
		INSERT INTO strategy (name, owner_id) VALUES ('mean-rev', $1) RETURNING id`, editor.ID).Scan(&strategyID)
	require.NoError(t, err)
	err = pool.QueryRow(ctx, `
		INSERT INTO service (image, status, owner_id) VALUES ('algo:local', $1, $2) RETURNING id`,
		int(service.Service_Status_READY), editor.ID).Scan(&serviceID)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `DELETE FROM strategy WHERE id = $1`, strategyID)
	require.NoError(t, err)
	versions := repository.Version{Conn: pool}
	_, deletedErr := versions.CreateForIDs(ctx, strategyID, serviceID, "algo:local", nil)
	requireConstraint(t, deletedErr, versionStrategyIDFK)
	requireStatus(t, mapVersionCreate("mean-rev", "algo:local", deletedErr),
		codes.NotFound, "There's no strategy named 'mean-rev', so nothing was added. "+
			"Create it with `fbull strategy create mean-rev`, then add the version.")
	require.NotContains(t, mapVersionCreate("mean-rev", "algo:local", deletedErr).Error(), "no service with image")

	// The strategy row is gone, so put it back before checking the service
	// foreign key. Otherwise that key is not the one Postgres reports.
	_, err = pool.Exec(ctx, `INSERT INTO strategy (id, name, owner_id) VALUES ($1, 'mean-rev', $2)`, strategyID, editor.ID)
	require.NoError(t, err)
	_, missingService := versions.CreateForIDs(ctx, strategyID, "no-such-service", "missing:image", nil)
	requireConstraint(t, missingService, versionServiceIDFK)
	requireStatus(t, mapVersionCreate("mean-rev", "missing:image", missingService),
		codes.FailedPrecondition, "There's no service with image 'missing:image', so nothing was added to 'mean-rev'. "+
			"Register the image on the Services page, wait until it shows READY, "+
			"then run `fbull strategy version add mean-rev --image missing:image` again.")
}

func requireConstraint(t *testing.T, err error, name string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, name, pgErr.ConstraintName)
}

// requireStrategyGone accepts the two shapes of a strategy that disappeared
// before the name-based insert: a named NOT NULL constraint, or Postgres
// reporting only the column.
func requireStrategyGone(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.NotEqual(t, versionServiceImageFK, pgErr.ConstraintName)
	require.NotEqual(t, versionServiceIDFK, pgErr.ConstraintName)
	switch pgErr.ConstraintName {
	case versionStrategyIDFK, versionStrategyIDNotNull:
		return
	}
	require.Equal(t, "23502", pgErr.Code)
	require.Equal(t, "strategy_id", pgErr.ColumnName)
}
