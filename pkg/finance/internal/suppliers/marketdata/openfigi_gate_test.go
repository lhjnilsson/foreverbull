package marketdata

import (
	"context"
	"errors"
)

var errOpenFIGIUnused = errors.New("openfigi current ticker is not used")

// acceptEquity lets a Yahoo unit test read a quote without calling OpenFIGI.
type acceptEquity struct{}

func (acceptEquity) Gate(context.Context, string, string, string) error { return nil }

func (acceptEquity) CurrentTicker(context.Context, string) (string, string, error) {
	return "", "", errOpenFIGIUnused
}

func (acceptEquity) WarmTickers(context.Context, []string) error { return nil }

type refuseEquity struct{ err error }

func (r refuseEquity) Gate(context.Context, string, string, string) error { return r.err }

func (refuseEquity) CurrentTicker(context.Context, string) (string, string, error) {
	return "", "", errOpenFIGIUnused
}

func (refuseEquity) WarmTickers(context.Context, []string) error { return nil }
