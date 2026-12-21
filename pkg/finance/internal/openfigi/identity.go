package openfigi

import (
	"errors"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
)

// ResolverName is the resolver column for an OpenFIGI /v3/mapping call.
const ResolverName = "openfigi:v3/mapping"

// Identity is one accepted US listing: exactly one share-class FIGI and
// exactly one US composite.
type Identity struct {
	ShareClassFIGI string
	CompositeFIGI  string
	Ticker         string
	Name           string
	SecurityType   string
	SecurityType2  string
}

// figiTicker is the id OpenFIGI is asked for. A separated share class uses
// a slash (BRK/B). BRK-B and BRK/B are that same class, not two lookups.
func figiTicker(symbol string) string {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	company, class, ok := mapping.ParseShareClass(symbol)
	if !ok {
		return symbol
	}
	return company + "/" + class
}

// RequestKey is the canonical observation key, such as TICKER|AAPL|US
// or ID_ISIN|US30303M1027|US|unlisted.
func RequestKey(job Job) string {
	value := strings.ToUpper(strings.TrimSpace(job.IDValue))
	if job.IDType == "TICKER" {
		value = figiTicker(value)
	}
	key := job.IDType + "|" + value + "|" + job.ExchCode
	if job.IncludeUnlisted {
		key += "|unlisted"
	}
	return key
}

// uniqueUS accepts the rows only when they name one share-class FIGI and
// one US composite. Anything else is ambiguous or no match.
func uniqueUS(rows []Row) (Identity, error) {
	if len(rows) == 0 {
		return Identity{}, ErrNoMatch
	}
	classes := map[string]struct{}{}
	composites := map[string]Row{}
	for _, row := range rows {
		if row.ShareClassFIGI == "" || row.ExchCode != "US" || row.CompositeFIGI == "" {
			return Identity{}, ErrAmbiguous
		}
		classes[row.ShareClassFIGI] = struct{}{}
		composites[row.CompositeFIGI] = row
	}
	if len(classes) != 1 || len(composites) != 1 {
		return Identity{}, ErrAmbiguous
	}
	var share string
	for value := range classes {
		share = value
	}
	var row Row
	for _, candidate := range composites {
		row = candidate
	}
	for _, candidate := range rows {
		if candidate.FIGI == candidate.CompositeFIGI {
			row = candidate
			break
		}
	}
	if row.Ticker == "" || row.Name == "" {
		return Identity{}, ErrAmbiguous
	}
	return Identity{
		ShareClassFIGI: share,
		CompositeFIGI:  row.CompositeFIGI,
		Ticker:         row.Ticker,
		Name:           row.Name,
		SecurityType:   row.SecurityType,
		SecurityType2:  row.SecurityType2,
	}, nil
}

func classify(result Result) (string, Identity, error) {
	if result.Error != "" {
		return "error", Identity{}, fmt.Errorf("api.openfigi.com: %s", clipUpstream(result.Error))
	}
	if strings.Contains(result.Warning, "No identifier found") {
		return "no_match", Identity{}, ErrNoMatch
	}
	if result.Warning != "" {
		return "error", Identity{}, fmt.Errorf("api.openfigi.com: %s", clipUpstream(result.Warning))
	}
	id, err := uniqueUS(result.Data)
	if errors.Is(err, ErrNoMatch) {
		return "no_match", Identity{}, err
	}
	if err != nil {
		return "ambiguous", Identity{}, err
	}
	return "ok", id, nil
}
