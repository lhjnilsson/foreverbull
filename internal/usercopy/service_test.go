package usercopy_test

import (
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestServiceImagePull(t *testing.T) {
	require.Equal(t,
		"Couldn't pull the image 'bdd/not-an-image:missing', so the service didn't start. Check the image name and tag, then register the service again with the right image.",
		usercopy.ServiceImagePull("bdd/not-an-image:missing"),
	)
}

func TestServiceDidNotRunUsesTheWait(t *testing.T) {
	require.Equal(t, 10*time.Second, container.ServiceRunningWait)
	require.Equal(t,
		"The service for image 'ghcr.io/lhjnilsson/zipline:local' didn't start running within 10 seconds. Check that the image starts a foreverbull service, then register the service again.",
		usercopy.ServiceDidNotRun("ghcr.io/lhjnilsson/zipline:local", container.ServiceRunningWait),
	)
}

func TestServiceStartInternal(t *testing.T) {
	require.Equal(t,
		"Couldn't start the service for image 'ghcr.io/lhjnilsson/zipline:local' because of a problem inside foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceStartInternal("ghcr.io/lhjnilsson/zipline:local"),
	)
}

func TestServiceStartDisabledNamesTheHelmKey(t *testing.T) {
	require.Equal(t, "broker.services.start.enabled", usercopy.ServiceStartHelmKey)
	require.Equal(t,
		"This broker isn't set up to start services, so the service for image 'algo:local' wasn't registered. To allow it, set `broker.services.start.enabled: true` in the Helm values and upgrade the release, then register the service again.",
		usercopy.ServiceStartDisabled("algo:local"),
	)
	require.Contains(t, usercopy.ServiceStartDisabled("algo:local"), usercopy.ServiceStartHelmKey)
}

func TestServiceStartDisabledAfterRegisterNamesTheHelmKey(t *testing.T) {
	require.Equal(t,
		"This broker isn't set up to start services, so the service for image 'algo:local' was registered but didn't start. To allow it, set `broker.services.start.enabled: true` in the Helm values and upgrade the release, then register the service again.",
		usercopy.ServiceStartDisabledAfterRegister("algo:local"),
	)
	require.Contains(t, usercopy.ServiceStartDisabledAfterRegister("algo:local"), usercopy.ServiceStartHelmKey)
}

func TestServiceImageInvalid(t *testing.T) {
	const want = "The image reference isn't valid, so the service wasn't registered. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then register the service again."
	require.Equal(t, want, usercopy.ServiceImageInvalid())
	require.NotContains(t, usercopy.ServiceImageInvalid(), "not an image")
}

func TestServiceStartNotQueued(t *testing.T) {
	require.Equal(t,
		"Couldn't queue the service for image 'algo:local' to start, so it wasn't registered. Check that foreverbull is running (for a local install, run `fbenv status`), then register the service again.",
		usercopy.ServiceStartNotQueued("algo:local"),
	)
}

func TestServiceStartNotRemoved(t *testing.T) {
	require.Equal(t,
		"Couldn't queue the service for image 'algo:local' to start, and couldn't remove it afterwards, so it's registered but won't start. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceStartNotRemoved("algo:local"),
	)
}

func TestServiceStartNotWired(t *testing.T) {
	require.Equal(t,
		"This broker can't start services because of a problem inside foreverbull, so the service for image 'algo:local' wasn't registered. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceStartNotWired("algo:local"),
	)
}

func TestInterviewSentencesArePlaceholders(t *testing.T) {
	sentences := []string{
		usercopy.InterviewInstanceMissing(),
		usercopy.InterviewNoInfo(),
		usercopy.InterviewUnreachable(),
		usercopy.InterviewNoFunctions(),
		usercopy.InterviewNotStored(),
		usercopy.InterviewTimedOut(),
		usercopy.InterviewInstanceDown(),
		usercopy.InterviewNotStopped(),
		usercopy.InterviewNotReady(),
	}
	for _, sentence := range sentences {
		require.NotEmpty(t, sentence)
		require.NotContains(t, sentence, "127.0.0.1")
		require.NotContains(t, sentence, "postgres://")
		require.NotContains(t, sentence, "rpc error")
	}
	require.Equal(t, "Couldn't find the worker for this service, so the service isn't ready.", usercopy.InterviewInstanceMissing())
	require.Equal(t, "The worker didn't report an algorithm, so the service isn't ready.", usercopy.InterviewNoInfo())
	require.Equal(t, "Couldn't reach the worker, so the service isn't ready.", usercopy.InterviewUnreachable())
	require.Equal(t, "The worker's algorithm has no functions, so the service isn't ready.", usercopy.InterviewNoFunctions())
	require.Equal(t, "Couldn't save the worker's algorithm, so the service isn't ready.", usercopy.InterviewNotStored())
	require.Equal(t, "The worker didn't answer in time, so the service isn't ready.", usercopy.InterviewTimedOut())
	require.Equal(t, "The worker stopped before it reported an algorithm, so the service isn't ready.", usercopy.InterviewInstanceDown())
	require.Equal(t, "Couldn't stop the worker after reading its algorithm, so the service isn't ready.", usercopy.InterviewNotStopped())
	require.Equal(t, "Couldn't mark the service ready after saving its algorithm, so the service isn't ready.", usercopy.InterviewNotReady())
}

func TestServiceImageHasCredentialsDoesNotEchoTheReference(t *testing.T) {
	sentence := usercopy.ServiceImageHasCredentials()
	require.Equal(t,
		"The image reference has a username or password in it, so the service wasn't registered and nothing was stored. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then register the service again.",
		sentence,
	)
	require.NotContains(t, sentence, "s3cret")
	require.NotContains(t, sentence, "@")
}
