package command

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest"
	backtestpb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/dependency"
	ss "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/rs/zerolog/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

var errServicesStartDisabled = errors.New("service start is disabled")

// UpdateServiceStatus writes the status from the command. Reason is the
// stored text. An empty reason leaves the error column unchanged.
func UpdateServiceStatus(ctx context.Context, message stream.Message) error {
	db, isDB := message.MustGet(stream.DBDep).(postgres.Query)
	if !isDB {
		return fmt.Errorf("db dependency casting failed")
	}

	var command ss.UpdateServiceStatusCommand
	if err := message.ParsePayload(&command); err != nil {
		return fmt.Errorf("error unmarshalling UpdateServiceStatus payload: %w", err)
	}
	if strings.TrimSpace(command.Image) == "" {
		return fmt.Errorf("service image is empty")
	}

	var cause error
	if strings.TrimSpace(command.Reason) != "" {
		cause = errors.New(command.Reason)
	}
	services := repository.Service{Conn: db}
	if command.Status == pb.Service_Status_ERROR || command.Status == pb.Service_Status_READY {
		changed, err := services.FinishStatus(ctx, command.Image, command.Status, cause)
		if err != nil {
			return fmt.Errorf("error updating service status: %w", err)
		}
		if !changed {
			log.Info().Str("image", command.Image).Str("status", command.Status.String()).Msg("service status was left as it is")
		}
		return nil
	}
	if err := services.UpdateStatus(ctx, command.Image, command.Status, cause); err != nil {
		return fmt.Errorf("error updating service status: %w", err)
	}
	return nil
}

func ServiceStart(ctx context.Context, message stream.Message) error {
	postgres, isDB := message.MustGet(stream.DBDep).(postgres.Query)
	if !isDB {
		return fmt.Errorf("db dependency casting failed")
	}

	runtime := message.MustGet(dependency.ContainerDep).(container.Engine)

	command := ss.ServiceStartCommand{}

	err := message.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling ServiceStart payload: %w", err)
	}

	services := repository.Service{Conn: postgres}
	ownerID := strings.TrimSpace(command.OwnerID)
	if environment.GetAuthEnabled() && ownerID == "" {
		log.Error().Str("image", command.Image).Msg("service start has no owner")
		return fmt.Errorf("service owner is empty")
	}

	// The flag is checked before any create or backtest read. A disabled
	// broker with no row stores nothing. A row that already exists keeps
	// the stored refusal.
	if !environment.GetServicesStartEnabled() {
		_, err = services.Get(ctx, command.Image)
		if errors.Is(err, repository.ErrServiceNotFound) {
			return errServicesStartDisabled
		}
		if err != nil {
			return fmt.Errorf("error getting service: %w", err)
		}

		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, false, errServicesStartDisabled)
	}

	_, err = services.Get(ctx, command.Image)
	if errors.Is(err, repository.ErrServiceNotFound) {
		if _, err := services.Create(ctx, command.Image); err != nil {
			return fmt.Errorf("error creating service: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("error getting service: %w", err)
	}

	provider, err := serviceStartProvider(ctx, postgres, command)
	if err != nil {
		return err
	}
	ctx = container.WithOHLCProvider(ctx, provider)

	started, err := runtime.Start(ctx, command.Image, command.InstanceID)
	if err != nil {
		// A redelivery or a duplicate start finds the pod already there.
		// Recording ERROR would overwrite a healthy row. The pod stays.
		if apierrors.IsAlreadyExists(err) {
			return err
		}

		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, false, err)
	}

	if err = runtime.WaitRunning(ctx, command.InstanceID); err != nil {
		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, true, err)
	}

	instances := repository.Instance{Conn: postgres}

	serviceID := ""
	if ownerID != "" {
		// The pod name is the instance id. The service row's id is what a
		// later stop uses to tell this account's pod from another owner's.
		serviceID, err = services.OwnedID(ctx, ownerID, command.Image)
		if err != nil {
			return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, true, err)
		}
	}
	if serviceID == "" {
		_, err = instances.Create(ctx, command.InstanceID, &command.Image)
	} else {
		_, err = instances.CreateForService(ctx, command.InstanceID, &command.Image, serviceID)
	}
	if err != nil {
		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, true, err)
	}

	host, port, err := serviceConnection(started)
	if err != nil {
		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, true, err)
	}
	if err = instances.UpdateHostPort(ctx, command.InstanceID, host, port); err != nil {
		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, true, err)
	}

	// INTERVIEW is the status while the worker is asked for its algorithm.
	// READY is written only after that algorithm is stored. A parallel
	// status message could replace a start failure, so the write is here,
	// after the pod is up.
	if err = services.UpdateStatusFor(ctx, command.Image, ownerID, pb.Service_Status_INTERVIEW, nil); err != nil {
		return failServiceStart(ctx, services, runtime, command.Image, command.InstanceID, ownerID, true, err)
	}

	// The order is the interview plan: sanity check, store the algorithm,
	// stop the worker, then READY. A failure stores its own sentence and
	// stops the pod. Wrapping it as a start fault would replace that sentence.
	return runInterview(ctx, postgres, runtime, command.Image, command.InstanceID, ownerID)
}

func serviceStartProvider(ctx context.Context, db postgres.Query, command ss.ServiceStartCommand) (string, error) {
	provider := strings.TrimSpace(command.OHLCProvider)
	if environment.GetAuthEnabled() && strings.TrimSpace(command.Backtest) != "" && strings.TrimSpace(command.BacktestID) == "" {
		return "", fmt.Errorf("backtest id is empty")
	}
	if provider == "" && environment.GetAuthEnabled() && strings.TrimSpace(command.BacktestID) != "" {
		reader, ok := backtest.NewStore(db).(interface {
			GetBacktestByID(context.Context, string) (*backtestpb.Backtest, error)
		})
		if !ok {
			return "", fmt.Errorf("backtest id is empty")
		}
		stored, getErr := reader.GetBacktestByID(ctx, strings.TrimSpace(command.BacktestID))
		if getErr != nil {
			return "", fmt.Errorf("error getting backtest %s: %w", command.BacktestID, getErr)
		}
		provider = strings.TrimSpace(stored.GetProvider())
	}
	if provider == "" && !environment.GetAuthEnabled() && strings.TrimSpace(command.Backtest) != "" {
		stored, getErr := backtest.NewStore(db).GetBacktest(ctx, strings.TrimSpace(command.Backtest))
		if getErr != nil {
			return "", fmt.Errorf("error getting backtest %s: %w", command.Backtest, getErr)
		}
		provider = strings.TrimSpace(stored.GetProvider())
	}

	return provider, nil
}

// failServiceStart stores ERROR. A pull failure and a wait that ends
// store their own sentences. Any other cause is an internal fault.
// The returned error keeps the cause, which the command log records.
// Remove runs only after this call's Start succeeded, so a redelivered
// message that finds the pod already there does not delete it.
func failServiceStart(ctx context.Context, services repository.Service, runtime container.Engine, image, podName, ownerID string, started bool, cause error) error {
	text := usercopy.ServiceStartInternal(image)
	var pull *container.ImagePullError
	var waiting *container.NotRunningError
	var capped *container.PodCapError
	var uncounted *container.PodCountError
	switch {
	case errors.Is(cause, errServicesStartDisabled):
		text = usercopy.ServiceStartDisabledAfterRegister(image)
	case errors.As(cause, &capped):
		text = usercopy.ServicePodsAtCap(image, capped.Limit)
	case errors.As(cause, &uncounted):
		text = usercopy.ServicePodsUncounted(image)
	case errors.As(cause, &pull):
		text = usercopy.ServiceImagePull(image)
	case errors.As(cause, &waiting):
		text = usercopy.ServiceDidNotRun(image, container.ServiceRunningWait)
	}

	// The start context may already be canceled. The ERROR write and the
	// delete still get interviewStopWait, and neither uses the canceled context.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interviewStopWait)
	defer cancel()

	wrote, updateErr := services.MarkStartErrorFor(writeCtx, image, ownerID, text)
	if updateErr != nil {
		updateErr = fmt.Errorf("error updating service status: %w", updateErr)
	} else if !wrote {
		log.Info().Str("image", image).Msg("service start failure left the status as it is")
	}

	var removeErr error
	if started {
		removeErr = runtime.Remove(writeCtx, podName)
		if removeErr != nil {
			log.Error().Err(removeErr).Str("pod", podName).Msg("service pod was not removed")
		}
	}

	if updateErr != nil {
		if removeErr != nil {
			return errors.Join(updateErr, removeErr)
		}
		return updateErr
	}

	if removeErr != nil {
		return fmt.Errorf("%s: %w", text, errors.Join(cause, removeErr))
	}

	return fmt.Errorf("%s: %w", text, cause)
}
