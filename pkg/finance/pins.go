package finance

import (
	"context"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
)

// manualPins reads fbull instrument pin rows. A pin wins over OpenFIGI.
type manualPins struct {
	conn postgres.Query
}

func (m manualPins) ManualIdentity(ctx context.Context, ticker string) (openfigi.Identity, bool, error) {
	got, ok, err := securitymaster.LookupManual(ctx, m.conn, ticker)
	if err != nil || !ok {
		return openfigi.Identity{}, false, err
	}
	return pinIdentity(got), true, nil
}

func (m manualPins) ManualForListing(ctx context.Context, isin string) (openfigi.Identity, bool, error) {
	got, ok, err := securitymaster.LookupManualForListing(ctx, m.conn, isin)
	if err != nil || !ok {
		return openfigi.Identity{}, false, err
	}
	return pinIdentity(got), true, nil
}

func pinIdentity(got securitymaster.ManualIdentity) openfigi.Identity {
	return openfigi.Identity{
		ShareClassFIGI: got.ShareClassFIGI,
		CompositeFIGI:  got.CompositeFIGI,
		Ticker:         got.Symbol,
		Name:           got.Name,
	}
}
