package command_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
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

func TestServiceStartStoresTheAlgorithmThenMarksReady(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	algo := &pb.Algorithm{
		FilePath:  "algo.py",
		Functions: []*pb.Algorithm_Function{{Name: "handle_data"}},
	}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(net.JoinHostPort(host, strconv.Itoa(int(port))), nil)
	eng.On("Start", mock.Anything, image, "worker-1").Return(pod, nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	require.NoError(t, command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1")))

	writes := conn.serviceStatuses()
	require.Len(t, writes, 2)
	require.Equal(t, pb.Service_Status_INTERVIEW, writes[0].status)
	require.Empty(t, writes[0].text)
	require.Equal(t, pb.Service_Status_READY, writes[1].status)
	require.Empty(t, writes[1].text)
	require.True(t, conn.insertedInstance())
	stored := conn.storedAlgorithm()
	require.NotNil(t, stored)
	require.Equal(t, "algo.py", stored.GetFilePath())
	require.Len(t, stored.GetFunctions(), 1)
	require.Equal(t, "handle_data", stored.GetFunctions()[0].GetName())
	require.GreaterOrEqual(t, algorithmExecIndex(conn), 0)
	require.GreaterOrEqual(t, statusExecIndex(conn, pb.Service_Status_READY), 0)
	require.Less(t, algorithmExecIndex(conn), statusExecIndex(conn, pb.Service_Status_READY))
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartDoesNotMarkReadyWhenTheAlgorithmHasNoFunctions(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	host, port := startInfoServer(t, &pb.Algorithm{FilePath: "algo.py"}, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(net.JoinHostPort(host, strconv.Itoa(int(port))), nil)
	eng.On("Start", mock.Anything, image, "worker-1").Return(pod, nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.EqualError(t, err, usercopy.InterviewNoFunctions())

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.InterviewNoFunctions(), text)
	require.Nil(t, conn.storedAlgorithm())
	for _, write := range conn.serviceStatuses() {
		require.NotEqual(t, pb.Service_Status_READY, write.status)
	}
	eng.AssertNumberOfCalls(t, "Remove", 1)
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

func TestServiceStartStoresThePodCapAndDoesNotRemove(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(nil, &container.PodCapError{Running: 8, Limit: 8})

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, usercopy.ServicePodsAtCap(image, 8))

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServicePodsAtCap(image, 8), text)
	require.False(t, conn.insertedInstance())
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
	eng.AssertNotCalled(t, "WaitRunning", mock.Anything, mock.Anything)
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

func TestServiceStartRemovesAPodLeftAfterTheErrorWasStored(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil).Once()
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.NotRunningError{Name: "worker-1"}).Once()
	eng.On("Remove", mock.Anything, "worker-1").Return(errors.New("delete failed")).Once()
	already := apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "worker-1")
	eng.On("Start", mock.Anything, image, "worker-1").Return(nil, fmt.Errorf("error creating pod: %w", already)).Once()
	eng.On("Remove", mock.Anything, "worker-1").Return(nil).Once()

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, "delete failed")

	err = command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.Error(t, err)
	require.True(t, apierrors.IsAlreadyExists(err))
	eng.AssertNumberOfCalls(t, "Remove", 2)
}

func TestServiceStartDoesNotRemoveAnExistingPodThatIsNotInError(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	for _, status := range []pb.Service_Status_Status{
		pb.Service_Status_CREATED,
		pb.Service_Status_INTERVIEW,
		pb.Service_Status_READY,
	} {
		t.Run(status.String(), func(t *testing.T) {
			conn := &recordingConn{image: image, rowStatus: status, rowStatusSet: status != pb.Service_Status_CREATED}
			eng := new(container.MockEngine)
			already := apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "worker-1")
			eng.On("Start", mock.Anything, image, "worker-1").Return(nil, fmt.Errorf("error creating pod: %w", already))

			err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
			require.Error(t, err)
			require.True(t, apierrors.IsAlreadyExists(err))
			eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
		})
	}
}

func TestServiceStartDoesNotRemoveWhenTheErrorStatusCannotBeRead(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image, serviceReadLimit: 1}
	eng := new(container.MockEngine)
	already := apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "worker-1")
	eng.On("Start", mock.Anything, image, "worker-1").Return(nil, fmt.Errorf("error creating pod: %w", already))

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, "status read failed")
	require.True(t, apierrors.IsAlreadyExists(err))
	eng.AssertNotCalled(t, "Remove", mock.Anything, mock.Anything)
}

func TestServiceStartReportsARemoveFailureForAPodLeftInError(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image, rowStatus: pb.Service_Status_ERROR, rowStatusSet: true}
	eng := new(container.MockEngine)
	already := apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "worker-1")
	eng.On("Start", mock.Anything, image, "worker-1").Return(nil, fmt.Errorf("error creating pod: %w", already))
	eng.On("Remove", mock.Anything, "worker-1").Return(errors.New("delete failed"))

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, "delete failed")
	require.True(t, apierrors.IsAlreadyExists(err))
	_, _, wrote := conn.statusUpdate()
	require.False(t, wrote)
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartRecordsAnExitInsteadOfTheWait(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.PodExitError{
		Name: "worker-1", Phase: container.PodPhaseFailed, Reason: "OOMKilled",
	})
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	sentence, ok := usercopy.ServiceStoppedBeforeRunning(image, container.PodPhaseFailed, "OOMKilled")
	require.True(t, ok)
	require.ErrorContains(t, err, sentence)
	require.NotContains(t, sentence, "10 seconds")

	_, text, wrote := conn.statusUpdate()
	require.True(t, wrote)
	require.Equal(t, sentence, text)
	eng.AssertNumberOfCalls(t, "Remove", 1)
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

func TestServiceStartRemovesThePodWhenTheStatusUpdateFails(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image, failReady: true}
	eng := new(container.MockEngine)
	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return("10.0.0.8:50055", nil)
	eng.On("Start", mock.Anything, image, "worker-1").Return(pod, nil)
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

func TestServiceStartStoresErrorWhenTheCommandContextIsCanceled(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	conn := &recordingConn{image: image}
	ctx, cancel := context.WithCancel(context.Background())
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.NotRunningError{Name: "worker-1"}).Run(func(mock.Arguments) {
		cancel()
	})
	eng.On("Remove", mock.Anything, "worker-1").Return(nil).Run(func(args mock.Arguments) {
		require.NoError(t, args.Get(0).(context.Context).Err())
	})

	err := command.ServiceStart(ctx, startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait))

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait), text)
	require.Contains(t, conn.execs[len(conn.execs)-1].sql, "status=$4 OR status=$5")
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestServiceStartReadyWriteLeavesAMovedRow(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/lhjnilsson/zipline:local"
	algo := &pb.Algorithm{FilePath: "algo.py", Functions: []*pb.Algorithm_Function{{Name: "handle_data"}}}
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port, refuseFinish: true}
	eng := new(container.MockEngine)
	pod := new(container.MockContainer)
	pod.On("GetConnectionString").Return(net.JoinHostPort(host, strconv.Itoa(int(port))), nil)
	eng.On("Start", mock.Anything, image, "worker-1").Return(pod, nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(nil)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	require.NoError(t, command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1")))
	status, _, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_READY, status)
	require.NotNil(t, conn.storedAlgorithm())
}

func TestServiceStartAfterReregisterRecordsTheError(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/acme/algo:local"
	conn := &recordingConn{
		image:        image,
		rowStatus:    pb.Service_Status_INTERVIEW,
		rowStatusSet: true,
	}
	eng := new(container.MockEngine)
	eng.On("Start", mock.Anything, image, "worker-1").Return(new(container.MockContainer), nil)
	eng.On("WaitRunning", mock.Anything, "worker-1").Return(&container.NotRunningError{Name: "worker-1"})
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.ServiceStart(context.Background(), startMessage(t, conn, eng, image, "worker-1"))
	require.ErrorContains(t, err, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait))

	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_ERROR, status)
	require.Equal(t, usercopy.ServiceDidNotRun(image, container.ServiceRunningWait), text)
	var sawOpen bool
	for _, call := range conn.execs {
		if !strings.Contains(call.sql, "status=$4 OR status=$5") {
			continue
		}
		sawOpen = true
		require.Equal(t, pb.Service_Status_CREATED, call.args[3])
		require.Equal(t, pb.Service_Status_INTERVIEW, call.args[4])
	}
	require.True(t, sawOpen)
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
	image           string
	execs           []execCall
	failInstance    bool
	failReady       bool
	failAlgorithm   bool
	missingService  bool
	instanceMissing bool
	host            string
	port            int32
	instanceStatus  pb.Instance_Status_Status
	rowStatus       pb.Service_Status_Status
	rowStatusSet    bool
	// refuseFinish makes an ERROR or READY write that names the current status change nothing.
	refuseFinish bool
	// serviceReadLimit, when set, fails the service read after that many.
	serviceReadLimit int
	serviceReads     int
}

func (c *recordingConn) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "service_instance") {
		if c.instanceMissing {
			return &oneRow{empty: true}, nil
		}
		return &oneRow{scan: c.scanInstance}, nil
	}
	if c.missingService {
		return &oneRow{empty: true}, nil
	}
	c.serviceReads++
	if c.serviceReadLimit > 0 && c.serviceReads > c.serviceReadLimit {
		return nil, errors.New("status read failed")
	}
	return &oneRow{scan: c.scanService}, nil
}

func (c *recordingConn) QueryRow(context.Context, string, ...any) pgx.Row {
	return errRow{err: errors.New("query row is not used")}
}

func (c *recordingConn) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if ctx.Err() != nil {
		return pgconn.CommandTag{}, ctx.Err()
	}
	if c.failInstance && strings.Contains(sql, "INSERT INTO service_instance") {
		return pgconn.CommandTag{}, errors.New("insert failed")
	}
	if c.failReady && strings.Contains(sql, "UPDATE service SET status") && !strings.Contains(sql, "error=") {
		return pgconn.CommandTag{}, errors.New("status update failed")
	}
	if c.failAlgorithm && strings.Contains(sql, "UPDATE service SET algorithm") {
		return pgconn.CommandTag{}, errors.New("disk full")
	}
	if strings.Contains(sql, "status=$4 OR status=$5") {
		current := c.currentStatus()
		open := current == pb.Service_Status_CREATED || current == pb.Service_Status_INTERVIEW
		if c.refuseFinish || !open {
			c.execs = append(c.execs, execCall{sql: sql, args: args})
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}
		c.rowStatus = args[1].(pb.Service_Status_Status)
		c.rowStatusSet = true
		c.execs = append(c.execs, execCall{sql: sql, args: args})
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	limited := strings.Contains(sql, "AND status=")
	if limited && (c.refuseFinish || c.currentStatus() != args[len(args)-1].(pb.Service_Status_Status)) {
		c.execs = append(c.execs, execCall{sql: sql, args: args})
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	if strings.Contains(sql, "UPDATE service SET status") {
		c.rowStatus = args[1].(pb.Service_Status_Status)
		c.rowStatusSet = true
	}
	c.execs = append(c.execs, execCall{sql: sql, args: args})
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (c *recordingConn) currentStatus() pb.Service_Status_Status {
	if !c.rowStatusSet {
		return pb.Service_Status_CREATED
	}
	return c.rowStatus
}

type serviceStatusWrite struct {
	status pb.Service_Status_Status
	text   string
}

func (c *recordingConn) serviceStatuses() []serviceStatusWrite {
	out := make([]serviceStatusWrite, 0)
	for _, call := range c.execs {
		if !strings.Contains(call.sql, "UPDATE service SET status") {
			continue
		}
		write := serviceStatusWrite{status: call.args[1].(pb.Service_Status_Status)}
		if strings.Contains(call.sql, "error=") && len(call.args) >= 3 {
			write.text = call.args[2].(string)
		}
		out = append(out, write)
	}
	return out
}

func (c *recordingConn) statusUpdate() (pb.Service_Status_Status, string, bool) {
	writes := c.serviceStatuses()
	if len(writes) == 0 {
		return 0, "", false
	}
	last := writes[len(writes)-1]
	return last.status, last.text, true
}

func (c *recordingConn) storedAlgorithm() *pb.Algorithm {
	for _, call := range c.execs {
		if !strings.Contains(call.sql, "UPDATE service SET algorithm") {
			continue
		}
		raw, ok := call.args[1].([]byte)
		if !ok {
			continue
		}
		algo := &pb.Algorithm{}
		if err := json.Unmarshal(raw, algo); err != nil {
			return nil
		}
		return algo
	}
	return nil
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

func (c *recordingConn) scanService(dest ...any) error {
	*dest[0].(*string) = c.image
	*dest[1].(*[]byte) = nil
	*dest[2].(*pb.Service_Status_Status) = c.currentStatus()
	*dest[3].(**string) = nil
	*dest[4].(*time.Time) = time.Unix(1, 0).UTC()
	return nil
}

func (c *recordingConn) scanInstance(dest ...any) error {
	*dest[0].(*string) = "worker-1"
	copied := c.image
	*dest[1].(**string) = &copied
	if c.host == "" {
		*dest[2].(**string) = nil
	} else {
		host := c.host
		*dest[2].(**string) = &host
	}
	if c.port == 0 {
		*dest[3].(**int32) = nil
	} else {
		port := c.port
		*dest[3].(**int32) = &port
	}
	status := c.instanceStatus
	if status == 0 {
		status = pb.Instance_Status_CREATED
	}
	*dest[4].(*pb.Instance_Status_Status) = status
	*dest[5].(**string) = nil
	*dest[6].(*time.Time) = time.Unix(2, 0).UTC()
	return nil
}
