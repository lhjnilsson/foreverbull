package finance

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/stream/dependency"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/trading"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"go.uber.org/fx"
	"golang.org/x/time/rate"
	"google.golang.org/grpc"
)

const StreamName = "finance"

type Subscriber stream.Subscriber

var Module = fx.Options( //nolint: gochecknoglobals
	fx.Provide(
		func(conn *pgxpool.Pool) (supplier.Marketdata, error) {
			// Search, GetAsset, and GetIndex stay on Yahoo. Bar download picks the backtest provider.
			// Equities are accepted only after OpenFIGI resolves one US share class.
			marketData, err := marketdata.NewYahooClient()
			if err != nil {
				return nil, fmt.Errorf("failed to create Yahoo client: %w", err)
			}
			key := environment.GetOpenFIGIAPIKey()
			interval := time.Minute / 25
			if key != "" {
				interval = 6 * time.Second / 25
			}
			client, err := openfigi.NewClient(openfigi.ClientOptions{
				APIKey: key,
				Pace:   rate.NewLimiter(rate.Every(interval), 1),
			})
			if err != nil {
				return nil, fmt.Errorf("failed to create OpenFIGI client: %w", err)
			}
			resolver := openfigi.NewResolver(client, openfigi.PG{Conn: conn})
			yahoo, ok := marketData.(*marketdata.YahooClient)
			if !ok {
				return nil, fmt.Errorf("yahoo client is %T", marketData)
			}
			yahoo.UseOpenFIGI(resolver)
			SetIdentityScreen(openfigi.NewScreen(resolver, yahooQuotes{client: yahoo}))
			return marketData, nil
		},
		func(conn *pgxpool.Pool) (supplier.Registry, error) {
			reg, err := trading.NewRegistry(
				environment.GetTradingProfilesFile(),
				environment.GetTradingEnabled(),
				trading.RegistryOptions{
					Directory:    newSymbolDirectory(conn),
					ListingsFile: environment.GetTradingListingsFile(),
				},
			)
			if err != nil {
				return nil, fmt.Errorf("failed to load trading profiles: %w", err)
			}
			return reg, nil
		},
		func(conn *pgxpool.Pool, marketData supplier.Marketdata, eventStream stream.Stream) (Subscriber, error) {
			dc := stream.NewDependencyContainer()
			dc.AddSingleton(stream.DBDep, conn)
			dc.AddSingleton(dependency.MarketDataDep, marketData)
			// No process-wide trading client. Deployments resolve a profile name.
			var tradingClient supplier.Trading
			dc.AddSingleton(dependency.TradingDep, tradingClient)
			sub, err := eventStream.NewSubscriber(StreamName, dc)
			if err != nil {
				return nil, fmt.Errorf("failed to create subscriber: %w", err)
			}
			return sub, nil
		},
	),
	fx.Invoke(
		func(s *grpc.Server, pgx *pgxpool.Pool, eventStream stream.Stream, md supplier.Marketdata) error {
			marketdataServer := api.NewMarketdataServer(pgx, md)
			servicePb.RegisterMarketdataServer(s, marketdataServer)
			tradingServer := api.NewTradingServer(pgx, eventStream, nil)
			servicePb.RegisterTradingServicerServer(s, tradingServer)
			return nil
		},
		func(conn *pgxpool.Pool) error {
			return repository.CreateTables(context.Background(), conn)
		},
		func(lc fx.Lifecycle, sub Subscriber) error {
			lc.Append(fx.Hook{
				OnStart: func(_ context.Context) error {
					err := sub.Subscribe("marketdata", "ingest", command.Ingest)
					if err != nil {
						return fmt.Errorf("failed to subscribe to ingest command: %w", err)
					}
					err = sub.Subscribe("trading", "run", command.SessionRun)
					if err != nil {
						return fmt.Errorf("failed to subscribe to run command: %w", err)
					}
					return nil
				},
				OnStop: func(_ context.Context) error {
					return sub.Unsubscribe()
				},
			})
			return nil
		},
	),
)

// symbolDirectory reads instrument and asset_symbol. Ticker is not identity.
// Zero or several ISINs are returned to the wrapper; they are not dropped.
type symbolDirectory struct {
	conn *pgxpool.Pool
}

func newSymbolDirectory(conn *pgxpool.Pool) trading.Directory {
	return symbolDirectory{conn: conn}
}

func (d symbolDirectory) Resolve(ctx context.Context, symbol string, at time.Time) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	symbol = strings.TrimSpace(symbol)
	if symbol == "" || d.conn == nil {
		return nil, nil
	}

	year, month, day := at.Date()
	at = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	rows, err := d.conn.Query(ctx, `
		SELECT DISTINCT i.isin
		  FROM asset_symbol s
		  JOIN instrument i ON i.isin = s.isin
		 WHERE s.symbol = $1
		   AND s.from_date <= $2::date
		   AND (s.to_date IS NULL OR $2::date < s.to_date)
		 ORDER BY i.isin`,
		symbol, at.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("resolve symbol: %w", err)
	}
	defer rows.Close()

	var out []string
	seen := make(map[string]struct{})
	for rows.Next() {
		var isin string
		if err := rows.Scan(&isin); err != nil {
			return nil, fmt.Errorf("resolve symbol: %w", err)
		}
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if isin == "" {
			continue
		}
		if _, ok := seen[isin]; ok {
			continue
		}
		seen[isin] = struct{}{}
		out = append(out, isin)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve symbol: %w", err)
	}
	return out, nil
}
