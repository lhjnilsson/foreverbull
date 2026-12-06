package stream_test

import (
	"testing"

	internalstream "github.com/lhjnilsson/foreverbull/internal/stream"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/stretchr/testify/require"
)

func TestServiceInterviewOrchestrationOrder(t *testing.T) {
	t.Parallel()

	plan, err := stream.NewServiceInterviewOrchestration("ghcr.io/acme/algo:local")
	require.NoError(t, err)
	require.Equal(t, []string{"start service", "sanity check", "interview", "stop service"}, stepNames(plan))

	require.Equal(t, []string{"start"}, methods(plan.Steps[0].Messages))
	require.Equal(t, []string{"sanity_check"}, methods(plan.Steps[1].Messages))
	require.Equal(t, []string{"interview"}, methods(plan.Steps[2].Messages))
	// Stop is the message before READY. A failed stop does not mark the service ready.
	require.Equal(t, []string{"stop", "status"}, methods(plan.Steps[3].Messages))
	require.Equal(t, []string{"stop", "status"}, methods(plan.Fallback))

	var ready stream.UpdateServiceStatusCommand
	require.NoError(t, plan.Steps[3].Messages[1].ParsePayload(&ready))
	require.Equal(t, pb.Service_Status_READY, ready.Status)
	require.Empty(t, ready.Reason)

	var failed stream.UpdateServiceStatusCommand
	require.NoError(t, plan.Fallback[1].ParsePayload(&failed))
	require.Equal(t, pb.Service_Status_ERROR, failed.Status)
	require.Empty(t, failed.Reason)

	var start stream.ServiceStartCommand
	require.NoError(t, plan.Steps[0].Messages[0].ParsePayload(&start))
	var sanity stream.InstanceSanityCheckCommand
	require.NoError(t, plan.Steps[1].Messages[0].ParsePayload(&sanity))
	var interview stream.InstanceInterviewCommand
	require.NoError(t, plan.Steps[2].Messages[0].ParsePayload(&interview))
	var stop stream.InstanceStopCommand
	require.NoError(t, plan.Steps[3].Messages[0].ParsePayload(&stop))
	var fallbackStop stream.InstanceStopCommand
	require.NoError(t, plan.Fallback[0].ParsePayload(&fallbackStop))

	require.NotEmpty(t, start.InstanceID)
	require.Equal(t, []string{start.InstanceID}, sanity.IDs)
	require.Equal(t, start.InstanceID, interview.ID)
	require.Equal(t, start.InstanceID, stop.ID)
	require.Equal(t, start.InstanceID, fallbackStop.ID)
	require.Equal(t, "ghcr.io/acme/algo:local", start.Image)
	require.Equal(t, start.Image, sanity.Image)
	require.Equal(t, start.Image, interview.Image)
	require.Equal(t, start.Image, ready.Image)
	require.Equal(t, start.Image, failed.Image)
}

func TestServiceInterviewOrchestrationRejectsAnEmptyImage(t *testing.T) {
	t.Parallel()

	plan, err := stream.NewServiceInterviewOrchestration("  ")
	require.Nil(t, plan)
	require.EqualError(t, err, "service image is empty")
}

func stepNames(plan *stream.InterviewPlan) []string {
	names := make([]string, 0, len(plan.Steps))
	for _, step := range plan.Steps {
		names = append(names, step.Name)
	}
	return names
}

func methods(messages []internalstream.Message) []string {
	out := make([]string, 0, len(messages))
	for _, message := range messages {
		out = append(out, message.GetMsg().GetMethod())
	}
	return out
}
