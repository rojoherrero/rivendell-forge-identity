-- name: InsertOutboxEvent :exec
INSERT INTO outbox_events (
    event_id, subject, correlation_id, payload, traceparent, tracestate, created_at, next_attempt_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $7
);

-- name: ClaimPendingOutboxEvents :many
SELECT id, event_id, subject, correlation_id, payload, traceparent, tracestate, created_at, attempts
FROM outbox_events
WHERE published_at IS NULL
  AND next_attempt_at <= $1
ORDER BY id ASC
LIMIT $2
FOR UPDATE SKIP LOCKED;

-- name: MarkOutboxEventPublished :exec
UPDATE outbox_events
SET published_at = $2,
    last_error = NULL
WHERE id = $1;

-- name: MarkOutboxEventFailed :exec
UPDATE outbox_events
SET attempts = attempts + 1,
    last_error = $2,
    next_attempt_at = $3
WHERE id = $1;
