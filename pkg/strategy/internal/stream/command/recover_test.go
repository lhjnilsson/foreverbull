package command_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/stream/command"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRecoverSweepTimeout(t *testing.T) {
	require.Equal(t, 2*time.Minute, command.RecoverSweepTimeout)
}

func (test *ExperimentCommandTest) TestRecoverStopsWhenTheContextIsDone() {
	running := test.seedExperiment("spy")
	ctx := context.Background()
	experiments := repository.Experiment{Conn: test.conn}
	test.Require().NoError(experiments.UpdateStatus(ctx, running.Id, pb.Experiment_RUNNING, nil))

	done, cancel := context.WithCancel(context.Background())
	cancel()
	err := command.RecoverInterruptedExperiments(done, test.conn, new(container.MockEngine))
	test.Require().ErrorIs(err, context.Canceled)

	got, err := experiments.Get(ctx, running.Id)
	test.Require().NoError(err)
	test.Equal(pb.Experiment_RUNNING, got.Status)
}

func (test *ExperimentCommandTest) TestRecoverInterruptedExperiments() {
	running := test.seedExperiment("spy")
	ctx := context.Background()
	_, err := test.conn.Exec(ctx, `INSERT INTO backtest (name, benchmark) VALUES ('eu', 'SPY')`)
	test.Require().NoError(err)
	experiments := repository.Experiment{Conn: test.conn}
	done, err := experiments.Create(ctx, running.GetVersionId(), "eu")
	test.Require().NoError(err)
	test.Require().NoError(experiments.UpdateStatus(ctx, running.Id, pb.Experiment_RUNNING, nil))
	test.Require().NoError(experiments.SetPodName(ctx, running.Id, "run-1"))
	test.Require().NoError(experiments.UpdateStatus(ctx, done.Id, pb.Experiment_COMPLETED, nil))

	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "run-1").Return(nil).Run(func(args mock.Arguments) {
		stopCtx := args.Get(0).(context.Context)
		deadline, ok := stopCtx.Deadline()
		test.True(ok)
		test.WithinDuration(time.Now().Add(30*time.Second), deadline, time.Second)
	})

	test.Require().NoError(command.RecoverInterruptedExperiments(ctx, test.conn, eng))

	got, err := experiments.Get(ctx, running.Id)
	test.Require().NoError(err)
	test.Equal(pb.Experiment_FAILED, got.Status)
	test.Equal(usercopy.ExperimentInterrupted("mean-rev", "spy"), got.GetError())

	finished, err := experiments.Get(ctx, done.Id)
	test.Require().NoError(err)
	test.Equal(pb.Experiment_COMPLETED, finished.Status)
	test.Empty(finished.GetError())

	wrote, err := experiments.FailIfRunning(ctx, done.Id, usercopy.ExperimentInterrupted("mean-rev", "eu"))
	test.Require().NoError(err)
	test.False(wrote)
	finished, err = experiments.Get(ctx, done.Id)
	test.Require().NoError(err)
	test.Equal(pb.Experiment_COMPLETED, finished.Status)
}

func (test *ExperimentCommandTest) TestRecoverInterruptedExperimentsSaysThePodMayStillBeRunning() {
	running := test.seedExperiment("spy")
	experiments := repository.Experiment{Conn: test.conn}
	ctx := context.Background()
	test.Require().NoError(experiments.UpdateStatus(ctx, running.Id, pb.Experiment_RUNNING, nil))
	test.Require().NoError(experiments.SetPodName(ctx, running.Id, "run-1"))

	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "run-1").Return(errors.New("forbidden: serviceaccount timed out"))

	test.Require().NoError(command.RecoverInterruptedExperiments(ctx, test.conn, eng))
	got, err := experiments.Get(ctx, running.Id)
	test.Require().NoError(err)
	test.Equal(usercopy.ExperimentInterruptedNotStopped("mean-rev", "spy"), got.GetError())
	test.NotContains(got.GetError(), "forbidden")
	test.NotContains(got.GetError(), "serviceaccount")
}

func (test *ExperimentCommandTest) TestRecoverCompletesAStoredResult() {
	running := test.seedExperiment("spy")
	executionID := test.insertExecution("spy")
	ctx := context.Background()
	experiments := repository.Experiment{Conn: test.conn}
	test.Require().NoError(experiments.UpdateStatus(ctx, running.Id, pb.Experiment_RUNNING, nil))
	test.Require().NoError(experiments.SetExecutionID(ctx, running.Id, executionID))
	test.Require().NoError(experiments.SetPodName(ctx, running.Id, "run-1"))
	test.storeCommittedResult(executionID)

	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "run-1").Return(errors.New("forbidden: serviceaccount timed out"))

	test.Require().NoError(command.RecoverInterruptedExperiments(ctx, test.conn, eng))
	got, err := experiments.Get(ctx, running.Id)
	test.Require().NoError(err)
	test.Equal(pb.Experiment_COMPLETED, got.Status)
	test.Empty(got.GetError())
	eng.AssertCalled(test.T(), "Remove", mock.Anything, "run-1")
}

func (test *ExperimentCommandTest) TestRecoverFailsAPartialResult() {
	running := test.seedExperiment("spy")
	executionID := test.insertExecution("spy")
	ctx := context.Background()
	experiments := repository.Experiment{Conn: test.conn}
	test.Require().NoError(experiments.UpdateStatus(ctx, running.Id, pb.Experiment_RUNNING, nil))
	test.Require().NoError(experiments.SetExecutionID(ctx, running.Id, executionID))
	_, err := test.conn.Exec(ctx, `
		UPDATE backtest_execution
		SET return_basis='total', foreign_dividends_gross=0
		WHERE id=$1`, executionID)
	test.Require().NoError(err)

	eng := new(container.MockEngine)
	test.Require().NoError(command.RecoverInterruptedExperiments(ctx, test.conn, eng))
	got, err := experiments.Get(ctx, running.Id)
	test.Require().NoError(err)
	test.Equal(pb.Experiment_FAILED, got.Status)
	test.Equal(usercopy.ExperimentInterrupted("mean-rev", "spy"), got.GetError())
	eng.AssertNotCalled(test.T(), "Remove", mock.Anything, mock.Anything)
}

func (test *ExperimentCommandTest) storeCommittedResult(executionID string) {
	test.T().Helper()
	ctx := context.Background()
	_, err := test.conn.Exec(ctx, `
		UPDATE backtest_execution
		SET return_basis='total', foreign_dividends_gross=1
		WHERE id=$1`, executionID)
	test.Require().NoError(err)
	_, err = test.conn.Exec(ctx, `
		INSERT INTO backtest_execution_period (
			backtest_execution, date, pnl, returns, portfolio_value,
			long_value, short_value, starting_exposure, ending_exposure, long_exposure, short_exposure,
			capital_used, gross_leverage, net_leverage,
			starting_value, ending_value, starting_cash, ending_cash,
			max_drawdown, max_leverage, excess_returns, treasury_period_return, algorithm_period_return
		) VALUES (
			$1, '2020-01-02', 0, 0, 1000,
			0, 0, 0, 0, 0, 0,
			0, 0, 0,
			0, 0, 0, 0,
			0, 0, 0, 0, 0
		)`, executionID)
	test.Require().NoError(err)
}
