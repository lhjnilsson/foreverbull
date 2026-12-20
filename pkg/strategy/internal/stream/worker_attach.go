package stream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	servicepb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	workerpb "github.com/lhjnilsson/foreverbull/pkg/pb/service/service"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	// workerOnlineWait is how long a run waits for the strategy pod to
	// answer after the pod is already running. The process can still be
	// binding its port.
	workerOnlineWait = 30 * time.Second
	// workerOnlinePoll is the pause between attempts.
	workerOnlinePoll = 200 * time.Millisecond
	// workerAttempt is one dial. A refused connection is retried until
	// workerOnlineWait ends.
	workerAttempt = 2 * time.Second
	// workerStopWait is how long the pod may take to leave after the run.
	workerStopWait = 30 * time.Second
)

// serviceAttach is one strategy pod for an experiment run.
type serviceAttach struct {
	Image        string
	Provider     string
	Strategy     string
	Backtest     string
	ExperimentID string
	ExecutionID  string
	// RecordPod stores the pod name before the pod is created, so a
	// restart can stop it. Nil skips the write.
	RecordPod func(context.Context, string) error
	Config    *servicepb.ExecutionConfiguration
}

// attachServiceWorker starts the strategy image and points it at the pool
// the session just created. Interview stops that pod after it stores the
// algorithm, so a run has to start another one. A nil engine or an empty
// image does not start a pod: tests that only exercise the session client
// leave Workers unset.
//
// The error is a fixed sentence. The cause is logged with the experiment
// and execution ids and is not returned.
func attachServiceWorker(ctx context.Context, runtime container.Engine, in serviceAttach) (func(context.Context) error, error) {
	image := strings.TrimSpace(in.Image)
	if runtime == nil || image == "" {
		return nil, nil
	}
	refuse := func(cause error) (func(context.Context) error, error) {
		logServiceStart(in, cause)
		return nil, serviceStartSentence(in.Strategy, in.Backtest, image, cause)
	}
	if in.Config == nil || in.Config.GetBrokerPort() == 0 || in.Config.GetNamespacePort() == 0 {
		return refuse(errors.New("strategy service has no worker ports"))
	}
	name := workerPodName()
	if in.RecordPod != nil {
		if err := in.RecordPod(ctx, name); err != nil {
			return refuse(err)
		}
	}
	startCtx := ctx
	if strings.TrimSpace(in.Provider) != "" {
		startCtx = container.WithOHLCProvider(ctx, in.Provider)
	}
	started, err := runtime.Start(startCtx, image, name)
	if err != nil {
		return refuse(err)
	}
	stop := func(stopCtx context.Context) error {
		return runtime.Remove(stopCtx, name)
	}
	fail := func(cause error) (func(context.Context) error, error) {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerStopWait)
		defer cancel()
		if stopErr := stop(stopCtx); stopErr != nil {
			logServiceStart(in, errors.Join(cause, stopErr))
		} else {
			logServiceStart(in, cause)
		}
		return nil, serviceStartSentence(in.Strategy, in.Backtest, image, cause)
	}
	if err = runtime.WaitRunning(ctx, name); err != nil {
		return fail(err)
	}
	if started == nil {
		return fail(errors.New("strategy service did not start"))
	}
	host, port, err := workerAddress(started)
	if err != nil {
		return fail(err)
	}
	if err = runWorker(ctx, host, port, in.Config); err != nil {
		return fail(err)
	}
	return stop, nil
}

func logServiceStart(in serviceAttach, cause error) {
	log.Error().Err(cause).
		Str("experiment", in.ExperimentID).
		Str("execution", in.ExecutionID).
		Str("image", strings.TrimSpace(in.Image)).
		Msg("strategy service did not start")
}

// serviceStartSentence is the only text a failed start returns. A pull
// failure and a pod that exited keep the register sentences. Anything else
// is the experiment sentence, or the backtest sentence when no strategy
// was named.
func serviceStartSentence(strategy, backtest, image string, cause error) error {
	var pull *container.ImagePullError
	var exited *container.PodExitError
	var waiting *container.NotRunningError
	var capped *container.PodCapError
	var uncounted *container.PodCountError
	switch {
	case errors.As(cause, &capped):
		return errors.New(usercopy.ServicePodsAtCap(image, capped.Limit))
	case errors.As(cause, &uncounted):
		return errors.New(usercopy.ServicePodsUncounted(image))
	case errors.As(cause, &pull):
		return errors.New(usercopy.ServiceImagePull(image))
	case errors.As(cause, &exited):
		if text, ok := usercopy.ServiceStoppedBeforeRunning(image, exited.Phase, exited.Reason); ok {
			return &serviceExitError{text: text, cause: exited}
		}
		if strings.TrimSpace(strategy) == "" {
			return errors.New(usercopy.BacktestServiceNotStarted(backtest, image))
		}
		return errors.New(usercopy.ExperimentServiceNotStarted(strategy, backtest, image))
	case errors.As(cause, &waiting):
		return errors.New(usercopy.ServiceDidNotRun(image, container.ServiceRunningWait))
	default:
		if strings.TrimSpace(strategy) == "" {
			return errors.New(usercopy.BacktestServiceNotStarted(backtest, image))
		}
		return errors.New(usercopy.ExperimentServiceNotStarted(strategy, backtest, image))
	}
}

// serviceExitError is the sentence a caller shows. Unwrap keeps the pod
// exit so a response can tell it from the startup timeout.
type serviceExitError struct {
	text  string
	cause error
}

func (e *serviceExitError) Error() string {
	if e == nil {
		return ""
	}
	return e.text
}

func (e *serviceExitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func workerPodName() string {
	name := "run-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if len(name) > 63 {
		return name[:63]
	}
	return name
}

func workerAddress(started container.Container) (string, int, error) {
	raw, err := started.GetConnectionString()
	if err != nil {
		return "", 0, err
	}
	host, portText, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return "", 0, fmt.Errorf("service address: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("service port is invalid")
	}
	if strings.TrimSpace(host) == "" {
		return "", 0, fmt.Errorf("service address has no host")
	}
	return host, port, nil
}

func runWorker(ctx context.Context, host string, port int, cfg *servicepb.ExecutionConfiguration) error {
	waitCtx, cancel := context.WithTimeout(ctx, workerOnlineWait)
	defer cancel()
	ticker := time.NewTicker(workerOnlinePoll)
	defer ticker.Stop()
	var last error
	for {
		err := workerOnce(waitCtx, host, port, cfg)
		if err == nil {
			return nil
		}
		if !workerNotReady(err) {
			return err
		}
		last = err
		select {
		case <-waitCtx.Done():
			if last == nil {
				last = waitCtx.Err()
			}
			return fmt.Errorf("strategy service did not answer: %w", last)
		case <-ticker.C:
		}
	}
}

func workerNotReady(err error) bool {
	code := status.Code(err)
	return code == codes.Unavailable || code == codes.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded)
}

func workerOnce(ctx context.Context, host string, port int, cfg *servicepb.ExecutionConfiguration) error {
	conn, err := grpc.NewClient(
		net.JoinHostPort(host, strconv.Itoa(port)),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	client := workerpb.NewWorkerClient(conn)
	if err = workerCall(ctx, func(attempt context.Context) error {
		_, callErr := client.GetServiceInfo(attempt, &workerpb.GetServiceInfoRequest{})
		return callErr
	}); err != nil {
		return err
	}
	if err = workerCall(ctx, func(attempt context.Context) error {
		_, callErr := client.ConfigureExecution(attempt, &workerpb.ConfigureExecutionRequest{Configuration: cfg})
		return callErr
	}); err != nil {
		return err
	}
	return workerCall(ctx, func(attempt context.Context) error {
		_, callErr := client.RunExecution(attempt, &workerpb.RunExecutionRequest{})
		return callErr
	})
}

func workerCall(ctx context.Context, call func(context.Context) error) error {
	attempt, cancel := context.WithTimeout(ctx, workerAttempt)
	defer cancel()
	return call(attempt)
}
