package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func TestStartupRecoversChecksBeforeConsumers(t *testing.T) {
	order := make([]string, 0)
	db := &startupDB{order: &order}
	eng := container.NewMockEngine(t)
	eng.On("Remove", mock.Anything, "pod-1").Return(nil)
	sub := &startupSub{order: &order}
	app := fx.New(
		fx.NopLogger,
		fx.Provide(
			func() postgres.Query { return db },
			func() container.Engine { return eng },
			func() Subscriber { return sub },
		),
		fx.Invoke(startServiceCommands),
	)
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	require.NoError(t, app.Stop(context.Background()))

	require.Equal(t, []string{
		"recover",
		"service.start",
		"instance.interview",
		"instance.sanity_check",
		"instance.stop",
		"service.status",
	}, order)
	require.Equal(t, usercopy.InterviewInterrupted(), db.sentence)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

type startupSub struct {
	order *[]string
}

func (s *startupSub) Subscribe(component, method string, _ func(context.Context, stream.Message) error) error {
	*s.order = append(*s.order, component+"."+method)
	return nil
}

func (s *startupSub) Unsubscribe() error { return nil }

type startupDB struct {
	order    *[]string
	sentence string
}

func (db *startupDB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "status <>") {
		*db.order = append(*db.order, "reconcile")
		return startupEmpty{}, nil
	}
	if strings.Contains(sql, "WHERE status") {
		*db.order = append(*db.order, "recover")
		return &startupImages{}, nil
	}
	return &startupPods{}, nil
}

func (db *startupDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return startupRow{}
}

func (db *startupDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "UPDATE service SET status") {
		db.sentence = args[2].(string)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type startupImages struct{ used bool }

func (r *startupImages) Close()                        {}
func (r *startupImages) Err() error                    { return nil }
func (r *startupImages) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *startupImages) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *startupImages) Next() bool {
	if r.used {
		return false
	}
	r.used = true
	return true
}
func (r *startupImages) Scan(dest ...any) error {
	*dest[0].(*string) = "algo:local"
	return nil
}
func (r *startupImages) Values() ([]any, error) { return nil, nil }
func (r *startupImages) RawValues() [][]byte    { return nil }
func (r *startupImages) Conn() *pgx.Conn        { return nil }
func (r *startupImages) TypeMap() *pgtype.Map   { return nil }

type startupPods struct{ used bool }

func (r *startupPods) Close()                        {}
func (r *startupPods) Err() error                    { return nil }
func (r *startupPods) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *startupPods) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *startupPods) Next() bool {
	if r.used {
		return false
	}
	r.used = true
	return true
}
func (r *startupPods) Scan(dest ...any) error {
	*dest[0].(*string) = "pod-1"
	image := "algo:local"
	*dest[1].(**string) = &image
	*dest[2].(**string) = nil
	*dest[3].(**int32) = nil
	*dest[4].(*pb.Instance_Status_Status) = pb.Instance_Status_RUNNING
	*dest[5].(**string) = nil
	*dest[6].(*time.Time) = time.Unix(1, 0).UTC()
	return nil
}
func (r *startupPods) Values() ([]any, error) { return nil, nil }
func (r *startupPods) RawValues() [][]byte    { return nil }
func (r *startupPods) Conn() *pgx.Conn        { return nil }
func (r *startupPods) TypeMap() *pgtype.Map   { return nil }

type startupRow struct{}

func (startupRow) Scan(...any) error { return nil }

func TestStartupReconcilesInstancesBeforeConsumers(t *testing.T) {
	order := make([]string, 0)
	db := &startupDB{order: &order}
	eng := container.NewMockEngine(t)
	eng.On("Remove", mock.Anything, "pod-1").Return(nil)
	sub := &startupSub{order: &order}
	app := fx.New(
		fx.NopLogger,
		fx.Provide(
			func() postgres.Query { return db },
			func() container.Engine { return &startupLister{Engine: eng} },
			func() Subscriber { return sub },
		),
		fx.Invoke(startServiceCommands),
	)
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	require.NoError(t, app.Stop(context.Background()))

	require.Equal(t, []string{
		"recover",
		"reconcile",
		"service.start",
		"instance.interview",
		"instance.sanity_check",
		"instance.stop",
		"service.status",
	}, order)
}

func TestStartupStopsWhenInstanceReconcileCannotListPods(t *testing.T) {
	order := make([]string, 0)
	db := &startupDB{order: &order}
	eng := container.NewMockEngine(t)
	eng.On("Remove", mock.Anything, "pod-1").Return(nil)
	sub := &startupSub{order: &order}
	app := fx.New(
		fx.NopLogger,
		fx.Provide(
			func() postgres.Query { return db },
			func() container.Engine {
				return &startupLister{Engine: eng, err: errors.New("api down")}
			},
			func() Subscriber { return sub },
		),
		fx.Invoke(startServiceCommands),
	)
	require.NoError(t, app.Err())
	err := app.Start(context.Background())
	require.ErrorContains(t, err, "reconcile stale service instances")
	require.ErrorContains(t, err, "api down")
	require.Equal(t, []string{"recover"}, order)
}

type startupLister struct {
	container.Engine
	err error
}

func (s *startupLister) ServicePodNames(context.Context) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	return nil, nil
}

type startupEmpty struct{}

func (startupEmpty) Close()                                       {}
func (startupEmpty) Err() error                                   { return nil }
func (startupEmpty) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (startupEmpty) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (startupEmpty) Next() bool                                   { return false }
func (startupEmpty) Scan(...any) error                            { return errors.New("no row") }
func (startupEmpty) Values() ([]any, error)                       { return nil, nil }
func (startupEmpty) RawValues() [][]byte                          { return nil }
func (startupEmpty) Conn() *pgx.Conn                              { return nil }
func (startupEmpty) TypeMap() *pgtype.Map                         { return nil }
