package snapshot

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// rotationFixture serves one mutable browser state and records each write as
// "session:tab". Fields are only touched while no service goroutine runs.
type rotationFixture struct {
	svc       *Service
	id        entity.SessionID
	tab       string
	onCapture func()
	onWrite   func()
	writes    []string
}

func newRotationFixture(t *testing.T) *rotationFixture {
	f := &rotationFixture{id: "old", tab: "closing"}
	provider := mocks.NewMockWindowStateProvider(t)
	provider.EXPECT().GetSessionID().RunAndReturn(func() entity.SessionID { return f.id }).Maybe()
	provider.EXPECT().GetWindowSnapshotState().RunAndReturn(func() ([]entity.WindowTabListState, int) {
		if hook := f.onCapture; hook != nil {
			f.onCapture = nil
			hook()
		}
		tabs := entity.NewTabList()
		tabs.Add(entity.NewTab(entity.TabID(f.tab), "ws", entity.NewPane("pane")))
		return []entity.WindowTabListState{{WindowID: "w", Tabs: tabs}}, 0
	}).Maybe()
	repo := repomocks.NewMockSessionStateRepository(t)
	repo.EXPECT().SaveSnapshot(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, state *entity.SessionState) error {
		if hook := f.onWrite; hook != nil {
			f.onWrite = nil
			hook()
		}
		f.writes = append(f.writes, string(state.SessionID)+":"+string(state.Windows[0].Tabs[0].ID))
		return nil
	}).Maybe()
	f.svc = NewService(usecase.NewSnapshotSessionUseCase(repo), provider, 5000)
	f.svc.Start(t.Context())
	return f
}

// reopen moves the browser to a new session with new content.
func (f *rotationFixture) reopen() {
	f.id, f.tab = "new", "reopened"
	f.svc.Unseal()
}

func TestSeal_KeepsChangeMadeJustBeforeClosing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRotationFixture(t)
		f.svc.SetReady("old")
		f.svc.MarkDirty()
		time.Sleep(time.Second)

		sealed := f.svc.Seal("old")
		f.tab = "torn-down"
		f.svc.MarkDirty()
		f.svc.SetReady("old")
		time.Sleep(time.Minute)
		require.Empty(t, f.writes, "the debounced save is dropped and changes while sealed are ignored")
		require.False(t, f.svc.Active())

		f.reopen()
		f.svc.MarkDirty()
		require.NoError(t, sealed.Flush(t.Context()))
		require.Equal(t, []string{"old:closing"}, f.writes)

		time.Sleep(time.Minute)
		f.svc.SetReady("old")
		synctest.Wait()
		require.Len(t, f.writes, 1, "no save before the new session is ready")

		f.svc.SetReady("new")
		synctest.Wait()
		require.Equal(t, []string{"old:closing", "new:reopened"}, f.writes)
		require.NoError(t, f.svc.Stop(t.Context()))
	})
}

func TestSeal_DropsSaveWhoseCaptureCrossedTheRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRotationFixture(t)
		f.svc.SetReady("old")
		capturing, resume := make(chan struct{}), make(chan struct{})
		f.onCapture = func() { close(capturing); <-resume }
		f.svc.MarkDirty()
		<-capturing

		sealed := f.svc.Seal("old")
		f.reopen()
		close(resume)
		synctest.Wait()
		require.Empty(t, f.writes, "new windows must not be written for the old session")

		require.NoError(t, sealed.Flush(t.Context()))
		require.Equal(t, []string{"old:closing"}, f.writes)
		require.NoError(t, f.svc.Stop(t.Context()))
	})
}

func TestSeal_FinalStateWinsOverRunningWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRotationFixture(t)
		f.tab = "earlier"
		f.svc.SetReady("old")
		writing, resume := make(chan struct{}), make(chan struct{})
		f.onWrite = func() { close(writing); <-resume }
		f.svc.MarkDirty()
		<-writing

		f.tab = "closing"
		sealed := f.svc.Seal("old")
		flushed := make(chan error, 1)
		go func() { flushed <- sealed.Flush(t.Context()) }()
		// A mutex wait is not durably blocking, so release the write directly.
		close(resume)
		require.NoError(t, <-flushed)
		require.Equal(t, []string{"old:earlier", "old:closing"}, f.writes)
		require.NoError(t, f.svc.Stop(t.Context()))
	})
}

func TestSeal_WritesNothingWhenAlreadySaved(t *testing.T) {
	f := newRotationFixture(t)
	f.svc.SetReady("old")
	require.NoError(t, f.svc.Seal("old").Flush(t.Context()))
	require.NoError(t, f.svc.Seal("old").Flush(t.Context()), "sealing twice is harmless")
	require.NoError(t, f.svc.Stop(t.Context()))
	require.Empty(t, f.writes)
}

func TestSeal_ReportsUnavailableWindows(t *testing.T) {
	provider := mocks.NewMockWindowStateProvider(t)
	provider.EXPECT().GetWindowSnapshotState().Return(nil, -1).Once()
	svc := NewService(usecase.NewSnapshotSessionUseCase(repomocks.NewMockSessionStateRepository(t)), provider, 5000)
	svc.dirty = true
	require.ErrorIs(t, svc.Seal("old").Flush(t.Context()), port.ErrSnapshotUnavailable)
}
