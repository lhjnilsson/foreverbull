// Package resolverobservation is the resolver_observation table.
// Finance and backtest both create this statement. Neither copies the other.
package resolverobservation

// Table is one resolver answer. Identity lookups read the newest ok row
// before calling the network again. Later-ticker lookups call first and
// use the newest ok row only when the resolver cannot be reached.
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
