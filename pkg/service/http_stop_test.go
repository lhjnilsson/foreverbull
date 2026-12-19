package service_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	servicestream "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/stretchr/testify/require"
)

const stopImage = "ghcr.io/acme/algo:local"

func TestStopQueuesEachRunningInstance(t *testing.T) {
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeIDs: []string{"pod-b", "pod-a", "pod-b", "  pod-a  "},
	}
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, published)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"  ghcr.io/acme/algo:local  "}`))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), stopImage)
	require.Equal(t, []string{"pod-b", "pod-a"}, published.ids)
}

func TestStopRefusesAServiceThatIsNotRunning(t *testing.T) {
	fake := &fakeServices{items: []*pb.Service{{Image: stopImage}}}
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, published)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceNotRunning(stopImage)), rec.Body.String())
	require.Empty(t, published.ids)
}

func TestStopRefusesAMissingService(t *testing.T) {
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, &fakeServices{}, published)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusNotFound, rec.Code)
	require.JSONEq(t, `{"error":"not found"}`, rec.Body.String())
	require.Empty(t, published.ids)
}

func TestStopRefusesABlankOrInvalidImage(t *testing.T) {
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, &fakeServices{}, &stopPublisher{})

	for _, body := range []string{`{"image":"   "}`, `{"image":"not an image"}`, `{}`} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", body))
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStopImageInvalid()), rec.Body.String(), body)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"user:secret@ghcr.io/acme/algo:local"}`))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceStopImageHasCredentials()), rec.Body.String())
	require.NotContains(t, rec.Body.String(), "secret")
}

func TestStopRejectsABadBody(t *testing.T) {
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, &fakeServices{}, &stopPublisher{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{`))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.JSONEq(t, `{"error":"bad request"}`, rec.Body.String())
}

func TestStopReportsAListFailureWithoutTheCause(t *testing.T) {
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeErr: errors.New("postgres password=secret"),
	}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, &stopPublisher{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceStopUnlisted(stopImage)), rec.Body.String())
	require.NotContains(t, rec.Body.String(), "password")
}

func TestStopReportsTooManyInstancesBeforeQueueing(t *testing.T) {
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeErr: repository.ErrTooManyActiveInstances,
	}
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, published)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceStopTooMany(stopImage)), rec.Body.String())
	require.Empty(t, published.ids)
}

func TestStopRefusesABlankInstanceID(t *testing.T) {
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeIDs: []string{"pod-a", "  "},
	}
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, published)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceStopNotWired(stopImage)), rec.Body.String())
	require.Empty(t, published.ids)
}

func TestStopReportsAPublishFailure(t *testing.T) {
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeIDs: []string{"pod-a"},
	}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, &stopPublisher{err: errors.New("nats is down")})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceStopNotQueued(stopImage)), rec.Body.String())
	require.NotContains(t, rec.Body.String(), "nats")
}

func TestStopWithoutAPublisherDoesNotPretendItStopped(t *testing.T) {
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeIDs: []string{"pod-a"},
	}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceStopNotWired(stopImage)), rec.Body.String())
}

func TestStopChecksTheAccountBeforeTheBody(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	mux := http.NewServeMux()
	service.RegisterHTTPWithAccess(mux, &fakeServices{}, nil, &stopPublisher{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{`))

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.JSONEq(t, `{"error":"unauthorized"}`, rec.Body.String())
}

func TestStopRefusesAViewer(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	mux := http.NewServeMux()
	service.RegisterHTTPWithAccess(mux, &fakeServices{items: []*pb.Service{{Image: stopImage}}}, nil, &stopPublisher{})
	req := jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`)
	req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "owner-1", Role: auth.RoleViewer}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code)
	require.JSONEq(t, `{"error":"forbidden"}`, rec.Body.String())
}

func TestStopHidesAnotherOwnersService(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTPWithAccess(mux, &fakeServices{
		items:       []*pb.Service{{Image: stopImage}},
		ownedActive: []string{"pod-a"},
	}, nil, published)
	req := jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`)
	req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "editor-2", Role: auth.RoleEditor}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Empty(t, published.ids)
}

func TestStopQueuesTheOwnersInstances(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	fake := &fakeServices{
		items:       []*pb.Service{{Image: stopImage}},
		ownedActive: []string{"pod-a"},
	}
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTPWithAccess(mux, fake, nil, published)
	req := jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`)
	req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "owner-1", Role: auth.RoleEditor}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "owner-1", fake.owner)
	require.Equal(t, []string{"pod-a"}, published.ids)
}

func TestStopStillRunsWhenStartingIsDisabled(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "false")
	fake := &fakeServices{
		items:     []*pb.Service{{Image: stopImage}},
		activeIDs: []string{"pod-a"},
	}
	published := &stopPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, published)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"pod-a"}, published.ids)
}

type stopPublisher struct {
	ids []string
	err error
}

func (p *stopPublisher) Publish(_ context.Context, message stream.Message, _ ...stream.PublishOpt) error {
	if p.err != nil {
		return p.err
	}
	var command servicestream.InstanceStopCommand
	if err := message.ParsePayload(&command); err != nil {
		return err
	}
	p.ids = append(p.ids, command.ID)
	return nil
}
