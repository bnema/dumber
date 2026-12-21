package sqlite

import (
	"io/fs"
	"path"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/domain/entity"
)

// An older Dumber knows neither the browser_profile column nor its migration. Both
// builds must be able to open the same database in turn.
func TestSessionProfileMigration_OlderBuildSharesTheDatabase(t *testing.T) {
	ctx := t.Context()
	db := openMigrationTestDB(t)
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

	files, err := fs.Glob(embedMigrations, "migrations/*.sql")
	require.NoError(t, err)
	older := fstest.MapFS{}
	for _, file := range files {
		if path.Base(file) >= "012" {
			continue
		}
		data, readErr := embedMigrations.ReadFile(file)
		require.NoError(t, readErr)
		older[file] = &fstest.MapFile{Data: data}
	}
	require.NoError(t, goose.SetDialect("sqlite3"))
	goose.SetLogger(goose.NopLogger())
	olderBuild := func(id string, at time.Time) {
		goose.SetBaseFS(older)
		require.NoError(t, goose.Up(db, "migrations"))
		_, execErr := db.ExecContext(ctx,
			"INSERT INTO sessions (id, type, started_at, ended_at, process_id) VALUES (?, 'browser', ?, NULL, NULL)", id, at)
		require.NoError(t, execErr)
		var count int
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM (SELECT id, type, started_at, ended_at, process_id FROM sessions)").Scan(&count))
		require.Positive(t, count)
	}

	olderBuild("before", start)
	runAllMigrations(t, db)
	repo := NewSessionRepository(db)
	work := entity.NamedBrowserProfile("work")
	for id, profile := range map[entity.SessionID]entity.BrowserProfile{
		"work": work, "temporary": entity.BrowserProfileEphemeral, "regular": entity.BrowserProfileDefault,
	} {
		require.NoError(t, repo.Save(ctx, &entity.Session{
			ID: id, Type: entity.SessionTypeBrowser, StartedAt: start.Add(time.Hour), Profile: profile,
		}))
	}
	olderBuild("after", start.Add(2*time.Hour))
	runAllMigrations(t, db)

	ids := func(profile entity.BrowserProfile, limit int) (out []entity.SessionID) {
		sessions, listErr := repo.GetRecentBrowser(ctx, profile, limit)
		require.NoError(t, listErr)
		for _, s := range sessions {
			require.Equal(t, profile, s.Profile)
			out = append(out, s.ID)
		}
		return out
	}
	require.Equal(t, []entity.SessionID{"after", "regular", "before"}, ids(entity.BrowserProfileDefault, 10))
	require.Equal(t, []entity.SessionID{"work"}, ids(work, 1), "other profiles do not use up the limit")
	require.Empty(t, ids(entity.NamedBrowserProfile("other"), 10))
}
