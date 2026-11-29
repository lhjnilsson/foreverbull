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
func ServiceImageInvalid(ref string) string {
	return fmt.Sprintf("'%s' isn't a valid image reference, so the service wasn't registered. Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, then register the service again.", ref)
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

// Answers of the service commands this version doesn't implement.
const (
	ServiceStatusUnimplemented = "This version of foreverbull can't report a strategy service's status. " + ReportIt
	InterviewUnimplemented     = "This version of foreverbull can't ask a strategy worker for its setup when it starts. " + ReportIt
	SanityCheckUnimplemented   = "This version of foreverbull can't check that a strategy worker is ready when it starts. " + ReportIt
	InstanceStopUnimplemented  = "This version of foreverbull can't stop a strategy worker. " + ReportIt
)
