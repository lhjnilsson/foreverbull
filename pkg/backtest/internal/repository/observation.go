package repository

import (
	"context"
	"fmt"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
)

// MigrateResolverObservation creates resolver_observation from the statement
// finance uses. Calling it twice is safe.
func MigrateResolverObservation(ctx context.Context, conn postgres.Query) error {
	if _, err := conn.Exec(ctx, resolverobservation.Table); err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	if _, err := conn.Exec(ctx, resolverobservation.Index); err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	if _, err := conn.Exec(ctx, resolverobservation.FetchedAtIndex); err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	return nil
}
