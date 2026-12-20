package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/internal/web"
	backtestpb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	servicepb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/stream"
)

// ServiceLookup reads one stored service by image.
// The image may contain slashes and is not a path segment.
type ServiceLookup interface {
	Get(ctx context.Context, image string) (*servicepb.Service, error)
}

// ExecutionReader loads the stored execution after a run returns.
type ExecutionReader interface {
	Get(ctx context.Context, id string) (*backtestpb.Execution, error)
}

type executionRoutes struct {
	services   ServiceLookup
	launcher   stream.ExperimentLauncher
	db         postgres.Query
	executions ExecutionReader
}

type executionStartBody struct {
	Service      string `json:"service"`
	ServiceOwner string `json:"service_owner"`
}

// RegisterExecutionHTTP mounts POST /api/backtests/{name}/executions.
// The handler loads the stored service and calls launcher.Run.
// It does not dial session gRPC and does not start a container.
func RegisterExecutionHTTP(mux *http.ServeMux, services ServiceLookup, launcher stream.ExperimentLauncher) {
	mountExecutionHTTP(mux, executionRoutes{services: services, launcher: launcher})
}

// RegisterExecutionHTTPWithAccess is the same mount with a database.
// While authentication is on, a missing database refuses the run.
func RegisterExecutionHTTPWithAccess(mux *http.ServeMux, services ServiceLookup, launcher stream.ExperimentLauncher, db postgres.Query) {
	var executions ExecutionReader
	if db != nil {
		executions = executionStatusQuery{db: db}
	}
	mountExecutionHTTP(mux, executionRoutes{services: services, launcher: launcher, db: db, executions: executions})
}

// RegisterExecutionHTTPWithReader mounts the route with a reader that supplies
// the stored status. Tests use it. Production uses RegisterExecutionHTTPWithAccess.
func RegisterExecutionHTTPWithReader(mux *http.ServeMux, services ServiceLookup, launcher stream.ExperimentLauncher, executions ExecutionReader) {
	mountExecutionHTTP(mux, executionRoutes{services: services, launcher: launcher, executions: executions})
}

func mountExecutionHTTP(mux *http.ServeMux, routes executionRoutes) {
	if mux == nil || routes.services == nil || routes.launcher == nil {
		return
	}
	mux.HandleFunc("POST /api/backtests/{name}/executions", routes.start)
}

func (h executionRoutes) start(w http.ResponseWriter, r *http.Request) {
	if h.services == nil || h.launcher == nil {
		web.WriteError(w, errors.New("execution start is not configured"))
		return
	}
	name := r.PathValue("name")
	if name == "" {
		web.NotFound(w)
		return
	}
	image, owner, ok := executionImage(w, r)
	if !ok {
		return
	}
	if environment.GetAuthEnabled() {
		h.startOwned(w, r, name, image, owner)
		return
	}
	stored, err := h.services.Get(r.Context(), image)
	if err != nil {
		if service.IsNotFound(err) {
			web.NotFound(w)
			return
		}
		web.WriteError(w, err)
		return
	}
	if stored == nil {
		web.NotFound(w)
		return
	}
	algorithm := stored.GetAlgorithm()
	if algorithm == nil {
		writeNoAlgorithm(w, image)
		return
	}
	serviceImage := stored.GetImage()
	if serviceImage == "" {
		serviceImage = image
	}
	serviceImage, err = h.runImageOrWrite(w, r.Context(), name, serviceImage, "", "")
	if err != nil {
		return
	}
	// StartDate and EndDate stay unset so SessionLauncher uses the backtest period.
	// Algorithm is the stored one. A nil algorithm is refused above and is not passed.
	out, err := h.launcher.Run(r.Context(), stream.RunInput{
		BacktestName: name,
		ServiceImage: serviceImage,
		Algorithm:    algorithm,
	})
	if err != nil {
		writeExecutionStartError(w, name, serviceImage, err)
		return
	}
	h.writeStarted(r.Context(), w, name, out)
}

func executionImage(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	var body executionStartBody
	if err := web.ReadJSON(r, &body); err != nil {
		web.BadRequest(w)
		return "", "", false
	}
	image := strings.TrimSpace(body.Service)
	if image == "" {
		web.BadRequest(w)
		return "", "", false
	}
	return image, strings.TrimSpace(body.ServiceOwner), true
}

func (h executionRoutes) startOwned(w http.ResponseWriter, r *http.Request, name, image, serviceOwner string) {
	account, ok := auth.FromContext(r.Context())
	if !ok || account.ID == "" {
		web.Unauthorized(w)
		return
	}
	if h.db == nil {
		web.Forbidden(w)
		return
	}
	backtestID, err := auth.Resolve(r.Context(), h.db, account, auth.DomainBacktest, name, r.URL.Query().Get("owner"), auth.ActionTrigger)
	if err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	serviceID, err := auth.Resolve(r.Context(), h.db, account, auth.DomainService, image, serviceOwner, auth.ActionRead)
	if err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	byID, ok := h.services.(interface {
		GetByID(ctx context.Context, id string) (*servicepb.Service, error)
	})
	if !ok {
		web.Forbidden(w)
		return
	}
	stored, err := byID.GetByID(r.Context(), serviceID)
	if err != nil {
		if service.IsNotFound(err) {
			web.NotFound(w)
			return
		}
		web.WriteError(w, err)
		return
	}
	if stored == nil || stored.GetAlgorithm() == nil {
		if stored == nil {
			web.NotFound(w)
			return
		}
		writeNoAlgorithm(w, image)
		return
	}
	serviceImage := stored.GetImage()
	if serviceImage == "" {
		serviceImage = image
	}
	serviceImage, err = h.runImageOrWrite(w, r.Context(), name, serviceImage, "", serviceID)
	if err != nil {
		return
	}
	out, err := h.launcher.Run(r.Context(), stream.RunInput{
		BacktestName: name,
		BacktestID:   backtestID,
		ServiceImage: serviceImage,
		Algorithm:    stored.GetAlgorithm(),
	})
	if err != nil {
		writeExecutionStartError(w, name, serviceImage, err)
		return
	}
	h.writeStarted(r.Context(), w, name, out)
}

// runImageOrWrite resolves the digest a run must start. A missing database
// keeps a :local tag, which has no digest to pin. A remote image without
// a database, or without a stored digest, writes the sentence and returns
// an error so the caller does not start the tag.
func (h executionRoutes) runImageOrWrite(w http.ResponseWriter, ctx context.Context, backtest, image, versionID, serviceID string) (string, error) {
	if h.db == nil {
		if container.LocalTag(image) {
			return image, nil
		}
		err := errors.New(usercopy.BacktestDigestMissing(backtest, image))
		writeExecutionStartError(w, backtest, image, err)
		return "", err
	}
	ref, err := service.RunImage(ctx, h.db, image, versionID, serviceID)
	if err != nil {
		var pre *service.PreDigestVersionError
		var missing *container.ImageDigestMissingError
		switch {
		case errors.As(err, &pre):
			err = errors.New(usercopy.BacktestPreDigest(backtest, image))
		case errors.As(err, &missing):
			err = errors.New(usercopy.BacktestDigestMissing(backtest, image))
		default:
			web.WriteError(w, err)
			return "", err
		}
		writeExecutionStartError(w, backtest, image, err)
		return "", err
	}
	return ref, nil
}

// writeExecutionStartError shows a fixed start sentence. A running-pod
// cap is 409, and a count that failed is 500, the same responses a
// service create uses. Any other cause stays off the response.
func writeExecutionStartError(w http.ResponseWriter, backtest, image string, err error) {
	if errors.Is(err, stream.ErrBacktestMissing) {
		web.NotFound(w)
		return
	}
	var exited *container.PodExitError
	if errors.As(err, &exited) {
		if text, ok := usercopy.ServiceStoppedBeforeRunning(image, exited.Phase, exited.Reason); ok {
			web.ServerSentence(w, text)
			return
		}
		web.WriteError(w, err)
		return
	}
	text := err.Error()
	switch {
	case text == usercopy.ServicePodsUncounted(image):
		web.ServerSentence(w, text)
		return
	case podsAtCapSentence(text, image):
		web.Conflict(w, text)
		return
	}
	switch text {
	case usercopy.BacktestServiceNotStarted(backtest, image),
		usercopy.BacktestDigestMissing(backtest, image),
		usercopy.BacktestPreDigest(backtest, image),
		usercopy.ServiceImagePull(image),
		usercopy.ServiceDidNotRun(image, container.ServiceRunningWait):
		encoded, encErr := json.Marshal(struct {
			Error string `json:"error"`
		}{Error: text})
		if encErr != nil {
			web.WriteError(w, encErr)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		if _, writeErr := w.Write(encoded); writeErr != nil {
			return
		}
		return
	}
	web.WriteError(w, err)
}

// podsAtCapSentence reports whether text is the cap sentence for image.
// The limit is part of that sentence, and this handler does not have it,
// so each allowed ceiling is compared.
func podsAtCapSentence(text, image string) bool {
	for limit := 1; limit <= environment.ServicePodMaxRunningMax; limit++ {
		if text == usercopy.ServicePodsAtCap(image, limit) {
			return true
		}
	}
	return false
}

func (h executionRoutes) writeStarted(ctx context.Context, w http.ResponseWriter, name string, out *stream.RunOutput) {
	if out == nil || strings.TrimSpace(out.ExecutionID) == "" {
		web.WriteError(w, errors.New("execution id is empty"))
		return
	}
	if h.executions == nil {
		web.WriteError(w, errors.New("execution storage is not configured"))
		return
	}
	stored, err := h.executions.Get(ctx, out.ExecutionID)
	if err != nil {
		log.Error().Err(err).Str("execution", out.ExecutionID).Str("backtest", name).Msg("started execution was not read")
		web.WriteError(w, errors.New(usercopy.ExecutionReadFailed(out.ExecutionID, "fbull backtest run "+name)))
		return
	}
	if stored == nil || stored.GetStatus() == backtestpb.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED {
		log.Error().Str("execution", out.ExecutionID).Str("backtest", name).Msg("started execution has no status")
		web.WriteError(w, errors.New(usercopy.ExecutionReadFailed(out.ExecutionID, "fbull backtest run "+name)))
		return
	}
	web.WriteMessage(w, &backtestpb.Execution{
		Id:           out.ExecutionID,
		Backtest:     name,
		Session:      out.SessionID,
		Status:       stored.GetStatus(),
		StatusReason: stored.GetStatusReason(),
	})
}

// executionStatusQuery reads the status the run stored. The response uses
// that row, including a failed or aborted run.
type executionStatusQuery struct {
	db postgres.Query
}

func (q executionStatusQuery) Get(ctx context.Context, id string) (*backtestpb.Execution, error) {
	var storedStatus, storedReason sql.NullString
	err := q.db.QueryRow(ctx,
		`SELECT status, status_reason FROM backtest_execution WHERE id=$1`, id,
	).Scan(&storedStatus, &storedReason)
	if err != nil {
		return nil, err
	}
	if !storedStatus.Valid {
		return &backtestpb.Execution{Id: id}, nil
	}
	status, err := executionStatusFromStored(storedStatus.String)
	if err != nil {
		return nil, err
	}
	return &backtestpb.Execution{Id: id, Status: status, StatusReason: storedReason.String}, nil
}

func executionStatusFromStored(name string) (backtestpb.ExecutionStatus, error) {
	switch name {
	case "running":
		return backtestpb.ExecutionStatus_EXECUTION_STATUS_RUNNING, nil
	case "completed":
		return backtestpb.ExecutionStatus_EXECUTION_STATUS_COMPLETED, nil
	case "aborted":
		return backtestpb.ExecutionStatus_EXECUTION_STATUS_ABORTED, nil
	case "failed":
		return backtestpb.ExecutionStatus_EXECUTION_STATUS_FAILED, nil
	default:
		return backtestpb.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED, fmt.Errorf("execution status %q is unknown", name)
	}
}

func writeNoAlgorithm(w http.ResponseWriter, image string) {
	encoded, err := json.Marshal(struct {
		Error string `json:"error"`
	}{
		Error: fmt.Sprintf("service %q has no algorithm", image),
	})
	if err != nil {
		web.WriteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	if _, err := w.Write(encoded); err != nil {
		return
	}
}
