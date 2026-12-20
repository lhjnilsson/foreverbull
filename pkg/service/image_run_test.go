package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
)

// TestRefreshedImageRunsPinnedDigest is a refreshed tag whose earlier
// strategy version still starts the digest that version was checked with.
// A version added after the check starts the digest that check resolved.
func TestRefreshedImageRunsPinnedDigest(t *testing.T) {
	pool := newRunPool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb,
			image_digest text
		)`)
	require.NoError(t, err)

	const image = "ghcr.io/acme/algo:v1"
	first := "sha256:" + strings.Repeat("ab", 32)
	second := "sha256:" + strings.Repeat("cd", 32)
	services := &repository.Service{Conn: pool}
	_, err = services.Create(ctx, image)
	require.NoError(t, err)
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	require.NoError(t, services.SetAlgorithm(ctx, image, oldAlgo))
	require.NoError(t, services.UpdateStatus(ctx, image, pb.Service_Status_INTERVIEW, nil))

	changed, err := services.PinAndSetAlgorithm(ctx, image, "", oldAlgo, first)
	require.NoError(t, err)
	require.True(t, changed)
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('v1', $1)`, image)
	require.NoError(t, err)

	client := fake.NewSimpleClientset()
	eng, err := container.NewEngineWithClient(client, "foreverbull")
	require.NoError(t, err)
	start := func(ref, name string) {
		t.Helper()
		_, err := eng.Start(ctx, ref, name)
		require.NoError(t, err)
	}
	podImage := func(name string) (string, corev1.PullPolicy) {
		t.Helper()
		pod, err := client.CoreV1().Pods("foreverbull").Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		return pod.Spec.Containers[0].Image, pod.Spec.Containers[0].ImagePullPolicy
	}

	before, err := service.RunImage(ctx, pool, image, "v1", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+first, before)
	start(before, "run-v1-before")

	nextAlgo := &pb.Algorithm{FilePath: "new.py", Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}
	changed, err = services.PinAndSetAlgorithm(ctx, image, "", nextAlgo, second)
	require.NoError(t, err)
	require.True(t, changed)
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('v2', $1)`, image)
	require.NoError(t, err)

	var pinned, open *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT image_digest FROM strategy_version WHERE id = 'v1'`).Scan(&pinned))
	require.NotNil(t, pinned)
	require.Equal(t, first, *pinned)
	require.NoError(t, pool.QueryRow(ctx, `SELECT image_digest FROM strategy_version WHERE id = 'v2'`).Scan(&open))
	require.Nil(t, open)
	var current string
	require.NoError(t, pool.QueryRow(ctx, `SELECT image_digest FROM service WHERE image = $1`, image).Scan(&current))
	require.Equal(t, second, current)

	prior, err := service.RunImage(ctx, pool, image, "v1", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+first, prior)
	fresh, err := service.RunImage(ctx, pool, image, "v2", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+second, fresh)

	start(prior, "run-v1")
	start(fresh, "run-v2")
	got, policy := podImage("run-v1")
	require.Equal(t, "ghcr.io/acme/algo@"+first, got)
	require.Equal(t, corev1.PullIfNotPresent, policy)
	got, policy = podImage("run-v2")
	require.Equal(t, "ghcr.io/acme/algo@"+second, got)
	require.Equal(t, corev1.PullIfNotPresent, policy)
	got, policy = podImage("run-v1-before")
	require.Equal(t, "ghcr.io/acme/algo@"+first, got)
	require.Equal(t, corev1.PullIfNotPresent, policy)
}

func TestPreDigestVersionDoesNotFollowTheNewDigest(t *testing.T) {
	pool := newRunPool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb,
			image_digest text
		)`)
	require.NoError(t, err)

	const image = "ghcr.io/acme/algo:v1"
	next := "sha256:" + strings.Repeat("cd", 32)
	services := &repository.Service{Conn: pool}
	_, err = services.Create(ctx, image)
	require.NoError(t, err)
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	require.NoError(t, services.SetAlgorithm(ctx, image, oldAlgo))
	require.NoError(t, services.UpdateStatus(ctx, image, pb.Service_Status_INTERVIEW, nil))
	oldRaw, err := repository.AlgorithmJSON(oldAlgo)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_version (id, service_image, algorithm) VALUES ('old', $1, $2)`,
		image, oldRaw)
	require.NoError(t, err)

	fresh := &pb.Algorithm{FilePath: "new.py", Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}
	changed, err := services.PinAndSetAlgorithm(ctx, image, "", fresh, next)
	require.NoError(t, err)
	require.True(t, changed)

	var pinned *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT image_digest FROM strategy_version WHERE id = 'old'`).Scan(&pinned))
	require.Nil(t, pinned)

	_, err = service.RunImage(ctx, pool, image, "old", "")
	var pre *service.PreDigestVersionError
	require.ErrorAs(t, err, &pre)
	require.Equal(t, image, pre.Image)
	var missing *container.ImageDigestMissingError
	require.NotErrorAs(t, err, &missing)

	_, err = service.RunImage(ctx, pool, image, "not-this-version", "")
	require.Error(t, err)
	require.NotErrorAs(t, err, &missing)
	require.ErrorContains(t, err, "not found")
}

func TestRefreshedImageRunsPinnedDigestWithAuth(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	pool := newRunPool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	require.NoError(t, auth.Migrate(ctx, pool))
	admin := insertRunAccount(t, pool, auth.RoleAdmin)
	require.NoError(t, repository.MigrateServiceOwner(ctx, pool, admin))
	editor := insertRunAccount(t, pool, auth.RoleEditor)

	const image = "ghcr.io/acme/algo:v1"
	first := "sha256:" + strings.Repeat("ab", 32)
	second := "sha256:" + strings.Repeat("cd", 32)
	var serviceID string
	err := pool.QueryRow(ctx, `
		INSERT INTO service (image, owner_id, status) VALUES ($1, $2, $3) RETURNING id`,
		image, editor, int32(pb.Service_Status_INTERVIEW)).Scan(&serviceID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			service_id text NOT NULL,
			algorithm jsonb,
			image_digest text
		)`)
	require.NoError(t, err)

	services := &repository.Service{Conn: pool}
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	require.NoError(t, services.SetAlgorithmFor(ctx, image, editor, oldAlgo))
	changed, err := services.PinAndSetAlgorithm(ctx, image, editor, oldAlgo, first)
	require.NoError(t, err)
	require.True(t, changed)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_version (id, service_image, service_id) VALUES ('v1', $1, $2)`,
		image, serviceID)
	require.NoError(t, err)

	before, err := service.RunImage(ctx, pool, image, "v1", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+first, before)

	nextAlgo := &pb.Algorithm{FilePath: "new.py", Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}}
	changed, err = services.PinAndSetAlgorithm(ctx, image, editor, nextAlgo, second)
	require.NoError(t, err)
	require.True(t, changed)
	_, err = pool.Exec(ctx, `
		INSERT INTO strategy_version (id, service_image, service_id) VALUES ('v2', $1, $2)`,
		image, serviceID)
	require.NoError(t, err)

	prior, err := service.RunImage(ctx, pool, image, "v1", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+first, prior)
	fresh, err := service.RunImage(ctx, pool, image, "v2", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+second, fresh)

	_, err = service.RunImage(ctx, pool, "ghcr.io/acme/other:v1", "v1", "")
	require.Error(t, err)
	var missing *container.ImageDigestMissingError
	require.NotErrorAs(t, err, &missing)
}

func insertRunAccount(t *testing.T, pool *pgxpool.Pool, role string) string {
	t.Helper()
	var id string
	err := pool.QueryRow(context.Background(), `INSERT INTO account (role) VALUES ($1) RETURNING id`, role).Scan(&id)
	require.NoError(t, err)
	return id
}

func TestPreDigestVersionRefusalAsksForANewVersion(t *testing.T) {
	pool := newRunPool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb,
			image_digest text
		)`)
	require.NoError(t, err)
	const image = "ghcr.io/acme/algo:v1"
	_, err = pool.Exec(ctx, `INSERT INTO service (image, image_digest) VALUES ($1, $2)`, image, "sha256:"+strings.Repeat("cd", 32))
	require.NoError(t, err)
	old := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	raw, err := repository.AlgorithmJSON(old)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image, algorithm) VALUES ('old', $1, $2)`, image, raw)
	require.NoError(t, err)

	_, err = service.RunImage(ctx, pool, image, "old", "")
	var pre *service.PreDigestVersionError
	require.ErrorAs(t, err, &pre)
	require.Equal(t, image, pre.Image)
	require.ErrorContains(t, err, "saved before image digests were recorded")
	var missing *container.ImageDigestMissingError
	require.NotErrorAs(t, err, &missing)
}

func TestFirstDigestRefreshRefusesAnEarlierVersion(t *testing.T) {
	pool := newRunPool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `
		CREATE TABLE strategy_version (
			id text PRIMARY KEY,
			service_image text NOT NULL,
			algorithm jsonb,
			image_digest text
		)`)
	require.NoError(t, err)

	const image = "ghcr.io/acme/algo:v1"
	first := "sha256:" + strings.Repeat("ab", 32)
	services := &repository.Service{Conn: pool}
	_, err = services.Create(ctx, image)
	require.NoError(t, err)
	oldAlgo := &pb.Algorithm{FilePath: "old.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	require.NoError(t, services.SetAlgorithm(ctx, image, oldAlgo))
	require.NoError(t, services.UpdateStatus(ctx, image, pb.Service_Status_INTERVIEW, nil))
	oldRaw, err := repository.AlgorithmJSON(oldAlgo)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image, algorithm) VALUES ('earlier', $1, $2)`, image, oldRaw)
	require.NoError(t, err)

	changed, err := services.PinAndSetAlgorithm(ctx, image, "", oldAlgo, first)
	require.NoError(t, err)
	require.True(t, changed)
	var earlier *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT image_digest FROM strategy_version WHERE id = 'earlier'`).Scan(&earlier))
	require.Nil(t, earlier)

	_, err = service.RunImage(ctx, pool, image, "earlier", "")
	var pre *service.PreDigestVersionError
	require.ErrorAs(t, err, &pre)

	_, err = pool.Exec(ctx, `INSERT INTO strategy_version (id, service_image) VALUES ('later', $1)`, image)
	require.NoError(t, err)
	later, err := service.RunImage(ctx, pool, image, "later", "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+first, later)
}

func TestLocalImageRunsTheTag(t *testing.T) {
	pool := newRunPool(t)
	ctx := context.Background()
	require.NoError(t, repository.CreateTables(ctx, pool))
	_, err := pool.Exec(ctx, `INSERT INTO service (image) VALUES ('algo:local'), ('ghcr.io/acme/algo:v1')`)
	require.NoError(t, err)
	ref, err := service.RunImage(ctx, pool, "algo:local", "", "")
	require.NoError(t, err)
	require.Equal(t, "algo:local", ref)

	_, err = service.RunImage(ctx, pool, "ghcr.io/acme/algo:v1", "", "")
	require.Error(t, err)
	var missing *container.ImageDigestMissingError
	require.ErrorAs(t, err, &missing)
}

func newRunPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}
