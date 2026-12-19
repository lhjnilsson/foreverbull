package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/internal/web"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	servicestream "github.com/lhjnilsson/foreverbull/pkg/service/stream"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeServices struct {
	items         []*pb.Service
	err           error
	got           string
	listed        bool
	created       string
	owner         string
	createErr     error
	stored        *pb.Service
	deleted       string
	deleteErr     error
	duplicate     bool
	claimErr      error
	claimed       int
	claimOwner    string
	previous      string
	restored      string
	refreshErr    error
	refreshStored *pb.Service
	refreshed     int
	refreshOwner  string
	restoredReady string
	activeIDs     []string
	ownedActive   []string
	activeErr     error
	ownedErr      error
}

func (f *fakeServices) List(context.Context) ([]*pb.Service, error) {
	f.listed = true
	if f.err != nil {
		return nil, f.err
	}
	return f.items, nil
}

func (f *fakeServices) Create(_ context.Context, image string) (*pb.Service, error) {
	f.created = image
	if f.duplicate {
		return nil, errors.Join(errors.New("failed to create service"), &pgconn.PgError{Code: "23505"})
	}
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.stored != nil {
		return f.stored, nil
	}
	return &pb.Service{Image: image}, nil
}

func (f *fakeServices) CreateOwned(_ context.Context, ownerID, image string) (*pb.Service, error) {
	f.owner = ownerID
	if f.duplicate {
		f.created = image
		return nil, auth.ErrAlreadyExists
	}
	return f.Create(context.Background(), image)
}

func (f *fakeServices) ClaimInterview(context.Context, string) (*repository.InterviewRestart, error) {
	f.claimed++
	return f.claimResult()
}

func (f *fakeServices) ClaimOwnedInterview(_ context.Context, ownerID, _ string) (*repository.InterviewRestart, error) {
	f.claimed++
	f.claimOwner = ownerID
	return f.claimResult()
}

func (f *fakeServices) claimResult() (*repository.InterviewRestart, error) {
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	item := f.stored
	if item == nil {
		item = &pb.Service{Image: f.created}
	}
	return &repository.InterviewRestart{Service: item, PreviousError: f.previous}, nil
}

func (f *fakeServices) RestoreInterviewError(_ context.Context, image, previous string) error {
	f.restored = image + " " + previous
	return nil
}

func (f *fakeServices) RestoreOwnedInterviewError(_ context.Context, ownerID, image, previous string) error {
	f.restored = ownerID + " " + image + " " + previous
	return nil
}

func (f *fakeServices) ClaimRefresh(context.Context, string) (*repository.InterviewRestart, error) {
	f.refreshed++
	if f.refreshErr != nil {
		return nil, f.refreshErr
	}
	return &repository.InterviewRestart{Service: f.refreshStored}, nil
}

func (f *fakeServices) ClaimOwnedRefresh(_ context.Context, ownerID, image string) (*repository.InterviewRestart, error) {
	f.refreshOwner = ownerID
	f.refreshed++
	if f.refreshErr != nil {
		return nil, f.refreshErr
	}
	if ownerID != "owner-1" {
		return nil, repository.ErrServiceNotFound
	}
	if image == "" {
		return nil, repository.ErrServiceNotFound
	}
	return &repository.InterviewRestart{Service: f.refreshStored}, nil
}

func (f *fakeServices) RestoreReady(ctx context.Context, image string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.restoredReady = image
	return nil
}

func (f *fakeServices) RestoreOwnedReady(ctx context.Context, ownerID, image string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.restoredReady = ownerID + " " + image
	return nil
}

func (f *fakeServices) ActiveInstanceIDs(context.Context, string) ([]string, error) {
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	return f.activeIDs, nil
}

func (f *fakeServices) ActiveOwnedInstanceIDs(_ context.Context, ownerID, image string) ([]string, error) {
	f.owner = ownerID
	f.got = image
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	if ownerID != "owner-1" {
		return nil, repository.ErrServiceNotFound
	}
	return f.ownedActive, nil
}

func (f *fakeServices) GetOwned(_ context.Context, ownerID, image string) (*pb.Service, error) {
	f.owner = ownerID
	f.got = image
	if f.ownedErr != nil {
		return nil, f.ownedErr
	}
	if ownerID != "owner-1" {
		return nil, repository.ErrServiceNotFound
	}
	return f.Get(context.Background(), image)
}

func (f *fakeServices) Delete(_ context.Context, image string) error {
	f.deleted = image
	return f.deleteErr
}

type recordingPublisher struct {
	images []string
	owners []string
	err    error
}

func (p *recordingPublisher) Publish(_ context.Context, message stream.Message, _ ...stream.PublishOpt) error {
	if p.err != nil {
		return p.err
	}
	var command servicestream.ServiceStartCommand
	if err := message.ParsePayload(&command); err != nil {
		return err
	}
	p.images = append(p.images, command.Image)
	p.owners = append(p.owners, command.OwnerID)
	return nil
}

func (f *fakeServices) Get(_ context.Context, image string) (*pb.Service, error) {
	f.got = image
	if f.err != nil {
		return nil, f.err
	}
	for _, item := range f.items {
		if item.GetImage() == image {
			return item, nil
		}
	}
	return nil, service.ErrNotFound
}

func sampleService() *pb.Service {
	lookback := "20"
	return &pb.Service{
		Image: "lhjnilsson/algo:local",
		Algorithm: &pb.Algorithm{
			FilePath:   "algo.py",
			Namespaces: []string{"close"},
			Functions: []*pb.Algorithm_Function{{
				Name:     "handle_data",
				RunFirst: true,
				Parameters: []*pb.Algorithm_FunctionParameter{{
					Key:          "lookback",
					DefaultValue: &lookback,
					ValueType:    "int",
				}},
			}},
		},
		Statuses: []*pb.Service_Status{{
			Status:     pb.Service_Status_READY,
			OccurredAt: timestamppb.New(time.Date(2024, 3, 9, 0, 0, 0, 0, time.UTC)),
		}},
	}
}

func TestHTTP(t *testing.T) {
	sample := sampleService()
	want, err := web.Marshal(sample)
	require.NoError(t, err)

	t.Run("list", func(t *testing.T) {
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, &fakeServices{items: []*pb.Service{sample}}, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/services", nil))

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "["+string(want)+"]", rec.Body.String())
	})

	t.Run("image query", func(t *testing.T) {
		fake := &fakeServices{items: []*pb.Service{sample}}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/services?image=lhjnilsson%2Falgo%3Alocal", nil))

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, string(want), rec.Body.String())
		require.Equal(t, "lhjnilsson/algo:local", fake.got)
		require.False(t, fake.listed)
	})

	t.Run("missing image", func(t *testing.T) {
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, &fakeServices{}, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/services?image=missing/image:local", nil))

		require.Equal(t, http.StatusNotFound, rec.Code)
		require.JSONEq(t, `{"error":"not found"}`, rec.Body.String())
	})

	t.Run("list failure hides the cause", func(t *testing.T) {
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, &fakeServices{err: errors.New("postgres password=secret")}, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/services", nil))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "secret")
	})

	t.Run("create", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		created := sampleService()
		created.Statuses = []*pb.Service_Status{{
			Status: pb.Service_Status_CREATED,
		}}
		wantCreated, err := web.Marshal(created)
		require.NoError(t, err)
		fake := &fakeServices{stored: created}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, published)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"lhjnilsson/algo:local"}`))

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		require.Equal(t, string(wantCreated), rec.Body.String())
		require.Equal(t, "lhjnilsson/algo:local", fake.created)
		require.Equal(t, []string{"lhjnilsson/algo:local"}, published.images)
		require.Empty(t, fake.deleted)
		require.False(t, fake.listed)
	})

	t.Run("create publishes for an owned service", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		created := sampleService()
		created.Statuses = []*pb.Service_Status{{Status: pb.Service_Status_CREATED}}
		fake := &fakeServices{stored: created}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, published)
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"lhjnilsson/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "acct-1", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "acct-1", fake.owner)
		require.Equal(t, []string{"lhjnilsson/algo:local"}, published.images)
	})

	t.Run("create removes the row when start cannot be published", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		logs := captureLog(t)
		fake := &fakeServices{stored: sampleService()}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{err: errors.New("nats is down")})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"algo:local"}`))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStartNotQueued("algo:local")), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "nats is down")
		require.Contains(t, logs.String(), "nats is down")
		require.Equal(t, "algo:local", fake.deleted)
		require.NotContains(t, rec.Body.String(), `{"error":"internal"}`)
	})

	t.Run("create keeps the row when it cannot be removed", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		logs := captureLog(t)
		fake := &fakeServices{stored: sampleService(), deleteErr: errors.New("delete failed")}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{err: errors.New("nats is down")})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"algo:local"}`))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStartNotRemoved("algo:local")), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "nats is down")
		require.NotContains(t, rec.Body.String(), "delete failed")
		require.Contains(t, logs.String(), "nats is down")
		require.Contains(t, logs.String(), "delete failed")
		require.Equal(t, "algo:local", fake.created)
		require.NotContains(t, rec.Body.String(), `{"error":"internal"}`)
	})

	t.Run("create refuses when the publisher is not wired", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		logs := captureLog(t)
		fake := &fakeServices{stored: sampleService()}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"algo:local"}`))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStartNotWired("algo:local")), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "not configured")
		require.Contains(t, logs.String(), "service start is not configured")
		require.Equal(t, "algo:local", fake.deleted)
		require.NotContains(t, rec.Body.String(), `{"error":"internal"}`)
	})

	t.Run("create rejects an empty image", func(t *testing.T) {
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"  "}`))

		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Empty(t, fake.created)
	})

	t.Run("create failure hides the cause", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, &fakeServices{createErr: errors.New("postgres password=secret")}, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"algo:local"}`))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "secret")
	})

	t.Run("create refuses when starting services is disabled", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "false")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"algo:local"}`))

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStartDisabled("algo:local")), rec.Body.String())
		require.Empty(t, fake.created)
		require.Empty(t, fake.deleted)
	})

	t.Run("create refuses an owned service when starting is disabled", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "false")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "acct-1", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStartDisabled("algo:local")), rec.Body.String())
		require.Empty(t, fake.created)
		require.Empty(t, fake.owner)
	})

	t.Run("create refuses an invalid image reference", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		const submitted = "not an image"
		logs := captureLog(t)
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"not an image"}`))

		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceImageInvalid()), rec.Body.String())
		require.NotContains(t, rec.Body.String(), submitted)
		require.NotContains(t, logs.String(), submitted)
		require.Empty(t, fake.created)
		require.Empty(t, fake.deleted)
	})

	t.Run("create refuses credentials without echoing them", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		refs := []string{
			"user@name:tag",
			"user:pass@name:tag",
			"https://user:pass@host/name:tag",
			"http://user:pass@host/img:tag",
			"docker://user:pass@host/img:tag",
			"user@host/img:tag",
			"user:s3cret@ghcr.io/acme/algo:local",
		}
		for _, ref := range refs {
			logs := captureLog(t)
			fake := &fakeServices{}
			mux := http.NewServeMux()
			service.RegisterHTTP(mux, fake, &recordingPublisher{})
			rec := httptest.NewRecorder()
			body, err := json.Marshal(map[string]string{"image": ref})
			require.NoError(t, err)
			mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", string(body)))

			require.Equal(t, http.StatusBadRequest, rec.Code, ref)
			require.Equal(t, sentenceBody(t, usercopy.ServiceImageHasCredentials()), rec.Body.String())
			require.NotContains(t, rec.Body.String(), ref)
			require.NotContains(t, rec.Body.String(), "s3cret")
			require.NotContains(t, logs.String(), ref)
			require.NotContains(t, logs.String(), "s3cret")
			require.Empty(t, fake.created)
			require.Empty(t, fake.deleted)
		}
	})

	t.Run("a digest is not treated as credentials", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		digest := "sha256:" + strings.Repeat("ab", 32)
		for _, image := range []string{
			"ghcr.io/lhjnilsson/zipline@" + digest,
			"name@" + digest,
			"host:5000/img@" + digest,
		} {
			fake := &fakeServices{}
			published := &recordingPublisher{}
			mux := http.NewServeMux()
			service.RegisterHTTP(mux, fake, published)
			rec := httptest.NewRecorder()
			body, err := json.Marshal(map[string]string{"image": image})
			require.NoError(t, err)
			mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", string(body)))

			require.Equal(t, http.StatusOK, rec.Code, image)
			require.Equal(t, image, fake.created)
			require.Equal(t, []string{image}, published.images)
			require.NotContains(t, rec.Body.String(), usercopy.ServiceImageHasCredentials())
		}
	})
}

func TestRegisterAgain(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	restarted := &pb.Service{
		Image:    image,
		Statuses: []*pb.Service_Status{{Status: pb.Service_Status_INTERVIEW}},
	}
	body, err := web.Marshal(restarted)
	require.NoError(t, err)

	t.Run("error image is checked again", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{duplicate: true, stored: restarted, previous: "old reason"}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, published)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, string(body), rec.Body.String())
		require.Equal(t, 1, fake.claimed)
		require.Equal(t, []string{image}, published.images)
		require.Empty(t, fake.deleted)
		require.Empty(t, fake.restored)
	})

	t.Run("ready image is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{duplicate: true, claimErr: repository.ErrServiceAlreadyReady}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, published)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceAlreadyReady(image)), rec.Body.String())
		require.Empty(t, published.images)
	})

	t.Run("interview image is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{duplicate: true, claimErr: repository.ErrServiceBeingChecked}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceBeingChecked(image)), rec.Body.String())
	})

	t.Run("a failed queue restores the error", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{duplicate: true, stored: restarted, previous: "old reason"}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{err: errors.New("nats is down")})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceStartNotQueued(image)), rec.Body.String())
		require.Equal(t, image+" old reason", fake.restored)
		require.Empty(t, fake.deleted)
	})

	t.Run("owned error image is checked again", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{duplicate: true, stored: restarted, previous: "old reason"}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, published)
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "owner-1", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, string(body), rec.Body.String())
		require.Equal(t, "owner-1", fake.claimOwner)
		require.Equal(t, []string{image}, published.images)
	})

	t.Run("owned ready image is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{duplicate: true, claimErr: repository.ErrServiceAlreadyReady}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "owner-1", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceAlreadyReady(image)), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "secret-reason")
	})

	t.Run("owned interview image is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{duplicate: true, claimErr: repository.ErrServiceBeingChecked}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "owner-1", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceBeingChecked(image)), rec.Body.String())
	})

	t.Run("a viewer is refused without a stored reason", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{duplicate: true, previous: "secret-reason"}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "viewer-1", Role: auth.RoleViewer}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusForbidden, rec.Code)
		require.JSONEq(t, `{"error":"forbidden"}`, rec.Body.String())
		require.NotContains(t, rec.Body.String(), "secret-reason")
		require.NotContains(t, rec.Body.String(), image)
		require.Equal(t, 0, fake.claimed)
		require.Empty(t, fake.created)
	})

	t.Run("another editor registers their own image", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		own := &pb.Service{Image: image, Statuses: []*pb.Service_Status{{Status: pb.Service_Status_CREATED}}}
		encoded, err := web.Marshal(own)
		require.NoError(t, err)
		fake := &fakeServices{stored: own, previous: "secret-reason"}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, published)
		req := jsonRequest(http.MethodPost, "/api/services", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "editor-2", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, string(encoded), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "secret-reason")
		require.Equal(t, "editor-2", fake.owner)
		require.Equal(t, 0, fake.claimed)
		require.Equal(t, []string{image}, published.images)
	})
}

func TestRefresh(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	restarted := &pb.Service{
		Image:    image,
		Statuses: []*pb.Service_Status{{Status: pb.Service_Status_INTERVIEW}},
	}
	body, err := web.Marshal(restarted)
	require.NoError(t, err)

	t.Run("ready image is checked again", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{refreshStored: restarted}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, published)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, string(body), rec.Body.String())
		require.Equal(t, 1, fake.refreshed)
		require.Equal(t, []string{image}, published.images)
		require.Empty(t, fake.restoredReady)
	})

	t.Run("an error image is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{refreshErr: repository.ErrServiceInError}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceRefreshInError(image)), rec.Body.String())
	})

	t.Run("a check in progress is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{refreshErr: repository.ErrServiceBeingChecked}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceRefreshBusy(image)), rec.Body.String())
	})

	t.Run("a failed queue restores ready", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{refreshStored: restarted}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{err: errors.New("nats is down")})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceRefreshNotQueued(image)), rec.Body.String())
		require.Equal(t, image, fake.restoredReady)
		require.NotContains(t, rec.Body.String(), "nats is down")
	})

	t.Run("the owner checks their image again", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{refreshStored: restarted}
		published := &recordingPublisher{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, published)
		req := jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "owner-1", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, string(body), rec.Body.String())
		require.Equal(t, "owner-1", fake.refreshOwner)
		require.Equal(t, []string{image}, published.images)
		require.Equal(t, []string{"owner-1"}, published.owners)
	})

	t.Run("another editor is not found", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{refreshStored: restarted, previous: "secret-reason"}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "editor-2", Role: auth.RoleEditor}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusNotFound, rec.Code)
		require.JSONEq(t, `{"error":"not found"}`, rec.Body.String())
		require.NotContains(t, rec.Body.String(), "secret-reason")
		require.Equal(t, "editor-2", fake.refreshOwner)
		require.Empty(t, fake.restoredReady)
	})

	t.Run("a viewer is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{previous: "secret-reason"}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "viewer-1", Role: auth.RoleViewer}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusForbidden, rec.Code)
		require.JSONEq(t, `{"error":"forbidden"}`, rec.Body.String())
		require.NotContains(t, rec.Body.String(), "secret-reason")
		require.Equal(t, 0, fake.refreshed)
	})

	t.Run("no account is refused", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.JSONEq(t, `{"error":"unauthorized"}`, rec.Body.String())
		require.Equal(t, 0, fake.refreshed)
	})

	t.Run("no account is refused before the body is read", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{`))

		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.JSONEq(t, `{"error":"unauthorized"}`, rec.Body.String())
		require.Equal(t, 0, fake.refreshed)
	})

	t.Run("a viewer is refused before the image is checked", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		t.Setenv(environment.AuthEnabled, "true")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTPWithAccess(mux, fake, nil, &recordingPublisher{})
		req := jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"not an image"}`)
		req = req.WithContext(auth.WithAccount(req.Context(), auth.Account{ID: "viewer-1", Role: auth.RoleViewer}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		require.Equal(t, http.StatusForbidden, rec.Code)
		require.NotContains(t, rec.Body.String(), usercopy.ServiceRefreshImageInvalid())
		require.Equal(t, 0, fake.refreshed)
	})

	t.Run("an invalid reference is not checked", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"not an image"}`))

		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceRefreshImageInvalid()), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "not an image")
		require.Equal(t, 0, fake.refreshed)
	})

	t.Run("credentials in the reference are not checked", func(t *testing.T) {
		t.Setenv(environment.ServicesStartEnabled, "true")
		fake := &fakeServices{}
		mux := http.NewServeMux()
		service.RegisterHTTP(mux, fake, &recordingPublisher{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"user:secret@ghcr.io/acme/algo:local"}`))

		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, sentenceBody(t, usercopy.ServiceRefreshImageHasCredentials()), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "secret")
		require.Equal(t, 0, fake.refreshed)
	})

}

func TestServiceRefreshRestoresReadyAfterRequestCanceled(t *testing.T) {
	t.Setenv(environment.ServicesStartEnabled, "true")
	const image = "ghcr.io/acme/algo:local"
	fake := &fakeServices{refreshStored: &pb.Service{
		Image:    image,
		Statuses: []*pb.Service_Status{{Status: pb.Service_Status_INTERVIEW}},
	}}
	mux := http.NewServeMux()
	service.RegisterHTTP(mux, fake, &recordingPublisher{err: errors.New("nats is down")})
	req := jsonRequest(http.MethodPost, "/api/services/refresh", `{"image":"ghcr.io/acme/algo:local"}`)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req.WithContext(ctx))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, sentenceBody(t, usercopy.ServiceRefreshNotQueued(image)), rec.Body.String())
	require.Equal(t, image, fake.restoredReady)
	require.NotContains(t, rec.Body.String(), "nats is down")
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = previous })
	return &buf
}

func sentenceBody(t *testing.T, sentence string) string {
	t.Helper()
	encoded, err := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: sentence})
	require.NoError(t, err)
	return string(encoded)
}

func jsonRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}
