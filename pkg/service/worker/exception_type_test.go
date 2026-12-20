package worker

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/service/service"
	"github.com/stretchr/testify/require"
)

func TestWorkerResponseErrorCapsTheExceptionType(t *testing.T) {
	message := "ValueError('boom')"
	long := strings.Repeat("Ä", 65)
	err := workerResponseError(&servicePb.WorkerResponse{Error: &message, ExceptionType: &long})
	var reported *ReportedError
	require.ErrorAs(t, err, &reported)
	require.Equal(t, strings.Repeat("Ä", 64), reported.ExceptionType)
	require.Equal(t, 64, utf8.RuneCountInString(reported.ExceptionType))
	require.True(t, utf8.ValidString(reported.ExceptionType))
	require.Equal(t, message, reported.Message)
	require.NotContains(t, reported.ExceptionType, strings.Repeat("Ä", 65))

	exact := strings.Repeat("A", 64)
	err = workerResponseError(&servicePb.WorkerResponse{Error: &message, ExceptionType: &exact})
	require.ErrorAs(t, err, &reported)
	require.Equal(t, exact, reported.ExceptionType)

	shorter := "ValueError"
	err = workerResponseError(&servicePb.WorkerResponse{Error: &message, ExceptionType: &shorter})
	require.ErrorAs(t, err, &reported)
	require.Equal(t, shorter, reported.ExceptionType)

	only := strings.Repeat("B", 80)
	err = workerResponseError(&servicePb.WorkerResponse{ExceptionType: &only})
	require.EqualError(t, err, fmt.Sprintf("worker failure has exception type %q and no error", strings.Repeat("B", 64)))
	require.NotErrorAs(t, err, &reported)
}
