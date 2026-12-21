package bootstrap

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/infrastructure/persistence/sqlite"
)

// The session cleanup deletes expired sessions, among them the one a launch restores.
func TestAutoRestore_LoadsAnExpiredSessionBeforeCleanupDeletesIt(t *testing.T) {
	for name, limit := range map[string]func(*config.Config){
		"too old":       func(cfg *config.Config) { cfg.Session.MaxExitedSessionAgeDays = 7 },
		"none are kept": func(cfg *config.Config) { cfg.Session.MaxExitedSessions = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, env := range []string{"XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
				t.Setenv(env, filepath.Join(root, env))
			}
			cfg := config.DefaultConfig()
			cfg.Logging.LogDir = filepath.Join(root, "logs")
			limit(cfg)
			db, err := sqlite.NewConnection(t.Context(), filepath.Join(root, "test.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			sessions, states := sqlite.NewSessionRepository(db), sqlite.NewSessionStateRepository(db)

			save := func(id entity.SessionID, profile entity.BrowserProfile, age time.Duration) {
				ended := time.Now().Add(-age)
				require.NoError(t, sessions.Save(t.Context(), &entity.Session{
					ID: id, Type: entity.SessionTypeBrowser, StartedAt: ended.Add(-time.Hour), EndedAt: &ended, Profile: profile,
				}))
				tabs := entity.NewTabList()
				tabs.Add(entity.NewTab("tab", "ws", entity.NewPane("pane")))
				require.NoError(t, states.SaveSnapshot(t.Context(),
					entity.SnapshotFromWindowTabLists(id, []entity.WindowTabListState{{WindowID: "w", Tabs: tabs}}, 0, ended)))
			}
			save("20260101_000000_aaaa", entity.BrowserProfileDefault, 30*24*time.Hour)
			save("20260201_000000_bbbb", entity.BrowserProfileEphemeral, time.Hour)

			profile := entity.BrowserProfileDefault
			bs, ctx, err := StartBrowserSession(t.Context(), cfg, sessions, profile)
			require.NoError(t, err)
			t.Cleanup(func() { bs.LogCleanup() })
			state, err := usecase.NewAutoRestoreSessionUseCase(bs.Lifecycle, bs.Lifecycle, bs.Cleanup,
				usecase.NewGetLastRestorableSessionUseCase(sessions, states), profile).Execute(ctx)
			require.NoError(t, err)
			require.NotNil(t, state)
			require.Equal(t, entity.SessionID("20260101_000000_aaaa"), state.SessionID)

			require.NoError(t, bs.Persist(ctx))
			require.Eventually(t, func() bool {
				old, findErr := sessions.FindByID(t.Context(), state.SessionID)
				return findErr == nil && old == nil
			}, 5*time.Second, 5*time.Millisecond, "the cleanup still applies")
			require.Len(t, state.Windows, 1)
			require.NoError(t, bs.End(ctx))
		})
	}
}

// A window reopened in an idle process saves its new session while it looks for the
// last one: that must not delete what it is about to show.
func TestAutoRestore_ReopenKeepsTheClosedSession(t *testing.T) {
	root := t.TempDir()
	for _, env := range []string{"XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(env, filepath.Join(root, env))
	}
	cfg := config.DefaultConfig()
	cfg.Session.MaxExitedSessions = 0
	cfg.Logging.LogDir = filepath.Join(root, "logs")
	db, err := sqlite.NewConnection(t.Context(), filepath.Join(root, "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := sqlite.NewSessionRepository(db)
	work := entity.NamedBrowserProfile("work")
	bs, ctx, err := StartBrowserSession(t.Context(), cfg, sessions, work)
	require.NoError(t, err)
	t.Cleanup(func() { bs.LogCleanup() })

	ended := time.Now()
	expired := &entity.Session{ID: "20260101_000000_aaaa", Type: entity.SessionTypeBrowser, StartedAt: ended, EndedAt: &ended}
	require.NoError(t, sessions.Save(t.Context(), expired))
	exists := func(id entity.SessionID) bool {
		found, findErr := sessions.FindByID(t.Context(), id)
		return findErr != nil || found != nil
	}
	require.NoError(t, bs.Persist(ctx))
	require.Eventually(t, func() bool { return !exists(expired.ID) }, 5*time.Second, 5*time.Millisecond, "startup cleans up")
	first := bs.Session.ID
	bs.Lifecycle.Retire()
	require.True(t, bs.Lifecycle.Resume())
	require.NoError(t, bs.Lifecycle.Activate(ctx))

	require.Never(t, func() bool { return !exists(first) }, 200*time.Millisecond, 10*time.Millisecond)
	recent, err := sessions.GetRecentBrowser(t.Context(), work, 10)
	require.NoError(t, err)
	require.Len(t, recent, 2, "every session of the process has its profile")
	require.NoError(t, bs.End(ctx))
}
