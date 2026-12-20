package repository

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/stretchr/testify/require"
)

func TestListOpenStopsAtTheCap(t *testing.T) {
	rows := make([]OpenInstance, openInstanceReadCap+1)
	for i := range rows {
		rows[i] = OpenInstance{ID: fmt.Sprintf("id-%04d", i), Status: pb.Instance_Status_CREATED}
	}
	db := &openDB{rows: rows}

	_, err := (&Instance{Conn: db}).ListOpen(context.Background())
	require.ErrorIs(t, err, ErrTooManyOpenInstances)
	require.Equal(t, []any{
		pb.Instance_Status_COMPLETED,
		pb.Instance_Status_ERROR,
		openInstanceReadCap + 1,
	}, db.args)
}

func TestListOpenReturnsTheRowsUnderTheCap(t *testing.T) {
	db := &openDB{rows: []OpenInstance{
		{ID: "a", Status: pb.Instance_Status_CREATED},
		{ID: "b", Status: pb.Instance_Status_RUNNING},
	}}

	got, err := (&Instance{Conn: db}).ListOpen(context.Background())
	require.NoError(t, err)
	require.Equal(t, db.rows, got)
}

func TestListOpenReturnsAScanError(t *testing.T) {
	db := &openDB{scanErr: errors.New("bad row")}

	_, err := (&Instance{Conn: db}).ListOpen(context.Background())
	require.ErrorContains(t, err, "bad row")
}

type openDB struct {
	rows    []OpenInstance
	args    []any
	scanErr error
}

func (db *openDB) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	db.args = args
	return &openScan{rows: db.rows, scanErr: db.scanErr}, nil
}

func (db *openDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return openErrRow{err: errors.New("query row is not used")}
}

func (db *openDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("exec is not used")
}

type openScan struct {
	rows    []OpenInstance
	index   int
	scanErr error
}

func (r *openScan) Close()                        {}
func (r *openScan) Err() error                    { return nil }
func (r *openScan) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *openScan) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *openScan) Next() bool {
	if r.scanErr != nil {
		return r.index == 0
	}
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}
func (r *openScan) Scan(dest ...any) error {
	if r.scanErr != nil {
		r.index++
		return r.scanErr
	}
	row := r.rows[r.index-1]
	*dest[0].(*string) = row.ID
	*dest[1].(*pb.Instance_Status_Status) = row.Status
	return nil
}
func (r *openScan) Values() ([]any, error) { return nil, nil }
func (r *openScan) RawValues() [][]byte    { return nil }
func (r *openScan) Conn() *pgx.Conn        { return nil }
func (r *openScan) TypeMap() *pgtype.Map   { return nil }

type openErrRow struct{ err error }

func (r openErrRow) Scan(...any) error { return r.err }
