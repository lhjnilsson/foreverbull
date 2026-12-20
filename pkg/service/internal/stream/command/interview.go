package command

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	workerpb "github.com/lhjnilsson/foreverbull/pkg/pb/service/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/dependency"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	// instanceOnlineWait is how long register waits for the worker process
	// to answer after the pod is already running. The pod wait is shorter
	// (container.ServiceRunningWait); the process can still be binding.
	instanceOnlineWait = 30 * time.Second
	// instanceOnlinePoll is the pause between attempts. The wait context
	// is the bound: at most instanceOnlineWait / instanceOnlinePoll tries.
	instanceOnlinePoll = 200 * time.Millisecond
	// interviewAttempt is one GetServiceInfo call. A call that does not
	// finish is retried until instanceOnlineWait ends.
	interviewAttempt = 2 * time.Second
	// interviewStopWait is how long any check-pod stop may take: the stop
	// before READY, a failed interview, a failed start, and the restart
	// sweep. Thirty seconds is longer than the pod's one-second stop grace,
	// so a slow delete still finishes, and a pod stuck Terminating becomes
	// InterviewNotStopped instead of hanging the register. The caller detaches
	// this from its own context, so a canceled command still gets the full wait.
	interviewStopWait = 30 * time.Second
)

// interviewError is a failed interview. retry means the worker may still
// be starting, so the wait tries again until it ends. sentence is the
// status text. cause is logged and is not that text.
type interviewError struct {
	sentence string
	cause    error
	retry    bool
}

func (e *interviewError) Error() string {
	if e == nil {
		return ""
	}
	return e.sentence
}

func (e *interviewError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func interviewDeps(message stream.Message) (postgres.Query, container.Engine, error) {
	db, isDB := message.MustGet(stream.DBDep).(postgres.Query)
	if !isDB {
		return nil, nil, fmt.Errorf("db dependency casting failed")
	}
	runtime, isRuntime := message.MustGet(dependency.ContainerDep).(container.Engine)
	if !isRuntime {
		return nil, nil, fmt.Errorf("container dependency casting failed")
	}
	return db, runtime, nil
}

// serviceConnection is the worker gRPC address the pod reports.
// The stored status never includes it; a parse failure stays on the error
// returned to the start command's log.
func serviceConnection(started container.Container) (string, int, error) {
	if started == nil {
		return "", 0, errors.New("service pod is missing")
	}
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
		return "", 0, errors.New("service address has no host")
	}
	return host, port, nil
}

// runInterview waits until the worker answers, stores its algorithm, stops
// the worker, and marks the service READY. A failure marks ERROR, stops
// the worker, and does not mark READY. The returned text is the sentence.
func runInterview(ctx context.Context, db postgres.Query, runtime container.Engine, image, instanceID, ownerID string) error {
	image = strings.TrimSpace(image)
	instanceID = strings.TrimSpace(instanceID)
	ownerID = strings.TrimSpace(ownerID)
	if image == "" || instanceID == "" {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewInstanceMissing(), errors.New("service image or instance id is empty"), instanceID)
	}

	algo, err := waitUntilOnline(ctx, db, instanceID)
	if err != nil {
		return failRegistration(ctx, db, runtime, image, ownerID, interviewSentence(err), interviewCause(err), instanceID)
	}
	if algo == nil {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewNoInfo(), errors.New("worker returned no algorithm"), instanceID)
	}
	if !algorithmHasFunction(algo) {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewNoFunctions(), errors.New("algorithm has no functions"), instanceID)
	}
	// Field caps, then the stored encoding. The first limit broken is the
	// sentence. Nothing is stored, and failRegistration stops the pod.
	sentence, err := algorithmLimit(image, algo)
	if err != nil {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewNotStored(), err, instanceID)
	}
	if sentence != "" {
		return failRegistration(ctx, db, runtime, image, ownerID, sentence, errors.New("algorithm is over a register limit"), instanceID)
	}
	digest, err := interviewedDigest(ctx, runtime, image, instanceID)
	if err != nil {
		return failRegistration(ctx, db, runtime, image, ownerID, interviewSentence(err), interviewCause(err), instanceID)
	}
	services := repository.Service{Conn: db}
	// One statement copies the current definition and digest onto versions
	// that have none, then stores the new definition and the digest this
	// container resolved, and only while the row is still INTERVIEW. A
	// version created after that statement reads the new ones.
	changed, err := services.PinAndSetAlgorithm(ctx, image, ownerID, algo, digest)
	if err != nil {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewNotStored(), err, instanceID)
	}
	if !changed {
		log.Info().Str("image", image).Msg("service algorithm was left as it is")
	}
	// Stop before READY. A worker that is still running is not a finished register.
	// waitPodGone would loop for as long as the caller allows, so this stop
	// gets interviewStopWait even when the command context has already ended.
	stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), interviewStopWait)
	err = stopInstance(stopCtx, db, runtime, instanceID)
	stopCancel()
	if err != nil {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewNotStopped(), err, instanceID)
	}
	changed, err = services.FinishStatusFor(ctx, image, ownerID, pb.Service_Status_READY, nil)
	if err != nil {
		return failRegistration(ctx, db, runtime, image, ownerID, usercopy.InterviewNotReady(), err, instanceID)
	}
	if !changed {
		log.Info().Str("image", image).Msg("service status was left as it is")
	}
	return nil
}

// sanityCheck waits until every id answers. It does not store an algorithm.
// The first failure marks ERROR and stops every id in the call.
func sanityCheck(ctx context.Context, db postgres.Query, runtime container.Engine, image string, ids []string) error {
	image = strings.TrimSpace(image)
	if len(ids) == 0 {
		return failRegistration(ctx, db, runtime, image, "", usercopy.InterviewInstanceMissing(), errors.New("instance id is empty"))
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return failRegistration(ctx, db, runtime, image, "", usercopy.InterviewInstanceMissing(), errors.New("instance id is empty"), ids...)
		}
	}

	g, gctx := errgroup.WithContext(ctx)
	for _, id := range ids {
		g.Go(func() error {
			_, err := waitUntilOnline(gctx, db, id)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return failRegistration(ctx, db, runtime, image, "", interviewSentence(err), interviewCause(err), ids...)
	}
	return nil
}

// interviewedDigest is the sha256 the running container resolved.
// A :local tag returns empty: Kind has no registry digest to pin, and
// the run keeps the tag. A remote image with no digest, a digest the
// runtime cannot read, or a digest that is not the one in the image
// name fails the check. The sentence is the text failRegistration stores.
func interviewedDigest(ctx context.Context, runtime container.Engine, image, instanceID string) (string, error) {
	image = strings.TrimSpace(image)
	if container.LocalTag(image) {
		return "", nil
	}
	reader, ok := runtime.(container.ImageDigester)
	if !ok {
		return "", &interviewError{
			sentence: usercopy.InterviewNoDigest(),
			cause:    errors.New("runtime does not report an image digest"),
		}
	}
	raw, err := reader.ImageDigest(ctx, instanceID)
	if err != nil {
		return "", &interviewError{sentence: usercopy.InterviewDigestUnreadable(), cause: err}
	}
	digest, err := registryOrResolvedDigest(raw)
	if err != nil {
		return "", &interviewError{sentence: usercopy.InterviewDigestUnreadable(), cause: err}
	}
	if digest == "" {
		return "", &interviewError{sentence: usercopy.InterviewNoDigest(), cause: errors.New("running image has no digest")}
	}
	requested, hasDigest, err := container.DigestFromReference(image)
	if err != nil {
		return "", &interviewError{sentence: usercopy.InterviewDigestUnreadable(), cause: err}
	}
	if hasDigest && requested != digest {
		return "", &interviewError{
			sentence: usercopy.InterviewDigestMismatch(),
			cause:    fmt.Errorf("running digest %s does not match %s", digest, requested),
		}
	}
	return digest, nil
}

// registryOrResolvedDigest keeps a registry digest from an image ID.
// A bare sha256 that is the whole value is the digest ImageDigest already
// resolved. docker://sha256 and any other local ID are not a digest.
func registryOrResolvedDigest(raw string) (string, error) {
	digest, err := container.RegistryDigest(raw)
	if err != nil || digest != "" {
		return digest, err
	}
	canonical, err := container.NormalizeDigest(raw)
	if err != nil {
		return "", err
	}
	if canonical != "" && strings.EqualFold(strings.TrimSpace(raw), canonical) {
		return canonical, nil
	}
	return "", nil
}

func interviewSentence(err error) string {
	var failed *interviewError
	if errors.As(err, &failed) && failed.sentence != "" {
		return failed.sentence
	}
	return usercopy.InterviewUnreachable()
}

func interviewCause(err error) error {
	var failed *interviewError
	if errors.As(err, &failed) && failed.cause != nil {
		return failed.cause
	}
	if err == nil {
		return errors.New("service interview failed")
	}
	return err
}

// waitUntilOnline dials GetServiceInfo until the worker answers or the wait
// ends. A refused connection is "still starting" and uses the whole wait.
// An answer, including an empty algorithm, is returned at once.
func waitUntilOnline(ctx context.Context, db postgres.Query, instanceID string) (*pb.Algorithm, error) {
	waitCtx, cancel := context.WithTimeout(ctx, instanceOnlineWait)
	defer cancel()

	ticker := time.NewTicker(instanceOnlinePoll)
	defer ticker.Stop()

	var last error
	for {
		algo, err := interviewAttemptOnce(waitCtx, db, instanceID)
		if err == nil {
			return algo, nil
		}
		var failed *interviewError
		if !errors.As(err, &failed) || !failed.retry {
			return nil, err
		}
		last = failed.cause
		if waitCtx.Err() != nil {
			if last == nil {
				last = waitCtx.Err()
			}
			return nil, &interviewError{sentence: usercopy.InterviewTimedOut(), cause: last}
		}
		select {
		case <-waitCtx.Done():
			if last == nil {
				last = waitCtx.Err()
			}
			return nil, &interviewError{sentence: usercopy.InterviewTimedOut(), cause: last}
		case <-ticker.C:
		}
	}
}

func interviewAttemptOnce(ctx context.Context, db postgres.Query, instanceID string) (*pb.Algorithm, error) {
	instances := repository.Instance{Conn: db}
	instance, err := instances.Get(ctx, instanceID)
	if err != nil {
		if strings.Contains(err.Error(), "instance not found") {
			return nil, &interviewError{sentence: usercopy.InterviewInstanceMissing(), cause: err}
		}
		return nil, &interviewError{sentence: usercopy.InterviewNotStored(), cause: err}
	}
	switch currentInstanceStatus(instance) {
	case pb.Instance_Status_ERROR, pb.Instance_Status_COMPLETED:
		return nil, &interviewError{
			sentence: usercopy.InterviewInstanceDown(),
			cause:    fmt.Errorf("instance status %s", currentInstanceStatus(instance)),
		}
	case pb.Instance_Status_CREATED, pb.Instance_Status_RUNNING, pb.Instance_Status_CONFIGURED, pb.Instance_Status_EXECUTING:
	default:
		return nil, &interviewError{
			sentence: usercopy.InterviewInstanceDown(),
			cause:    fmt.Errorf("instance status %s", currentInstanceStatus(instance)),
		}
	}
	host := strings.TrimSpace(instance.GetHost())
	port := instance.GetPort()
	if instance.Host == nil || instance.Port == nil || host == "" || port < 1 || port > 65535 {
		return nil, &interviewError{sentence: usercopy.InterviewTimedOut(), cause: errors.New("instance has no address"), retry: true}
	}
	algo, err := readAlgorithm(ctx, host, port)
	if err != nil {
		return nil, classifyDial(err)
	}
	return algo, nil
}

func currentInstanceStatus(instance *pb.Instance) pb.Instance_Status_Status {
	var latest *pb.Instance_Status
	for _, status := range instance.GetStatuses() {
		if status == nil {
			continue
		}
		if latest == nil || status.GetOccurredAt().AsTime().After(latest.GetOccurredAt().AsTime()) {
			latest = status
		}
	}
	if latest == nil {
		return pb.Instance_Status_CREATED
	}
	return latest.GetStatus()
}

// readAlgorithm calls Worker.GetServiceInfo. The Python service image is
// expected to serve that RPC on the pod's gRPC port. Zipline does not.
func readAlgorithm(ctx context.Context, host string, port int32) (*pb.Algorithm, error) {
	attempt, cancel := context.WithTimeout(ctx, interviewAttempt)
	defer cancel()

	conn, err := grpc.NewClient(
		net.JoinHostPort(host, strconv.Itoa(int(port))),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, err
	}
	defer conn.Close() //nolint:errcheck

	rsp, err := workerpb.NewWorkerClient(conn).GetServiceInfo(attempt, &workerpb.GetServiceInfoRequest{})
	if err != nil {
		return nil, err
	}
	return rsp.GetAlgorithm(), nil
}

func classifyDial(err error) *interviewError {
	if status.Code(err) == codes.Unimplemented {
		return &interviewError{sentence: usercopy.InterviewNoInfo(), cause: err}
	}
	// Unavailable is the process not listening yet. DeadlineExceeded is one
	// attempt; the wait tries again until instanceOnlineWait ends.
	if status.Code(err) == codes.Unavailable || errors.Is(err, context.DeadlineExceeded) {
		return &interviewError{sentence: usercopy.InterviewTimedOut(), cause: err, retry: true}
	}
	return &interviewError{sentence: usercopy.InterviewUnreachable(), cause: err}
}

func algorithmHasFunction(algo *pb.Algorithm) bool {
	for _, function := range algo.GetFunctions() {
		if function != nil && strings.TrimSpace(function.GetName()) != "" {
			return true
		}
	}
	return false
}

// failRegistration stores ERROR, stops every id, and returns the sentence.
// cause is logged. The sentence is the only text the status and the
// returned error carry, so a dial address or a database error stays in the log.
func failRegistration(ctx context.Context, db postgres.Query, runtime container.Engine, image, ownerID, sentence string, cause error, ids ...string) error {
	if cause == nil {
		cause = errors.New(sentence)
	}
	log.Error().Err(cause).Str("image", image).Strs("instance", ids).Msg("service interview failed")

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interviewStopWait)
	defer cancel()

	stored := true
	if strings.TrimSpace(image) != "" {
		services := repository.Service{Conn: db}
		changed, err := services.FinishStatusFor(writeCtx, image, ownerID, pb.Service_Status_ERROR, errors.New(sentence))
		if err != nil {
			log.Error().Err(err).Str("image", image).Msg("service interview status was not stored")
		}
		if err == nil && !changed {
			stored = false
			log.Info().Str("image", image).Msg("service status was left as it is")
		}
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || runtime == nil {
			continue
		}
		if err := stopInstance(writeCtx, db, runtime, id); err != nil {
			log.Error().Err(err).Str("instance", id).Msg("service worker was not stopped")
		}
	}
	if !stored {
		return nil
	}
	return errors.New(sentence)
}

func stopInstance(ctx context.Context, db postgres.Query, runtime container.Engine, instanceID string) error {
	if err := runtime.Remove(ctx, instanceID); err != nil {
		return fmt.Errorf("error removing instance: %w", err)
	}
	instances := repository.Instance{Conn: db}
	err := instances.UpdateStatus(ctx, instanceID, pb.Instance_Status_COMPLETED, nil)
	if err != nil {
		return fmt.Errorf("error updating instance status: %w", err)
	}
	return nil
}
