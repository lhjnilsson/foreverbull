package command_test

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
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRecoverInterruptedChecksStopsThePodAndMarksError(t *testing.T) {
	db := &interruptedDB{images: []string{"algo:local"}, pods: map[string][]string{"algo:local": {"pod-1"}}}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "pod-1").Return(nil)

	require.NoError(t, command.RecoverInterruptedChecks(context.Background(), db, eng))
	require.Equal(t, []interruptedUpdate{{image: "algo:local", text: usercopy.InterviewInterrupted()}}, db.updates)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestRecoverInterruptedChecksCountsAMissingPodAsStopped(t *testing.T) {
	db := &interruptedDB{images: []string{"algo:local"}}
	eng := new(container.MockEngine)

	require.NoError(t, command.RecoverInterruptedChecks(context.Background(), db, eng))
	require.Equal(t, []interruptedUpdate{{image: "algo:local", text: usercopy.InterviewInterrupted()}}, db.updates)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestRecoverInterruptedChecksSaysThePodMayStillBeRunning(t *testing.T) {
	db := &interruptedDB{images: []string{"algo:local"}, pods: map[string][]string{"algo:local": {"pod-1"}}}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "pod-1").Return(errors.New("api down"))

	require.NoError(t, command.RecoverInterruptedChecks(context.Background(), db, eng))
	require.Equal(t, []interruptedUpdate{{
		image: "algo:local",
		text:  usercopy.InterviewInterruptedNotStopped(),
	}}, db.updates)
}

type interruptedUpdate struct {
	image string
	text  string
}

type interruptedDB struct {
	images  []string
	pods    map[string][]string
	updates []interruptedUpdate
}

func (db *interruptedDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "WHERE status") {
		return &stringRows{values: db.images}, nil
	}
	image := args[0].(string)
	return &instanceRows{ids: db.pods[image]}, nil
}

func (db *interruptedDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return errRow{err: errors.New("query row is not used")}
}

func (db *interruptedDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "UPDATE service SET status") {
		db.updates = append(db.updates, interruptedUpdate{image: args[0].(string), text: args[2].(string)})
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type stringRows struct {
	values []string
	index  int
}

func (r *stringRows) Close()                        {}
func (r *stringRows) Err() error                    { return nil }
func (r *stringRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *stringRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *stringRows) Next() bool {
	if r.index >= len(r.values) {
		return false
	}
	r.index++
	return true
}
func (r *stringRows) Scan(dest ...any) error {
	*dest[0].(*string) = r.values[r.index-1]
	return nil
}
func (r *stringRows) Values() ([]any, error) { return nil, nil }
func (r *stringRows) RawValues() [][]byte    { return nil }
func (r *stringRows) Conn() *pgx.Conn        { return nil }
func (r *stringRows) TypeMap() *pgtype.Map   { return nil }

type instanceRows struct {
	ids   []string
	index int
}

func (r *instanceRows) Close()                        {}
func (r *instanceRows) Err() error                    { return nil }
func (r *instanceRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *instanceRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r *instanceRows) Next() bool {
	if r.index >= len(r.ids) {
		return false
	}
	r.index++
	return true
}
func (r *instanceRows) Scan(dest ...any) error {
	*dest[0].(*string) = r.ids[r.index-1]
	image := "algo:local"
	*dest[1].(**string) = &image
	*dest[2].(**string) = nil
	*dest[3].(**int32) = nil
	*dest[4].(*pb.Instance_Status_Status) = pb.Instance_Status_RUNNING
	*dest[5].(**string) = nil
	*dest[6].(*time.Time) = time.Unix(1, 0).UTC()
	return nil
}
func (r *instanceRows) Values() ([]any, error) { return nil, nil }
func (r *instanceRows) RawValues() [][]byte    { return nil }
func (r *instanceRows) Conn() *pgx.Conn        { return nil }
func (r *instanceRows) TypeMap() *pgtype.Map   { return nil }
