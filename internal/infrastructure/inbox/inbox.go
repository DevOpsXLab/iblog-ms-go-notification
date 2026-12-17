// Package inbox makes consumers idempotent: a handler claims an event id in
// the same transaction as its writes, so a redelivered message is a no-op.
package inbox

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Schema is copied into each consuming service's migrations.
const Schema = `
CREATE TABLE IF NOT EXISTS processed_events (
    consumer     TEXT        NOT NULL,
    event_id     TEXT        NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, event_id)
);
`

// Claim records eventID for consumer. It returns false when the event was
// already processed; the caller then skips its writes and commits.
func Claim(ctx context.Context, tx pgx.Tx, consumer, eventID string) (bool, error) {
	tag, err := tx.Exec(ctx,
		`INSERT INTO processed_events (consumer, event_id) VALUES ($1, $2)
		 ON CONFLICT DO NOTHING`, consumer, eventID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
