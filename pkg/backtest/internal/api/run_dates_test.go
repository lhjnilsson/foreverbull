package api

import (
	"testing"

	fbgrpc "github.com/lhjnilsson/foreverbull/internal/grpc"
	commonPB "github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestResolveRunDatesTagsFixedSentences(t *testing.T) {
	t.Parallel()

	stored := &backtest.Backtest{
		Name: "spy",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &commonPB.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &commonPB.Date{Year: 2024, Month: 6, Day: 28},
		}},
	}
	cases := []struct {
		name  string
		start *commonPB.Date
		end   *commonPB.Date
		code  codes.Code
		text  string
	}{
		{
			name:  "start before the backtest",
			start: &commonPB.Date{Year: 2023, Month: 12, Day: 29},
			end:   &commonPB.Date{Year: 2024, Month: 6, Day: 28},
			code:  codes.InvalidArgument,
			text:  "Start 2023-12-29 is before backtest 'spy' begins. Pick dates between 2024-01-02 and 2024-06-28, or leave out the dates to run the whole backtest.",
		},
		{
			name:  "end after the backtest",
			start: &commonPB.Date{Year: 2024, Month: 1, Day: 2},
			end:   &commonPB.Date{Year: 2024, Month: 6, Day: 29},
			code:  codes.InvalidArgument,
			text:  "End 2024-06-29 is after backtest 'spy' ends. Pick dates between 2024-01-02 and 2024-06-28, or leave out the dates to run the whole backtest.",
		},
		{
			name:  "start after end",
			start: &commonPB.Date{Year: 2024, Month: 6, Day: 28},
			end:   &commonPB.Date{Year: 2024, Month: 1, Day: 2},
			code:  codes.InvalidArgument,
			text:  "Start 2024-06-28 is after end 2024-01-02. Pick a start on or before the end.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := resolveRunDates(stored, tc.start, tc.end)
			message, ok := fbgrpc.UserSentenceMessage(err)
			require.True(t, ok)
			require.Equal(t, tc.code, status.Code(err))
			require.Equal(t, tc.text, message)
		})
	}

	_, _, err := resolveRunDates(&backtest.Backtest{Name: "spy"}, nil, nil)
	message, ok := fbgrpc.UserSentenceMessage(err)
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.Equal(t, "Backtest 'spy' has no data to run. Delete it with `fbull backtest delete spy`, "+
		"then create it again with `fbull backtest create`.", message)
}
