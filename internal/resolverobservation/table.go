// Package resolverobservation is the resolver_observation table.
// Finance and backtest both create this statement. Neither copies the other.
package resolverobservation

import "time"

// ObservationRetention is how long a resolver_observation row may decide
// a lookup. Thirty days keeps a recent no_match fail-closed through an
// outage, including one that lasts past the 24-hour freshness window,
// and it lets a holding that was relisted after an older no_match be
// asked again instead of staying "no longer listed". A row this old, or
// older, is not a match, not a miss, and not a fallback.
const ObservationRetention = 30 * 24 * time.Hour

// Table is one resolver answer. A ticker, a name, or a Yahoo chart meta
// younger than 24 hours is used with no network call. An older row inside
// ObservationRetention is refreshed. When the source is unreachable or
// answers 429, that row is still the answer. A row at or past
// ObservationRetention is neither. The FIGI is kept. Only the ticker and
// the name are refreshed after 24 hours.
const Table = `
CREATE TABLE IF NOT EXISTS resolver_observation (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	resolver text NOT NULL,
	request_key text NOT NULL,
	request jsonb NOT NULL,
	status text NOT NULL CHECK (status IN ('ok', 'no_match', 'ambiguous', 'error')),
	response jsonb,
	fetched_at timestamptz NOT NULL
);
`

// Index looks up the newest answer for one request.
const Index = `
CREATE INDEX IF NOT EXISTS resolver_observation_lookup_idx
	ON resolver_observation (resolver, request_key, fetched_at DESC);
`

// FetchedAtIndex is the prune scan. Rows are deleted by age, not by key.
const FetchedAtIndex = `
CREATE INDEX IF NOT EXISTS resolver_observation_fetched_at_idx
	ON resolver_observation (fetched_at);
`
