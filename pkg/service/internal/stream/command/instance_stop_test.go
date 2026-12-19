package command_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/dependency"
	st "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestInstanceStopRejectsABadPayload(t *testing.T) {
	msg := new(stream.MockMessage)
	msg.On("ParsePayload", mock.Anything).Return(errors.New("bad json"))

	err := command.InstanceStop(context.Background(), msg)
	require.ErrorContains(t, err, "error unmarshalling InstanceStop payload")
	require.ErrorContains(t, err, "bad json")
}

func TestInstanceStopRejectsAnEmptyID(t *testing.T) {
	msg := new(stream.MockMessage)
	msg.On("ParsePayload", &st.InstanceStopCommand{}).Return(nil)

	err := command.InstanceStop(context.Background(), msg)
	require.EqualError(t, err, "instance id is empty")
}

func TestInstanceStopReturnsTheRemoveError(t *testing.T) {
	conn := &recordingConn{}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(errors.New("api down"))

	err := command.InstanceStop(context.Background(), stopMessage(t, conn, eng, "worker-1"))
	require.ErrorContains(t, err, "error removing instance")
	require.ErrorContains(t, err, "api down")
	require.Empty(t, conn.execs)
}

func TestInstanceStopMarksTheInstanceCompleted(t *testing.T) {
	conn := &recordingConn{}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.InstanceStop(context.Background(), stopMessage(t, conn, eng, "worker-1"))
	require.NoError(t, err)
	require.Len(t, conn.execs, 1)
	require.Contains(t, conn.execs[0].sql, "UPDATE service_instance SET status")
	require.Equal(t, "worker-1", conn.execs[0].args[0])
	require.Equal(t, pb.Instance_Status_COMPLETED, conn.execs[0].args[1])
}

func stopMessage(t *testing.T, conn *recordingConn, eng container.Engine, id string) *stream.MockMessage {
	t.Helper()
	msg := new(stream.MockMessage)
	msg.On("MustGet", dependency.ContainerDep).Return(eng)
	msg.On("MustGet", stream.DBDep).Return(conn)
	msg.On("ParsePayload", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*st.InstanceStopCommand)
		payload.ID = id
	})
	return msg
}

func TestInstanceStopKeepsADeadlineAfterTheCommandIsCanceled(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	cancel()

	conn := &recordingConn{}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Run(func(args mock.Arguments) {
		stopCtx := args.Get(0).(context.Context)
		require.NoError(t, stopCtx.Err())
		deadline, ok := stopCtx.Deadline()
		require.True(t, ok)
		// interviewStopWait is 30s, the same budget as a register stop.
		require.WithinDuration(t, time.Now().Add(30*time.Second), deadline, 2*time.Second)
	}).Return(nil)

	err := command.InstanceStop(parent, stopMessage(t, conn, eng, "worker-1"))
	require.NoError(t, err)
	require.Len(t, conn.execs, 1)
	require.Contains(t, conn.execs[0].sql, "UPDATE service_instance SET status")
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestInstanceStopRejectsWhitespaceID(t *testing.T) {
	msg := new(stream.MockMessage)
	msg.On("ParsePayload", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*st.InstanceStopCommand)
		payload.ID = "  "
	})

	err := command.InstanceStop(context.Background(), msg)
	require.EqualError(t, err, "instance id is empty")
}
