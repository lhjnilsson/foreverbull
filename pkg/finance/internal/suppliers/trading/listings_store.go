package trading

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// Store writes the book's broker ids as provider_symbol rows on each
// listing. A row whose ISIN has no single US listing is named, and nothing
// from this call is kept. An existing row for the same provider and start
// is left in place when the symbol matches, and is refused when it does not.
func (b *Book) Store(ctx context.Context, conn postgres.Query) error {
	if b == nil {
		return fmt.Errorf("trading listings: no book")
	}
	begin, ok := conn.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return b.store(ctx, conn)
	}
	return pgx.BeginFunc(ctx, begin, func(tx pgx.Tx) error {
		return b.store(ctx, tx)
	})
}

type brokerSymbol struct {
	provider string
	symbol   string
}

func (b *Book) store(ctx context.Context, conn postgres.Query) error {
	var causes []string
	for _, row := range b.rows {
		listingID, instrumentID, err := listingForISIN(ctx, conn, row.ISIN)
		if err != nil {
			causes = append(causes, fmt.Sprintf("%s: %s", row.ISIN, err.Error()))
			continue
		}
		for _, item := range brokerSymbols(row) {
			if err := writeBrokerSymbol(ctx, conn, instrumentID, listingID, row.ValidFrom, item); err != nil {
				causes = append(causes, fmt.Sprintf("%s %s: %s", row.ISIN, item.provider, err.Error()))
			}
		}
	}
	if len(causes) > 0 {
		return fmt.Errorf("trading listings: %s", strings.Join(causes, "; "))
	}
	return nil
}

func brokerSymbols(row Listing) []brokerSymbol {
	var out []brokerSymbol
	if row.SaxoUIC > 0 {
		out = append(out, brokerSymbol{provider: "saxo", symbol: strconv.FormatInt(row.SaxoUIC, 10)})
	}
	if row.IBKRConID > 0 {
		out = append(out, brokerSymbol{provider: "ibkr", symbol: strconv.FormatInt(row.IBKRConID, 10)})
	}
	if epic := strings.TrimSpace(row.IGEpic); epic != "" {
		out = append(out, brokerSymbol{provider: "ig", symbol: epic})
	}
	if symbol := strings.TrimSpace(row.AlpacaSymbol); symbol != "" {
		out = append(out, brokerSymbol{provider: "alpaca", symbol: symbol})
	}
	return out
}

func listingForISIN(ctx context.Context, conn postgres.Query, isin string) (int64, string, error) {
	rows, err := conn.Query(ctx, `
		SELECT l.id, l.instrument_id
		  FROM listing l
		  JOIN instrument i ON i.id = l.instrument_id
		 WHERE i.isin = $1 AND l.market = 'US' AND l.currency = 'USD'
		 ORDER BY l.id`, isin)
	if err != nil {
		return 0, "", fmt.Errorf("listing: %w", err)
	}
	defer rows.Close()
	var id int64
	var instrumentID string
	count := 0
	for rows.Next() {
		if err := rows.Scan(&id, &instrumentID); err != nil {
			return 0, "", fmt.Errorf("listing: %w", err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("listing: %w", err)
	}
	if count != 1 {
		return 0, "", fmt.Errorf("%d US listings", count)
	}
	return id, instrumentID, nil
}

func writeBrokerSymbol(ctx context.Context, conn postgres.Query, instrumentID string, listingID int64, from time.Time, item brokerSymbol) error {
	start := "2010-01-01"
	if !from.IsZero() {
		start = from.UTC().Format("2006-01-02")
	}
	var existing string
	err := conn.QueryRow(ctx, `
		SELECT symbol FROM provider_symbol
		 WHERE instrument_id = $1 AND provider = $2 AND from_date = $3::date`,
		instrumentID, item.provider, start).Scan(&existing)
	if err == nil {
		if existing != item.symbol {
			return fmt.Errorf("stored %s, file has %s", existing, item.symbol)
		}
		_, err = conn.Exec(ctx, `
			UPDATE provider_symbol SET listing_id = $4
			 WHERE instrument_id = $1 AND provider = $2 AND from_date = $3::date
			   AND listing_id IS NULL`,
			instrumentID, item.provider, start, listingID)
		return err
	}
	if err != pgx.ErrNoRows {
		return err
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO provider_symbol (instrument_id, listing_id, provider, symbol, from_date, evidence)
		VALUES ($1, $2, $3, $4, $5::date, 'broker')`,
		instrumentID, listingID, item.provider, item.symbol, start)
	return err
}
