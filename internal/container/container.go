package container

import (
	"context"
	"fmt"
)

const (
	// HealthHealthy is the GetHealth value callers treat as ready.
	HealthHealthy   = "healthy"
	HealthUnhealthy = "unhealthy"
	HealthStarting  = "starting"

	LabelPlatform = "platform"
	LabelType     = "type"
	LabelAppName  = "app.kubernetes.io/name"

	LabelPlatformValue = "foreverbull"
	LabelTypeService   = "service"

	grpcPort = 50055
)

type Container interface {
	GetStatus() (string, error)
	GetHealth() (string, error)
	GetIpAddress() (string, error)
	GetConnectionString() (string, error)
	Stop() error
}

type Engine interface {
	Get(ctx context.Context, name string) (Container, error)
	Start(ctx context.Context, image, name string) (Container, error)
	// WaitRunning reports when the named pod is running. An image-pull
	// failure is returned as soon as the kubelet records it. A Failed or
	// Succeeded phase is returned as PodExitError as soon as it is
	// observed, not as the startup timeout.
	WaitRunning(ctx context.Context, name string) error
	// Remove deletes the named service pod and waits until it is gone.
	// A missing pod is success. A pod without platform=foreverbull and
	// type=service is refused. The name is exact: a pod found only by
	// label is left alone. The delete is for the UID that was read, so a
	// pod recreated with the same name is left alone.
	Remove(ctx context.Context, name string) error
	StopAll(ctx context.Context, remove bool) error
}

// ImageDigester reads the digest a running service container resolved.
// A runtime that cannot read it does not implement this. Callers of a
// remote image treat a missing reader as a failure, not as "no digest".
type ImageDigester interface {
	// ImageDigest returns sha256 and 64 hex digits, or empty when the
	// pod is running and recorded no image ID. An error is a failed read
	// or an image ID that is not a sha256 digest.
	ImageDigest(ctx context.Context, name string) (string, error)
}

// ServicePodPresence lists service pods that still exist.
// A runner that cannot list pods does not implement this. Callers must
// not treat that as an empty cluster: a missing list is not "every pod is gone".
type ServicePodPresence interface {
	// ServicePodNames returns the names of service pods that still exist,
	// including pods that have already failed or succeeded. A list that
	// does not finish is an error, and no partial list is returned.
	ServicePodNames(ctx context.Context) ([]string, error)
}

// PodCapError is a start refused because too many service pods are already
// up or starting. Running is how many were counted. Limit is the configured cap.
type PodCapError struct {
	Running int
	Limit   int
}

func (e *PodCapError) Error() string {
	if e == nil {
		return "service pod cap reached"
	}
	return fmt.Sprintf("service pod cap reached: %d of %d", e.Running, e.Limit)
}

// PodCountError is a start that could not count service pods. The cause is
// the list error. Callers show a sentence and do not start a pod.
type PodCountError struct {
	Err error
}

func (e *PodCountError) Error() string {
	if e == nil || e.Err == nil {
		return "service pods were not counted"
	}
	return e.Err.Error()
}

func (e *PodCountError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
