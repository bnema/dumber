package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
)

func TestAutoRestoreSession(t *testing.T) {
	ctx := testContext()
	ended := time.Now()
	tabs := entity.NewTabList()
	tabs.Add(entity.NewTab("tab", "ws", entity.NewPane("pane")))
	closed := entity.SnapshotFromWindowTabLists("closed", []entity.WindowTabListState{{Tabs: tabs}}, 0, ended)
	require.Empty(t, closed.Tabs, "snapshots keep their tabs per window")

	work := entity.NamedBrowserProfile("work")
	type fixture struct {
		windows  *portmocks.MockBrowserSessionWindows
		sessions *repomocks.MockSessionRepository
		states   *repomocks.MockSessionStateRepository
		leases   *portmocks.MockSessionLeaseStore
		uc       *usecase.AutoRestoreSessionUseCase
	}
	setup := func(t *testing.T) fixture {
		f := fixture{
			windows:  portmocks.NewMockBrowserSessionWindows(t),
			sessions: repomocks.NewMockSessionRepository(t),
			states:   repomocks.NewMockSessionStateRepository(t),
			leases:   portmocks.NewMockSessionLeaseStore(t),
		}
		current := portmocks.NewMockCurrentSessionProvider(t)
		current.EXPECT().CurrentSessionID().Return("new").Maybe()
		f.uc = usecase.NewAutoRestoreSessionUseCase(f.windows, current,
			usecase.NewCleanupSessionsUseCase(f.sessions, nil, f.leases),
			usecase.NewGetLastRestorableSessionUseCase(f.sessions, f.states), work)
		return f
	}
	current := &entity.Session{ID: "new", Type: entity.SessionTypeBrowser}

	t.Run("skips a session with only empty windows", func(t *testing.T) {
		f := setup(t)
		settled := f.windows.EXPECT().AwaitSettled(ctx).Return(nil).Once()
		listed := f.sessions.EXPECT().ListActiveBrowser(ctx).Return([]*entity.Session{current}, nil).Once().NotBefore(settled)
		f.sessions.EXPECT().GetRecentBrowser(ctx, work, 10).Return([]*entity.Session{
			current,
			{ID: "empty", Type: entity.SessionTypeBrowser, EndedAt: &ended},
			{ID: "closed", Type: entity.SessionTypeBrowser, EndedAt: &ended},
		}, nil).Once().NotBefore(listed)
		empty := entity.SnapshotFromWindowTabLists("empty", []entity.WindowTabListState{{Tabs: entity.NewTabList()}}, 0, ended)
		f.states.EXPECT().GetSnapshot(ctx, entity.SessionID("empty")).Return(empty, nil).Once()
		f.states.EXPECT().GetSnapshot(ctx, entity.SessionID("closed")).Return(closed, nil).Once()

		state, err := f.uc.Execute(ctx)
		require.NoError(t, err)
		require.Same(t, closed, state)
	})

	t.Run("ends a crashed session, then finds it", func(t *testing.T) {
		f := setup(t)
		crashed := &entity.Session{ID: "closed", Type: entity.SessionTypeBrowser}
		f.windows.EXPECT().AwaitSettled(ctx).Return(nil).Once()
		f.sessions.EXPECT().ListActiveBrowser(ctx).Return([]*entity.Session{current, crashed}, nil).Once()
		f.leases.EXPECT().Probe(ctx, crashed.ID).Return(port.SessionLeaseFree, nil).Once()
		f.leases.EXPECT().Remove(ctx, crashed.ID).Return(nil).Once()
		f.sessions.EXPECT().MarkEndedAtLastActivity(ctx, crashed.ID).
			RunAndReturn(func(context.Context, entity.SessionID) (bool, error) { crashed.EndedAt = &ended; return true, nil }).Once()
		f.sessions.EXPECT().GetRecentBrowser(ctx, work, 10).Return([]*entity.Session{current, crashed}, nil).Once()
		f.states.EXPECT().GetSnapshot(ctx, crashed.ID).Return(closed, nil).Once()

		state, err := f.uc.Execute(ctx)
		require.NoError(t, err)
		require.Same(t, closed, state)
	})

	t.Run("finds nothing on the first run", func(t *testing.T) {
		f := setup(t)
		f.windows.EXPECT().AwaitSettled(ctx).Return(nil).Once()
		f.sessions.EXPECT().ListActiveBrowser(ctx).Return([]*entity.Session{current}, nil).Once()
		f.sessions.EXPECT().GetRecentBrowser(ctx, work, 10).Return([]*entity.Session{current}, nil).Once()

		state, err := f.uc.Execute(ctx)
		require.NoError(t, err)
		require.Nil(t, state)
	})

	busy := errors.New("database is locked")
	t.Run("fails when the closed session is not ended", func(t *testing.T) {
		f := setup(t)
		f.windows.EXPECT().AwaitSettled(ctx).Return(busy).Once()
		_, err := f.uc.Execute(ctx)
		require.ErrorIs(t, err, busy)
	})
	t.Run("fails when crashed sessions are not ended", func(t *testing.T) {
		f := setup(t)
		f.windows.EXPECT().AwaitSettled(ctx).Return(nil).Once()
		f.sessions.EXPECT().ListActiveBrowser(ctx).Return(nil, busy).Once()
		_, err := f.uc.Execute(ctx)
		require.ErrorIs(t, err, busy)
	})

	t.Run("never restores into a temporary profile", func(t *testing.T) {
		sessions, states := repomocks.NewMockSessionRepository(t), repomocks.NewMockSessionStateRepository(t)
		last := usecase.NewGetLastRestorableSessionUseCase(sessions, states)
		uc := usecase.NewAutoRestoreSessionUseCase(portmocks.NewMockBrowserSessionWindows(t), portmocks.NewMockCurrentSessionProvider(t),
			usecase.NewCleanupSessionsUseCase(sessions, nil, portmocks.NewMockSessionLeaseStore(t)), last, entity.BrowserProfileEphemeral)
		state, err := uc.Execute(ctx)
		require.NoError(t, err)
		require.Nil(t, state)
		output, err := last.Execute(ctx, usecase.GetLastRestorableSessionInput{Profile: entity.BrowserProfileEphemeral})
		require.NoError(t, err)
		require.Nil(t, output.State)
	})
}
