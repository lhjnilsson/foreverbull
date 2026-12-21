package usercopy_test

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestExperimentDigestMissing(t *testing.T) {
	require.Equal(t,
		"The experiment wasn't started because service \"ghcr.io/acme/algo:v1\" has no pinned image digest, so a run would follow the tag. "+
			"Check the image again on the Services page, wait until it shows READY, "+
			"then run `fbull strategy experiment mean-rev` again with the same options.",
		usercopy.ExperimentDigestMissing("ghcr.io/acme/algo:v1", "mean-rev"))
	require.Equal(t,
		"The experiment wasn't started because service \"ghcr.io/acme/algo:v1\" has no pinned image digest, so a run would follow the tag. "+
			"Check the image again on the Services page, wait until it shows READY, "+
			"then run the experiment again with the same options.",
		usercopy.ExperimentDigestMissing("ghcr.io/acme/algo:v1", ""))
	require.Equal(t,
		"Couldn't run backtest 'spy': the service for image 'ghcr.io/acme/algo:v1' has no pinned image digest, so a run would follow the tag and no result was saved. "+
			"Check the image again on the Services page, wait until it shows READY, then run the backtest again with the same options.",
		usercopy.BacktestDigestMissing("spy", "ghcr.io/acme/algo:v1"))
}

func TestExperimentPreDigest(t *testing.T) {
	require.Equal(t,
		"The experiment wasn't started because this version of service \"ghcr.io/acme/algo:v1\" was saved before image digests were recorded. "+
			"Checking the image again can't add a digest to this version. "+
			"Run `fbull strategy version add mean-rev --image ghcr.io/acme/algo:v1`, then run the experiment on the new version.",
		usercopy.ExperimentPreDigest("ghcr.io/acme/algo:v1", "mean-rev"))
	require.Equal(t,
		"The experiment wasn't started because this version of service \"ghcr.io/acme/algo:v1\" was saved before image digests were recorded. "+
			"Checking the image again can't add a digest to this version. "+
			"Add a new version, then run the experiment on that version.",
		usercopy.ExperimentPreDigest("ghcr.io/acme/algo:v1", "  "))
	require.Equal(t,
		"Couldn't run backtest 'spy': this version of image 'ghcr.io/acme/algo:v1' was saved before image digests were recorded, so it wasn't started and no result was saved. "+
			"Checking the image again can't add a digest to this version. Add a new version, then run the backtest on that version.",
		usercopy.BacktestPreDigest("spy", "ghcr.io/acme/algo:v1"))
}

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

func TestExperimentLauncherSentences(t *testing.T) {
	const step = "Run `fbenv status` to check that the environment is running, then run `fbull strategy experiment mean-rev --backtest spy` again."
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': foreverbull couldn't connect to the backtest session, so the run wasn't started. "+step,
		usercopy.ExperimentSessionDialFailed("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the backtest run failed, and no result was saved. "+step,
		usercopy.ExperimentExecutionRunFailed("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the backtest finished, but its result couldn't be saved. "+step,
		usercopy.ExperimentExecutionResultNotStored("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the backtest run stopped because your algorithm raised ValueError, and no result was saved.",
		usercopy.ExperimentExecutionReported("mean-rev", "The backtest run stopped because your algorithm raised ValueError, and no result was saved."))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the backtest run was canceled before it finished, and no result was saved. Run the same command again to start a new run.",
		usercopy.ExperimentExecutionReported("mean-rev", usercopy.RunCanceled()))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the run stopped because the connection that started it closed before it finished, and no result was saved.",
		usercopy.ExperimentExecutionReported("mean-rev", "The run stopped because the connection that started it closed before it finished, and no result was saved."))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': foreverbull restarted before this run finished, so it's marked aborted and no result was saved.",
		usercopy.ExperimentExecutionReported("mean-rev", "foreverbull restarted before this run finished, so it's marked aborted and no result was saved."))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the execution couldn't be created, so the run wasn't started. "+step,
		usercopy.ExperimentExecutionNotCreated("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': foreverbull couldn't read the backtest session, so the run wasn't started. "+step,
		usercopy.ExperimentSessionNotRead("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': foreverbull couldn't create the backtest session, so the run wasn't started. "+step,
		usercopy.ExperimentSessionNotCreated("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the backtest session didn't start, so the run wasn't started. "+step,
		usercopy.ExperimentSessionNotStarted("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': backtest 'spy' has no data to run. Experiments don't load data on their own, "+
			"so delete it with `fbull backtest delete spy`, then create it again with `fbull backtest create`, "+
			"then run `fbull strategy experiment mean-rev --backtest spy` again.",
		usercopy.ExperimentSessionDidNotStart("mean-rev", "spy"))
	require.Equal(t,
		"Couldn't run the experiment: backtest 'spy' has no data to run. Experiments don't load data on their own, "+
			"so delete it with `fbull backtest delete spy`, then create it again with `fbull backtest create`.",
		usercopy.ExperimentSessionDidNotStart("  ", " spy "))
	require.NotContains(t, usercopy.ExperimentSessionDidNotStart("mean-rev", "spy"), "did not start")
	require.NotContains(t, usercopy.ExperimentSessionDidNotStart("mean-rev", "spy"), "do not")
	require.NotContains(t, usercopy.ExperimentSessionDidNotStart("mean-rev", "spy"), "—")
	for _, sentence := range []string{
		usercopy.ExperimentSessionDialFailed("mean-rev", "spy"),
		usercopy.ExperimentExecutionRunFailed("mean-rev", "spy"),
		usercopy.ExperimentExecutionResultNotStored("mean-rev", "spy"),
		usercopy.ExperimentExecutionNotCreated("mean-rev", "spy"),
		usercopy.ExperimentSessionNotRead("mean-rev", "spy"),
		usercopy.ExperimentSessionNotCreated("mean-rev", "spy"),
		usercopy.ExperimentSessionNotStarted("mean-rev", "spy"),
		usercopy.ExperimentSessionDidNotStart("mean-rev", "spy"),
	} {
		require.NotContains(t, sentence, "rpc error")
		require.NotContains(t, sentence, "postgres://")
		require.NotContains(t, sentence, "Foreverbull")
		require.NotContains(t, sentence, "Kubernetes")
	}
}

func TestExperimentExecutionReportedDropsTheBacktestLead(t *testing.T) {
	market := usercopy.GlobalMarketsRun("spy", []usercopy.MarketSymbol{{
		Symbol: "AAPL", Place: "London", Currency: "GBP",
	}}, nil)
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': AAPL is listed outside the US (London, GBP). Global markets aren't supported yet. Nothing was run. Delete it with `fbull backtest delete spy`, remove AAPL from the backtest file, then create it again with `fbull backtest create`.",
		usercopy.ExperimentExecutionReported("mean-rev", market))
	require.NotContains(t, usercopy.ExperimentExecutionReported("mean-rev", market), "couldn't run backtest")

	denied := "Couldn't run backtest: the data service can't read market data. This is a bug in the Foreverbull install, not in your strategy."
	require.Equal(t,
		"Couldn't run experiment 'mean-rev': the data service can't read market data. This is a bug in the Foreverbull install, not in your strategy.",
		usercopy.ExperimentExecutionReported("mean-rev", denied))
}

func TestExperimentBacktestMissing(t *testing.T) {
	require.Equal(t,
		"backtest 'spy' wasn't found. Experiments don't load data on their own, so create it with `fbull backtest create`.",
		usercopy.ExperimentBacktestMissing("spy"))
	require.NotContains(t, usercopy.ExperimentBacktestMissing("spy"), "do not")
	require.NotContains(t, usercopy.ExperimentBacktestMissing("spy"), "—")
	require.NotContains(t, usercopy.ExperimentBacktestMissing("spy"), "auto-ingest")
	require.NotContains(t, usercopy.ExperimentBacktestMissing("spy"), "session did not start")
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

func TestStrategyTextRefusals(t *testing.T) {
	nameControl := usercopy.StrategyNameHasControl()
	nameLong := usercopy.StrategyNameTooLong(257, 256)
	versionNameControl := usercopy.VersionStrategyNameHasControl()
	versionNameLong := usercopy.VersionStrategyNameTooLong(257, 256)
	imageControl := usercopy.VersionImageHasControl("mean-rev")
	imageLong := usercopy.VersionImageTooLong("mean-rev", 457, 456)
	require.Equal(t,
		"The strategy name has a character that isn't allowed, so nothing was created. "+
			"Use letters, numbers, spaces, and ordinary symbols, then run `fbull strategy create <name>`.",
		nameControl)
	require.Equal(t,
		"The strategy name is 257 characters long, over foreverbull's limit of 256, so nothing was created. "+
			"Shorten it to 256 characters or fewer, then run `fbull strategy create <name>`.",
		nameLong)
	require.Equal(t,
		"The strategy name has a character that isn't allowed, so nothing was added. "+
			"Use letters, numbers, spaces, and ordinary symbols, then run `fbull strategy version add <name> --image <image>`.",
		versionNameControl)
	require.Equal(t,
		"The strategy name is 257 characters long, over foreverbull's limit of 256, so nothing was added. "+
			"Shorten it to 256 characters or fewer, then run `fbull strategy version add <name> --image <image>`.",
		versionNameLong)
	require.Equal(t,
		"The service image has a character that isn't allowed, so nothing was added to 'mean-rev'. "+
			"Use the image name from the Services page, then run `fbull strategy version add mean-rev --image <image>`.",
		imageControl)
	require.Equal(t,
		"The service image is 457 characters long, over foreverbull's limit of 456, so nothing was added to 'mean-rev'. "+
			"Use an image of 456 characters or fewer from the Services page, then run `fbull strategy version add mean-rev --image <image>`.",
		imageLong)
	for _, sentence := range []string{nameControl, nameLong, versionNameControl, versionNameLong, imageControl, imageLong} {
		require.NotContains(t, sentence, "try again")
		require.NotContains(t, sentence, "do not")
		require.NotContains(t, sentence, "—")
		require.NotContains(t, sentence, "control character")
		require.NotContains(t, sentence, "NUL")
		require.NotContains(t, sentence, "InvalidArgument")
	}
}

func TestVersionAmbiguousSentences(t *testing.T) {
	require.Equal(t,
		"Several strategies named 'mean-rev' are visible to your account, so nothing was added. "+
			"Run the command again with --strategy-owner <login> to choose one.",
		usercopy.VersionStrategyAmbiguous("mean-rev"))
	require.Equal(t,
		"Several services with image 'algo:local' are visible to your account, so nothing was added to 'mean-rev'. "+
			"Run the command again with --service-owner <login> to choose one.",
		usercopy.VersionImageAmbiguous("mean-rev", "algo:local"))
}

func TestExecutionBacktestCheckFailed(t *testing.T) {
	require.Equal(t, "Couldn't check your access to backtest 'spy' for execution e-1. "+
		"Run `fbenv status` to check that the environment is running, then open the experiment again.",
		usercopy.ExecutionBacktestCheckFailed("e-1", "spy"))
	require.NotContains(t, usercopy.ExecutionBacktestCheckFailed("e-1", "spy"), "try again")
}
