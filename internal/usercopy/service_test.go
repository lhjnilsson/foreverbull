package usercopy_test

import (
	"strings"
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

func TestServiceStoppedBeforeRunning(t *testing.T) {
	image := "ghcr.io/lhjnilsson/zipline:local"
	guide := "https://github.com/lhjnilsson/foreverbull/blob/main/docs/strategy-service-image.md"
	failed, ok := usercopy.ServiceStoppedBeforeRunning(image, "Failed", "OOMKilled")
	require.True(t, ok)
	require.Equal(t,
		"The service for image 'ghcr.io/lhjnilsson/zipline:local' failed before it was running (OOMKilled). Check that the image starts a foreverbull service ("+guide+") and keeps running, then register the service again.",
		failed,
	)
	failed, ok = usercopy.ServiceStoppedBeforeRunning(image, "Failed", "")
	require.True(t, ok)
	require.Equal(t,
		"The service for image 'ghcr.io/lhjnilsson/zipline:local' failed before it was running. Check that the image starts a foreverbull service ("+guide+") and keeps running, then register the service again.",
		failed,
	)
	exited, ok := usercopy.ServiceStoppedBeforeRunning(image, "Succeeded", "Completed")
	require.True(t, ok)
	require.Equal(t,
		"The service for image 'ghcr.io/lhjnilsson/zipline:local' exited before it was running (Completed). Check that the image starts a foreverbull service ("+guide+") and keeps running, then register the service again.",
		exited,
	)
	exited, ok = usercopy.ServiceStoppedBeforeRunning(image, "Succeeded", "secret token")
	require.True(t, ok)
	require.Equal(t,
		"The service for image 'ghcr.io/lhjnilsson/zipline:local' exited before it was running. Check that the image starts a foreverbull service ("+guide+") and keeps running, then register the service again.",
		exited,
	)
	_, ok = usercopy.ServiceStoppedBeforeRunning(image, "Pending", "OOMKilled")
	require.False(t, ok)
}

func TestInstanceLeftByRestart(t *testing.T) {
	require.Equal(t,
		"foreverbull restarted before this service was ready, so it isn't running. Start it again if you still want it running.",
		usercopy.InstanceLeftByRestart(),
	)
}

func TestServiceDidNotRunUsesTheWait(t *testing.T) {
	require.Equal(t, 10*time.Second, container.ServiceRunningWait)
	require.Equal(t,
		"The service for image 'ghcr.io/lhjnilsson/zipline:local' didn't start running within 10 seconds. Check that the image starts a foreverbull service (https://github.com/lhjnilsson/foreverbull/blob/main/docs/strategy-service-image.md), then register the service again.",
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
		"The image started but didn't report an algorithm, so the service isn't ready. This happens when the image doesn't run a foreverbull algorithm, for example the backtest engine image. Check that the image starts your algorithm with foreverbull (https://github.com/lhjnilsson/foreverbull/blob/main/docs/strategy-service-image.md), then register it again.",
		usercopy.InterviewNoInfo(),
	)
	require.Equal(t,
		"The image started but didn't report an image digest, so the service isn't ready. A tag that doesn't end in :local has to resolve to a sha256 digest so a later run stays on this image. Nothing was saved. Push the image to a registry or use a :local tag, then register the image again. If it still fails, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewNoDigest(),
	)
	require.Equal(t,
		"The image started, but foreverbull couldn't read a sha256 digest to pin it, so the service isn't ready. Nothing was saved. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.InterviewDigestUnreadable(),
	)
	require.Equal(t,
		"The image that started doesn't match the digest in its name, so the service isn't ready. Nothing was saved. Register the image again with the tag, or with the digest the registry published.",
		usercopy.InterviewDigestMismatch(),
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
		"The image didn't answer within 30 seconds of starting, so the service isn't ready. Check that the image starts your algorithm with foreverbull (https://github.com/lhjnilsson/foreverbull/blob/main/docs/strategy-service-image.md) and is ready within 30 seconds. If it is, run `fbenv status` to check that the environment is running, then register it again.",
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
		"'ghcr.io/acme/algo:local' is already registered and READY, so it wasn't registered again. To use it, run `fbull strategy version add <strategy> --image ghcr.io/acme/algo:local`. To check a rebuilt image with this same tag, run `fbull service refresh ghcr.io/acme/algo:local`.",
		usercopy.ServiceAlreadyReady(image),
	)
	require.Contains(t, usercopy.ServiceAlreadyReady(image), "fbull strategy version add <strategy> --image "+image)
	require.Equal(t,
		"'ghcr.io/acme/algo:local' is still being checked, so it wasn't registered again. The check takes up to about 30 seconds after the image starts. Wait until the Services page shows it as READY or ERROR. Use it if it's READY. If it's in ERROR, read the reason there and register it again.",
		usercopy.ServiceBeingChecked(image),
	)
}

func TestRefreshSentences(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	require.Equal(t,
		"'ghcr.io/acme/algo:local' is still being checked, so it wasn't checked again. The check takes up to about 30 seconds after the image starts. Wait until the Services page shows it as READY or ERROR.",
		usercopy.ServiceRefreshBusy(image),
	)
	require.Equal(t,
		"'ghcr.io/acme/algo:local' is in ERROR, so it wasn't checked again. Read the reason on the Services page, fix the image, then register it again.",
		usercopy.ServiceRefreshInError(image),
	)
	require.Equal(t,
		"'ghcr.io/acme/algo:local' isn't READY, so it wasn't checked again. Wait until the Services page shows it as READY, then run `fbull service refresh ghcr.io/acme/algo:local` again.",
		usercopy.ServiceRefreshNotReady(image),
	)
	require.Equal(t,
		"'ghcr.io/acme/algo:local' was checked by another request at the same time, so this one didn't start. Run `fbull service refresh ghcr.io/acme/algo:local` again.",
		usercopy.ServiceRefreshLost(image),
	)
	require.Equal(t,
		"The image reference isn't valid, so nothing was checked. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then run `fbull service refresh` again.",
		usercopy.ServiceRefreshImageInvalid(),
	)
	require.Equal(t,
		"The image reference has a username or password in it, so nothing was checked. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then run `fbull service refresh` again.",
		usercopy.ServiceRefreshImageHasCredentials(),
	)
	require.Equal(t,
		"foreverbull isn't set up to start services, so 'ghcr.io/acme/algo:local' wasn't checked again and is still READY. To allow it, set `broker.services.start.enabled: true` in the Helm values and upgrade the release, then run `fbull service refresh ghcr.io/acme/algo:local` again.",
		usercopy.ServiceRefreshDisabled(image),
	)
	require.Equal(t,
		"Couldn't queue the service for image 'ghcr.io/acme/algo:local' to be checked again, so it's still READY with the algorithm it already has. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service refresh ghcr.io/acme/algo:local` again.",
		usercopy.ServiceRefreshNotQueued(image),
	)
	require.Equal(t,
		"Couldn't queue the service for image 'ghcr.io/acme/algo:local' to be checked again, and couldn't put it back to READY afterwards, so it may stay on INTERVIEW. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceRefreshNotRestored(image),
	)
	require.Equal(t,
		"foreverbull can't start services because of an internal problem, so the service for image 'ghcr.io/acme/algo:local' wasn't checked again and is still READY. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceRefreshNotWired(image),
	)
}

func TestAlgorithmLimitSentences(t *testing.T) {
	const image = "algo:local"
	require.Equal(t,
		"The algorithm in 'algo:local' is 257 KB, over foreverbull's limit of 256 KB, so the service isn't ready. Make the algorithm smaller, for example with fewer functions, fewer parameters or shorter default values, rebuild the image, then register it again.",
		usercopy.AlgorithmTooLarge(image, 257),
	)
	require.Equal(t,
		"The algorithm in 'algo:local' has 257 functions, over foreverbull's limit of 256, so the service isn't ready. Pass at most 256 functions to `Algorithm(functions=[...])`, rebuild the image, then register it again.",
		usercopy.AlgorithmTooManyFunctions(image, 257, 256),
	)
	require.Equal(t,
		"Function 'rebalance' in the algorithm in 'algo:local' has 257 parameters, over foreverbull's limit of 256, so the service isn't ready. Give 'rebalance' at most 256 parameters, not counting its Asset, Assets or Portfolio argument, rebuild the image, then register it again.",
		usercopy.AlgorithmTooManyParameters(image, "rebalance", 257, 256),
	)
	require.Equal(t,
		"Function 'rebalance' in the algorithm in 'algo:local' has a name that's 257 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the function to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmFunctionNameTooLong(image, "rebalance", 257, 256),
	)
	require.Equal(t,
		"Parameter 'lookback' of function 'rebalance' in the algorithm in 'algo:local' has a name that's 257 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the parameter to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmParameterKeyTooLong(image, "rebalance", "lookback", 257, 256),
	)
	require.Equal(t,
		"Parameter 'lookback' of function 'rebalance' in the algorithm in 'algo:local' has a type that's 257 characters long, over foreverbull's limit of 256, so the service isn't ready. Annotate 'lookback' as int, float, bool or str, rebuild the image, then register it again.",
		usercopy.AlgorithmParameterTypeTooLong(image, "rebalance", "lookback", 257, 256),
	)
	require.Equal(t,
		"The default value of parameter 'lookback' of function 'rebalance' in the algorithm in 'algo:local' is 4097 characters long, over foreverbull's limit of 4096, so the service isn't ready. Give 'lookback' a default of 4096 characters or fewer, or no default, rebuild the image, then register it again.",
		usercopy.AlgorithmDefaultTooLong(image, "rebalance", "lookback", 4097, 4096),
	)
	require.Equal(t,
		"The algorithm in 'algo:local' has 257 namespaces, over foreverbull's limit of 256, so the service isn't ready. Pass at most 256 names to `Algorithm(namespaces=[...])`, rebuild the image, then register it again.",
		usercopy.AlgorithmTooManyNamespaces(image, 257, 256),
	)
	require.Equal(t,
		"Namespace 'signals' in the algorithm in 'algo:local' has a name that's 257 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the namespace to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmNamespaceTooLong(image, "signals", 257, 256),
	)
	require.Equal(t,
		"The algorithm file's path in 'algo:local' is 4097 characters long, over foreverbull's limit of 4096, so the service isn't ready. Move the algorithm file to a shorter path in the image, rebuild the image, then register it again.",
		usercopy.AlgorithmFilePathTooLong(image, 4097, 4096),
	)
	require.NotContains(t, usercopy.AlgorithmTooManyFunctions(image, 1000, 256), "1,000")
	require.NotContains(t, usercopy.AlgorithmTooLarge(image, 257), "fbenv status")
}

func TestAlgorithmLimitSentencesClipNamesPastFortyCharacters(t *testing.T) {
	const image = "algo:local"
	exact := strings.Repeat("n", 40)
	over := strings.Repeat("n", 41)
	clipped := strings.Repeat("n", 40) + "..."
	require.Equal(t,
		"Function '"+exact+"' in the algorithm in 'algo:local' has a name that's 40 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the function to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmFunctionNameTooLong(image, exact, 40, 256),
	)
	require.Equal(t,
		"Function '"+clipped+"' in the algorithm in 'algo:local' has a name that's 41 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the function to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmFunctionNameTooLong(image, over, 41, 256),
	)

	exactKey := strings.Repeat("k", 40)
	overKey := strings.Repeat("k", 41)
	clippedKey := strings.Repeat("k", 40) + "..."
	require.Equal(t,
		"Parameter '"+exactKey+"' of function 'rebalance' in the algorithm in 'algo:local' has a name that's 40 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the parameter to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmParameterKeyTooLong(image, "rebalance", exactKey, 40, 256),
	)
	require.Equal(t,
		"Parameter '"+clippedKey+"' of function '"+clipped+"' in the algorithm in 'algo:local' has a name that's 41 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the parameter to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmParameterKeyTooLong(image, over, overKey, 41, 256),
	)

	exactNamespace := strings.Repeat("s", 40)
	overNamespace := strings.Repeat("s", 41)
	clippedNamespace := strings.Repeat("s", 40) + "..."
	require.Equal(t,
		"Namespace '"+exactNamespace+"' in the algorithm in 'algo:local' has a name that's 40 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the namespace to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmNamespaceTooLong(image, exactNamespace, 40, 256),
	)
	require.Equal(t,
		"Namespace '"+clippedNamespace+"' in the algorithm in 'algo:local' has a name that's 41 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the namespace to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmNamespaceTooLong(image, overNamespace, 41, 256),
	)

	exactRune := strings.Repeat("é", 40)
	overRune := strings.Repeat("é", 41)
	clippedRune := strings.Repeat("é", 40) + "..."
	require.Equal(t,
		"Function '"+exactRune+"' in the algorithm in 'algo:local' has a name that's 40 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the function to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmFunctionNameTooLong(image, exactRune, 40, 256),
	)
	require.Equal(t,
		"Function '"+clippedRune+"' in the algorithm in 'algo:local' has a name that's 257 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the function to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmFunctionNameTooLong(image, strings.Repeat("é", 257), 257, 256),
	)
	require.Equal(t,
		"Function '"+clippedRune+"' in the algorithm in 'algo:local' has a name that's 41 characters long, over foreverbull's limit of 256, so the service isn't ready. Rename the function to 256 characters or fewer, rebuild the image, then register it again.",
		usercopy.AlgorithmFunctionNameTooLong(image, overRune, 41, 256),
	)
}

func TestServiceStopSentences(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	require.Equal(t,
		"The image reference isn't valid, so nothing was stopped. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then run `fbull service stop` again.",
		usercopy.ServiceStopImageInvalid(),
	)
	credentials := usercopy.ServiceStopImageHasCredentials()
	require.Equal(t,
		"The image reference has a username or password in it, so nothing was stopped. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then run `fbull service stop` again.",
		credentials,
	)
	require.NotContains(t, credentials, "user:secret")
	require.Equal(t,
		"'"+image+"' isn't running, so it wasn't stopped. A READY or ERROR service only runs during a check or strategy run. If a check is in progress, the Services page shows INTERVIEW.",
		usercopy.ServiceNotRunning(image),
	)
	require.Equal(t,
		"Couldn't tell whether '"+image+"' is running, so it wasn't stopped. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service stop "+image+"` again.",
		usercopy.ServiceStopUnlisted(image),
	)
	require.Equal(t,
		"'"+image+"' has too many running instances to stop in one request, so none were stopped. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceStopTooMany(image),
	)
	require.Equal(t,
		"Couldn't queue the stop for '"+image+"', so it may still be running. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service stop "+image+"` again.",
		usercopy.ServiceStopNotQueued(image),
	)
	require.Equal(t,
		"foreverbull can't stop services because of an internal problem, so '"+image+"' wasn't stopped. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ServiceStopNotWired(image),
	)
}

func TestServicePodCapSentences(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	require.Equal(t, "broker.services.maxRunning", usercopy.ServicePodMaxHelmKey)
	require.Equal(t,
		"foreverbull is already running its limit of 8 services, so the service for image 'ghcr.io/acme/algo:local' wasn't started. Stop one you aren't using with `fbull service stop <image>`, or wait until a running check or strategy run finishes, then start the service again.",
		usercopy.ServicePodsAtCap(image, 8),
	)
	require.Equal(t,
		"Couldn't tell how many services are already running, so the service for image 'ghcr.io/acme/algo:local' wasn't started. Check that foreverbull is running (for a local install, run `fbenv status`), then start the service again.",
		usercopy.ServicePodsUncounted(image),
	)
	require.Equal(t,
		"foreverbull's limit on running services isn't a whole number from 1 to 64, so the service for image 'ghcr.io/acme/algo:local' wasn't started. Set `broker.services.maxRunning` to a number in that range and upgrade the release, then start the service again.",
		usercopy.ServicePodCapInvalid(image, 64),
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
