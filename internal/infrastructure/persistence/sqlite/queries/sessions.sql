-- name: InsertSession :exec
INSERT INTO sessions (id, type, started_at, ended_at, process_id, browser_profile)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetSessionByID :one
SELECT * FROM sessions WHERE id = ? LIMIT 1;

-- name: GetActiveBrowserSession :one
SELECT * FROM sessions
WHERE type = 'browser' AND ended_at IS NULL
ORDER BY started_at DESC
LIMIT 1;

-- name: ListActiveBrowserSessions :many
SELECT * FROM sessions
WHERE type = 'browser' AND ended_at IS NULL
ORDER BY started_at DESC;

-- name: GetRecentSessions :many
SELECT * FROM sessions
ORDER BY started_at DESC
LIMIT ?;

-- name: GetRecentBrowserSessionsByProfile :many
SELECT * FROM sessions
WHERE type = 'browser' AND browser_profile = ?
ORDER BY started_at DESC
LIMIT ?;

-- name: MarkSessionEnded :exec
UPDATE sessions
SET ended_at = ?
WHERE id = ?;

-- name: MarkSessionEndedAtLastActivity :execrows
-- Ends an active session at its last snapshot, or its start when it never saved one.
-- A session that already ended keeps its real ended_at.
UPDATE sessions
SET ended_at = COALESCE(
    (SELECT updated_at FROM session_states WHERE session_id = sessions.id),
    started_at
)
WHERE id = ? AND ended_at IS NULL;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = ?;

-- name: DeleteOldestExitedSessions :execrows
-- Deletes exited browser sessions beyond the keep limit, keeping the most recent ones.
-- started_at breaks ties between sessions ended together by startup reconciliation.
DELETE FROM sessions
WHERE id IN (
    SELECT id FROM sessions
    WHERE type = 'browser' AND ended_at IS NOT NULL
    ORDER BY ended_at DESC, started_at DESC
    LIMIT -1 OFFSET ?
);

-- name: DeleteExitedSessionsBefore :execrows
-- Deletes exited browser sessions older than the given cutoff time.
DELETE FROM sessions
WHERE type = 'browser'
  AND ended_at IS NOT NULL
  AND ended_at < ?;
