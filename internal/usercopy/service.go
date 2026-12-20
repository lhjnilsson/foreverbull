package usercopy

import (
	"fmt"
	"strings"
	"time"
)

// ServiceStartHelmKey is the chart value that allows a registered service to start.
// The refusal sentence and the values file share this spelling.
const ServiceStartHelmKey = "broker.services.start.enabled"

// ServicePodMaxHelmKey is the chart value for how many service pods may run at once.
const ServicePodMaxHelmKey = "broker.services.maxRunning"

// ServiceImagePull is the ERROR text when the cluster cannot pull a service image.
func ServiceImagePull(image string) string {
	return fmt.Sprintf("Couldn't pull the image '%s', so the service didn't start. Check the image name and tag, then register the service again with the right image.", image)
}

// ServiceDidNotRun is the ERROR text when the pod is still not running
// after wait. The number of seconds is wait, not a separate copy of it.
func ServiceDidNotRun(image string, wait time.Duration) string {
	return fmt.Sprintf("The service for image '%s' didn't start running within %d seconds. Check that the image starts a foreverbull service (%s), then register the service again.", image, int(wait.Seconds()), ServiceImageGuide)
}

// ServiceStoppedBeforeRunning is the ERROR text when the pod reaches Failed
// or Succeeded before it is running. phase is "Failed" or "Succeeded".
// reason is a short kubelet token, or empty. The bool is false when phase
// is neither, and the sentence is empty.
func ServiceStoppedBeforeRunning(image, phase, reason string) (string, bool) {
	reason = displayReason(reason)
	switch phase {
	case "Failed":
		if reason == "" {
			return fmt.Sprintf("The service for image '%s' failed before it was running. Check that the image starts a foreverbull service (%s) and keeps running, then register the service again.", image, ServiceImageGuide), true
		}
		return fmt.Sprintf("The service for image '%s' failed before it was running (%s). Check that the image starts a foreverbull service (%s) and keeps running, then register the service again.", image, reason, ServiceImageGuide), true
	case "Succeeded":
		if reason == "" {
			return fmt.Sprintf("The service for image '%s' exited before it was running. Check that the image starts a foreverbull service (%s) and keeps running, then register the service again.", image, ServiceImageGuide), true
		}
		return fmt.Sprintf("The service for image '%s' exited before it was running (%s). Check that the image starts a foreverbull service (%s) and keeps running, then register the service again.", image, reason, ServiceImageGuide), true
	default:
		return "", false
	}
}

// displayReason keeps a kubelet reason token. Anything else is dropped so
// it cannot change the sentence.
func displayReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 64 {
		return ""
	}
	for _, r := range reason {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return reason
}

// ServiceStartInternal is the ERROR text when starting the pod fails
// for a reason the user cannot fix from the image name.
func ServiceStartInternal(image string) string {
	return fmt.Sprintf("Couldn't start the service for image '%s' because of a problem inside foreverbull. %s", image, ReportIt)
}

// ServiceStartDisabled is the 409 text when the broker is not allowed to start services.
func ServiceStartDisabled(image string) string {
	return fmt.Sprintf("This broker isn't set up to start services, so the service for image '%s' wasn't registered. To allow it, set `%s: true` in the Helm values and upgrade the release, then register the service again.", image, ServiceStartHelmKey)
}

// ServiceStartDisabledAfterRegister is the stored ERROR text when a start
// command runs after the row exists and starting is still off.
func ServiceStartDisabledAfterRegister(image string) string {
	return fmt.Sprintf("This broker isn't set up to start services, so the service for image '%s' was registered but didn't start. To allow it, set `%s: true` in the Helm values and upgrade the release, then register the service again.", image, ServiceStartHelmKey)
}

// ServiceImageInvalid is the 400 text when the image string is not a reference.
// It takes no reference: the submitted string is not repeated.
func ServiceImageInvalid() string {
	return "The image reference isn't valid, so the service wasn't registered. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then register the service again."
}

// ServiceImageHasCredentials is the 400 text when the image string carries
// a username or password. It does not repeat that string.
func ServiceImageHasCredentials() string {
	return "The image reference has a username or password in it, so the service wasn't registered and nothing was stored. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then register the service again."
}

// ServiceStartNotQueued is the 500 text when the start could not be queued
// and the new row was removed.
func ServiceStartNotQueued(image string) string {
	return fmt.Sprintf("Couldn't queue the service for image '%s' to start, so it wasn't registered. Check that foreverbull is running (for a local install, run `fbenv status`), then register the service again.", image)
}

// ServiceStartNotRemoved is the 500 text when the start could not be queued
// and the new row could not be removed.
func ServiceStartNotRemoved(image string) string {
	return fmt.Sprintf("Couldn't queue the service for image '%s' to start, and couldn't remove it afterwards, so it's registered but won't start. %s", image, ReportIt)
}

// ServiceStartNotWired is the 500 text when the broker has no way to queue a start.
func ServiceStartNotWired(image string) string {
	return fmt.Sprintf("This broker can't start services because of a problem inside foreverbull, so the service for image '%s' wasn't registered. %s", image, ReportIt)
}

// InterviewInstanceMissing is the ERROR text when register cannot find the worker it started.
func InterviewInstanceMissing() string {
	return "foreverbull lost track of the image it started to check it, so the service isn't ready. This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// InterviewNoDigest is the ERROR text when a remote image is running and
// no registry digest was reported. Nothing is stored.
func InterviewNoDigest() string {
	return "The image started but didn't report an image digest, so the service isn't ready. A tag that doesn't end in :local has to resolve to a sha256 digest so a later run stays on this image. Nothing was saved. Push the image to a registry or use a :local tag, then register the image again. If it still fails, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// InterviewDigestUnreadable is the ERROR text when the digest could not be
// read, or what was read is not a sha256 digest. Nothing is stored.
func InterviewDigestUnreadable() string {
	return "The image started, but foreverbull couldn't read a sha256 digest to pin it, so the service isn't ready. Nothing was saved. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// InterviewDigestMismatch is the ERROR text when the running image's digest
// is not the digest in the image name. Nothing is stored.
func InterviewDigestMismatch() string {
	return "The image that started doesn't match the digest in its name, so the service isn't ready. Nothing was saved. Register the image again with the tag, or with the digest the registry published."
}

// InterviewNoInfo is the ERROR text when the worker answered without an algorithm.
func InterviewNoInfo() string {
	return "The image started but didn't report an algorithm, so the service isn't ready. This happens when the image doesn't run a foreverbull algorithm, for example the backtest engine image. Check that the image starts your algorithm with foreverbull (" + ServiceImageGuide + "), then register it again."
}

// InterviewUnreachable is the ERROR text when the worker answered with a failure that is not "still starting".
func InterviewUnreachable() string {
	return "The image answered with an error when foreverbull asked for its algorithm, so the service isn't ready. Registering the same image again will fail the same way. Fix the algorithm, rebuild the image, then register it again."
}

// InterviewNoFunctions is the ERROR text when the algorithm has no callable function.
func InterviewNoFunctions() string {
	return "The image's algorithm has no functions, so there's nothing for foreverbull to run and the service isn't ready. Add at least one function to the algorithm, rebuild the image, then register it again."
}

// InterviewNotStored is the ERROR text when the algorithm or the instance row could not be saved or read.
func InterviewNotStored() string {
	return "foreverbull couldn't save the image's algorithm, so the service isn't ready. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// InterviewTimedOut is the ERROR text when the worker does not answer within the wait.
func InterviewTimedOut() string {
	return "The image didn't answer within 30 seconds of starting, so the service isn't ready. Check that the image starts your algorithm with foreverbull (" + ServiceImageGuide + ") and is ready within 30 seconds. If it is, run `fbenv status` to check that the environment is running, then register it again."
}

// InterviewInstanceDown is the ERROR text when the worker is already stopped or failed.
func InterviewInstanceDown() string {
	return "The image stopped before it reported its algorithm, so the service isn't ready. Check that the image starts your algorithm without an error, rebuild it, then register it again."
}

// imageMayStillBeRunning is the clause a check adds when its pod could not be stopped.
const imageMayStillBeRunning = "and that image may still be running"

// InterviewNotStopped is the ERROR text when the worker could not be stopped after its algorithm was read.
func InterviewNotStopped() string {
	return "foreverbull saved the image's algorithm but couldn't stop the image it started to check it, so the service isn't ready, " + imageMayStillBeRunning + ". This is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// InterviewInterrupted is the ERROR text when a restart finds a check that never finished.
// The pod for that check is stopped before this sentence is stored.
func InterviewInterrupted() string {
	return "foreverbull restarted before it finished checking the image, so the service isn't ready. Register the image again to check it."
}

// InterviewInterruptedNotStopped is InterviewInterrupted when that pod could not be stopped.
// The clause is the same one InterviewNotStopped uses, and ReportIt is the same ending.
func InterviewInterruptedNotStopped() string {
	return "foreverbull restarted before it finished checking the image, so the service isn't ready, " + imageMayStillBeRunning + ". Register the image again to check it. An image left running is a bug in foreverbull. " + ReportIt
}

// InstanceLeftByRestart is the instance ERROR text when a restart finds a
// service instance that never became ready and whose pod is gone.
// Nothing starts that pod again.
func InstanceLeftByRestart() string {
	return "foreverbull restarted before this service was ready, so it isn't running. Start it again if you still want it running."
}

// InterviewNotReady is the ERROR text when the algorithm was saved but the READY status was not.
func InterviewNotReady() string {
	return "foreverbull saved the image's algorithm and stopped the image it started, but couldn't mark the service ready. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// displayedNameRunes is the longest function, parameter, or namespace name
// a sentence quotes in full. A longer name is the first 40 characters and
// then "...". The character count in the sentence is still the full name.
const displayedNameRunes = 40

func displayedName(name string) string {
	runes := []rune(name)
	if len(runes) <= displayedNameRunes {
		return name
	}
	return string(runes[:displayedNameRunes]) + "..."
}

// AlgorithmTooLarge is the ERROR text when the stored encoding is over 256 KB.
// sizeKB is that encoding's length in KB, rounded up, so it is never 256.
func AlgorithmTooLarge(image string, sizeKB int) string {
	return fmt.Sprintf("The algorithm in '%s' is %d KB, over foreverbull's limit of 256 KB, so the service isn't ready. Make the algorithm smaller, for example with fewer functions, fewer parameters or shorter default values, rebuild the image, then register it again.", image, sizeKB)
}

// AlgorithmTooManyFunctions is the ERROR text when the algorithm declares too many functions.
func AlgorithmTooManyFunctions(image string, n, max int) string {
	return fmt.Sprintf("The algorithm in '%s' has %d functions, over foreverbull's limit of %d, so the service isn't ready. Pass at most %d functions to `Algorithm(functions=[...])`, rebuild the image, then register it again.", image, n, max, max)
}

// AlgorithmTooManyParameters is the ERROR text when one function declares too many parameters.
// The count is the parameters the image sent. Asset, Assets, and Portfolio are not in it.
func AlgorithmTooManyParameters(image, function string, n, max int) string {
	function = displayedName(function)
	return fmt.Sprintf("Function '%s' in the algorithm in '%s' has %d parameters, over foreverbull's limit of %d, so the service isn't ready. Give '%s' at most %d parameters, not counting its Asset, Assets or Portfolio argument, rebuild the image, then register it again.", function, image, n, max, function, max)
}

// AlgorithmFunctionNameTooLong is the ERROR text when a function name is over the character cap.
func AlgorithmFunctionNameTooLong(image, function string, n, max int) string {
	function = displayedName(function)
	return fmt.Sprintf("Function '%s' in the algorithm in '%s' has a name that's %d characters long, over foreverbull's limit of %d, so the service isn't ready. Rename the function to %d characters or fewer, rebuild the image, then register it again.", function, image, n, max, max)
}

// AlgorithmParameterKeyTooLong is the ERROR text when a parameter name is over the character cap.
func AlgorithmParameterKeyTooLong(image, function, key string, n, max int) string {
	function = displayedName(function)
	key = displayedName(key)
	return fmt.Sprintf("Parameter '%s' of function '%s' in the algorithm in '%s' has a name that's %d characters long, over foreverbull's limit of %d, so the service isn't ready. Rename the parameter to %d characters or fewer, rebuild the image, then register it again.", key, function, image, n, max, max)
}

// AlgorithmParameterTypeTooLong is the ERROR text when a parameter type is over the character cap.
func AlgorithmParameterTypeTooLong(image, function, key string, n, max int) string {
	function = displayedName(function)
	key = displayedName(key)
	return fmt.Sprintf("Parameter '%s' of function '%s' in the algorithm in '%s' has a type that's %d characters long, over foreverbull's limit of %d, so the service isn't ready. Annotate '%s' as int, float, bool or str, rebuild the image, then register it again.", key, function, image, n, max, key)
}

// AlgorithmDefaultTooLong is the ERROR text when a parameter default is over the character cap.
func AlgorithmDefaultTooLong(image, function, key string, n, max int) string {
	function = displayedName(function)
	key = displayedName(key)
	return fmt.Sprintf("The default value of parameter '%s' of function '%s' in the algorithm in '%s' is %d characters long, over foreverbull's limit of %d, so the service isn't ready. Give '%s' a default of %d characters or fewer, or no default, rebuild the image, then register it again.", key, function, image, n, max, key, max)
}

// AlgorithmTooManyNamespaces is the ERROR text when the algorithm declares too many namespaces.
func AlgorithmTooManyNamespaces(image string, n, max int) string {
	return fmt.Sprintf("The algorithm in '%s' has %d namespaces, over foreverbull's limit of %d, so the service isn't ready. Pass at most %d names to `Algorithm(namespaces=[...])`, rebuild the image, then register it again.", image, n, max, max)
}

// AlgorithmNamespaceTooLong is the ERROR text when a namespace name is over the character cap.
func AlgorithmNamespaceTooLong(image, namespace string, n, max int) string {
	namespace = displayedName(namespace)
	return fmt.Sprintf("Namespace '%s' in the algorithm in '%s' has a name that's %d characters long, over foreverbull's limit of %d, so the service isn't ready. Rename the namespace to %d characters or fewer, rebuild the image, then register it again.", namespace, image, n, max, max)
}

// AlgorithmFilePathTooLong is the ERROR text when the algorithm file path is over the character cap.
func AlgorithmFilePathTooLong(image string, n, max int) string {
	return fmt.Sprintf("The algorithm file's path in '%s' is %d characters long, over foreverbull's limit of %d, so the service isn't ready. Move the algorithm file to a shorter path in the image, rebuild the image, then register it again.", image, n, max)
}

// ServiceAlreadyReady is the 409 text when the image is already READY.
// <strategy> stays literal: this call does not know which strategy will use the image.
func ServiceAlreadyReady(image string) string {
	return "'" + image + "' is already registered and READY, so it wasn't registered again. To use it, run `fbull strategy version add <strategy> --image " + image + "`. To check a rebuilt image with this same tag, run `fbull service refresh " + image + "`."
}

// ServiceRefreshBusy is the 409 text when a check of this image is already in progress.
func ServiceRefreshBusy(image string) string {
	return "'" + image + "' is still being checked, so it wasn't checked again. The check takes up to about 30 seconds after the image starts. Wait until the Services page shows it as READY or ERROR."
}

// ServiceRefreshInError is the 409 text when the image's latest check failed.
func ServiceRefreshInError(image string) string {
	return "'" + image + "' is in ERROR, so it wasn't checked again. Read the reason on the Services page, fix the image, then register it again."
}

// ServiceRefreshImageInvalid is the 400 text when a refresh image is not a reference.
// It takes no reference: the submitted string is not repeated.
func ServiceRefreshImageInvalid() string {
	return "The image reference isn't valid, so nothing was checked. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then run `fbull service refresh` again."
}

// ServiceRefreshImageHasCredentials is the 400 text when a refresh image carries
// a username or password. It does not repeat that string.
func ServiceRefreshImageHasCredentials() string {
	return "The image reference has a username or password in it, so nothing was checked. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then run `fbull service refresh` again."
}

// ServiceRefreshNotReady is the 409 text when the image is not READY.
func ServiceRefreshNotReady(image string) string {
	return "'" + image + "' isn't READY, so it wasn't checked again. Wait until the Services page shows it as READY, then run `fbull service refresh " + image + "` again."
}

// ServiceRefreshLost is the 409 text when another check finished as this one started.
func ServiceRefreshLost(image string) string {
	return "'" + image + "' was checked by another request at the same time, so this one didn't start. Run `fbull service refresh " + image + "` again."
}

// ServiceRefreshDisabled is the 409 text when the broker is not allowed to start services.
func ServiceRefreshDisabled(image string) string {
	return "foreverbull isn't set up to start services, so '" + image + "' wasn't checked again and is still READY. To allow it, set `" + ServiceStartHelmKey + ": true` in the Helm values and upgrade the release, then run `fbull service refresh " + image + "` again."
}

// ServiceRefreshNotQueued is the 500 text when the check could not be queued and the row was put back to READY.
func ServiceRefreshNotQueued(image string) string {
	return "Couldn't queue the service for image '" + image + "' to be checked again, so it's still READY with the algorithm it already has. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service refresh " + image + "` again."
}

// ServiceRefreshNotRestored is the 500 text when the check could not be queued and the row could not be put back to READY.
func ServiceRefreshNotRestored(image string) string {
	return "Couldn't queue the service for image '" + image + "' to be checked again, and couldn't put it back to READY afterwards, so it may stay on INTERVIEW. " + ReportIt
}

// ServiceRefreshNotWired is the 500 text when the broker has no way to queue a check.
func ServiceRefreshNotWired(image string) string {
	return "foreverbull can't start services because of an internal problem, so the service for image '" + image + "' wasn't checked again and is still READY. " + ReportIt
}

// ServiceBeingChecked is the 409 text when a check of this image is already in progress.
func ServiceBeingChecked(image string) string {
	return "'" + image + "' is still being checked, so it wasn't registered again. The check takes up to about 30 seconds after the image starts. Wait until the Services page shows it as READY or ERROR. Use it if it's READY. If it's in ERROR, read the reason there and register it again."
}

// ServiceStopImageInvalid is the 400 text when a stop image is not a reference.
// It takes no reference: the submitted string is not repeated.
func ServiceStopImageInvalid() string {
	return "The image reference isn't valid, so nothing was stopped. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then run `fbull service stop` again."
}

// ServiceStopImageHasCredentials is the 400 text when a stop image carries
// a username or password. It does not repeat that string.
func ServiceStopImageHasCredentials() string {
	return "The image reference has a username or password in it, so nothing was stopped. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then run `fbull service stop` again."
}

// ServiceNotRunning is the 409 text when the image has no pod to stop.
func ServiceNotRunning(image string) string {
	return "'" + image + "' isn't running, so it wasn't stopped. A READY or ERROR service only runs during a check or strategy run. If a check is in progress, the Services page shows INTERVIEW."
}

// ServiceStopUnlisted is the 500 text when the broker could not tell which pods are running.
func ServiceStopUnlisted(image string) string {
	return "Couldn't tell whether '" + image + "' is running, so it wasn't stopped. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service stop " + image + "` again."
}

// ServiceStopTooMany is the 500 text when one image has more running pods than one stop can list.
// Nothing is queued: a partial stop would leave the rest running and report success.
func ServiceStopTooMany(image string) string {
	return "'" + image + "' has too many running instances to stop in one request, so none were stopped. " + ReportIt
}

// ServiceStopNotQueued is the 500 text when the stop could not be queued.
// A pod that was already queued may still finish stopping.
func ServiceStopNotQueued(image string) string {
	return "Couldn't queue the stop for '" + image + "', so it may still be running. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service stop " + image + "` again."
}

// ServiceStopNotWired is the 500 text when the broker has no way to queue a stop.
func ServiceStopNotWired(image string) string {
	return "foreverbull can't stop services because of an internal problem, so '" + image + "' wasn't stopped. " + ReportIt
}

// ServicePodsAtCap is the 409 text when another service pod would pass the limit.
// limit is the configured ceiling. <image> stays literal: this call does not
// know which running service the user should stop.
func ServicePodsAtCap(image string, limit int) string {
	return fmt.Sprintf("foreverbull is already running its limit of %d services, so the service for image '%s' wasn't started. Stop one you aren't using with `fbull service stop <image>`, or wait until a running check or strategy run finishes, then start the service again.", limit, image)
}

// ServicePodsUncounted is the 500 text when the broker could not count running pods.
func ServicePodsUncounted(image string) string {
	return "Couldn't tell how many services are already running, so the service for image '" + image + "' wasn't started. Check that foreverbull is running (for a local install, run `fbenv status`), then start the service again."
}

// ServicePodCapInvalid is the 500 text when the configured limit is not a whole number in range.
// ceiling is that range's top, the same number Helm refuses above.
func ServicePodCapInvalid(image string, ceiling int) string {
	return fmt.Sprintf("foreverbull's limit on running services isn't a whole number from 1 to %d, so the service for image '%s' wasn't started. Set `%s` to a number in that range and upgrade the release, then start the service again.", ceiling, image, ServicePodMaxHelmKey)
}
