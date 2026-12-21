package bootstrap

import (
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/infrastructure/persistence/sqlite"
	corelogging "bnema.dev/dumber/internal/logging"
	"github.com/stretchr/testify/require"
)

func TestBrowserSessionRotatesWithinOneProcess(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, filepath.Join(root, name))
	}
	logDir := filepath.Join(root, "logs")
	cfg := config.DefaultConfig()
	cfg.Logging.LogDir = logDir
	cfg.Logging.EnableFileLog = true
	db, err := sqlite.NewConnection(t.Context(), filepath.Join(root, "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := sqlite.NewSessionRepository(db)

	bs, ctx, err := StartBrowserSession(t.Context(), cfg, repo, entity.BrowserProfileDefault)
	require.NoError(t, err)
	require.NoError(t, bs.Persist(ctx))
	first := bs.Session.ID
	requireCurrent := func(id entity.SessionID) {
		t.Helper()
		require.Equal(t, id, bs.Lifecycle.CurrentSessionID())
		metadata, ok := corelogging.SessionMetadataFromContext(ctx)
		require.True(t, ok)
		require.Equal(t, string(id), metadata.ID)
		active, listErr := repo.ListActiveBrowser(ctx)
		require.NoError(t, listErr)
		if id == "" {
			require.Empty(t, active)
			require.NoFileExists(t, pidFilePath(logDir))
			return
		}
		require.Len(t, active, 1)
		require.Equal(t, id, active[0].ID)
		raw, readErr := os.ReadFile(pidFilePath(logDir))
		require.NoError(t, readErr)
		_, owner, parseErr := parsePIDFile(string(raw))
		require.NoError(t, parseErr)
		require.Equal(t, string(id), owner)
	}
	requireCurrent(first)

	bs.Lifecycle.Retire()
	require.NoError(t, bs.Lifecycle.Settle(ctx))
	requireCurrent("")

	require.True(t, bs.Lifecycle.Resume())
	second := bs.Lifecycle.CurrentSessionID()
	require.NotEqual(t, first, second)
	require.NoError(t, bs.Lifecycle.Activate(ctx))
	requireCurrent(second)
	corelogging.FromContext(ctx).Info().Msg("after rotation")

	require.NoError(t, bs.End(ctx))
	requireCurrent("")
	bs.LogCleanup()

	content, err := os.ReadFile(sessionLogPath(logDir, second))
	require.NoError(t, err)
	require.Contains(t, string(content), "after rotation")
	require.NotContains(t, string(content), string(first))
	require.Empty(t, bs.CrashReports(), "a rotated session is not a crash")
}
