// Package usercopy holds the sentences foreverbull shows a user when
// something fails, so a wording change is a swap in one place. A sentence
// here never carries a Go error chain: the cause goes to the log, and the
// user gets a plain cause and the next step.
package usercopy

import (
	"fmt"
	"strings"
)

// IssuesURL is where a sentence asks for a report.
const IssuesURL = "https://github.com/lhjnilsson/foreverbull/issues"

// ServiceImageGuide is the page that shows how to build a strategy service image.
const ServiceImageGuide = "https://github.com/lhjnilsson/foreverbull/blob/main/docs/strategy-service-image.md"

// ReportIt ends a sentence for a fault only a fix can clear.
const ReportIt = "Please report it at " + IssuesURL + " with this message."

// RetryStep is the step after a fault the environment may have caused:
// check it, then run command again. command is that command. An empty or
// blank command panics: a step that does not name a command is a
// programmer error, and "try again" is not a step.
func RetryStep(command string) string {
	if strings.TrimSpace(command) == "" {
		panic("RetryStep called with no command")
	}
	return fmt.Sprintf("Run `fbenv status` to check that the environment is running, then run `%s` again.", command)
}
