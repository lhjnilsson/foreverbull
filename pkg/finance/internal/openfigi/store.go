package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Observation is one stored resolver call.
type Observation struct {
	RequestKey string
	Request    json.RawMessage
	Status     string
	Response   json.RawMessage
	FetchedAt  time.Time
}

// Store reads and writes resolver_observation.
type Store interface {
	NewestOK(ctx context.Context, resolver, requestKey string) (Observation, bool, error)
	Newest(ctx context.Context, resolver, requestKey string) (Observation, bool, error)
	// NewestStatus is the newest row with that status, of any age. A lookup
	// that decides a holding applies ObservationRetention before trusting it.
	NewestStatus(ctx context.Context, resolver, requestKey, status string) (Observation, bool, error)
	Insert(ctx context.Context, resolver string, obs Observation) error
}

// Memory is a process-local store for tests.
type Memory struct {
	mu   sync.Mutex
	rows []stored
}

type stored struct {
	resolver string
	obs      Observation
}

// NewestOK is the newest ok row for the key.
func (m *Memory) NewestOK(ctx context.Context, resolver, requestKey string) (Observation, bool, error) {
	return m.newest(ctx, resolver, requestKey, "ok")
}

// Newest is the newest row of any status.
func (m *Memory) Newest(ctx context.Context, resolver, requestKey string) (Observation, bool, error) {
	return m.newest(ctx, resolver, requestKey, "")
}

// NewestStatus is the newest row with that status.
func (m *Memory) NewestStatus(ctx context.Context, resolver, requestKey, status string) (Observation, bool, error) {
	return m.newest(ctx, resolver, requestKey, status)
}

func (m *Memory) newest(ctx context.Context, resolver, requestKey, status string) (Observation, bool, error) {
	if err := ctx.Err(); err != nil {
		return Observation{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var found Observation
	var ok bool
	for _, row := range m.rows {
		if row.resolver != resolver || row.obs.RequestKey != requestKey {
			continue
		}
		if status != "" && row.obs.Status != status {
			continue
		}
		if !ok || row.obs.FetchedAt.After(found.FetchedAt) {
			found = row.obs
			ok = true
		}
	}
	return found, ok, nil
}

// Insert appends one observation.
func (m *Memory) Insert(ctx context.Context, resolver string, obs Observation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if obs.FetchedAt.IsZero() {
		obs.FetchedAt = time.Now().UTC()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, stored{resolver: resolver, obs: obs})
	return nil
}

// PG is the durable store.
type PG struct {
	Conn *pgxpool.Pool
}

// NewestOK reads the newest ok observation.
func (p PG) NewestOK(ctx context.Context, resolver, requestKey string) (Observation, bool, error) {
	return p.newest(ctx, resolver, requestKey, "ok")
}

// Newest reads the newest observation of any status.
func (p PG) Newest(ctx context.Context, resolver, requestKey string) (Observation, bool, error) {
	return p.newest(ctx, resolver, requestKey, "")
}

// NewestStatus reads the newest observation with that status, of any age.
// A lookup that decides a holding does not use this row until it has
// applied ObservationRetention. A no_match past that window is not a miss.
func (p PG) NewestStatus(ctx context.Context, resolver, requestKey, status string) (Observation, bool, error) {
	return p.newest(ctx, resolver, requestKey, status)
}

func (p PG) newest(ctx context.Context, resolver, requestKey, status string) (Observation, bool, error) {
	if p.Conn == nil {
		return Observation{}, false, errors.New("resolver observation store is not configured")
	}
	query := `
		SELECT request_key, request, status, response, fetched_at
		  FROM resolver_observation
		 WHERE resolver = $1 AND request_key = $2`
	args := []any{resolver, requestKey}
	if status != "" {
		query += ` AND status = $3`
		args = append(args, status)
	}
	query += ` ORDER BY fetched_at DESC LIMIT 1`
	var obs Observation
	var response []byte
	err := p.Conn.QueryRow(ctx, query, args...).Scan(
		&obs.RequestKey, &obs.Request, &obs.Status, &response, &obs.FetchedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Observation{}, false, nil
	}
	if err != nil {
		return Observation{}, false, fmt.Errorf("resolver_observation: %w", err)
	}
	obs.Response = response
	return obs, true, nil
}

// Insert writes one observation. response may be nil.
func (p PG) Insert(ctx context.Context, resolver string, obs Observation) error {
	if p.Conn == nil {
		return errors.New("resolver observation store is not configured")
	}
	if obs.FetchedAt.IsZero() {
		obs.FetchedAt = time.Now().UTC()
	}
	var response any
	if len(obs.Response) > 0 {
		response = obs.Response
	}
	_, err := p.Conn.Exec(ctx, `
		INSERT INTO resolver_observation (resolver, request_key, request, status, response, fetched_at)
		VALUES ($1, $2, $3::jsonb, $4, $5::jsonb, $6)`,
		resolver, obs.RequestKey, []byte(obs.Request), obs.Status, response, obs.FetchedAt)
	if err != nil {
		return fmt.Errorf("resolver_observation: %w", err)
	}
	return nil
}
