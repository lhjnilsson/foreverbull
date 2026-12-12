package command

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	"github.com/stretchr/testify/require"
)

func TestPeriodsAllHaveStart(t *testing.T) {
	t.Parallel()
	day := &pb.Date{Year: 2024, Month: 1, Day: 1}
	require.False(t, periodsAllHaveStart(nil))
	require.False(t, periodsAllHaveStart([]*backtest.Backtest_Period{}))
	require.False(t, periodsAllHaveStart([]*backtest.Backtest_Period{{EndDate: day}}))
	require.False(t, periodsAllHaveStart([]*backtest.Backtest_Period{
		{StartDate: day, EndDate: day},
		{EndDate: day},
	}))
	require.True(t, periodsAllHaveStart([]*backtest.Backtest_Period{
		{StartDate: day, EndDate: day},
		{StartDate: &pb.Date{Year: 2024, Month: 4, Day: 1}, EndDate: day},
	}))
}
