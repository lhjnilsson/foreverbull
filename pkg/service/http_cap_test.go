package service_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service"
	"github.com/stretchr/testify/require"
)

type fakePods struct {
	n     int
	err   error
	calls int
}

func (f *fakePods) CountRunning(context.Context) (int, error) {
	f.calls++
	if f.err != nil {
		return 0, f.err
	}
	return f.n, nil
}

func TestCreateRefusesAtThePodCapWithTheSentence(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "2")
	fake := &fakeServices{}
	published := &recordingPublisher{}
	pods := &fakePods{n: 2}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, published, pods)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServicePodsAtCap("ghcr.io/acme/algo:local", 2)), rec.Body.String())
	require.Empty(t, fake.created)
	require.Empty(t, published.images)
	require.Equal(t, 0, fake.claimed)
}

func TestCreateAllowsAStartBelowThePodCap(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "2")
	fake := &fakeServices{}
	published := &recordingPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, published, &fakePods{n: 1})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ghcr.io/acme/algo:local", fake.created)
	require.Equal(t, []string{"ghcr.io/acme/algo:local"}, published.images)
}

func TestCreateAfterAStopIsUnderTheCap(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "1")
	const image = "ghcr.io/acme/algo:local"
	fake := &fakeServices{
		items:     []*pb.Service{{Image: image}},
		activeIDs: []string{"pod-a"},
	}
	published := &recordingPublisher{}
	stopped := &stopPublisher{}
	pods := &fakePods{n: 1}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, published, pods)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/other:local"}`))
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServicePodsAtCap("ghcr.io/acme/other:local", 1)), rec.Body.String())
	require.Empty(t, fake.created)

	// The stop route uses the same mux. Publish of the stop is a different
	// message, so this request uses a publisher that records instance ids.
	// The count drops when that pod is gone, which this test does after the
	// stop is queued.
	stopMux := http.NewServeMux()
	service.RegisterHTTPWithPods(stopMux, fake, nil, stopped, pods)
	rec = httptest.NewRecorder()
	stopMux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/stop", `{"image":"ghcr.io/acme/algo:local"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"pod-a"}, stopped.ids)
	pods.n = 0

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/other:local"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ghcr.io/acme/other:local", fake.created)
	require.Equal(t, []string{"ghcr.io/acme/other:local"}, published.images)
}

func TestRefreshRefusesAtThePodCapBeforeItClaims(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "1")
	fake := &fakeServices{refreshStored: &pb.Service{Image: "ghcr.io/acme/algo:local"}}
	published := &recordingPublisher{}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, published, &fakePods{n: 1})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServicePodsAtCap("ghcr.io/acme/algo:local", 1)), rec.Body.String())
	require.Equal(t, 0, fake.refreshed)
	require.Empty(t, published.images)
}

func TestCreateReportsAnUncountedPodList(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	fake := &fakeServices{}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, &recordingPublisher{}, &fakePods{err: errors.New("api down")})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServicePodsUncounted("ghcr.io/acme/algo:local")), rec.Body.String())
	require.NotContains(t, rec.Body.String(), "api down")
	require.Empty(t, fake.created)
}

func TestCreateRejectsAnInvalidPodCap(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "nope")
	fake := &fakeServices{}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, &recordingPublisher{}, &fakePods{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServicePodCapInvalid("ghcr.io/acme/algo:local", environment.ServicePodMaxRunningMax)), rec.Body.String())
	require.Empty(t, fake.created)
}

func TestCreateRejectsAnUnauthenticatedRequestBeforeItReads(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "1")

	serve := func(t *testing.T, body string) (*fakeServices, *fakePods, *httptest.ResponseRecorder) {
		t.Helper()
		fake := &fakeServices{}
		pods := &fakePods{n: 1}
		mux := http.NewServeMux()
		service.RegisterHTTPWithPods(mux, fake, nil, &recordingPublisher{}, pods)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", body))
		return fake, pods, rec
	}

	t.Run("malformed body", func(t *testing.T) {
		fake, pods, rec := serve(t, `{`)

		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.JSONEq(t, `{"error":"unauthorized"}`, rec.Body.String())
		require.Empty(t, fake.created)
		require.Equal(t, 0, pods.calls)
	})

	t.Run("invalid image", func(t *testing.T) {
		fake, pods, rec := serve(t, `{"image":"not an image"}`)

		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.JSONEq(t, `{"error":"unauthorized"}`, rec.Body.String())
		require.NotContains(t, rec.Body.String(), usercopy.ServiceImageInvalid())
		require.Empty(t, fake.created)
		require.Equal(t, 0, pods.calls)
	})

	t.Run("pods already at the cap", func(t *testing.T) {
		fake, pods, rec := serve(t, `{"image":"ghcr.io/acme/algo:local"}`)

		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.JSONEq(t, `{"error":"unauthorized"}`, rec.Body.String())
		require.NotContains(t, rec.Body.String(), usercopy.ServicePodsAtCap("ghcr.io/acme/algo:local", 1))
		require.Empty(t, fake.created)
		require.Equal(t, 0, pods.calls)
	})
}

func TestCreateStillAdmitsAfterTheAccountIsAllowed(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "1")
	fake := &fakeServices{}
	pods := &fakePods{n: 1}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, &recordingPublisher{}, pods)
	req := jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`)
	req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "acct-1", Role: auth.RoleEditor}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServicePodsAtCap("ghcr.io/acme/algo:local", 1)), rec.Body.String())
	require.Empty(t, fake.created)
	require.Equal(t, 1, pods.calls)
}

func TestCreateRefusesAViewerBeforeItReads(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	t.Setenv(environment.ServicesStartEnabled, "true")
	t.Setenv(environment.ServicePodMaxRunning, "1")
	fake := &fakeServices{}
	pods := &fakePods{n: 1}
	mux := http.NewServeMux()
	service.RegisterHTTPWithPods(mux, fake, nil, &recordingPublisher{}, pods)
	req := jsonRequest(http.MethodPost, "/api/services", `{"image":"not an image"}`)
	req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "viewer-1", Role: auth.RoleViewer}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code)
	require.JSONEq(t, `{"error":"forbidden"}`, rec.Body.String())
	require.NotContains(t, rec.Body.String(), usercopy.ServiceImageInvalid())
	require.Empty(t, fake.created)
	require.Equal(t, 0, pods.calls)
}
