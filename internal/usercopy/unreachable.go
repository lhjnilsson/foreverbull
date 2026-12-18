package usercopy

import "fmt"

// ServicesUnreachable is the plain cause when one foreverbull service
// couldn't reach another, or couldn't store what the other needs to find
// it.
const ServicesUnreachable = "foreverbull's services couldn't reach each other"

// BacktestRunUnreachable is the sentence for a backtest run whose session
// couldn't start because the services couldn't reach each other.
// command is the fbull command to run again. An empty command means the
// run was not an fbull command, so the step is to run the backtest again
// with the same options. A blank command is not that case: RetryStep
// panics, because whitespace is not a command.
func BacktestRunUnreachable(backtest, command string) string {
	if command != "" {
		return fmt.Sprintf("Couldn't run backtest '%s': %s. %s", backtest, ServicesUnreachable, RetryStep(command))
	}
	return fmt.Sprintf("Couldn't run backtest '%s': %s. Run `fbenv status` to check that the environment is running, then run the backtest again with the same options.",
		backtest, ServicesUnreachable)
}

// TradingSessionUnreachable is the sentence for a trading session that
// couldn't start because the services couldn't reach each other. A trading
// session has no name, so it is named by its id.
func TradingSessionUnreachable(sessionID string) string {
	return fmt.Sprintf("Couldn't start trading session '%s': %s. %s", sessionID, ServicesUnreachable, RetryStep("fbull trading run"))
}
