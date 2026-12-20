package trading_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/trading"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	"github.com/stretchr/testify/require"
)

// pinISIN is the one row in the custom listings file. It is not a sample ISIN.
const pinISIN = "GB0000000099"

func TestPlaceOrderRefusesNonUSDAndMismatchedSymbol(t *testing.T) {
	brokers := []struct {
		name string
		open func(t *testing.T, book *trading.Book) (supplier.Trading, func() int)
	}{
		{
			name: "alpaca",
			open: func(t *testing.T, book *trading.Book) (supplier.Trading, func() int) {
				t.Helper()
				b := &broker{}
				return newAlpacaBook(t, b, book), func() int { return len(b.orderPosts()) }
			},
		},
		{
			name: "ibkr",
			open: func(t *testing.T, book *trading.Book) (supplier.Trading, func() int) {
				t.Helper()
				b := &ibkrBroker{}
				return newIBKRBook(t, b, book, trading.IBKRConfig{}), func() int { return len(b.orderPosts()) }
			},
		},
		{
			name: "saxo",
			open: func(t *testing.T, book *trading.Book) (supplier.Trading, func() int) {
				t.Helper()
				b := &saxoBroker{}
				return newSaxoBook(t, b, book, trading.SaxoConfig{}), func() int { return len(b.orderPosts()) }
			},
		},
		{
			name: "ig",
			open: func(t *testing.T, book *trading.Book) (supplier.Trading, func() int) {
				t.Helper()
				b := &igBroker{}
				return newIGBook(t, b, book, trading.IGConfig{}), func() int { return len(b.orderPosts()) }
			},
		},
	}
	refusals := []struct {
		name        string
		symbol      string
		currency    string
		orderSymbol string
		want        string
		cause       error
		place       bool
	}{
		{
			name:        "non-usd",
			symbol:      "VOD",
			currency:    "GBP",
			orderSymbol: "VOD",
			want:        pinISIN + " is listed in GBP, not USD. Global markets aren't supported yet. No order was sent. Use a USD-listed symbol.",
			cause:       supplier.ErrNotTradable,
		},
		{
			name:        "different symbol",
			symbol:      "AAPL",
			currency:    "USD",
			orderSymbol: "VOD",
			want:        "The order symbol VOD doesn't match the listing symbol AAPL for " + pinISIN + ". No order was sent. Use symbol AAPL for " + pinISIN + ", or check the ISIN.",
			cause:       supplier.ErrNotTradable,
		},
		{
			name:        "empty symbol",
			symbol:      "AAPL",
			currency:    "USD",
			orderSymbol: "",
			want:        "The order for " + pinISIN + " has no symbol, so it can't be checked against the listing. No order was sent. Set the order's symbol to AAPL.",
			cause:       supplier.ErrRejected,
		},
		{
			name:        "blank symbol",
			symbol:      "AAPL",
			currency:    "USD",
			orderSymbol: "   ",
			want:        "The order for " + pinISIN + " has no symbol, so it can't be checked against the listing. No order was sent. Set the order's symbol to AAPL.",
			cause:       supplier.ErrRejected,
		},
		{
			name:        "usd",
			symbol:      "AAPL",
			currency:    "USD",
			orderSymbol: "AAPL",
			place:       true,
		},
		{
			name:        "lowercase usd",
			symbol:      "AAPL",
			currency:    "usd",
			orderSymbol: "AAPL",
			place:       true,
		},
	}

	for _, broker := range brokers {
		for _, refusal := range refusals {
			t.Run(broker.name+"/"+refusal.name, func(t *testing.T) {
				book := pinListing(t, refusal.symbol, refusal.currency)
				client, posts := broker.open(t, book)
				order := marketOrder(10)
				order.Isin = pinISIN
				order.Symbol = refusal.orderSymbol
				placed, err := client.PlaceOrder(context.Background(), order)
				if refusal.place {
					require.NoError(t, err)
					require.NotNil(t, placed)
					require.Equal(t, 1, posts())
					return
				}
				require.EqualError(t, err, refusal.want)
				require.ErrorIs(t, err, refusal.cause)
				require.Nil(t, placed)
				require.Zero(t, posts())
			})
		}
	}
}

func TestPlaceOrderAcceptsShareClassSpellings(t *testing.T) {
	const isin = "US00000000B1"
	cases := []struct {
		name   string
		listed string
		order  string
		alpaca string
		place  bool
	}{
		{name: "BRK.B and BRKB", listed: "BRKB", order: "BRK.B", alpaca: "BRK.B", place: true},
		{name: "BRKB and BRK.B", listed: "BRK.B", order: "BRKB", alpaca: "BRK.B", place: true},
		{name: "aapl and AAPL", listed: "AAPL", order: "aapl", alpaca: "AAPL", place: true},
		{name: "BRKA and BRKB", listed: "BRKB", order: "BRKA", alpaca: "BRK.B", place: false},
	}
	brokers := []string{"alpaca", "ibkr", "saxo", "ig"}
	for _, name := range brokers {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				book := spellListing(t, isin, tc.listed, "USD", tc.alpaca)
				order := marketOrder(10)
				order.Isin = isin
				order.Symbol = tc.order
				placed, body, n, err := placePinned(t, name, book, order)
				if !tc.place {
					require.EqualError(t, err, "The order symbol "+tc.order+" doesn't match the listing symbol "+tc.listed+" for "+isin+". No order was sent. Use symbol "+tc.listed+" for "+isin+", or check the ISIN.")
					require.ErrorIs(t, err, supplier.ErrNotTradable)
					require.Nil(t, placed)
					require.Zero(t, n)
					return
				}
				require.NoError(t, err)
				require.NotNil(t, placed)
				require.Equal(t, 1, n)
				if name == "alpaca" && tc.order != tc.alpaca && tc.order == "BRKB" {
					require.Contains(t, body, `"symbol":"BRK.B"`)
					require.NotContains(t, body, "BRKB")
				}
				if name == "ig" {
					require.Contains(t, body, `"epic":"UA.D.TEST.DAILY.IP"`)
					require.NotContains(t, body, tc.order)
				}
			})
		}
	}
}

// pinListing is one tradable row. The broker ids are set, so a missed check
// would post an order to the fake server.
func pinListing(t *testing.T, symbol, currency string) *trading.Book {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "listings.json")
	body := fmt.Sprintf(`[{
		"isin": %q,
		"symbol": %q,
		"currency": %q,
		"alpaca_symbol": "VOD",
		"saxo_uic": 424242,
		"saxo_asset_type": "Stock",
		"ibkr_conid": 424242,
		"ig_epic": "UA.D.VOD.DAILY.IP",
		"ig_share_size": 1
	}]`, pinISIN, symbol, currency)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	book, err := trading.Load(path)
	require.NoError(t, err)
	return book
}

func spellListing(t *testing.T, isin, symbol, currency, alpaca string) *trading.Book {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "listings.json")
	body := fmt.Sprintf(`[{
		"isin": %q,
		"symbol": %q,
		"currency": %q,
		"alpaca_symbol": %q,
		"saxo_uic": 424242,
		"saxo_asset_type": "Stock",
		"ibkr_conid": 424242,
		"ig_epic": "UA.D.TEST.DAILY.IP",
		"ig_share_size": 1
	}]`, isin, symbol, currency, alpaca)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	book, err := trading.Load(path)
	require.NoError(t, err)
	return book
}

func placePinned(t *testing.T, name string, book *trading.Book, order *pb.Order) (*pb.Order, string, int, error) {
	t.Helper()
	switch name {
	case "alpaca":
		b := &broker{}
		client := newAlpacaBook(t, b, book)
		placed, err := client.PlaceOrder(context.Background(), order)
		posts := b.orderPosts()
		body := ""
		if len(posts) > 0 {
			body = string(posts[0].body)
		}
		return placed, body, len(posts), err
	case "ibkr":
		b := &ibkrBroker{}
		client := newIBKRBook(t, b, book, trading.IBKRConfig{})
		placed, err := client.PlaceOrder(context.Background(), order)
		posts := b.orderPosts()
		body := ""
		if len(posts) > 0 {
			body = string(posts[0].body)
		}
		return placed, body, len(posts), err
	case "saxo":
		b := &saxoBroker{}
		client := newSaxoBook(t, b, book, trading.SaxoConfig{})
		placed, err := client.PlaceOrder(context.Background(), order)
		posts := b.orderPosts()
		body := ""
		if len(posts) > 0 {
			body = string(posts[0].body)
		}
		return placed, body, len(posts), err
	case "ig":
		b := &igBroker{}
		client := newIGBook(t, b, book, trading.IGConfig{})
		placed, err := client.PlaceOrder(context.Background(), order)
		posts := b.orderPosts()
		body := ""
		if len(posts) > 0 {
			body = string(posts[0].body)
		}
		return placed, body, len(posts), err
	default:
		t.Fatalf("broker %s", name)
		return nil, "", 0, nil
	}
}
