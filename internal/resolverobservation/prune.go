package resolverobservation

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

const (
	// pruneInterval is how often rows past ObservationRetention are deleted.
	// A row can outlive the window by at most this long.
	pruneInterval = time.Hour

	// pruneBatch rows are deleted per statement, and at most pruneBatches
	// statements run per prune, so one prune deletes at most 100,000 rows.
	// A larger backlog is left for the next prune.
	pruneBatch   = 1_000
	pruneBatches = 100
)

// Pruner deletes resolver_observation rows older than ObservationRetention.
type Pruner struct {
	conn     postgres.Query
	now      func() time.Time
	interval time.Duration
	batch    int
	batches  int
}

// NewPruner deletes expired observations on conn. A nil conn fails the
// first prune and names the store, so the broker does not start a loop
// that can only log.
func NewPruner(conn postgres.Query) *Pruner {
	return &Pruner{
		conn:     conn,
		now:      time.Now,
		interval: pruneInterval,
		batch:    pruneBatch,
		batches:  pruneBatches,
	}
}

// Prune deletes rows fetched at or before now minus ObservationRetention,
// oldest first, until a batch comes back short or the batch count is
// reached. It returns how many rows it deleted.
func (p *Pruner) Prune(ctx context.Context) (int64, error) {
	if p == nil || p.conn == nil {
		return 0, fmt.Errorf("resolver_observation: store is not configured")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	now := time.Now
	if p.now != nil {
		now = p.now
	}
	cutoff := now().Add(-ObservationRetention)
	var deleted int64
	for range p.batches {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		n, err := deleteOlder(ctx, p.conn, cutoff, p.batch)
		deleted += n
		if err != nil {
			return deleted, fmt.Errorf("resolver_observation: %w", err)
		}
		if n < int64(p.batch) {
			return deleted, nil
		}
	}
	log.Printf("resolver observation prune hit its cap of %d rows; the rest is left for the next prune", deleted)
	return deleted, nil
}

// Run prunes at once and then every interval until ctx is done. The first
// prune's error is returned, so startup can stop the broker. A later
// prune logs the error and tries again on the next interval: a read
// already ignores a row past ObservationRetention. ctx ending the loop
// is not an error.
func (p *Pruner) Run(ctx context.Context) error {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	startup := true
	for {
		deleted, err := p.Prune(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if startup {
				return err
			}
			log.Printf("resolver observation prune failed; the next prune will try again: %v", err)
		} else if deleted > 0 {
			log.Printf("pruned %d resolver observations older than %s", deleted, ObservationRetention)
		}
		startup = false
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func deleteOlder(ctx context.Context, conn postgres.Query, cutoff time.Time, limit int) (int64, error) {
	tag, err := conn.Exec(ctx, `
		DELETE FROM resolver_observation
		 WHERE id IN (
			SELECT id FROM resolver_observation
			 WHERE fetched_at <= $1
			 ORDER BY fetched_at, id
			 LIMIT $2
		 )`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
