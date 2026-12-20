package command

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/rs/zerolog/log"
)

// ReconcileStaleInstances closes service_instance rows whose pods are gone.
// A row that had started (RUNNING, CONFIGURED, or EXECUTING) becomes
// COMPLETED, the same terminal status a stop writes. A CREATED row that
// never reached that becomes ERROR. Nothing starts the pod again.
//
// A runner that cannot list pods is left unchanged. Treating "no list" as
// "no pods" would mark every row terminal. A list that fails is an error:
// no row is updated.
//
// Call this after RecoverInterruptedChecks and before the service consumers
// start. One broker only. The chart keeps replicaCount at 1 and the broker
// Deployment on Recreate.
func ReconcileStaleInstances(ctx context.Context, db postgres.Query, runtime container.Engine) error {
	if runtime == nil {
		return fmt.Errorf("service pod client is missing")
	}
	lister, ok := runtime.(container.ServicePodPresence)
	if !ok {
		return nil
	}
	names, err := lister.ServicePodNames(ctx)
	if err != nil {
		return fmt.Errorf("list service pods: %w", err)
	}
	present, err := servicePodSet(names)
	if err != nil {
		return err
	}

	instances := repository.Instance{Conn: db}
	open, err := instances.ListOpen(ctx)
	if err != nil {
		return err
	}

	changes, err := staleInstanceChanges(open, present)
	if err != nil {
		return err
	}

	var stopped, failed int
	for _, change := range changes {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("reconcile stale service instances: %w", err)
		}
		if err := instances.UpdateStatus(ctx, change.id, change.status, change.cause); err != nil {
			return err
		}
		if change.status == pb.Instance_Status_ERROR {
			failed++
			continue
		}
		stopped++
	}
	log.Info().Int("stopped", stopped).Int("failed", failed).Msg("service instances left without a pod were closed")
	return nil
}

func servicePodSet(names []string) (map[string]struct{}, error) {
	present := make(map[string]struct{}, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("service pod name is empty")
		}
		present[name] = struct{}{}
	}
	return present, nil
}

type instanceClose struct {
	id     string
	status pb.Instance_Status_Status
	cause  error
}

func staleInstanceChanges(open []repository.OpenInstance, present map[string]struct{}) ([]instanceClose, error) {
	changes := make([]instanceClose, 0)
	for _, row := range open {
		id := strings.TrimSpace(row.ID)
		if id == "" {
			return nil, fmt.Errorf("open service instance id is empty")
		}
		if _, ok := present[id]; ok {
			continue
		}
		next, cause, err := staleInstanceClose(row.Status)
		if err != nil {
			return nil, fmt.Errorf("instance %s: %w", id, err)
		}
		changes = append(changes, instanceClose{id: id, status: next, cause: cause})
	}
	return changes, nil
}

// staleInstanceClose is the terminal status for a row whose pod is gone.
// COMPLETED is the stopped state: the instance had started, and the user
// starts it again. ERROR is a start that never left CREATED.
func staleInstanceClose(status pb.Instance_Status_Status) (pb.Instance_Status_Status, error, error) {
	switch status {
	case pb.Instance_Status_CREATED:
		return pb.Instance_Status_ERROR, errors.New(usercopy.InstanceLeftByRestart()), nil
	case pb.Instance_Status_RUNNING, pb.Instance_Status_CONFIGURED, pb.Instance_Status_EXECUTING:
		return pb.Instance_Status_COMPLETED, nil, nil
	case pb.Instance_Status_COMPLETED, pb.Instance_Status_ERROR:
		return 0, nil, fmt.Errorf("instance status %s is already terminal", status)
	default:
		return 0, nil, fmt.Errorf("instance status %s is not a known status", status)
	}
}
