package command_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/dependency"
	ss "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestServiceStartRecordsReadyWhenThePodIsRunning(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)

	require.NoError(t, command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1")))

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_READY, status)
	require.Empty(t, text)
	require.True(t, conn.insertedInstance())
	eng.AssertNumberOfCalls(t, "Start", 1)
	eng.AssertNumberOfCalls(t, "WaitRunning", 1)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestServiceStartRecordsThePullSentence(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "bdd/not-an-image:missing"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.ImagePullError{
		Image:  image,
		Reason: "ErrImagePull",
	})
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, usercopy.ServiceImagePull(image))
	var pull *container.ImagePullError
	require.ErrorAs(t, err, &pull)
	require.Equal(t, "ErrImagePull", pull.Reason)

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceImagePull(image), text)
	require.False(t, conn.insertedInstance())
	eng.AssertNumberOfCalls(t, "Start", 1)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartDisabledRecordsTheRefusalAndCreatesNoPod(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "false")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t,
		"This broker isn't set up to start services, so the service for image 'ghcr.io/lhjnilsson/zipline:local' was registered but didn't start. To allow it, set `broker.services.start.enabled: true` in the Helm values and upgrade the release, then register the service again.",
		text,
	)
	require.Equal(t, usercopy.ServiceStartDisabledAfterRegister(image), text)
	eng.AssertNotCalled(t, "Start", mock.Anything, mock.Anything, mock.Anything)
	eng.AssertNotCalled(t, "WaitRunning", mock.Anything, mock.Anything)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestServiceStartRecordsTheWaitSentence(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.NotRunningError{Name: "worker-1"})
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait), text)
	require.False(t, conn.insertedInstance())
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartRecordsAnInternalFaultWhenThePodIsNotCreated(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(nil, errors.New("kube api down"))

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceStartInternal(image), text)
	eng.AssertNotCalled(t, "WaitRunning", mock.Anything, mock.Anything)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestServiceStartRecordsAnInternalFaultWhenTheInstanceInsertFails(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image, failInstance: true}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceStartInternal(image), text)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartDisabledWithNoRowWritesNothing(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "false")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image, missingService: true}
	eng := new(container.MockEngine)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.EqualError(t, err, "service start is disabled")
	require.Empty(t, conn.execs)
	eng.AssertNotCalled(t, "Start", mock.Anything, mock.Anything, mock.Anything)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestServiceStartDoesNotRemoveWhenThePodAlreadyExists(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	already := apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "worker-1")
	eng.On("Start", mock.Anything, image, "worker-1").Return(nil, fmt.Errorf("error creating pod: %w", already))

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)
	require.True(t, apierrors.IsAlreadyExists(err))
	require.Empty(t, conn.execs)
	_, _, wroteStatus := conn.statusUpdate()
	require.False(t, wroteStatus)
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
	eng.AssertNotCalled(t, "WaitRunning", mock.Anything, mock.Anything)
}

func TestServiceStartRemovesThePodWhenReadyStatusFails(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image, failReady: true}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceStartInternal(image), text)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartJoinsARemoveErrorAndStillStoresError(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.NotRunningError{Name: "worker-1"})
	eng.On("Remove", mock.Anything, "worker-1").Return(errors.New("delete failed"))

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait))
	require.ErrorContains(t, err, "delete failed")

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait), text)
}

func startMessage(t *testing.T, conn *recordingConn, eng container.Engine, image, instanceID string) *stream.MockMessage {
	t.Helper()
	msg := new(stream.MockMessage)
	msg.On("MustGet", stream.DBDep).Return(conn)
	msg.On("MustGet", dependency.ContainerDep).Return(eng)
	msg.On("ParsePayload", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		started := args.Get(0).(*ss.ServiceStartCommand)
		started.Image = image
		started.InstanceID = instanceID
	})
	return msg
}

type execCall struct {
	sql  string
	args []any
}

type recordingConn struct {
	image          string
	execs          []execCall
	failInstance   bool
	failReady      bool
	missingService bool
}

func (c *recordingConn) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "service_instance") {
		return &oneRow{scan: instanceScan(c.image)}, nil
	}
	if c.missingService {
		return &oneRow{empty: true}, nil
	}
	return &oneRow{scan: serviceScan(c.image)}, nil
}

func (c *recordingConn) QueryRow(context.Context, string, ...any) pgx.Row {
	return errRow{err: errors.New("query row is not used")}
}

func (c *recordingConn) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if c.failInstance && strings.Contains(sql, "INSERT INTO service_instance") {
		return pgconn.CommandTag{}, errors.New("insert failed")
	}
	if c.failReady && strings.Contains(sql, "UPDATE service SET status") && !strings.Contains(sql, "error=") {
		return pgconn.CommandTag{}, errors.New("status update failed")
	}
	c.execs = append(c.execs, execCall{sql: sql, args: args})
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (c *recordingConn) statusUpdate() (pb.Service_Status_Status, string, bool) {
	for _, call := range c.execs {
		if !strings.Contains(call.sql, "UPDATE service SET status") {
			continue
		}
		status := call.args[1].(pb.Service_Status_Status)
		if len(call.args) < 3 {
			return status, "", true
		}
		return status, call.args[2].(string), true
	}
	return 0, "", false
}

func (c *recordingConn) insertedInstance() bool {
	for _, call := range c.execs {
		if strings.Contains(call.sql, "INSERT INTO service_instance") {
			return true
		}
	}
	return false
}

type oneRow struct {
	used  bool
	empty bool
	scan  func(dest ...any) error
}

func (r *oneRow) Close()                                       {}
func (r *oneRow) Err() error                                   { return nil }
func (r *oneRow) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *oneRow) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *oneRow) Next() bool {
	if r.empty || r.used {
		return false
	}
	r.used = true
	return true
}
func (r *oneRow) Scan(dest ...any) error { return r.scan(dest...) }
func (r *oneRow) Values() ([]any, error) { return nil, nil }
func (r *oneRow) RawValues() [][]byte    { return nil }
func (r *oneRow) Conn() *pgx.Conn        { return nil }
func (r *oneRow) TypeMap() *pgtype.Map   { return nil }

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

func serviceScan(image string) func(...any) error {
	return func(dest ...any) error {
		*dest[0].(*string) = image
		*dest[1].(*[]byte) = nil
		*dest[2].(*pb.Service_Status_Status) = pb.Service_Status_CREATED
		*dest[3].(**string) = nil
		*dest[4].(*time.Time) = time.Unix(1, 0).UTC()
		return nil
	}
}

func instanceScan(image string) func(...any) error {
	return func(dest ...any) error {
		*dest[0].(*string) = "worker-1"
		copied := image
		*dest[1].(**string) = &copied
		*dest[2].(**string) = nil
		*dest[3].(**int32) = nil
		*dest[4].(*pb.Instance_Status_Status) = pb.Instance_Status_CREATED
		*dest[5].(**string) = nil
		*dest[6].(*time.Time) = time.Unix(2, 0).UTC()
		return nil
	}
}
