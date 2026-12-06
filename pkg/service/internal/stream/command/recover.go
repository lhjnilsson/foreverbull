package command

import (
	"context"
	"fmt"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/rs/zerolog/log"
)

// RecoverInterruptedChecks marks every CREATED or INTERVIEW service ERROR
// and stops that image's check pod. A broker that died mid-check leaves
// the row there, and register again refuses it until it is ERROR.
// A missing pod counts as stopped. A stop that fails still stores ERROR,
// with the sentence that says the image may still be running.
// Each stop is bounded by interviewStopWait, the same limit as a register stop.
// Call this before the service command consumers start.
//
// One broker only. The chart keeps replicaCount at 1 (0 stops the
// workloads) and the broker Deployment on Recreate, so a second process
// cannot mark the same check ERROR.
func RecoverInterruptedChecks(ctx context.Context, db postgres.Query, runtime container.Engine) error {
	if runtime == nil {
		return fmt.Errorf("service pod client is missing")
	}
	services := repository.Service{Conn: db}
	images, err := services.ListInterrupted(ctx)
	if err != nil {
		return err
	}

	var recovered int64
	for _, image := range images {
		sentence := usercopy.InterviewInterrupted()
		if stopErr := stopCheckPods(ctx, db, runtime, image); stopErr != nil {
			log.Error().Err(stopErr).Str("image", image).Msg("service check pod was not stopped")
			sentence = usercopy.InterviewInterruptedNotStopped()
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interviewStopWait)
		n, markErr := services.MarkInterrupted(writeCtx, image, sentence)
		cancel()
		if markErr != nil {
			return markErr
		}
		recovered += n
	}
	log.Info().Int64("count", recovered).Msg("service checks left by a restart were marked ERROR")
	return nil
}

func stopCheckPods(ctx context.Context, db postgres.Query, runtime container.Engine, image string) error {
	instances := repository.Instance{Conn: db}
	listed, err := instances.ListByImage(ctx, image)
	if err != nil {
		return err
	}
	var failed error
	for _, instance := range listed {
		id := instance.GetID()
		if id == "" {
			continue
		}
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interviewStopWait)
		err = stopCheckPod(stopCtx, db, runtime, id)
		cancel()
		if err != nil {
			failed = err
		}
	}
	return failed
}

// stopCheckPod is the start-failure stop: Remove, and a missing pod is success.
// The instance row is then marked completed. That write is not the stop:
// a pod Remove that succeeded leaves the clean sentence even if the row write fails.
func stopCheckPod(ctx context.Context, db postgres.Query, runtime container.Engine, instanceID string) error {
	if err := runtime.Remove(ctx, instanceID); err != nil {
		return fmt.Errorf("error removing instance: %w", err)
	}
	instances := repository.Instance{Conn: db}
	if err := instances.UpdateStatus(ctx, instanceID, pb.Instance_Status_COMPLETED, nil); err != nil {
		log.Error().Err(err).Str("instance", instanceID).Msg("service instance was not marked completed")
	}
	return nil
}
