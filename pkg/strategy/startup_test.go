package strategy

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func TestRecoverFinishesBeforeGRPCServe(t *testing.T) {
	var order []string
	db := &recoverDB{order: &order}
	eng := container.NewMockEngine(t)
	app := fx.New(
		fx.NopLogger,
		fx.Provide(
			func() postgres.Query { return db },
			func() container.Engine { return eng },
		),
		fx.Invoke(func(lc fx.Lifecycle) {
			lc.Append(fx.Hook{OnStart: func(context.Context) error {
				order = append(order, "serve")
				return nil
			}})
		}),
		fx.Invoke(func(db postgres.Query, runtime container.Engine) error {
			return recoverExperiments(db, runtime)
		}),
	)
	require.NoError(t, app.Err())
	require.Equal(t, []string{"recover"}, order)

	require.NoError(t, app.Start(context.Background()))
	require.Equal(t, []string{"recover", "serve"}, order)
	require.NoError(t, app.Stop(context.Background()))
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

type recoverDB struct {
	order *[]string
}

func (db *recoverDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	*db.order = append(*db.order, "recover")
	return &recoverRows{}, nil
}

func (db *recoverDB) QueryRow(context.Context, string, ...any) pgx.Row { return recoverRow{} }

func (db *recoverDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

type recoverRows struct{}

func (recoverRows) Close()                        {}
func (recoverRows) Err() error                    { return nil }
func (recoverRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (recoverRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (recoverRows) Next() bool             { return false }
func (recoverRows) Scan(...any) error      { return nil }
func (recoverRows) Values() ([]any, error) { return nil, nil }
func (recoverRows) RawValues() [][]byte    { return nil }
func (recoverRows) Conn() *pgx.Conn        { return nil }
func (recoverRows) TypeMap() *pgtype.Map   { return nil }

type recoverRow struct{}

func (recoverRow) Scan(...any) error { return nil }
