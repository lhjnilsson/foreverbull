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

// Interview sentences are placeholders. Each function comment marks the sentence to replace.
// A sentence here never includes an address, a database URL, or a traceback.
// Those stay in the broker log.

// InterviewInstanceMissing is the ERROR text when register cannot find the worker it started.
func InterviewInstanceMissing() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "Couldn't find the worker for this service, so the service isn't ready."
}

// InterviewNoInfo is the ERROR text when the worker answered without an algorithm.
func InterviewNoInfo() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "The worker didn't report an algorithm, so the service isn't ready."
}

// InterviewUnreachable is the ERROR text when the worker answered with a failure that is not "still starting".
func InterviewUnreachable() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "Couldn't reach the worker, so the service isn't ready."
}

// InterviewNoFunctions is the ERROR text when the algorithm has no callable function.
func InterviewNoFunctions() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "The worker's algorithm has no functions, so the service isn't ready."
}

// InterviewNotStored is the ERROR text when the algorithm or the instance row could not be saved or read.
func InterviewNotStored() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "Couldn't save the worker's algorithm, so the service isn't ready."
}

// InterviewTimedOut is the ERROR text when the worker does not answer within the wait.
func InterviewTimedOut() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "The worker didn't answer in time, so the service isn't ready."
}

// InterviewInstanceDown is the ERROR text when the worker is already stopped or failed.
func InterviewInstanceDown() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "The worker stopped before it reported an algorithm, so the service isn't ready."
}

// InterviewNotStopped is the ERROR text when the worker could not be stopped after its algorithm was read.
func InterviewNotStopped() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "Couldn't stop the worker after reading its algorithm, so the service isn't ready."
}

// InterviewNotReady is the ERROR text when the algorithm was saved but the READY status was not.
func InterviewNotReady() string { //nolint:godox // TODO: placeholder sentence; replace with the user-facing copy.
	return "Couldn't mark the service ready after saving its algorithm, so the service isn't ready."
}
