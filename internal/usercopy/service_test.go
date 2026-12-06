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

func TestInterviewSentences(t *testing.T) {
	require.Equal(t,
		"foreverbull lost track of the image it started to check it, so the service isn't ready. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewInstanceMissing(),
	)
	require.Equal(t,
		"The image started but didn't report an algorithm, so the service isn't ready. This happens when the image doesn't run a foreverbull algorithm, for example the backtest engine image. Check that the image starts your algorithm with foreverbull, then register it again.",
		usercopy.InterviewNoInfo(),
	)
	require.Equal(t,
		"The image answered with an error when foreverbull asked for its algorithm, so the service isn't ready. Registering the same image again will fail the same way. Fix the algorithm, rebuild the image, then register it again.",
		usercopy.InterviewUnreachable(),
	)
	require.Equal(t,
		"The image's algorithm has no functions, so there's nothing for foreverbull to run and the service isn't ready. Add at least one function to the algorithm, rebuild the image, then register it again.",
		usercopy.InterviewNoFunctions(),
	)
	require.Equal(t,
		"foreverbull couldn't save the image's algorithm, so the service isn't ready. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewNotStored(),
	)
	require.Equal(t,
		"The image didn't answer within 30 seconds of starting, so the service isn't ready. Check that the image starts your algorithm with foreverbull and is ready within 30 seconds. If it is, run `fbenv status` to check that the environment is running, then register it again.",
		usercopy.InterviewTimedOut(),
	)
	require.Equal(t,
		"The image stopped before it reported its algorithm, so the service isn't ready. Check that the image starts your algorithm without an error, rebuild it, then register it again.",
		usercopy.InterviewInstanceDown(),
	)
	require.Equal(t,
		"foreverbull saved the image's algorithm but couldn't stop the image it started to check it, so the service isn't ready, and that image may still be running. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewNotStopped(),
	)
	require.Equal(t,
		"foreverbull saved the image's algorithm and stopped the image it started, but couldn't mark the service ready. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewNotReady(),
	)
	require.Equal(t,
		"foreverbull restarted before it finished checking the image, so the service isn't ready. Register the image again to check it.",
		usercopy.InterviewInterrupted(),
	)
	require.Equal(t,
		"foreverbull restarted before it finished checking the image, so the service isn't ready, and that image may still be running. Register the image again to check it. An image left running is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewInterruptedNotStopped(),
	)
}

func TestReregisterRefusals(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	require.Equal(t,
		"'ghcr.io/acme/algo:local' is already registered and READY, so it wasn't registered again. To use it, run `fbull strategy version add <strategy> --image ghcr.io/acme/algo:local`. To register a changed algorithm, build it under a new tag and register that tag.",
		usercopy.ServiceAlreadyReady(image),
	)
	require.Contains(t, usercopy.ServiceAlreadyReady(image), "fbull strategy version add <strategy> --image "+image)
	require.Equal(t,
		"'ghcr.io/acme/algo:local' is still being checked, so it wasn't registered again. The check takes up to about 30 seconds after the image starts. Wait until the Services page shows it as READY or ERROR. Use it if it's READY. If it's in ERROR, read the reason there and register it again.",
		usercopy.ServiceBeingChecked(image),
	)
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
