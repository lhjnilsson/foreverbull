package stream

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
)

func TestInterviewedAlgorithmKeepsAPinnedVersion(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))

	_, err = pool.Exec(ctx, `
		INSERT INTO service (image, algorithm) VALUES (
			'algo:local',
			'{"file_path":"old.py","functions":[{"name":"handle_data"}]}'
		)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO strategy (name) VALUES ('mean-rev')`)
	require.NoError(t, err)
	var versionID string
	err = pool.QueryRow(ctx, `
		INSERT INTO strategy_version (strategy_id, rev, service_image)
		VALUES ((SELECT id FROM strategy WHERE name = 'mean-rev'), 1, 'algo:local')
		RETURNING id`).Scan(&versionID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO backtest (name, benchmark) VALUES ('spy', 'SPY')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_experiment (strategy_id, version_id, backtest_name, status)
		VALUES ((SELECT id FROM strategy WHERE name = 'mean-rev'), $1, 'spy', 3)`, versionID)
	require.NoError(t, err)

	got, err := InterviewedAlgorithm(ctx, pool, "algo:local", versionID, "mean-rev")
	require.NoError(t, err)
	require.Equal(t, "handle_data", got.GetFunctions()[0].GetName())

	_, err = pool.Exec(ctx, `
		UPDATE strategy_version
		SET algorithm = (SELECT algorithm FROM service WHERE image = 'algo:local')
		WHERE id = $1 AND algorithm IS NULL`, versionID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		UPDATE service SET algorithm = '{"file_path":"new.py","functions":[{"name":"rebalance"}]}'
		WHERE image = 'algo:local'`)
	require.NoError(t, err)

	got, err = InterviewedAlgorithm(ctx, pool, "algo:local", versionID, "mean-rev")
	require.NoError(t, err)
	require.Equal(t, "handle_data", got.GetFunctions()[0].GetName())
	require.Equal(t, "old.py", got.GetFilePath())

	var storedVersion string
	var status int
	err = pool.QueryRow(ctx, `
		SELECT version_id, status FROM strategy_experiment WHERE version_id = $1`, versionID).Scan(&storedVersion, &status)
	require.NoError(t, err)
	require.Equal(t, versionID, storedVersion)
	require.Equal(t, 3, status)

	fresh, err := InterviewedAlgorithm(ctx, pool, "algo:local", "", "mean-rev")
	require.NoError(t, err)
	require.Equal(t, "rebalance", fresh.GetFunctions()[0].GetName())
}

func TestInterviewedAlgorithmPinnedVersionAfterRefresh(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(ctx, pool))

	const image = "ghcr.io/acme/algo:v1"
	_, err = pool.Exec(ctx, `
		INSERT INTO service (image, algorithm, status) VALUES (
			$1,
			'{"file_path":"old.py","functions":[{"name":"handle_data","parameters":[{"key":"lookback","defaultValue":"20","valueType":"int"}]}]}',
			1
		)`, image)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO strategy (name) VALUES ('mean-rev')`)
	require.NoError(t, err)
	var versionID string
	err = pool.QueryRow(ctx, `
		INSERT INTO strategy_version (strategy_id, rev, service_image, algorithm)
		VALUES (
			(SELECT id FROM strategy WHERE name = 'mean-rev'),
			1,
			$1,
			(SELECT algorithm FROM service WHERE image = $1)
		) RETURNING id`, image).Scan(&versionID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		UPDATE service
		SET algorithm = '{"file_path":"new.py","functions":[{"name":"rebalance"}]}'
		WHERE image = $1`, image)
	require.NoError(t, err)

	got, err := InterviewedAlgorithm(ctx, pool, image, versionID, "mean-rev")
	require.NoError(t, err)
	require.Equal(t, "old.py", got.GetFilePath())
	require.Equal(t, "handle_data", got.GetFunctions()[0].GetName())
	require.Equal(t, "lookback", got.GetFunctions()[0].GetParameters()[0].GetKey())
	require.Equal(t, "20", got.GetFunctions()[0].GetParameters()[0].GetDefaultValue())

	var serviceImage string
	var serviceFile string
	err = pool.QueryRow(ctx, `
		SELECT image, algorithm->>'file_path' FROM service WHERE image = $1`, image).Scan(&serviceImage, &serviceFile)
	require.NoError(t, err)
	require.Equal(t, image, serviceImage)
	require.Equal(t, "new.py", serviceFile)
}
