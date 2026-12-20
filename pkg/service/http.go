package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/internal/web"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	servicestream "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/rs/zerolog/log"
)

// ServiceStore reads and creates stored services. *repository.Service satisfies it.
// There is no service gRPC list or CreateService RPC. The image is the id and is not a path segment.
// Create stores the image. The route then publishes a service start.
type ServiceStore interface {
	List(ctx context.Context) ([]*pb.Service, error)
	Get(ctx context.Context, image string) (*pb.Service, error)
	Create(ctx context.Context, image string) (*pb.Service, error)
}

var _ ServiceStore = (*repository.Service)(nil)

// ServicePublisher queues service.service.start. The broker stream satisfies it.
type ServicePublisher interface {
	Publish(ctx context.Context, message stream.Message, opts ...stream.PublishOpt) error
}

// RunningPods counts service pods that are up or starting.
// A nil count skips the HTTP check. The pod client still refuses the start.
type RunningPods interface {
	CountRunning(context.Context) (int, error)
}

type serviceRoutes struct {
	store     ServiceStore
	db        postgres.Query
	publisher ServicePublisher
	pods      RunningPods
}

// RegisterHTTP mounts service reads and create on mux.
// One service is selected with the image query because an image may contain slashes.
// publisher is required for create. Reads do not use it.
func RegisterHTTP(mux *http.ServeMux, store ServiceStore, publisher ServicePublisher) {
	mountServiceHTTP(mux, serviceRoutes{store: store, publisher: publisher})
}

// RegisterHTTPWithAccess is the same mount with a database for authorization.
// While authentication is off the database is unused.
func RegisterHTTPWithAccess(mux *http.ServeMux, store ServiceStore, db postgres.Query, publisher ServicePublisher) {
	mountServiceHTTP(mux, serviceRoutes{store: store, db: db, publisher: publisher})
}

// RegisterHTTPWithPods is RegisterHTTPWithAccess plus the running-pod count.
// The count is checked before a start is queued.
func RegisterHTTPWithPods(mux *http.ServeMux, store ServiceStore, db postgres.Query, publisher ServicePublisher, pods RunningPods) {
	mountServiceHTTP(mux, serviceRoutes{store: store, db: db, publisher: publisher, pods: pods})
}

func mountServiceHTTP(mux *http.ServeMux, routes serviceRoutes) {
	if mux == nil || routes.store == nil {
		return
	}
	mux.HandleFunc("GET /api/services", routes.serve)
	mux.HandleFunc("POST /api/services", routes.create)
	mux.HandleFunc("POST /api/services/refresh", routes.refresh)
	mux.HandleFunc("POST /api/services/stop", routes.stop)
}

type serviceCreateBody struct {
	Image string `json:"image"`
}

// create stores the image and queues a start. The account is checked
// before the body, the same way a refresh or a stop is, so a direct
// mount does not parse, validate, or count pods for a caller who
// cannot create.
func (h serviceRoutes) create(w http.ResponseWriter, r *http.Request) {
	if environment.GetAuthEnabled() {
		account, ok := h.account(w, r)
		if !ok {
			return
		}
		if err := auth.MayCreate(account); err != nil {
			auth.WriteHTTP(w, err)
			return
		}
	}
	var body serviceCreateBody
	if err := web.ReadJSON(r, &body); err != nil {
		web.BadRequest(w)
		return
	}
	image := strings.TrimSpace(body.Image)
	if image == "" {
		web.BadRequest(w)
		return
	}
	if !h.acceptImage(w, image) {
		return
	}
	if !h.admitPod(w, r, image) {
		return
	}
	if environment.GetAuthEnabled() {
		h.createOwned(w, r, image)
		return
	}
	item, err := h.store.Create(r.Context(), image)
	if isUniqueViolation(err) {
		h.registerAgain(w, r, image, "")
		return
	}
	if err != nil {
		web.WriteError(w, err)
		return
	}
	if item == nil {
		web.WriteError(w, errors.New("create service returned nothing"))
		return
	}
	if !h.queueStart(w, r, image, "", nil, false) {
		return
	}
	web.WriteMessage(w, item)
}

func (h serviceRoutes) refresh(w http.ResponseWriter, r *http.Request) {
	ownerID := ""
	if environment.GetAuthEnabled() {
		account, ok := h.account(w, r)
		if !ok {
			return
		}
		if err := auth.MayCreate(account); err != nil {
			auth.WriteHTTP(w, err)
			return
		}
		ownerID = account.ID
	}
	var body serviceCreateBody
	if err := web.ReadJSON(r, &body); err != nil {
		web.BadRequest(w)
		return
	}
	image := strings.TrimSpace(body.Image)
	if image == "" {
		web.BadRequest(w)
		return
	}
	if !h.acceptRefreshImage(w, image) {
		return
	}
	if !h.admitPod(w, r, image) {
		return
	}
	claimer, ok := h.store.(refreshClaimer)
	if !ok {
		web.WriteError(w, errors.New("service store cannot refresh"))
		return
	}
	var restart *repository.InterviewRestart
	var err error
	if ownerID == "" {
		restart, err = claimer.ClaimRefresh(r.Context(), image)
	} else {
		restart, err = claimer.ClaimOwnedRefresh(r.Context(), ownerID, image)
	}
	if err != nil {
		h.writeRefreshError(w, image, err)
		return
	}
	if restart == nil || restart.Service == nil {
		web.WriteError(w, errors.New("refresh returned nothing"))
		return
	}
	restore := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), refreshRestoreWait)
		defer cancel()
		if ownerID == "" {
			return claimer.RestoreReady(ctx, image)
		}
		return claimer.RestoreOwnedReady(ctx, ownerID, image)
	}
	if !h.queueStart(w, r, image, ownerID, restore, true) {
		return
	}
	web.WriteMessage(w, restart.Service)
}

func (h serviceRoutes) serve(w http.ResponseWriter, r *http.Request) {
	image := r.URL.Query().Get("image")
	if image != "" {
		h.one(w, r, image)
		return
	}
	h.list(w, r)
}

func (h serviceRoutes) list(w http.ResponseWriter, r *http.Request) {
	if environment.GetAuthEnabled() {
		h.listOwned(w, r)
		return
	}
	items, err := h.store.List(r.Context())
	if err != nil {
		web.WriteError(w, err)
		return
	}
	web.WriteMessages(w, items)
}

func (h serviceRoutes) one(w http.ResponseWriter, r *http.Request, image string) {
	if environment.GetAuthEnabled() {
		h.oneOwned(w, r, image)
		return
	}
	item, err := h.store.Get(r.Context(), image)
	if err != nil {
		if IsNotFound(err) {
			web.NotFound(w)
			return
		}
		web.WriteError(w, err)
		return
	}
	if item == nil {
		web.NotFound(w)
		return
	}
	web.WriteMessage(w, item)
}

func (h serviceRoutes) createOwned(w http.ResponseWriter, r *http.Request, image string) {
	account, ok := h.account(w, r)
	if !ok {
		return
	}
	if err := auth.MayCreate(account); err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	owned, ok := h.store.(interface {
		CreateOwned(ctx context.Context, ownerID, image string) (*pb.Service, error)
	})
	if !ok {
		web.Forbidden(w)
		return
	}
	item, err := owned.CreateOwned(r.Context(), account.ID, image)
	if errors.Is(err, auth.ErrAlreadyExists) {
		h.registerAgain(w, r, image, account.ID)
		return
	}
	if err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	if item == nil {
		web.WriteError(w, errors.New("create service returned nothing"))
		return
	}
	if !h.queueStart(w, r, image, account.ID, nil, false) {
		return
	}
	web.WriteMessage(w, item)
}

// acceptImage applies the checks in order: credentials, then a valid
// reference, then whether this broker is allowed to start a pod.
// A refusal writes the response and stores nothing.
func (h serviceRoutes) acceptImage(w http.ResponseWriter, image string) bool {
	if imageHasUserinfo(image) {
		web.BadRequestSentence(w, usercopy.ServiceImageHasCredentials())
		return false
	}
	if !validImageReference(image) {
		web.BadRequestSentence(w, usercopy.ServiceImageInvalid())
		return false
	}
	if !environment.GetServicesStartEnabled() {
		web.Conflict(w, usercopy.ServiceStartDisabled(image))
		return false
	}
	return true
}

// acceptRefreshImage applies the same reference checks as register, then
// whether this broker is allowed to start a pod. A refusal writes the
// response and does not claim the row.
func (h serviceRoutes) acceptRefreshImage(w http.ResponseWriter, image string) bool {
	if imageHasUserinfo(image) {
		web.BadRequestSentence(w, usercopy.ServiceRefreshImageHasCredentials())
		return false
	}
	if !validImageReference(image) {
		web.BadRequestSentence(w, usercopy.ServiceRefreshImageInvalid())
		return false
	}
	if !environment.GetServicesStartEnabled() {
		web.Conflict(w, usercopy.ServiceRefreshDisabled(image))
		return false
	}
	return true
}

// admitPod refuses a start when the running-pod count is already at the
// limit, or when the count cannot be read. A nil counter leaves the check
// to the pod client, which still refuses before it creates a pod.
func (h serviceRoutes) admitPod(w http.ResponseWriter, r *http.Request, image string) bool {
	if h.pods == nil {
		return true
	}
	limit, err := environment.GetServicePodMaxRunning()
	if err != nil {
		log.Error().Err(err).Str("image", image).Msg("service pod limit is not configured")
		web.ServerSentence(w, usercopy.ServicePodCapInvalid(image, environment.ServicePodMaxRunningMax))
		return false
	}
	running, err := h.pods.CountRunning(r.Context())
	if err != nil {
		log.Error().Err(err).Str("image", image).Msg("service pods were not counted")
		web.ServerSentence(w, usercopy.ServicePodsUncounted(image))
		return false
	}
	if running >= limit {
		web.Conflict(w, usercopy.ServicePodsAtCap(image, limit))
		return false
	}
	return true
}

// refreshRestoreWait is how long a failed queue may take to put the row
// back to READY. The request may already be canceled, so this wait does
// not use that context.
const refreshRestoreWait = 30 * time.Second

var errServiceStartNotWired = errors.New("service start is not configured")

var errServiceStopNotWired = errors.New("service stop is not configured")

// queueStart publishes the start. The response is the sentence. The log
// keeps the cause, including both failures when the row cannot be removed.
// restore, when set, puts an existing row back instead of deleting it.
// refresh selects the sentences for a check of a READY image.
func (h serviceRoutes) queueStart(w http.ResponseWriter, r *http.Request, image, ownerID string, restore func() error, refresh bool) bool {
	err := h.publishStart(r.Context(), image, ownerID)
	if err == nil {
		return true
	}
	cause := err
	sentence := usercopy.ServiceStartNotQueued(image)
	wired := usercopy.ServiceStartNotWired(image)
	undone := usercopy.ServiceStartNotRemoved(image)
	if refresh {
		sentence = usercopy.ServiceRefreshNotQueued(image)
		wired = usercopy.ServiceRefreshNotWired(image)
		undone = usercopy.ServiceRefreshNotRestored(image)
	}
	if errors.Is(err, errServiceStartNotWired) {
		sentence = wired
	}
	var undoErr error
	if restore != nil {
		undoErr = restore()
	} else {
		undoErr = h.removeCreated(r.Context(), image)
	}
	if undoErr != nil {
		cause = errors.Join(err, undoErr)
		sentence = undone
	}
	log.Error().Err(cause).Str("image", image).Msg("service start was not queued")
	web.ServerSentence(w, sentence)
	return false
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

type interviewClaimer interface {
	ClaimInterview(ctx context.Context, image string) (*repository.InterviewRestart, error)
	ClaimOwnedInterview(ctx context.Context, ownerID, image string) (*repository.InterviewRestart, error)
	RestoreInterviewError(ctx context.Context, image, previous string) error
	RestoreOwnedInterviewError(ctx context.Context, ownerID, image, previous string) error
}

func (h serviceRoutes) registerAgain(w http.ResponseWriter, r *http.Request, image, ownerID string) {
	if !h.admitPod(w, r, image) {
		return
	}
	claimer, ok := h.store.(interviewClaimer)
	if !ok {
		web.WriteError(w, errors.New("service store cannot register again"))
		return
	}
	var restart *repository.InterviewRestart
	var err error
	if ownerID == "" {
		restart, err = claimer.ClaimInterview(r.Context(), image)
	} else {
		restart, err = claimer.ClaimOwnedInterview(r.Context(), ownerID, image)
	}
	if err != nil {
		h.writeClaimError(w, image, err)
		return
	}
	if restart == nil || restart.Service == nil {
		web.WriteError(w, errors.New("register again returned nothing"))
		return
	}
	restore := func() error {
		if ownerID == "" {
			return claimer.RestoreInterviewError(r.Context(), image, restart.PreviousError)
		}
		return claimer.RestoreOwnedInterviewError(r.Context(), ownerID, image, restart.PreviousError)
	}
	if !h.queueStart(w, r, image, ownerID, restore, false) {
		return
	}
	web.WriteMessage(w, restart.Service)
}

func (h serviceRoutes) writeClaimError(w http.ResponseWriter, image string, err error) {
	switch {
	case errors.Is(err, repository.ErrServiceAlreadyReady):
		web.Conflict(w, usercopy.ServiceAlreadyReady(image))
	case errors.Is(err, repository.ErrServiceBeingChecked):
		web.Conflict(w, usercopy.ServiceBeingChecked(image))
	case errors.Is(err, repository.ErrServiceNotFound), errors.Is(err, auth.ErrNotFound):
		web.NotFound(w)
	case errors.Is(err, auth.ErrForbidden):
		web.Forbidden(w)
	default:
		web.WriteError(w, err)
	}
}

type refreshClaimer interface {
	ClaimRefresh(ctx context.Context, image string) (*repository.InterviewRestart, error)
	ClaimOwnedRefresh(ctx context.Context, ownerID, image string) (*repository.InterviewRestart, error)
	RestoreReady(ctx context.Context, image string) error
	RestoreOwnedReady(ctx context.Context, ownerID, image string) error
}

func (h serviceRoutes) writeRefreshError(w http.ResponseWriter, image string, err error) {
	switch {
	case errors.Is(err, repository.ErrServiceInError):
		web.Conflict(w, usercopy.ServiceRefreshInError(image))
	case errors.Is(err, repository.ErrServiceBeingChecked):
		web.Conflict(w, usercopy.ServiceRefreshBusy(image))
	case errors.Is(err, repository.ErrServiceRefreshLost):
		web.Conflict(w, usercopy.ServiceRefreshLost(image))
	case errors.Is(err, repository.ErrServiceNotReady):
		web.Conflict(w, usercopy.ServiceRefreshNotReady(image))
	case errors.Is(err, repository.ErrServiceNotFound), errors.Is(err, auth.ErrNotFound):
		web.NotFound(w)
	case errors.Is(err, auth.ErrForbidden):
		web.Forbidden(w)
	default:
		web.WriteError(w, err)
	}
}

func (h serviceRoutes) publishStart(ctx context.Context, image, ownerID string) error {
	if h.publisher == nil {
		return errServiceStartNotWired
	}

	var msg stream.Message
	var err error
	if ownerID == "" {
		msg, err = servicestream.NewServiceStartCommand(image, servicestream.NewInstanceID())
	} else {
		msg, err = servicestream.NewServiceStartForOwner(image, servicestream.NewInstanceID(), ownerID)
	}
	if err != nil {
		return err
	}

	if err := h.publisher.Publish(ctx, msg); err != nil {
		return fmt.Errorf("error publishing service start: %w", err)
	}

	return nil
}

func (h serviceRoutes) removeCreated(ctx context.Context, image string) error {
	deleter, ok := h.store.(interface {
		Delete(context.Context, string) error
	})
	if !ok {
		return errors.New("service store cannot delete")
	}

	return deleter.Delete(ctx, image)
}

func (h serviceRoutes) listOwned(w http.ResponseWriter, r *http.Request) {
	account, ok := h.account(w, r)
	if !ok {
		return
	}
	visible, ok := h.store.(interface {
		ListVisible(ctx context.Context, caller auth.Account) ([]*pb.Service, error)
	})
	if !ok {
		web.Forbidden(w)
		return
	}
	items, err := visible.ListVisible(r.Context(), account)
	if err != nil {
		web.WriteError(w, err)
		return
	}
	web.WriteMessages(w, items)
}

func (h serviceRoutes) oneOwned(w http.ResponseWriter, r *http.Request, image string) {
	account, ok := h.account(w, r)
	if !ok {
		return
	}
	if h.db == nil {
		web.Forbidden(w)
		return
	}
	id, err := auth.Resolve(r.Context(), h.db, account, auth.DomainService, image, r.URL.Query().Get("owner"), auth.ActionRead)
	if err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	byID, ok := h.store.(interface {
		GetByID(ctx context.Context, id string) (*pb.Service, error)
	})
	if !ok {
		web.Forbidden(w)
		return
	}
	item, err := byID.GetByID(r.Context(), id)
	if err != nil {
		if IsNotFound(err) {
			web.NotFound(w)
			return
		}
		web.WriteError(w, err)
		return
	}
	web.WriteMessage(w, item)
}

// stop queues service.instance.stop for each running instance of the image.
// The account check is before the body, the same way a refresh is.
func (h serviceRoutes) stop(w http.ResponseWriter, r *http.Request) {
	ownerID := ""
	if environment.GetAuthEnabled() {
		account, ok := h.account(w, r)
		if !ok {
			return
		}
		if err := auth.MayCreate(account); err != nil {
			auth.WriteHTTP(w, err)
			return
		}
		ownerID = account.ID
	}
	var body serviceCreateBody
	if err := web.ReadJSON(r, &body); err != nil {
		web.BadRequest(w)
		return
	}
	image := strings.TrimSpace(body.Image)
	if image == "" {
		web.BadRequestSentence(w, usercopy.ServiceStopImageInvalid())
		return
	}
	if !h.acceptStopImage(w, image) {
		return
	}
	item, err := h.loadForStop(r.Context(), ownerID, image)
	if err != nil {
		h.writeStopLookup(w, image, err)
		return
	}
	if item == nil {
		web.NotFound(w)
		return
	}
	ids, err := h.runningInstances(r.Context(), ownerID, image)
	if err != nil {
		h.writeStopList(w, image, err)
		return
	}
	ids, err = normalizeStopIDs(ids)
	if err != nil {
		log.Error().Err(err).Str("image", image).Msg("service stop ids are not usable")
		web.ServerSentence(w, usercopy.ServiceStopNotWired(image))
		return
	}
	if len(ids) == 0 {
		web.Conflict(w, usercopy.ServiceNotRunning(image))
		return
	}
	if err = h.publishStops(r.Context(), ids); err != nil {
		log.Error().Err(err).Str("image", image).Msg("service stop was not queued")
		sentence := usercopy.ServiceStopNotQueued(image)
		if errors.Is(err, errServiceStopNotWired) {
			sentence = usercopy.ServiceStopNotWired(image)
		}
		web.ServerSentence(w, sentence)
		return
	}
	web.WriteMessage(w, item)
}

// acceptStopImage applies the reference checks. A refusal writes the
// response. Starting services can be off: a pod from before that may still be up.
func (h serviceRoutes) acceptStopImage(w http.ResponseWriter, image string) bool {
	if imageHasUserinfo(image) {
		web.BadRequestSentence(w, usercopy.ServiceStopImageHasCredentials())
		return false
	}
	if !validImageReference(image) {
		web.BadRequestSentence(w, usercopy.ServiceStopImageInvalid())
		return false
	}
	return true
}

func (h serviceRoutes) loadForStop(ctx context.Context, ownerID, image string) (*pb.Service, error) {
	if ownerID == "" {
		return h.store.Get(ctx, image)
	}
	type ownedReader interface {
		GetOwned(context.Context, string, string) (*pb.Service, error)
	}
	owned, ok := h.store.(ownedReader)
	if !ok {
		if h.db == nil {
			return nil, errServiceStopNotWired
		}
		owned = &repository.Service{Conn: h.db}
	}
	return owned.GetOwned(ctx, ownerID, image)
}

func (h serviceRoutes) writeStopLookup(w http.ResponseWriter, image string, err error) {
	switch {
	case errors.Is(err, errServiceStopNotWired):
		web.ServerSentence(w, usercopy.ServiceStopNotWired(image))
	case IsNotFound(err), errors.Is(err, auth.ErrNotFound):
		web.NotFound(w)
	case errors.Is(err, auth.ErrForbidden):
		web.Forbidden(w)
	default:
		log.Error().Err(err).Str("image", image).Msg("service stop could not read the service")
		web.WriteError(w, err)
	}
}

func (h serviceRoutes) runningInstances(ctx context.Context, ownerID, image string) ([]string, error) {
	if ownerID != "" {
		if lister, ok := h.store.(interface {
			ActiveOwnedInstanceIDs(context.Context, string, string) ([]string, error)
		}); ok {
			return lister.ActiveOwnedInstanceIDs(ctx, ownerID, image)
		}
		if h.db == nil {
			return nil, errServiceStopNotWired
		}
		return (&repository.Instance{Conn: h.db}).ActiveIDsByOwner(ctx, ownerID, image)
	}
	if lister, ok := h.store.(interface {
		ActiveInstanceIDs(context.Context, string) ([]string, error)
	}); ok {
		return lister.ActiveInstanceIDs(ctx, image)
	}
	if h.db == nil {
		return nil, errServiceStopNotWired
	}
	return (&repository.Instance{Conn: h.db}).ActiveIDsByImage(ctx, image)
}

func (h serviceRoutes) writeStopList(w http.ResponseWriter, image string, err error) {
	switch {
	case errors.Is(err, errServiceStopNotWired):
		web.ServerSentence(w, usercopy.ServiceStopNotWired(image))
	case errors.Is(err, repository.ErrTooManyActiveInstances):
		log.Error().Err(err).Str("image", image).Msg("service stop list was too long")
		web.ServerSentence(w, usercopy.ServiceStopTooMany(image))
	default:
		log.Error().Err(err).Str("image", image).Msg("service stop could not list instances")
		web.ServerSentence(w, usercopy.ServiceStopUnlisted(image))
	}
}

func normalizeStopIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, errors.New("instance id is empty")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func (h serviceRoutes) publishStops(ctx context.Context, ids []string) error {
	if h.publisher == nil {
		return errServiceStopNotWired
	}
	var errs []error
	for _, id := range ids {
		msg, err := servicestream.NewInstanceStopCommand(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err = h.publisher.Publish(ctx, msg); err != nil {
			errs = append(errs, fmt.Errorf("error publishing instance stop: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (h serviceRoutes) account(w http.ResponseWriter, r *http.Request) (auth.Account, bool) {
	account, ok := auth.FromContext(r.Context())
	if !ok || account.ID == "" {
		web.Unauthorized(w)
		return auth.Account{}, false
	}
	return account, true
}
