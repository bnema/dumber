package usecase_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
)

func TestRestoreReopenedSession(t *testing.T) {
	ctx := testContext()
	ended := time.Now()
	tabs := entity.NewTabList()
	tabs.Add(entity.NewTab("tab", "ws", entity.NewPane("pane")))
	closed := entity.SnapshotFromWindowTabLists("closed", []entity.WindowTabListState{{Tabs: tabs}}, 0, ended)
	require.Empty(t, closed.Tabs, "snapshots keep their tabs per window")

	t.Run("waits, then finds the closed session", func(t *testing.T) {
		windows := portmocks.NewMockBrowserSessionWindows(t)
		current := portmocks.NewMockCurrentSessionProvider(t)
		sessions := repomocks.NewMockSessionRepository(t)
		states := repomocks.NewMockSessionStateRepository(t)
		settled := windows.EXPECT().AwaitSettled(ctx).Return(nil).Once()
		current.EXPECT().CurrentSessionID().Return("new").Once()
		sessions.EXPECT().GetRecent(ctx, 10).Return([]*entity.Session{
			{ID: "new", Type: entity.SessionTypeBrowser},
			{ID: "empty", Type: entity.SessionTypeBrowser, EndedAt: &ended},
			{ID: "closed", Type: entity.SessionTypeBrowser, EndedAt: &ended},
		}, nil).Once().NotBefore(settled)
		empty := entity.SnapshotFromWindowTabLists("empty", []entity.WindowTabListState{{Tabs: entity.NewTabList()}}, 0, ended)
		states.EXPECT().GetSnapshot(ctx, entity.SessionID("empty")).Return(empty, nil).Once()
		states.EXPECT().GetSnapshot(ctx, entity.SessionID("closed")).Return(closed, nil).Once()

		uc := usecase.NewRestoreReopenedSessionUseCase(windows, current, usecase.NewGetLastRestorableSessionUseCase(sessions, states))
		state, err := uc.Execute(ctx)
		require.NoError(t, err)
		require.Same(t, closed, state)
	})

	t.Run("fails instead of restoring an older session", func(t *testing.T) {
		windows := portmocks.NewMockBrowserSessionWindows(t)
		busy := errors.New("database is locked")
		windows.EXPECT().AwaitSettled(ctx).Return(busy).Once()
		uc := usecase.NewRestoreReopenedSessionUseCase(windows, portmocks.NewMockCurrentSessionProvider(t),
			usecase.NewGetLastRestorableSessionUseCase(repomocks.NewMockSessionRepository(t), repomocks.NewMockSessionStateRepository(t)))
		_, err := uc.Execute(ctx)
		require.ErrorIs(t, err, busy)
	})
}
