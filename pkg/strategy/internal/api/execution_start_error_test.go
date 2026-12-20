package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestWriteExecutionStartErrorShowsAPodThatFailed(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExecutionStartError(rec, "spy", "algo:local", &container.PodExitError{
		Name: "run-1", Phase: container.PodPhaseFailed, Reason: "OOMKilled",
	})

	sentence, ok := usercopy.ServiceStoppedBeforeRunning("algo:local", container.PodPhaseFailed, "OOMKilled")
	require.True(t, ok)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), sentence)
	require.NotContains(t, rec.Body.String(), "10 seconds")
	require.NotContains(t, rec.Body.String(), "run-1")
}

func TestWriteExecutionStartErrorHidesAnUnknownPodPhase(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExecutionStartError(rec, "spy", "algo:local", &container.PodExitError{
		Name: "run-1", Phase: "Unknown", Reason: "OOMKilled",
	})

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotContains(t, rec.Body.String(), "run-1")
	require.NotContains(t, rec.Body.String(), "OOMKilled")
	require.Contains(t, rec.Body.String(), "internal")
}
