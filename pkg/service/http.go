package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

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

type serviceRoutes struct {
	store     ServiceStore
	db        postgres.Query
	publisher ServicePublisher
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

func mountServiceHTTP(mux *http.ServeMux, routes serviceRoutes) {
	if mux == nil || routes.store == nil {
		return
	}
	mux.HandleFunc("GET /api/services", routes.serve)
	mux.HandleFunc("POST /api/services", routes.create)
}

type serviceCreateBody struct {
	Image string `json:"image"`
}

func (h serviceRoutes) create(w http.ResponseWriter, r *http.Request) {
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
	if !h.queueStart(w, r, image, nil) {
		return
	}
	web.WriteMessage(w, item)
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
	if !h.queueStart(w, r, image, nil) {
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

var errServiceStartNotWired = errors.New("service start is not configured")

// queueStart publishes the start. The response is the sentence. The log
// keeps the cause, including both failures when the row cannot be removed.
// restore, when set, puts an existing row back to ERROR instead of deleting it.
func (h serviceRoutes) queueStart(w http.ResponseWriter, r *http.Request, image string, restore func() error) bool {
	err := h.publishStart(r.Context(), image)
	if err == nil {
		return true
	}
	cause := err
	sentence := usercopy.ServiceStartNotQueued(image)
	if errors.Is(err, errServiceStartNotWired) {
		sentence = usercopy.ServiceStartNotWired(image)
	}
	var undoErr error
	if restore != nil {
		undoErr = restore()
	} else {
		undoErr = h.removeCreated(r.Context(), image)
	}
	if undoErr != nil {
		cause = errors.Join(err, undoErr)
		sentence = usercopy.ServiceStartNotRemoved(image)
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
	if !h.queueStart(w, r, image, restore) {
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

func (h serviceRoutes) publishStart(ctx context.Context, image string) error {
	if h.publisher == nil {
		return errServiceStartNotWired
	}

	msg, err := servicestream.NewServiceStartCommand(image, servicestream.NewInstanceID())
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

func (h serviceRoutes) account(w http.ResponseWriter, r *http.Request) (auth.Account, bool) {
	account, ok := auth.FromContext(r.Context())
	if !ok || account.ID == "" {
		web.Unauthorized(w)
		return auth.Account{}, false
	}
	return account, true
}
