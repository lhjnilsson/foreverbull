package container

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestImagePullFailureReadsTheWaitingReason(t *testing.T) {
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: "bdd/not-an-image:missing"}}},
	}

	reason, image, failed := imagePullFailure(pod)
	require.False(t, failed)
	require.Empty(t, reason)
	require.Empty(t, image)

	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Image: "bdd/not-an-image:missing",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
	}}
	_, _, failed = imagePullFailure(pod)
	require.False(t, failed)

	for _, waiting := range []string{reasonErrImagePull, reasonImagePullBackOff} {
		pod.Status.ContainerStatuses[0].State.Waiting.Reason = waiting
		reason, image, failed = imagePullFailure(pod)
		require.True(t, failed)
		require.Equal(t, waiting, reason)
		require.Equal(t, "bdd/not-an-image:missing", image)
	}
}

func TestWaitRunningReturnsAPullFailureAtOnce(t *testing.T) {
	for _, waiting := range []string{reasonErrImagePull, reasonImagePullBackOff} {
		t.Run(waiting, func(t *testing.T) {
			eng := testEngine(t)
			_, err := eng.Start(context.Background(), "bdd/not-an-image:missing", "worker-1")
			require.NoError(t, err)
			setPodStatus(t, eng, "worker-1", corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "service",
					Image: "bdd/not-an-image:missing",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: waiting}},
				}},
			})

			started := time.Now()
			err = eng.WaitRunning(context.Background(), "worker-1")
			require.Less(t, time.Since(started), time.Second)

			var pull *ImagePullError
			require.ErrorAs(t, err, &pull)
			require.Equal(t, waiting, pull.Reason)
			require.Equal(t, "bdd/not-an-image:missing", pull.Image)
		})
	}
}

func TestWaitRunningWhenThePodIsRunning(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "ghcr.io/lhjnilsson/zipline:local", "worker-1")
	require.NoError(t, err)
	setPodStatus(t, eng, "worker-1", corev1.PodStatus{
		Phase: corev1.PodRunning,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "service",
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}},
	})

	require.NoError(t, eng.WaitRunning(context.Background(), "worker-1"))
}

func TestWaitRunningReturnsAtOnceWhenThePhaseIsTerminal(t *testing.T) {
	for _, phase := range []corev1.PodPhase{corev1.PodFailed, corev1.PodSucceeded} {
		t.Run(string(phase), func(t *testing.T) {
			eng := testEngine(t)
			_, err := eng.Start(context.Background(), "ghcr.io/lhjnilsson/zipline:local", "worker-1")
			require.NoError(t, err)
			setPodStatus(t, eng, "worker-1", corev1.PodStatus{Phase: phase})

			started := time.Now()
			err = eng.WaitRunning(context.Background(), "worker-1")
			require.Less(t, time.Since(started), time.Second)

			var exited *PodExitError
			require.ErrorAs(t, err, &exited)
			require.Equal(t, "worker-1", exited.Name)
			require.Equal(t, string(phase), exited.Phase)
			require.Empty(t, exited.Reason)
			var pending *NotRunningError
			require.NotErrorAs(t, err, &pending)
			var pull *ImagePullError
			require.NotErrorAs(t, err, &pull)
		})
	}
}

func TestWaitRunningReportsTheTerminatedReason(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "ghcr.io/lhjnilsson/zipline:local", "worker-1")
	require.NoError(t, err)
	setPodStatus(t, eng, "worker-1", corev1.PodStatus{
		Phase: corev1.PodFailed,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name: "service",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Reason:   "OOMKilled",
				Message:  "secret token sk-live and a stack",
				ExitCode: 137,
			}},
		}},
	})

	err = eng.WaitRunning(context.Background(), "worker-1")
	var exited *PodExitError
	require.ErrorAs(t, err, &exited)
	require.Equal(t, PodPhaseFailed, exited.Phase)
	require.Equal(t, "OOMKilled", exited.Reason)
	require.NotContains(t, err.Error(), "sk-live")
	require.NotContains(t, err.Error(), "10")
}

func TestWaitRunningStopsWhenThePodStaysPending(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "ghcr.io/lhjnilsson/zipline:local", "worker-1")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = eng.WaitRunning(ctx, "worker-1")
	require.Less(t, time.Since(started), 2*time.Second)

	var pending *NotRunningError
	require.ErrorAs(t, err, &pending)
	require.Equal(t, "worker-1", pending.Name)
	var pull *ImagePullError
	require.NotErrorAs(t, err, &pull)
}

func setPodStatus(t *testing.T, eng Engine, name string, status corev1.PodStatus) {
	t.Helper()

	client := eng.(*engine).client.CoreV1().Pods(testNamespace)
	pod, err := client.Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	pod.Status = status
	_, err = client.UpdateStatus(context.Background(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)
}
