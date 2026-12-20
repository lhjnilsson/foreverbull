package command_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/stretchr/testify/require"
)

func TestReconcileMarksAStartedInstanceStoppedWhenItsPodIsGone(t *testing.T) {
	for _, status := range []pb.Instance_Status_Status{
		pb.Instance_Status_RUNNING,
		pb.Instance_Status_CONFIGURED,
		pb.Instance_Status_EXECUTING,
	} {
		t.Run(status.String(), func(t *testing.T) {
			db := &reconcileDB{rows: []repository.OpenInstance{{ID: "pod-ready", Status: status}}}
			lister := &podLister{names: nil}

			require.NoError(t, command.ReconcileStaleInstances(context.Background(), db, lister))

			require.Equal(t, []reconcileUpdate{{
				id:     "pod-ready",
				status: pb.Instance_Status_COMPLETED,
			}}, db.updates)
		})
	}
}

func TestReconcileMarksACreatedInstanceErrorWhenItsPodIsGone(t *testing.T) {
	db := &reconcileDB{rows: []repository.OpenInstance{{ID: "pod-new", Status: pb.Instance_Status_CREATED}}}

	require.NoError(t, command.ReconcileStaleInstances(context.Background(), db, &podLister{}))

	require.Equal(t, []reconcileUpdate{{
		id:     "pod-new",
		status: pb.Instance_Status_ERROR,
		cause:  usercopy.InstanceLeftByRestart(),
	}}, db.updates)
}

func TestReconcileLeavesAnInstanceWhosePodIsStillThere(t *testing.T) {
	db := &reconcileDB{rows: []repository.OpenInstance{
		{ID: "live-ready", Status: pb.Instance_Status_RUNNING},
		{ID: "live-new", Status: pb.Instance_Status_CREATED},
		{ID: "gone-ready", Status: pb.Instance_Status_EXECUTING},
		{ID: "gone-new", Status: pb.Instance_Status_CREATED},
	}}
	lister := &podLister{names: []string{"live-ready", "live-new"}}

	require.NoError(t, command.ReconcileStaleInstances(context.Background(), db, lister))

	require.Equal(t, []reconcileUpdate{
		{id: "gone-ready", status: pb.Instance_Status_COMPLETED},
		{id: "gone-new", status: pb.Instance_Status_ERROR, cause: usercopy.InstanceLeftByRestart()},
	}, db.updates)
}

func TestReconcileFailsWhenThePodListFails(t *testing.T) {
	db := &reconcileDB{rows: []repository.OpenInstance{{ID: "pod-1", Status: pb.Instance_Status_RUNNING}}}
	lister := &podLister{err: errors.New("api down")}

	err := command.ReconcileStaleInstances(context.Background(), db, lister)
	require.ErrorContains(t, err, "list service pods")
	require.ErrorContains(t, err, "api down")
	require.False(t, db.queried)
	require.Empty(t, db.updates)
}

func TestReconcileFailsWhenThePodListDoesNotFinishAName(t *testing.T) {
	db := &reconcileDB{rows: []repository.OpenInstance{{ID: "pod-1", Status: pb.Instance_Status_CREATED}}}

	err := command.ReconcileStaleInstances(context.Background(), db, &podLister{names: []string{"ok", " "}})
	require.EqualError(t, err, "service pod name is empty")
	require.False(t, db.queried)
	require.Empty(t, db.updates)
}

func TestReconcileFailsWhenTheInstanceListFails(t *testing.T) {
	db := &reconcileDB{queryErr: errors.New("db down")}

	err := command.ReconcileStaleInstances(context.Background(), db, &podLister{})
	require.ErrorContains(t, err, "db down")
	require.Empty(t, db.updates)
}

func TestReconcileDoesNotWriteWhenAnOpenInstanceCannotBeClosed(t *testing.T) {
	for _, status := range []pb.Instance_Status_Status{
		pb.Instance_Status_COMPLETED,
		pb.Instance_Status_ERROR,
		pb.Instance_Status_Status(99),
	} {
		t.Run(status.String(), func(t *testing.T) {
			db := &reconcileDB{rows: []repository.OpenInstance{
				{ID: "earlier", Status: pb.Instance_Status_RUNNING},
				{ID: "bad", Status: status},
			}}

			err := command.ReconcileStaleInstances(context.Background(), db, &podLister{})
			require.ErrorContains(t, err, "instance bad")
			require.Empty(t, db.updates)
		})
	}
}

func TestReconcileFailsWhenAnInstanceIDIsEmpty(t *testing.T) {
	db := &reconcileDB{rows: []repository.OpenInstance{
		{ID: "pod-1", Status: pb.Instance_Status_RUNNING},
		{ID: " ", Status: pb.Instance_Status_CREATED},
	}}

	err := command.ReconcileStaleInstances(context.Background(), db, &podLister{})
	require.EqualError(t, err, "open service instance id is empty")
	require.Empty(t, db.updates)
}

func TestReconcileStopsWhenAStatusWriteFails(t *testing.T) {
	db := &reconcileDB{
		rows: []repository.OpenInstance{
			{ID: "first", Status: pb.Instance_Status_RUNNING},
			{ID: "second", Status: pb.Instance_Status_CREATED},
		},
		updateErr: map[string]error{"second": errors.New("disk full")},
	}

	err := command.ReconcileStaleInstances(context.Background(), db, &podLister{})
	require.ErrorContains(t, err, "disk full")
	require.Equal(t, []reconcileUpdate{{
		id:     "first",
		status: pb.Instance_Status_COMPLETED,
	}}, db.updates)
}

func TestReconcileDoesNotWriteWhenTheContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db := &reconcileDB{rows: []repository.OpenInstance{{ID: "pod-1", Status: pb.Instance_Status_RUNNING}}}

	err := command.ReconcileStaleInstances(ctx, db, &podLister{})
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, db.updates)
}

func TestReconcileLeavesRowsAloneWhenTheRunnerCannotListPods(t *testing.T) {
	db := &reconcileDB{queryErr: errors.New("should not query")}

	require.NoError(t, command.ReconcileStaleInstances(context.Background(), db, new(container.MockEngine)))
	require.False(t, db.queried)
	require.Empty(t, db.updates)
}

func TestReconcileRejectsAMissingPodClient(t *testing.T) {
	db := &reconcileDB{queryErr: errors.New("should not query")}

	err := command.ReconcileStaleInstances(context.Background(), db, nil)
	require.EqualError(t, err, "service pod client is missing")
	require.False(t, db.queried)
}

type podLister struct {
	container.Engine
	names []string
	err   error
}

func (p *podLister) ServicePodNames(context.Context) ([]string, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.names, nil
}

type reconcileUpdate struct {
	id     string
	status pb.Instance_Status_Status
	cause  string
}

type reconcileDB struct {
	rows      []repository.OpenInstance
	queryErr  error
	updateErr map[string]error
	updates   []reconcileUpdate
	queried   bool
}

func (db *reconcileDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	db.queried = true
	if db.queryErr != nil {
		return nil, db.queryErr
	}
	if !strings.Contains(sql, "status <>") {
		return nil, errors.New("unexpected query")
	}
	requireArgs := []any{pb.Instance_Status_COMPLETED, pb.Instance_Status_ERROR}
	if len(args) < 2 || args[0] != requireArgs[0] || args[1] != requireArgs[1] {
		return nil, errors.New("open instance query did not exclude terminal statuses")
	}
	return &openRows{rows: db.rows}, nil
}

func (db *reconcileDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return errRow{err: errors.New("query row is not used")}
}

func (db *reconcileDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if !strings.Contains(sql, "UPDATE service_instance SET status") {
		return pgconn.CommandTag{}, errors.New("unexpected exec")
	}
	update := reconcileUpdate{id: args[0].(string), status: args[1].(pb.Instance_Status_Status)}
	if strings.Contains(sql, "error=") {
		update.cause = args[2].(string)
	}
	if err := db.updateErr[update.id]; err != nil {
		return pgconn.CommandTag{}, err
	}
	db.updates = append(db.updates, update)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type openRows struct {
	rows  []repository.OpenInstance
	index int
}

func (r *openRows) Close()                        {}
func (r *openRows) Err() error                    { return nil }
func (r *openRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *openRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *openRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}
func (r *openRows) Scan(dest ...any) error {
	row := r.rows[r.index-1]
	*dest[0].(*string) = row.ID
	*dest[1].(*pb.Instance_Status_Status) = row.Status
	return nil
}
func (r *openRows) Values() ([]any, error) { return nil, nil }
func (r *openRows) RawValues() [][]byte    { return nil }
func (r *openRows) Conn() *pgx.Conn        { return nil }
func (r *openRows) TypeMap() *pgtype.Map   { return nil }
