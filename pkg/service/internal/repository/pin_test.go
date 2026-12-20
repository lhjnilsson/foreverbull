package repository_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
)

func TestPinAlgorithmsKeepsVersionsAndExperiments(t *testing.T) {
	pool := newServicePool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb
		);
		CREATE TABLE strategy_experiment (
			id text PRIMARY KEY,
			version_id text NOT NULL,
			execution_id text,
			status int NOT NULL
		)`)
	require.NoError(t, err)

	services := &repository.Service{Conn: pool}
	_, err = services.Create(ctx, "algo:local")
	require.NoError(t, err)
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	require.NoError(t, services.SetAlgorithm(ctx, "algo:local", oldAlgo))
	_, err = services.Create(ctx, "other:local")
	require.NoError(t, err)
	otherAlgo := &pb.Algorithm{FilePath: "other.py", Functions: []*pb.Algorithm_Function{{Name: "other"}}}
	require.NoError(t, services.SetAlgorithm(ctx, "other:local", otherAlgo))

	oldRaw, err := repository.AlgorithmJSON(oldAlgo)
	require.NoError(t, err)
	keptRaw, err := repository.AlgorithmJSON(&pb.Algorithm{FilePath: "kept.py", Functions: []*pb.Algorithm_Function{{Name: "kept"}}})
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_version (id, service_image, algorithm) VALUES
			('open', 'algo:local', NULL),
			('kept', 'algo:local', $1),
			('other', 'other:local', NULL)`, keptRaw)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_experiment (id, version_id, execution_id, status)
		VALUES ('exp-1', 'open', 'exec-1', 2)`)
	require.NoError(t, err)

	require.NoError(t, services.PinAlgorithms(ctx, "algo:local", ""))

	var pinned, kept []byte
	var other []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'open'`).Scan(&pinned))
	require.JSONEq(t, string(oldRaw), string(pinned))
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'kept'`).Scan(&kept))
	require.JSONEq(t, string(keptRaw), string(kept))
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'other'`).Scan(&other))
	require.Nil(t, other)
	otherRaw, err := repository.AlgorithmJSON(otherAlgo)
	require.NoError(t, err)
	var storedOther []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM service WHERE image = 'other:local'`).Scan(&storedOther))
	require.JSONEq(t, string(otherRaw), string(storedOther))

	var execution string
	var status int
	require.NoError(t, pool.QueryRow(ctx, `SELECT execution_id, status FROM strategy_experiment WHERE id = 'exp-1'`).Scan(&execution, &status))
	require.Equal(t, "exec-1", execution)
	require.Equal(t, 2, status)

	next := &pb.Algorithm{FilePath: "new.py", Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}
	require.NoError(t, services.SetAlgorithm(ctx, "algo:local", next))
	require.NoError(t, services.PinAlgorithms(ctx, "algo:local", ""))
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'open'`).Scan(&pinned))
	require.JSONEq(t, string(oldRaw), string(pinned))
	require.NoError(t, pool.QueryRow(ctx, `SELECT execution_id, status FROM strategy_experiment WHERE id = 'exp-1'`).Scan(&execution, &status))
	require.Equal(t, "exec-1", execution)
	require.Equal(t, 2, status)
}

func TestPinAlgorithmsStaysOnOneOwner(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	pool := newServicePool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	require.NoError(t, auth.Migrate(ctx, pool))
	admin := insertAccount(t, pool, auth.RoleAdmin)
	require.NoError(t, repository.MigrateServiceOwner(ctx, pool, admin))
	editor := insertAccount(t, pool, auth.RoleEditor)
	other := insertAccount(t, pool, auth.RoleEditor)

	var ownerService, otherService string
	err := pool.QueryRow(ctx, `
		INSERT INTO service (image, owner_id, status) VALUES ('algo:local', $1, $2) RETURNING id`,
		editor, int32(pb.Service_Status_READY)).Scan(&ownerService)
	require.NoError(t, err)
	err = pool.QueryRow(ctx, `
		INSERT INTO service (image, owner_id, status) VALUES ('algo:local', $1, $2) RETURNING id`,
		other, int32(pb.Service_Status_READY)).Scan(&otherService)
	require.NoError(t, err)

	services := &repository.Service{Conn: pool}
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	otherAlgo := &pb.Algorithm{FilePath: "other.py", Functions: []*pb.Algorithm_Function{{Name: "other"}}}
	require.NoError(t, services.SetAlgorithmFor(ctx, "algo:local", editor, oldAlgo))
	require.NoError(t, services.SetAlgorithmFor(ctx, "algo:local", other, otherAlgo))

	_, err = pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			service_id text NOT NULL,
			algorithm jsonb
		)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_version (id, service_image, service_id) VALUES
			('owner', 'algo:local', $1),
			('other', 'algo:local', $2)`, ownerService, otherService)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		CREATE TABLE strategy_experiment (
			id text PRIMARY KEY,
			version_id text NOT NULL,
			execution_id text
		);
		INSERT INTO strategy_experiment (id, version_id, execution_id) VALUES ('exp-1', 'owner', 'exec-1')`)
	require.NoError(t, err)

	require.NoError(t, services.PinAlgorithms(ctx, "algo:local", editor))

	oldRaw, err := repository.AlgorithmJSON(oldAlgo)
	require.NoError(t, err)
	var pinned []byte
	var otherPinned []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'owner'`).Scan(&pinned))
	require.JSONEq(t, string(oldRaw), string(pinned))
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'other'`).Scan(&otherPinned))
	require.Nil(t, otherPinned)

	var execution string
	require.NoError(t, pool.QueryRow(ctx, `SELECT execution_id FROM strategy_experiment WHERE id = 'exp-1'`).Scan(&execution))
	require.Equal(t, "exec-1", execution)

	_, err = services.ClaimOwnedRefresh(ctx, other, "algo:local")
	require.NoError(t, err)
	var ownerStatus int32
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM service WHERE id = $1`, ownerService).Scan(&ownerStatus))
	require.Equal(t, int32(pb.Service_Status_READY), ownerStatus)

	_, err = services.ClaimOwnedRefresh(ctx, editor, "algo:local")
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM service WHERE id = $1`, ownerService).Scan(&ownerStatus))
	require.Equal(t, int32(pb.Service_Status_INTERVIEW), ownerStatus)
	_, err = services.ClaimOwnedRefresh(ctx, "missing-owner", "algo:local")
	require.Error(t, err)
	require.ErrorIs(t, err, repository.ErrServiceNotFound)
}

func TestPinAndSetAlgorithmIsAtomic(t *testing.T) {
	pool := newServicePool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb
		)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		CREATE FUNCTION reject_boom_algorithm() RETURNS trigger AS $$
		BEGIN
			IF NEW.algorithm::text LIKE '%boom.py%' THEN
				RAISE EXCEPTION 'rejected algorithm';
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER reject_boom_algorithm
			BEFORE UPDATE OF algorithm ON service
			FOR EACH ROW EXECUTE PROCEDURE reject_boom_algorithm()`)
	require.NoError(t, err)

	services := &repository.Service{Conn: pool}
	_, err = services.Create(ctx, "algo:local")
	require.NoError(t, err)
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	require.NoError(t, services.SetAlgorithm(ctx, "algo:local", oldAlgo))
	require.NoError(t, services.UpdateStatus(ctx, "algo:local", pb.Service_Status_INTERVIEW, nil))
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('v1', 'algo:local')`)
	require.NoError(t, err)

	boom := &pb.Algorithm{FilePath: "boom.py", Functions: []*pb.Algorithm_Function{{Name: "boom"}}}
	changed, err := services.PinAndSetAlgorithm(ctx, "algo:local", "", boom)
	require.Error(t, err)
	require.False(t, changed)
	var pinned []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'v1'`).Scan(&pinned))
	require.Nil(t, pinned)
	var stored []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM service WHERE image = 'algo:local'`).Scan(&stored))
	oldRaw, err := repository.AlgorithmJSON(oldAlgo)
	require.NoError(t, err)
	require.JSONEq(t, string(oldRaw), string(stored))

	next := &pb.Algorithm{FilePath: "new.py", Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}
	changed, err = services.PinAndSetAlgorithm(ctx, "algo:local", "", next)
	require.NoError(t, err)
	require.True(t, changed)
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'v1'`).Scan(&pinned))
	require.JSONEq(t, string(oldRaw), string(pinned))
	nextRaw, err := repository.AlgorithmJSON(next)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM service WHERE image = 'algo:local'`).Scan(&stored))
	require.JSONEq(t, string(nextRaw), string(stored))

	ready, err := services.FinishStatus(ctx, "algo:local", pb.Service_Status_READY, nil)
	require.NoError(t, err)
	require.True(t, ready)
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('late', 'algo:local')`)
	require.NoError(t, err)
	changed, err = services.PinAndSetAlgorithm(ctx, "algo:local", "", &pb.Algorithm{
		FilePath:  "later.py",
		Functions: []*pb.Algorithm_Function{{Name: "later"}},
	})
	require.NoError(t, err)
	require.False(t, changed)
	var late []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'late'`).Scan(&late))
	require.Nil(t, late)
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM service WHERE image = 'algo:local'`).Scan(&stored))
	require.JSONEq(t, string(nextRaw), string(stored))
}

func TestPinAlgorithmsAcrossTwoRefreshes(t *testing.T) {
	pool := newServicePool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb
		)`)
	require.NoError(t, err)

	services := &repository.Service{Conn: pool}
	_, err = services.Create(ctx, "algo:local")
	require.NoError(t, err)
	first := &pb.Algorithm{FilePath: "first.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	second := &pb.Algorithm{FilePath: "second.py", Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}
	third := &pb.Algorithm{FilePath: "third.py", Functions: []*pb.Algorithm_Function{{Name: "exit"}}}
	require.NoError(t, services.SetAlgorithm(ctx, "algo:local", first))
	require.NoError(t, services.UpdateStatus(ctx, "algo:local", pb.Service_Status_INTERVIEW, nil))
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('v1', 'algo:local')`)
	require.NoError(t, err)

	changed, err := services.PinAndSetAlgorithm(ctx, "algo:local", "", second)
	require.NoError(t, err)
	require.True(t, changed)
	ready, err := services.FinishStatus(ctx, "algo:local", pb.Service_Status_READY, nil)
	require.NoError(t, err)
	require.True(t, ready)

	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('v2', 'algo:local')`)
	require.NoError(t, err)
	changed, err = services.PinAndSetAlgorithm(ctx, "algo:local", "", third)
	require.NoError(t, err)
	require.False(t, changed)

	require.NoError(t, services.UpdateStatus(ctx, "algo:local", pb.Service_Status_INTERVIEW, nil))
	changed, err = services.PinAndSetAlgorithm(ctx, "algo:local", "", third)
	require.NoError(t, err)
	require.True(t, changed)

	firstRaw, err := repository.AlgorithmJSON(first)
	require.NoError(t, err)
	secondRaw, err := repository.AlgorithmJSON(second)
	require.NoError(t, err)
	thirdRaw, err := repository.AlgorithmJSON(third)
	require.NoError(t, err)
	var v1, v2, stored []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'v1'`).Scan(&v1))
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM strategy_version WHERE id = 'v2'`).Scan(&v2))
	require.NoError(t, pool.QueryRow(ctx, `SELECT algorithm FROM service WHERE image = 'algo:local'`).Scan(&stored))
	require.JSONEq(t, string(firstRaw), string(v1))
	require.JSONEq(t, string(secondRaw), string(v2))
	require.JSONEq(t, string(thirdRaw), string(stored))
}

func TestPinAlgorithmsRefusesAnEmptyOwnerWhenAuthIsOn(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	pool := newServicePool(t)
	services := &repository.Service{Conn: pool}
	err := services.PinAlgorithms(context.Background(), "algo:local", "")
	require.EqualError(t, err, "service owner is empty")
}

func TestOwnedWritesRefuseAnEmptyOwnerWhenAuthIsOn(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	// The refusal is before any query. A nil connection panics if it is not.
	services := &repository.Service{}
	ctx := context.Background()
	algo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	owners := []string{"", "  "}

	for _, ownerID := range owners {
		err := services.UpdateStatusFor(ctx, "algo:local", ownerID, pb.Service_Status_READY, nil)
		require.EqualError(t, err, "service owner is empty")
		changed, err := services.FinishStatusFor(ctx, "algo:local", ownerID, pb.Service_Status_READY, nil)
		require.EqualError(t, err, "service owner is empty")
		require.False(t, changed)
		wrote, err := services.MarkStartErrorFor(ctx, "algo:local", ownerID, "the pod did not start")
		require.EqualError(t, err, "service owner is empty")
		require.False(t, wrote)
		err = services.SetAlgorithmFor(ctx, "algo:local", ownerID, algo)
		require.EqualError(t, err, "service owner is empty")
	}
}
