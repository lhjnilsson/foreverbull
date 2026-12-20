package service

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/dependency"
	"go.uber.org/fx"
)

const StreamName = "service"

type Subscriber stream.Subscriber

var Module = fx.Options( //nolint: gochecknoglobals
	fx.Provide(
		func(eventStream stream.Stream, conn *pgxpool.Pool, pods container.Engine) (Subscriber, error) {
			dc := stream.NewDependencyContainer()
			dc.AddSingleton(stream.DBDep, conn)
			dc.AddSingleton(dependency.ContainerDep, pods)
			sub, err := eventStream.NewSubscriber(StreamName, dc)
			if err != nil {
				return nil, fmt.Errorf("failed to create subscriber: %w", err)
			}
			return sub, nil
		},
	),
	fx.Invoke(
		func(conn *pgxpool.Pool) error {
			return repository.CreateTables(context.Background(), conn)
		},
		registerServiceHTTP,
		func(lc fx.Lifecycle, sub Subscriber, conn *pgxpool.Pool, pods container.Engine) error {
			return startServiceCommands(lc, sub, conn, pods)
		},
	),
)

// startServiceCommands recovers checks a dead broker left behind, then
// subscribes. The recover runs in OnStart before any service consumer,
// and the pod client is already constructed.
func startServiceCommands(lc fx.Lifecycle, sub Subscriber, db postgres.Query, pods container.Engine) error {
	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			if err := command.RecoverInterruptedChecks(ctx, db, pods); err != nil {
				return fmt.Errorf("recover interrupted service checks: %w", err)
			}
			// Pods owned by the previous broker are already gone. Close the
			// rows that still say they are running. Do not start them again.
			if err := command.ReconcileStaleInstances(ctx, db, pods); err != nil {
				return fmt.Errorf("reconcile stale service instances: %w", err)
			}
			err := sub.Subscribe("service", "start", command.ServiceStart)
			if err != nil {
				return fmt.Errorf("error subscribing to service.start: %w", err)
			}
			err = sub.Subscribe("instance", "interview", command.InstanceInterview)
			if err != nil {
				return fmt.Errorf("error subscribing to instance.interview: %w", err)
			}
			err = sub.Subscribe("instance", "sanity_check", command.InstanceSanityCheck)
			if err != nil {
				return fmt.Errorf("error subscribing to instance.sanity_check: %w", err)
			}
			err = sub.Subscribe("instance", "stop", command.InstanceStop)
			if err != nil {
				return fmt.Errorf("error subscribing to instance.stop: %w", err)
			}
			err = sub.Subscribe("service", "status", command.UpdateServiceStatus)
			if err != nil {
				return fmt.Errorf("error subscribing to service.status: %w", err)
			}
			return nil
		},
		OnStop: func(context.Context) error {
			err := sub.Unsubscribe()
			if err != nil {
				return fmt.Errorf("error unsubscribing: %w", err)
			}
			return nil
		},
	})
	return nil
}

type serviceHTTPParams struct {
	fx.In

	Mux    *http.ServeMux `optional:"true"`
	Conn   *pgxpool.Pool
	Stream stream.Stream
	Pods   container.Engine `optional:"true"`
}

// registerServiceHTTP mounts service reads when the HTTP mux is in the process.
// The image is not a path segment. Module tests without the mux do not listen.
// A pod client that can count running pods is the HTTP check. The start
// itself still refuses when that count is missing.
func registerServiceHTTP(p serviceHTTPParams) {
	if p.Mux == nil || p.Conn == nil {
		return
	}
	var pods RunningPods
	if counter, ok := p.Pods.(RunningPods); ok {
		pods = counter
	}
	RegisterHTTPWithPods(p.Mux, NewStore(p.Conn), p.Conn, p.Stream, pods)
}
