package usercopy

import (
	"fmt"
	"time"
)

// ServiceStartHelmKey is the chart value that allows a registered service to start.
// The refusal sentence and the values file share this spelling.
const ServiceStartHelmKey = "broker.services.start.enabled"

// ServiceImagePull is the ERROR text when the cluster cannot pull a service image.
func ServiceImagePull(image string) string {
	return fmt.Sprintf("Couldn't pull the image '%s', so the service didn't start. Check the image name and tag, then register the service again with the right image.", image)
}

// ServiceDidNotRun is the ERROR text when the pod is still not running
// after wait. The number of seconds is wait, not a separate copy of it.
func ServiceDidNotRun(image string, wait time.Duration) string {
	return fmt.Sprintf("The service for image '%s' didn't start running within %d seconds. Check that the image starts a foreverbull service, then register the service again.", image, int(wait.Seconds()))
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

// InterviewNoInfo is the ERROR text when the worker answered without an algorithm.
func InterviewNoInfo() string {
	return "The image started but didn't report an algorithm, so the service isn't ready. This happens when the image doesn't run a foreverbull algorithm, for example the backtest engine image. Check that the image starts your algorithm with foreverbull, then register it again."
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
	return "The image didn't answer within 30 seconds of starting, so the service isn't ready. Check that the image starts your algorithm with foreverbull and is ready within 30 seconds. If it is, run `fbenv status` to check that the environment is running, then register it again."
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

// InterviewNotReady is the ERROR text when the algorithm was saved but the READY status was not.
func InterviewNotReady() string {
	return "foreverbull saved the image's algorithm and stopped the image it started, but couldn't mark the service ready. Run `fbenv status` to check that the environment is running, then register the image again. If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
}

// ServiceAlreadyReady is the 409 text when the image is already READY.
// <strategy> stays literal: this call does not know which strategy will use the image.
func ServiceAlreadyReady(image string) string {
	return "'" + image + "' is already registered and READY, so it wasn't registered again. To use it, run `fbull strategy version add <strategy> --image " + image + "`. To register a changed algorithm, build it under a new tag and register that tag."
}

// ServiceBeingChecked is the 409 text when a check of this image is already in progress.
func ServiceBeingChecked(image string) string {
	return "'" + image + "' is still being checked, so it wasn't registered again. The check takes up to about 30 seconds after the image starts. Wait until the Services page shows it as READY or ERROR. Use it if it's READY. If it's in ERROR, read the reason there and register it again."
}
