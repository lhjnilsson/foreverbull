package command

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
)

func TestListingMarketMatchesItsMIC(t *testing.T) {
	t.Parallel()
	market, err := listingMarket("XNYS")
	if err != nil || market != "US" {
		t.Fatalf("XNYS: %s %v", market, err)
	}
	market, err = listingMarket("XNAS")
	if err != nil || market != "US" {
		t.Fatalf("XNAS: %s %v", market, err)
	}
	market, err = listingMarket("")
	if err != nil || market != "US" {
		t.Fatalf("empty MIC: %s %v", market, err)
	}
	if _, err = listingMarket("XSTO"); err == nil {
		t.Fatal("XSTO was accepted as a US listing")
	}
}

// CreateBacktestFromETF calls refuseHoldingsMarket before pinUniverse.
// pinUniverse is the only caller of ensureListing, and ensureListing is
// the only caller of listingMarket. For the US market both checks use,
// every MIC listingMarket rejects is already off-market.
func TestListingMarketErrorIsCoveredByOffMarketHoldings(t *testing.T) {
	t.Parallel()
	for _, mic := range []string{"", "XNYS", "XNAS", "XSTO", "XLON", "XETR", "XFRA", "XBER", "NOPE"} {
		_, err := listingMarket(mic)
		in := securitymaster.InMarket("US", "USD", mic, "USD")
		if err != nil && in {
			t.Fatalf("%s: listingMarket refused a holding the market check allows", mic)
		}
		if err == nil && !in {
			t.Fatalf("%s: listingMarket allowed a holding OffMarketHoldings refuses", mic)
		}
		if err == nil {
			continue
		}
		off := securitymaster.OffMarket("US", "USD", []securitymaster.Held{{
			Symbol: "SAP", MIC: mic, Currency: "USD",
		}})
		if len(off) != 1 || off[0] != "SAP" {
			t.Fatalf("%s: OffMarket = %v", mic, off)
		}
	}
}
