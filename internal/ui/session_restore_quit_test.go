package ui

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/infrastructure/persistence/sqlite"
	"bnema.dev/dumber/internal/infrastructure/snapshot"
	"bnema.dev/dumber/internal/ui/component"
)

// Saving the new session starts the cleanup, which deletes the expired session that was
// restored. A quit before any page changed must leave the tabs in the new one.
func TestColdRestore_QuitAtOnceKeepsTheTabsOfAnExpiredSession(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.NewConnection(ctx, filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions, states := sqlite.NewSessionRepository(db), sqlite.NewSessionStateRepository(db)

	ended := time.Now().Add(-30 * 24 * time.Hour)
	require.NoError(t, sessions.Save(ctx, &entity.Session{
		ID: "expired", Type: entity.SessionTypeBrowser, StartedAt: ended, EndedAt: &ended,
	}))
	saved := entity.NewTabList()
	pane := entity.NewPane("saved-pane")
	pane.URI = "https://saved.example"
	saved.Add(entity.NewTab("saved-tab", "saved-ws", pane))
	state := entity.SnapshotFromWindowTabLists("expired", []entity.WindowTabListState{{WindowID: "w", Tabs: saved}}, 0, ended)
	require.NoError(t, states.SaveSnapshot(ctx, state))

	journal := portmocks.NewMockBrowserSessionJournal(t)
	journal.EXPECT().Starting(mock.Anything, mock.Anything).Once()
	journal.EXPECT().Started(mock.Anything, mock.Anything).Run(func(ctx context.Context, _ *entity.Session) {
		deleted, cleanupErr := sessions.DeleteExitedBefore(ctx, time.Now().Add(-7*24*time.Hour))
		require.NoError(t, cleanupErr)
		require.EqualValues(t, 1, deleted)
	}).Once()
	journal.EXPECT().Ended(mock.Anything, mock.Anything).Once()
	lifecycle := usecase.NewBrowserSessionLifecycleUseCase(
		usecase.NewBrowserSessionLifetimeUseCase(sessions, nil), journal,
		&entity.Session{ID: "current", Type: entity.SessionTypeBrowser, StartedAt: time.Now()}, nil)

	window := &browserWindow{id: "initial", tabs: entity.NewTabList()}
	app := &App{
		deps:           &Dependencies{RestoreState: state, SessionWindows: lifecycle, CurrentSession: lifecycle},
		cancel:         func(error) {},
		runtimeConfig:  runtimeConfigStateForTest(&config.Config{}),
		tabs:           entity.NewTabList(),
		browserWindows: map[string]*browserWindow{"initial": window}, browserWindowOrder: []string{"initial"}, lastFocusedWindowID: "initial",
		windowForTab: map[entity.TabID]*browserWindow{}, workspaceViews: map[entity.TabID]*component.WorkspaceView{},
	}
	app.workspaceViewCreateOverride = func(_ context.Context, tab *entity.Tab) bool {
		app.workspaceViews[tab.ID] = &component.WorkspaceView{}
		return true
	}
	app.snapshotService = snapshot.NewService(usecase.NewSnapshotSessionUseCase(states), app, 5000)
	app.snapshotService.Start(ctx)
	app.bindSessionSnapshots()

	app.createInitialTab(ctx)
	app.onShutdown(ctx)
	require.NoError(t, lifecycle.Close(ctx))

	gone, err := sessions.FindByID(ctx, "expired")
	require.NoError(t, err)
	require.Nil(t, gone)
	kept, err := states.GetSnapshot(ctx, "current")
	require.NoError(t, err)
	require.NotNil(t, kept, "the restored tabs are in no saved session")
	require.Len(t, kept.Windows, 1)
	require.Len(t, kept.Windows[0].Tabs, 1)
	require.Equal(t, "https://saved.example", kept.Windows[0].Tabs[0].Workspace.Root.Pane.URI)
}
