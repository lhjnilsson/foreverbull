package usercopy_test

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestExperimentAlgorithmMissing(t *testing.T) {
	require.Equal(t,
		"The experiment wasn't started because service \"algo:local\" has no stored algorithm, so there's nothing to run. "+
			"Register the image again on the Services page, wait until it shows READY, "+
			"then run `fbull strategy experiment mean-rev` again with the same options.",
		usercopy.ExperimentAlgorithmMissing("algo:local", "mean-rev"))
	require.Equal(t,
		"The experiment wasn't started because service \"algo:local\" has no stored algorithm, so there's nothing to run. "+
			"Register the image again on the Services page, wait until it shows READY, "+
			"then run the experiment again with the same options.",
		usercopy.ExperimentAlgorithmMissing("algo:local", "  "))
}

func TestExperimentServiceNotStarted(t *testing.T) {
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the service for image 'algo:local' didn't start or didn't answer, so the experiment is marked FAILED and no result was saved. "+
			"Run `fbenv status` to check that the environment is running, then run `fbull strategy experiment mean-rev --backtest spy` again with the same options. "+
			"If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ExperimentServiceNotStarted("mean-rev", "spy", "algo:local"))
}

func TestBacktestServiceNotStarted(t *testing.T) {
	require.Equal(t,
		"Couldn't run backtest 'spy': the service for image 'algo:local' didn't start or didn't answer, so no result was saved. "+
			"Run `fbenv status` to check that the environment is running, then run the backtest again with the same options. "+
			"If it fails again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.BacktestServiceNotStarted("spy", "algo:local"))
}

func TestExperimentInterrupted(t *testing.T) {
	require.Equal(t,
		"foreverbull restarted before experiment 'mean-rev' finished, so it's marked FAILED and no result was saved. "+
			"Run `fbull strategy experiment mean-rev --backtest spy` again with the same options to run it.",
		usercopy.ExperimentInterrupted("mean-rev", "spy"))
}

func TestExperimentInterruptedNotStopped(t *testing.T) {
	require.Equal(t,
		"foreverbull restarted before experiment 'mean-rev' finished, so it's marked FAILED, no result was saved, and its service may still be running. "+
			"Run `fbull strategy experiment mean-rev --backtest spy` again with the same options to run it. "+
			"A service left running is a bug in foreverbull. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.ExperimentInterruptedNotStopped("mean-rev", "spy"))
}

func TestExperimentRunFailed(t *testing.T) {
	step := "Run `fbenv status` to check that the environment is running, " +
		"then run `fbull strategy experiment mean-rev --backtest spy` again."
	require.Equal(t, "Couldn't run experiment 'mean-rev': the backtest run failed. "+step,
		usercopy.ExperimentRunFailed("mean-rev", "spy", []string{usercopy.CauseRunFailed}))
	require.Equal(t, "Couldn't run experiment 'mean-rev': the backtest run failed and the failure couldn't be saved. "+step,
		usercopy.ExperimentRunFailed("mean-rev", "spy", []string{usercopy.CauseRunFailed, usercopy.CauseFailureNotStored}))
	require.Equal(t, "Couldn't run experiment 'mean-rev':\n"+
		"  the backtest run failed.\n"+
		"  the failure couldn't be saved.\n"+
		"  fbull couldn't be told which step failed.\n"+step,
		usercopy.ExperimentRunFailed("mean-rev", "spy",
			[]string{usercopy.CauseRunFailed, usercopy.CauseFailureNotStored, usercopy.CauseNotSent}))
}

func TestDryRunRecorded(t *testing.T) {
	require.Equal(t,
		"Dry run: orders were worked out from the portfolio for trading profile 'alpaca-paper' and recorded only, and none were sent.",
		usercopy.DryRunRecorded("alpaca-paper"))
}

func TestDryRunEmptyPortfolio(t *testing.T) {
	require.Equal(t,
		"Dry run: foreverbull didn't read your trading account. Orders were worked out from an empty portfolio and recorded only, and none were sent.",
		usercopy.DryRunEmptyPortfolio)
}

func TestDryRunPortfolioUnreadable(t *testing.T) {
	require.Equal(t,
		"Dry run for deployment 'mean-rev' couldn't read the portfolio for trading profile 'alpaca-paper', so it didn't trade that session and stopped with an error. "+
			"Check that the account for 'alpaca-paper' is reachable and its keys are right, "+
			"then run `fbull strategy deploy mean-rev` again with the same options.",
		usercopy.DryRunPortfolioUnreadable("mean-rev", "alpaca-paper"))
	require.Equal(t,
		"A dry-run deployment couldn't read the portfolio for trading profile 'alpaca-paper', so it didn't trade that session and stopped with an error. "+
			"Check that the account for 'alpaca-paper' is reachable and its keys are right, "+
			"then run `fbull strategy deploy` again with the same options.",
		usercopy.DryRunPortfolioUnreadable("  ", "alpaca-paper"))
}

func TestMissedSessionClose(t *testing.T) {
	require.Equal(t,
		"Deployment 'mean-rev' missed the close on 2024-03-04, so it didn't trade that session and stopped with an error. "+
			"Run `fbull strategy deploy mean-rev` again with the same options plus --skip-missed to skip missed closes and keep trading.",
		mustMissed(t, "mean-rev", []string{"2024-03-04"}))
	require.Equal(t,
		"A deployment missed the close on 2024-03-04, so it didn't trade that session and stopped with an error. "+
			"Run `fbull strategy deploy` again with the same options plus --skip-missed to skip missed closes and keep trading.",
		mustMissed(t, "  ", []string{"2024-03-04"}))
	require.Equal(t,
		"Deployment 'mean-rev' missed the closes on 2024-03-04 and 2024-03-05, so it didn't trade those sessions and stopped with an error. "+
			"Run `fbull strategy deploy mean-rev` again with the same options plus --skip-missed to skip missed closes and keep trading.",
		mustMissed(t, "mean-rev", []string{"2024-03-04", "2024-03-05"}))
	require.Equal(t,
		"A deployment missed the closes on 2024-03-04 and 2024-03-05, so it didn't trade those sessions and stopped with an error. "+
			"Run `fbull strategy deploy` again with the same options plus --skip-missed to skip missed closes and keep trading.",
		mustMissed(t, "", []string{"2024-03-04", "2024-03-05"}))
	require.Equal(t,
		"Deployment 'mean-rev' missed the closes on 2024-03-04 to 2024-03-08 (5 sessions), so it didn't trade those sessions and stopped with an error. "+
			"Run `fbull strategy deploy mean-rev` again with the same options plus --skip-missed to skip missed closes and keep trading.",
		mustMissed(t, "mean-rev", []string{
			"2024-03-04", "2024-03-05", "2024-03-06", "2024-03-07", "2024-03-08",
		}))
	require.Equal(t,
		"A deployment missed the closes on 2024-03-04 to 2024-03-08 (5 sessions), so it didn't trade those sessions and stopped with an error. "+
			"Run `fbull strategy deploy` again with the same options plus --skip-missed to skip missed closes and keep trading.",
		mustMissed(t, " ", []string{
			"2024-03-04", "2024-03-05", "2024-03-06", "2024-03-07", "2024-03-08",
		}))
}

func TestMissedSessionCloseRejectsNoDates(t *testing.T) {
	sentence, err := usercopy.MissedSessionClose("mean-rev", nil)
	require.EqualError(t, err, "missed close has no session date")
	require.Empty(t, sentence)
	sentence, err = usercopy.MissedSessionClose("mean-rev", []string{})
	require.EqualError(t, err, "missed close has no session date")
	require.Empty(t, sentence)
}

func mustMissed(t *testing.T, strategy string, dates []string) string {
	t.Helper()
	sentence, err := usercopy.MissedSessionClose(strategy, dates)
	require.NoError(t, err)
	return sentence
}

func TestRevisionRequired(t *testing.T) {
	require.Equal(t,
		"A deployment needs a strategy name, so the deployment wasn't started. "+
			"Run `fbull strategy deploy <name> --rev <n>` with the strategy's name.",
		usercopy.DeployNeedsName())
	require.Equal(t,
		"There's no version chosen for 'mean-rev', so the deployment wasn't started. "+
			"Run `fbull strategy deploy mean-rev` again with the same options plus `--rev <n>`, "+
			"where <n> is the number in the Version column of `fbull strategy status mean-rev`.",
		usercopy.DeployNeedsRevision("mean-rev"))
	require.Equal(t,
		"An experiment needs a strategy name, so the experiment wasn't run. "+
			"Run `fbull strategy experiment <name> --rev <n>` with the strategy's name.",
		usercopy.ExperimentNeedsName())
	require.Equal(t,
		"There's no version chosen for 'mean-rev', so the experiment wasn't run. "+
			"Run `fbull strategy experiment mean-rev` again with the same options plus `--rev <n>`, "+
			"where <n> is the Rev shown by `fbull strategy version add`.",
		usercopy.ExperimentNeedsRevision("mean-rev"))
}

func TestDeploymentSentences(t *testing.T) {
	require.Equal(t, "Couldn't start deployment 'mean-rev'. Run `fbenv status` to check that the environment is running, "+
		"then run `fbull strategy deploy mean-rev` again.", usercopy.DeploymentStartFailed("mean-rev", false))
	require.Equal(t, "Couldn't start deployment 'mean-rev', and the failure couldn't be saved, so the deployment still shows as running. "+
		"Run `fbenv status` to check that the environment is running, "+
		"then run `fbull strategy stop mean-rev`, then `fbull strategy deploy mean-rev`.",
		usercopy.DeploymentStartFailed("mean-rev", true))
	require.Equal(t, "Couldn't stop deployment 'mean-rev'. Run `fbenv status` to check that the environment is running, "+
		"then run `fbull strategy stop mean-rev` again.", usercopy.DeploymentStopFailed("mean-rev"))
}

func TestExecutionBacktestCheckFailed(t *testing.T) {
	require.Equal(t, "Couldn't check your access to backtest 'spy' for execution e-1. "+
		"Run `fbenv status` to check that the environment is running, then try again.",
		usercopy.ExecutionBacktestCheckFailed("e-1", "spy"))
}
