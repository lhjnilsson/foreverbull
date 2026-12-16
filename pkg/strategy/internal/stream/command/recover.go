package command

import (
	"context"
	"fmt"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
	"github.com/rs/zerolog/log"
)

// experimentStopWait is how long one strategy pod may take to leave during
// the restart sweep. It matches the stop after a run.
const experimentStopWait = 30 * time.Second

// RecoverSweepTimeout bounds the restart sweep. ListRunning and
// ResultCommitted otherwise wait with no deadline. Each pod stop keeps
// its own limit.
const RecoverSweepTimeout = 2 * time.Minute

// RecoverInterruptedExperiments finishes every RUNNING experiment and stops
// its strategy pod. A stored result, the basis and at least one period from
// StoreResult's transaction, marks the experiment COMPLETED with no sentence.
// Anything else marks it FAILED. A missing pod counts as stopped. A stop that
// fails or times out still leaves a completed result COMPLETED, and uses the
// sentence that says the service may still be running when the result is not
// stored. Each status write matches only a row that is still RUNNING.
// Each pod stop is bounded by experimentStopWait.
//
// The caller runs this while the process is built, before the gRPC listener
// starts, so a CreateExperiment cannot land in the window and be marked
// FAILED. One broker only. The chart refuses replicaCount other than 0 or 1
// and keeps the broker Deployment on Recreate, so a second process cannot
// mark the same experiment.
func RecoverInterruptedExperiments(ctx context.Context, db postgres.Query, runtime container.Engine) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, RecoverSweepTimeout)
		defer cancel()
	}
	if runtime == nil {
		return fmt.Errorf("strategy pod client is missing")
	}
	experiments := repository.Experiment{Conn: db}
	running, err := experiments.ListRunning(ctx)
	if err != nil {
		return err
	}
	var completed, failed int
	for _, row := range running {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("recover interrupted experiments: %w", err)
		}
		stored, storedErr := experiments.ResultCommitted(ctx, row.ExecutionID)
		if storedErr != nil {
			return storedErr
		}
		stopFailed := false
		if row.PodName != "" {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), experimentStopWait)
			stopErr := runtime.Remove(stopCtx, row.PodName)
			cancel()
			if stopErr != nil {
				log.Error().Err(stopErr).
					Str("experiment", row.ID).
					Str("execution", row.ExecutionID).
					Str("pod", row.PodName).
					Msg("strategy service was not stopped")
				stopFailed = true
			}
		}
		if stored {
			wrote, markErr := experiments.CompleteIfRunning(ctx, row.ID)
			if markErr != nil {
				return markErr
			}
			if wrote {
				completed++
			}
			continue
		}
		sentence := usercopy.ExperimentInterrupted(row.Strategy, row.Backtest)
		if stopFailed {
			sentence = usercopy.ExperimentInterruptedNotStopped(row.Strategy, row.Backtest)
		}
		wrote, markErr := experiments.FailIfRunning(ctx, row.ID, sentence)
		if markErr != nil {
			return markErr
		}
		if wrote {
			failed++
		}
	}
	log.Info().Int("completed", completed).Int("failed", failed).Msg("experiments left by a restart were finished")
	return nil
}
