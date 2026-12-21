-- +goose Up
-- The browser profile whose cookies and site data the session used. Empty is the
-- default profile, also for rows written without this column.
ALTER TABLE sessions ADD COLUMN browser_profile TEXT NOT NULL DEFAULT '';

-- +goose Down
-- SQLite cannot drop columns portably in older versions; keep the metadata column.
