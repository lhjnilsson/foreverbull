package openfigi

import (
	"io"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// componentLog is the logger a client, a resolver, or a screen writes to.
// It is a copy taken at construction, so a test can replace it without
// writing the process-wide logger.
type componentLog struct {
	logger zerolog.Logger
}

func processLog() componentLog {
	return componentLog{logger: log.Logger}
}

func logTo(w io.Writer) componentLog {
	return componentLog{logger: zerolog.New(w)}
}

func (c componentLog) info() *zerolog.Event {
	return c.logger.Info()
}

func (c componentLog) error() *zerolog.Event {
	return c.logger.Error()
}
