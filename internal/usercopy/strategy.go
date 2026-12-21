package usercopy

import (
	"fmt"
	"strings"
)

// Plain causes of a failed experiment run, in the order they happen.
const (
	CauseRunFailed          = "the backtest run failed"
	CauseExecutionNotStored = "the run couldn't be recorded"
	CauseFailureNotStored   = "the failure couldn't be saved"
	CauseNotReloaded        = "the saved run couldn't be read back"
	CauseNotSent            = "fbull couldn't be told which step failed"
	// CauseStartNotSent is a run that never started: fbull couldn't be
	// told it was running, so it isn't started.
	CauseStartNotSent = "fbull couldn't be told the run had started"
)

// ExperimentDigestMissing is the refusal when a remote service has no
// pinned digest, so a run would follow the mutable tag. image is the
// service image. strategy is the strategy name, used in the command. An
// empty name leaves the command out.
func ExperimentDigestMissing(image, strategy string) string {
	lead := fmt.Sprintf("The experiment wasn't started because service %q has no pinned image digest, so a run would follow the tag. "+
		"Check the image again on the Services page, wait until it shows READY, ", image)
	name := strings.TrimSpace(strategy)
	if name == "" {
		return lead + "then run the experiment again with the same options."
	}
	return lead + fmt.Sprintf("then run `fbull strategy experiment %s` again with the same options.", name)
}

// BacktestDigestMissing is the refusal when a backtest execution starts a
// remote service that has no pinned digest.
func BacktestDigestMissing(backtest, image string) string {
	return fmt.Sprintf("Couldn't run backtest '%s': the service for image '%s' has no pinned image digest, so a run would follow the tag and no result was saved. "+
		"Check the image again on the Services page, wait until it shows READY, then run the backtest again with the same options.",
		backtest, image)
}

// ExperimentPreDigest is the refusal when a version already has an
// algorithm and no digest. A later check does not add a digest to that
// version. image is the service image. strategy is the strategy name,
// used in the command. An empty name leaves the command out.
func ExperimentPreDigest(image, strategy string) string {
	lead := fmt.Sprintf("The experiment wasn't started because this version of service %q was saved before image digests were recorded. "+
		"Checking the image again can't add a digest to this version. ", image)
	name := strings.TrimSpace(strategy)
	if name == "" {
		return lead + "Add a new version, then run the experiment on that version."
	}
	return lead + fmt.Sprintf("Run `fbull strategy version add %s --image %s`, then run the experiment on the new version.", name, image)
}

// BacktestPreDigest is the refusal when a backtest execution would start
// a version that was saved before image digests were recorded.
func BacktestPreDigest(backtest, image string) string {
	return fmt.Sprintf("Couldn't run backtest '%s': this version of image '%s' was saved before image digests were recorded, so it wasn't started and no result was saved. "+
		"Checking the image again can't add a digest to this version. Add a new version, then run the backtest on that version.",
		backtest, image)
}

// ExperimentAlgorithmMissing is the refusal when the service has no
// interviewed algorithm, so the experiment is not started. image is the
// service image. strategy is the strategy name, used in the command. An
// empty name leaves the command out.
func ExperimentAlgorithmMissing(image, strategy string) string {
	lead := fmt.Sprintf("The experiment wasn't started because service %q has no stored algorithm, so there's nothing to run. "+
		"Register the image again on the Services page, wait until it shows READY, ", image)
	name := strings.TrimSpace(strategy)
	if name == "" {
		return lead + "then run the experiment again with the same options."
	}
	return lead + fmt.Sprintf("then run `fbull strategy experiment %s` again with the same options.", name)
}

// ExperimentCommand is the command that runs an experiment of strategy on
// backtest.
func ExperimentCommand(strategy, backtest string) string {
	return fmt.Sprintf("fbull strategy experiment %s --backtest %s", strategy, backtest)
}

// ExperimentServiceNotStarted is the sentence when the strategy service
// did not start or did not answer, and the cause is not an image pull or
// a pod that exited. strategy, backtest, and image are the stored values.
func ExperimentServiceNotStarted(strategy, backtest, image string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': the service for image '%s' didn't start or didn't answer, so the experiment is marked FAILED and no result was saved. "+
		"Run `fbenv status` to check that the environment is running, then run `%s` again with the same options. If it fails again, please report it at %s with this message.",
		strategy, image, ExperimentCommand(strategy, backtest), IssuesURL)
}

// BacktestServiceNotStarted is the sentence when a backtest execution
// starts a service directly, with no strategy. The execution table has no
// status, so the sentence does not say the run was marked FAILED.
func BacktestServiceNotStarted(backtest, image string) string {
	return fmt.Sprintf("Couldn't run backtest '%s': the service for image '%s' didn't start or didn't answer, so no result was saved. "+
		"Run `fbenv status` to check that the environment is running, then run the backtest again with the same options. If it fails again, please report it at %s with this message.",
		backtest, image, IssuesURL)
}

// ExperimentInterrupted is the sentence when a restart finds an experiment
// that was still running. The strategy pod was stopped.
func ExperimentInterrupted(strategy, backtest string) string {
	return fmt.Sprintf("foreverbull restarted before experiment '%s' finished, so it's marked FAILED and no result was saved. "+
		"Run `%s` again with the same options to run it.",
		strategy, ExperimentCommand(strategy, backtest))
}

// ExperimentInterruptedNotStopped is ExperimentInterrupted when that pod
// could not be stopped.
func ExperimentInterruptedNotStopped(strategy, backtest string) string {
	return fmt.Sprintf("foreverbull restarted before experiment '%s' finished, so it's marked FAILED, no result was saved, and its service may still be running. "+
		"Run `%s` again with the same options to run it. A service left running is a bug in foreverbull. %s",
		strategy, ExperimentCommand(strategy, backtest), ReportIt)
}

// ExperimentRunFailed is the sentence for an experiment that couldn't run.
// One or two causes fit the sentence ("A and B."); three or more go one per
// line under the lead, each ending with a period.
func ExperimentRunFailed(strategy, backtest string, causes []string) string {
	step := RetryStep(ExperimentCommand(strategy, backtest))
	if len(causes) >= 3 {
		return fmt.Sprintf("Couldn't run experiment '%s':\n  %s.\n%s", strategy, strings.Join(causes, ".\n  "), step)
	}
	return fmt.Sprintf("Couldn't run experiment '%s': %s. %s", strategy, strings.Join(causes, " and "), step)
}

// ExperimentSessionDialFailed is the sentence when the experiment cannot
// open the backtest session. The dial error stays in the log.
func ExperimentSessionDialFailed(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': foreverbull couldn't connect to the backtest session, so the run wasn't started. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// ExperimentExecutionRunFailed is the sentence when the backtest run fails
// for a reason that is not already a fixed sentence. The cause can be
// transport text, so it stays in the log.
func ExperimentExecutionRunFailed(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': the backtest run failed, and no result was saved. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// ExperimentExecutionReported keeps a run's own sentence on the experiment.
// sentence is the fixed text the run already produced. A sentence that
// already starts "Couldn't run backtest '...': ", or "Couldn't run backtest: "
// with no name, would say Couldn't run twice, so that lead is dropped and
// the rest stays as written. Any other sentence continues after the colon,
// with its first letter lowercased. A sentence that already starts in
// lowercase, such as "foreverbull...", is left as it is.
func ExperimentExecutionReported(strategy, sentence string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': %s", strategy, experimentReportedDetail(sentence))
}

func experimentReportedDetail(sentence string) string {
	const named = "Couldn't run backtest '"
	if strings.HasPrefix(sentence, named) {
		rest := sentence[len(named):]
		if i := strings.Index(rest, "': "); i >= 0 {
			return rest[i+len("': "):]
		}
	}
	const unnamed = "Couldn't run backtest: "
	if rest, ok := strings.CutPrefix(sentence, unnamed); ok {
		return rest
	}
	return lowerFirstASCII(sentence)
}

func lowerFirstASCII(sentence string) string {
	if sentence == "" || sentence[0] < 'A' || sentence[0] > 'Z' {
		return sentence
	}
	return string(sentence[0]+'a'-'A') + sentence[1:]
}

// ExperimentExecutionNotCreated is the sentence when CreateExecution fails
// and the error is not already a fixed sentence.
func ExperimentExecutionNotCreated(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': the execution couldn't be created, so the run wasn't started. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// ExperimentSessionNotRead is the sentence when the session row cannot be read.
func ExperimentSessionNotRead(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': foreverbull couldn't read the backtest session, so the run wasn't started. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// ExperimentSessionNotCreated is the sentence when the session row cannot be created.
func ExperimentSessionNotCreated(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': foreverbull couldn't create the backtest session, so the run wasn't started. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// ExperimentSessionNotStarted is the sentence when the session server does not start.
func ExperimentSessionNotStarted(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': the backtest session didn't start, so the run wasn't started. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// ExperimentSessionDidNotStart is the sentence when the session row has no
// port, so nothing is listening. Experiments don't load prices. strategy
// is the strategy name. An empty name leaves the experiment command out.
func ExperimentSessionDidNotStart(strategy, backtest string) string {
	name := strings.TrimSpace(strategy)
	bt := strings.TrimSpace(backtest)
	subject := "Couldn't run the experiment"
	if name != "" {
		subject = fmt.Sprintf("Couldn't run experiment '%s'", name)
	}
	lead := fmt.Sprintf("%s: backtest '%s' has no data to run. Experiments don't load data on their own, "+
		"so delete it with `fbull backtest delete %s`, then create it again with `fbull backtest create`",
		subject, bt, bt)
	if name == "" {
		return lead + "."
	}
	return lead + fmt.Sprintf(", then run `%s` again.", ExperimentCommand(name, bt))
}

// ExperimentBacktestMissing is the sentence when an experiment names a
// backtest that isn't stored. Experiments don't load prices, so the step
// is to create it. name is the backtest name.
func ExperimentBacktestMissing(name string) string {
	return fmt.Sprintf("backtest '%s' wasn't found. Experiments don't load data on their own, so create it with `fbull backtest create`.", name)
}

// ExperimentExecutionResultNotStored is the sentence when the run finished
// and its result could not be saved. The store error stays in the log.
func ExperimentExecutionResultNotStored(strategy, backtest string) string {
	return fmt.Sprintf("Couldn't run experiment '%s': the backtest finished, but its result couldn't be saved. %s",
		strategy, RetryStep(ExperimentCommand(strategy, backtest)))
}

// DeploymentListingNotStored is a deployment whose listing decision could
// not be read or saved. The deployment is not started.
func DeploymentListingNotStored(strategy string) string {
	name := strings.TrimSpace(strategy)
	const cause = "foreverbull couldn't save or read where its symbols are listed. The deployment wasn't started. " +
		"Run `fbenv status` to check that the environment is running, then run `fbull strategy deploy"
	if name == "" {
		return "Couldn't start the deployment: " + cause + "` again with the same options."
	}
	return "Couldn't start deployment '" + name + "': " + cause + " " + name + "` again with the same options."
}

// DeploymentStartFailed is the sentence for a deployment whose runner
// couldn't start. notStored is a failure that couldn't be saved either: the
// deployment still reads RUNNING and would resume on the next start, so the
// step stops it before deploying again.
func DeploymentStartFailed(strategy string, notStored bool) string {
	if notStored {
		return fmt.Sprintf("Couldn't start deployment '%s', and the failure couldn't be saved, so the deployment still shows as running. "+
			"Run `fbenv status` to check that the environment is running, "+
			"then run `fbull strategy stop %s`, then `fbull strategy deploy %s`.", strategy, strategy, strategy)
	}
	return fmt.Sprintf("Couldn't start deployment '%s'. %s", strategy, RetryStep("fbull strategy deploy "+strategy))
}

// DryRunRecorded is the broker log line when a dry run read the portfolio of
// the deployment's trading profile. provider is that profile name, the value
// stored as backend, such as alpaca-paper.
func DryRunRecorded(provider string) string {
	return "Dry run: orders were worked out from the portfolio for trading profile '" + provider +
		"' and recorded only, and none were sent."
}

// DryRunEmptyPortfolio is the broker log line when a dry run has no trading
// profile, so the book is empty.
const DryRunEmptyPortfolio = "Dry run: foreverbull didn't read your trading account. Orders were worked out from an empty portfolio and recorded only, and none were sent."

// DryRunPortfolioUnreadable is the sentence stored on a dry-run deployment
// whose trading profile could not be read. strategy is the strategy name.
// provider is the profile name. An empty name is not quoted. The provider's
// own error is not included.
func DryRunPortfolioUnreadable(strategy, provider string) string {
	name := strings.TrimSpace(strategy)
	if name == "" {
		return fmt.Sprintf(
			"A dry-run deployment couldn't read the portfolio for trading profile '%s', so it didn't trade that session and stopped with an error. "+
				"Check that the account for '%s' is reachable and its keys are right, "+
				"then run `fbull strategy deploy` again with the same options.",
			provider, provider,
		)
	}
	return fmt.Sprintf(
		"Dry run for deployment '%s' couldn't read the portfolio for trading profile '%s', so it didn't trade that session and stopped with an error. "+
			"Check that the account for '%s' is reachable and its keys are right, "+
			"then run `fbull strategy deploy %s` again with the same options.",
		name, provider, provider, name,
	)
}

// UnknownTradingProfile is the deploy refusal when the name is not in the
// trading-profile registry.
func UnknownTradingProfile(name string) string {
	return fmt.Sprintf("There's no trading profile named '%s', so the deployment wasn't started. "+
		"Check the name against the trading profiles set up for foreverbull, then deploy again.", name)
}

// NoTradingProfiles is the deploy refusal when the broker has no registry,
// so a named profile cannot be used.
func NoTradingProfiles(name string) string {
	return fmt.Sprintf("This broker has no trading profiles set up, so it can't use '%s' and the deployment wasn't started. "+
		"Deploy without a trading profile to dry-run from an empty portfolio, or set up the profile, then deploy again.", name)
}

// DeployNeedsName is a blank strategy name when deploy also has no version.
// Checked first so DeployNeedsRevision always names a strategy.
func DeployNeedsName() string {
	return "A deployment needs a strategy name, so the deployment wasn't started. " +
		"Run `fbull strategy deploy <name> --rev <n>` with the strategy's name."
}

// DeployNeedsRevision is the InvalidArgument when deploy has no version id
// and no rev. name is the strategy, already known to be non-blank.
func DeployNeedsRevision(name string) string {
	return fmt.Sprintf("There's no version chosen for '%s', so the deployment wasn't started. "+
		"Run `fbull strategy deploy %s` again with the same options plus `--rev <n>`, "+
		"where <n> is the number in the Version column of `fbull strategy status %s`.",
		name, name, name)
}

// ExperimentNeedsName is a blank strategy name when an experiment also has
// no version. Checked first so ExperimentNeedsRevision always names a strategy.
func ExperimentNeedsName() string {
	return "An experiment needs a strategy name, so the experiment wasn't run. " +
		"Run `fbull strategy experiment <name> --rev <n>` with the strategy's name."
}

// ExperimentNeedsRevision is the InvalidArgument when an experiment has no
// version id and no rev. name is the strategy, already known to be non-blank.
func ExperimentNeedsRevision(name string) string {
	return fmt.Sprintf("There's no version chosen for '%s', so the experiment wasn't run. "+
		"Run `fbull strategy experiment %s` again with the same options plus `--rev <n>`, "+
		"where <n> is the Rev shown by `fbull strategy version add`.",
		name, name)
}

// MissedSessionClose is the sentence stored on a deployment that was down
// across one or more session closes when skip-missed is off. strategy is the
// strategy name. dates are the missed session dates, YYYY-MM-DD, oldest
// first. An empty name is not quoted. One date names that close. Two dates
// are joined with "and". Three or more name the first, the last, and the count.
// No dates is an error: the sentence is not rendered.
func MissedSessionClose(strategy string, dates []string) (string, error) {
	missed, err := missedCloses(dates)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(strategy)
	who := "A deployment"
	command := "fbull strategy deploy"
	if name != "" {
		who = "Deployment '" + name + "'"
		command = "fbull strategy deploy " + name
	}
	return who + " " + missed +
		" Run `" + command + "` again with the same options plus --skip-missed to skip missed closes and keep trading.", nil
}

func missedCloses(dates []string) (string, error) {
	switch len(dates) {
	case 0:
		return "", fmt.Errorf("missed close has no session date")
	case 1:
		return "missed the close on " + dates[0] + ", so it didn't trade that session and stopped with an error.", nil
	case 2:
		return "missed the closes on " + dates[0] + " and " + dates[1] +
			", so it didn't trade those sessions and stopped with an error.", nil
	default:
		return fmt.Sprintf(
			"missed the closes on %s to %s (%d sessions), so it didn't trade those sessions and stopped with an error.",
			dates[0], dates[len(dates)-1], len(dates),
		), nil
	}
}

// DeploymentStopFailed is the sentence for a deployment whose runner
// couldn't stop.
func DeploymentStopFailed(strategy string) string {
	return fmt.Sprintf("Couldn't stop deployment '%s'. %s", strategy, RetryStep("fbull strategy stop "+strategy))
}

// StrategyCreateNeedsName is a blank name on CreateStrategy.
func StrategyCreateNeedsName() string {
	return "A strategy needs a name, so nothing was created. " +
		"Run `fbull strategy create <name>` with a name that isn't blank."
}

// StrategyNameHasControl is a name that contains a control character,
// including a NUL byte. The submitted name is not repeated.
func StrategyNameHasControl() string {
	return "The strategy name has a character that isn't allowed, so nothing was created. " +
		"Use letters, numbers, spaces, and ordinary symbols, then run `fbull strategy create <name>`."
}

// StrategyNameTooLong is a name over the character cap. length is the
// trimmed name in characters. limit is that cap. The name is not repeated.
func StrategyNameTooLong(length, limit int) string {
	return fmt.Sprintf("The strategy name is %d characters long, over foreverbull's limit of %d, so nothing was created. "+
		"Shorten it to %d characters or fewer, then run `fbull strategy create <name>`.",
		length, limit, limit)
}

// StrategyAlreadyExists is a duplicate strategy name. The image in the
// suggested command is a placeholder: create does not know an image.
func StrategyAlreadyExists(name string) string {
	return fmt.Sprintf("There's already a strategy named '%s', so nothing was created. "+
		"Choose another name, or add a version to it with `fbull strategy version add %s --image <image>`.",
		name, name)
}

// StrategyCreateForbidden is an account that may view strategies and may
// not create one.
func StrategyCreateForbidden() string {
	return "Your account can view strategies but not create them, so nothing was created. " +
		"Ask a foreverbull admin to give your account the editor role."
}

// VersionChangeForbidden is a view-only account calling CreateVersion.
// The method gate runs before the handler, so the sentence has no name.
func VersionChangeForbidden() string {
	return "Your account can view strategies but not change them, so nothing was added. " +
		"Ask a foreverbull admin to give your account the editor role."
}

// VersionNeedsStrategyName is a blank strategy name on CreateVersion.
func VersionNeedsStrategyName() string {
	return "A version needs a strategy name, so nothing was added. " +
		"Run `fbull strategy version add <name> --image <image>` with the strategy's name."
}

// VersionNeedsImage is a blank service image. name is the strategy.
func VersionNeedsImage(name string) string {
	return fmt.Sprintf("A version needs a service image, so nothing was added to '%s'. "+
		"Run `fbull strategy version add %s --image <image>` with an image from the Services page.",
		name, name)
}

// VersionStrategyNameHasControl is a strategy name on CreateVersion that
// contains a control character. The name is not repeated.
func VersionStrategyNameHasControl() string {
	return "The strategy name has a character that isn't allowed, so nothing was added. " +
		"Use letters, numbers, spaces, and ordinary symbols, then run `fbull strategy version add <name> --image <image>`."
}

// VersionStrategyNameTooLong is a strategy name on CreateVersion over the
// character cap. length is the trimmed name in characters. limit is that cap.
func VersionStrategyNameTooLong(length, limit int) string {
	return fmt.Sprintf("The strategy name is %d characters long, over foreverbull's limit of %d, so nothing was added. "+
		"Shorten it to %d characters or fewer, then run `fbull strategy version add <name> --image <image>`.",
		length, limit, limit)
}

// VersionImageHasControl is a service image that contains a control
// character. name is the strategy. The image is not repeated.
func VersionImageHasControl(name string) string {
	return fmt.Sprintf("The service image has a character that isn't allowed, so nothing was added to '%s'. "+
		"Use the image name from the Services page, then run `fbull strategy version add %s --image <image>`.",
		name, name)
}

// VersionImageTooLong is a service image over the character cap. name is
// the strategy. length is the trimmed image in characters. limit is that cap.
// The image is not repeated.
func VersionImageTooLong(name string, length, limit int) string {
	return fmt.Sprintf("The service image is %d characters long, over foreverbull's limit of %d, so nothing was added to '%s'. "+
		"Use an image of %d characters or fewer from the Services page, then run `fbull strategy version add %s --image <image>`.",
		length, limit, name, limit, name)
}

// VersionStrategyMissing is an unknown or hidden strategy. One sentence
// covers both, including a version row whose strategy id was null.
func VersionStrategyMissing(name string) string {
	return fmt.Sprintf("There's no strategy named '%s', so nothing was added. "+
		"Create it with `fbull strategy create %s`, then add the version.", name, name)
}

// VersionImageMissing is an unknown or hidden service image.
func VersionImageMissing(name, image string) string {
	return fmt.Sprintf("There's no service with image '%s', so nothing was added to '%s'. "+
		"Register the image on the Services page, wait until it shows READY, "+
		"then run `fbull strategy version add %s --image %s` again.",
		image, name, name, image)
}

// VersionStrategyForbidden is a visible strategy the caller cannot change.
func VersionStrategyForbidden(name string) string {
	return fmt.Sprintf("Your account can't add versions to '%s', so nothing was added. "+
		"Ask the strategy's owner to give your account editor access to it.", name)
}

// VersionImageForbidden is a visible service the caller cannot use.
func VersionImageForbidden(name, image string) string {
	return fmt.Sprintf("Your account can't use the service with image '%s', so nothing was added to '%s'. "+
		"Ask the service's owner to give your account viewer access to it.", image, name)
}

// VersionRevConflict is two creates that picked the same revision.
func VersionRevConflict(name, image string) string {
	return fmt.Sprintf("Another version of '%s' was added at the same moment, so this one wasn't saved. "+
		"Run `fbull strategy version add %s --image %s` again to add it as the next rev.",
		name, name, image)
}

// VersionStrategyAmbiguous is more than one visible strategy with this name.
// The sentence leaves <login> for the reader to replace.
func VersionStrategyAmbiguous(name string) string {
	return fmt.Sprintf("Several strategies named '%s' are visible to your account, so nothing was added. "+
		"Run the command again with --strategy-owner <login> to choose one.", name)
}

// VersionImageAmbiguous is more than one visible service with this image.
// The sentence leaves <login> for the reader to replace.
func VersionImageAmbiguous(name, image string) string {
	return fmt.Sprintf("Several services with image '%s' are visible to your account, so nothing was added to '%s'. "+
		"Run the command again with --service-owner <login> to choose one.",
		image, name)
}

// ExecutionBacktestCheckFailed is the sentence when the check that the
// caller may read the backtest of an execution errored. A denied read is an
// answer, not this sentence. It surfaces only on the GetExperiment API,
// which no fbull command calls, so the step is to open the experiment
// again after checking the environment.
func ExecutionBacktestCheckFailed(executionID, backtest string) string {
	return fmt.Sprintf("Couldn't check your access to backtest '%s' for execution %s. "+
		"Run `fbenv status` to check that the environment is running, then open the experiment again.",
		backtest, executionID)
}
