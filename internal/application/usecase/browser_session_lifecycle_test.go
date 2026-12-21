package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
)

type lifecycleFixture struct {
	uc        *usecase.BrowserSessionLifecycleUseCase
	repo      *repomocks.MockSessionRepository
	journal   *portmocks.MockBrowserSessionJournal
	snapshots *portmocks.MockSessionSnapshots
}

// newLifecycleFixture names the sessions s1, s2, ... in creation order.
func newLifecycleFixture(t *testing.T) *lifecycleFixture {
	t.Helper()
	count := 0
	next := func() *entity.Session {
		count++
		return &entity.Session{ID: entity.SessionID(fmt.Sprintf("s%d", count)), Type: entity.SessionTypeBrowser, StartedAt: time.Now()}
	}
	f := &lifecycleFixture{
		repo:      repomocks.NewMockSessionRepository(t),
		journal:   portmocks.NewMockBrowserSessionJournal(t),
		snapshots: portmocks.NewMockSessionSnapshots(t),
	}
	f.uc = usecase.NewBrowserSessionLifecycleUseCase(
		usecase.NewBrowserSessionLifetimeUseCase(f.repo, nil), f.journal, next(), next)
	f.uc.BindSnapshots(f.snapshots)
	return f
}

func sessionWithID(id entity.SessionID) any {
	return mock.MatchedBy(func(s *entity.Session) bool { return s.ID == id })
}

func (f *lifecycleFixture) expectBegin(id entity.SessionID) (started *mock.Call) {
	f.journal.EXPECT().Starting(mock.Anything, sessionWithID(id)).Once()
	f.repo.EXPECT().Save(mock.Anything, sessionWithID(id)).Return(nil).Once()
	return f.journal.EXPECT().Started(mock.Anything, sessionWithID(id)).Once()
}

func (f *lifecycleFixture) expectEnd(id entity.SessionID) (ended *mock.Call) {
	f.repo.EXPECT().MarkEnded(mock.Anything, id, mock.Anything).Return(nil).Once()
	return f.journal.EXPECT().Ended(mock.Anything, sessionWithID(id)).Once()
}

func TestBrowserSessionLifecycle_RotatesOnReopen(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	require.Equal(t, entity.SessionID("s1"), f.uc.CurrentSessionID())

	f.expectBegin("s1")
	f.snapshots.EXPECT().SetReady(entity.SessionID("s1")).Twice()
	require.NoError(t, f.uc.Activate(ctx))
	require.NoError(t, f.uc.Activate(ctx), "a session is saved once")

	sealed := portmocks.NewMockSealedSnapshot(t)
	f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
	f.uc.Retire()
	f.uc.Retire()
	require.Empty(t, f.uc.CurrentSessionID(), "an idle process has no session")
	require.NoError(t, f.uc.Activate(ctxAfterFlush(ctx, f, sealed)), "nothing to start while idle")

	f.snapshots.EXPECT().Unseal().Once()
	require.True(t, f.uc.Resume())
	require.False(t, f.uc.Resume(), "a second window joins the session")
	require.Equal(t, entity.SessionID("s2"), f.uc.CurrentSessionID())
	f.expectBegin("s2")
	f.snapshots.EXPECT().SetReady(entity.SessionID("s2")).Once()
	require.NoError(t, f.uc.Activate(ctx))

	f.expectEnd("s2")
	require.NoError(t, f.uc.Close(ctx))
	require.NoError(t, f.uc.Close(ctx), "sessions end once")
	require.False(t, f.uc.Resume(), "no session starts after Close")
	f.uc.Retire()
}

// ctxAfterFlush expects the retired s1 to be written, then ended.
func ctxAfterFlush(ctx context.Context, f *lifecycleFixture, sealed *portmocks.MockSealedSnapshot) context.Context {
	flush := sealed.EXPECT().Flush(ctx).Return(nil).Once()
	f.repo.EXPECT().MarkEnded(ctx, entity.SessionID("s1"), mock.Anything).Return(nil).Once().NotBefore(flush)
	f.journal.EXPECT().Ended(ctx, sessionWithID("s1")).Once()
	return ctx
}

func TestBrowserSessionLifecycle_ReopenBeforeSettleEndsOldSessionFirst(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	sealed := portmocks.NewMockSealedSnapshot(t)
	f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
	f.snapshots.EXPECT().Unseal().Once()

	// Closed before its row was written: the row comes first, then its snapshot.
	f.uc.Retire()
	f.uc.Resume()

	begun := f.expectBegin("s1")
	sealed.EXPECT().Flush(ctx).Return(nil).Once().NotBefore(begun)
	ended := f.expectEnd("s1")
	f.journal.EXPECT().Starting(mock.Anything, sessionWithID("s2")).Once().NotBefore(ended)
	f.repo.EXPECT().Save(mock.Anything, sessionWithID("s2")).Return(nil).Once()
	f.journal.EXPECT().Started(mock.Anything, sessionWithID("s2")).Once()
	f.snapshots.EXPECT().SetReady(entity.SessionID("s2")).Once()

	require.NoError(t, f.uc.Activate(ctx))
	require.NoError(t, f.uc.Settle(ctx), "a late Settle has nothing left to do")
}

func TestBrowserSessionLifecycle_FailedStartKeepsSnapshotsClosed(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	saveErr := errors.New("disk full")
	f.journal.EXPECT().Starting(mock.Anything, sessionWithID("s1")).Once()
	f.repo.EXPECT().Save(mock.Anything, sessionWithID("s1")).Return(saveErr).Once()

	require.ErrorIs(t, f.uc.Activate(ctx), saveErr)
	require.ErrorIs(t, f.uc.Activate(ctx), saveErr)
	f.snapshots.AssertNotCalled(t, "SetReady", mock.Anything)

	// Its captured state is not written either: there is no row to own it.
	f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(portmocks.NewMockSealedSnapshot(t)).Once()
	f.uc.Retire()
	f.expectEnd("s1")
	require.NoError(t, f.uc.Settle(ctx))
}

func TestBrowserSessionLifecycle_SavesSessionDespiteCanceledCaller(t *testing.T) {
	ctx, cancel := context.WithCancel(testContext())
	cancel()
	f := newLifecycleFixture(t)
	f.journal.EXPECT().Starting(mock.Anything, sessionWithID("s1")).Once()
	f.repo.EXPECT().Save(mock.Anything, sessionWithID("s1")).
		RunAndReturn(func(saveCtx context.Context, _ *entity.Session) error { return saveCtx.Err() }).Once()
	f.journal.EXPECT().Started(mock.Anything, sessionWithID("s1")).Once()
	f.expectEnd("s1")
	require.NoError(t, f.uc.Close(ctx))
}

func TestBrowserSessionLifecycle_RetriesSessionThatFailedToEnd(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	f.expectBegin("s1")
	sealed := portmocks.NewMockSealedSnapshot(t)
	sealed.EXPECT().Flush(ctx).Return(nil).Once()
	f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
	f.uc.Retire()

	busy := errors.New("database is locked")
	var endedAt []time.Time
	f.repo.EXPECT().MarkEnded(mock.Anything, entity.SessionID("s1"), mock.Anything).
		RunAndReturn(func(_ context.Context, _ entity.SessionID, at time.Time) error {
			endedAt = append(endedAt, at)
			if len(endedAt) == 1 {
				return busy
			}
			return nil
		}).Twice()
	f.journal.EXPECT().Ended(mock.Anything, sessionWithID("s1")).Once()

	require.ErrorIs(t, f.uc.Settle(ctx), busy)
	require.NoError(t, f.uc.Close(ctx))
	require.Equal(t, endedAt[0], endedAt[1], "the session ended when its last window closed")
}

func TestBrowserSessionLifecycle_FailedFlushStillEndsSession(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	f.expectBegin("s1")
	sealed := portmocks.NewMockSealedSnapshot(t)
	busy := errors.New("database is locked")
	sealed.EXPECT().Flush(mock.Anything).Return(busy).Once()
	f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
	f.uc.Retire()
	f.expectEnd("s1") // Once: the retry below must not end it again.
	require.ErrorIs(t, f.uc.Settle(ctx), busy)

	sealed.EXPECT().Flush(mock.Anything).Return(nil).Once()
	require.NoError(t, f.uc.AwaitSettled(ctx), "the final state is kept for a later try")
	require.NoError(t, f.uc.Close(ctx))
}

func TestBrowserSessionLifecycle_UnavailableSnapshotIsNotRetried(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	f.expectBegin("s1")
	sealed := portmocks.NewMockSealedSnapshot(t)
	sealed.EXPECT().Flush(ctx).Return(port.ErrSnapshotUnavailable).Once()
	f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
	f.uc.Retire()
	f.expectEnd("s1")
	require.NoError(t, f.uc.Settle(ctx))
	require.NoError(t, f.uc.Close(ctx))
}

// Reopen, expiry and quit may overlap: whatever the order, every saved session is
// ended exactly once and none stays current.
func TestBrowserSessionLifecycle_ConcurrentTransitions(t *testing.T) {
	ctx := testContext()
	f := newLifecycleFixture(t)
	var mu sync.Mutex
	saved, ended := map[entity.SessionID]int{}, map[entity.SessionID]int{}
	sealed := portmocks.NewMockSealedSnapshot(t)
	sealed.EXPECT().Flush(mock.Anything).Return(nil).Maybe()
	f.snapshots.EXPECT().Seal(mock.Anything).Return(sealed).Maybe()
	f.snapshots.EXPECT().Unseal().Maybe()
	f.snapshots.EXPECT().SetReady(mock.Anything).Maybe()
	f.journal.EXPECT().Starting(mock.Anything, mock.Anything).Maybe()
	f.journal.EXPECT().Started(mock.Anything, mock.Anything).Maybe()
	f.journal.EXPECT().Ended(mock.Anything, mock.Anything).Maybe()
	f.repo.EXPECT().Save(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, s *entity.Session) error {
		mu.Lock()
		defer mu.Unlock()
		saved[s.ID]++
		return nil
	})
	f.repo.EXPECT().MarkEnded(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, id entity.SessionID, _ time.Time) error {
			mu.Lock()
			defer mu.Unlock()
			ended[id]++
			return nil
		})

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				f.uc.Retire()
				_ = f.uc.Settle(ctx)
				f.uc.Resume()
				_ = f.uc.CurrentSessionID()
				_ = f.uc.Activate(ctx)
			}
		})
	}
	wg.Go(func() { _ = f.uc.Close(ctx) })
	wg.Wait()
	require.NoError(t, f.uc.Close(ctx))

	require.Empty(t, f.uc.CurrentSessionID())
	require.Equal(t, saved, ended)
	for id, n := range ended {
		require.Equal(t, 1, n, "session %s", id)
	}
}

func TestBrowserSessionLifecycle_WindowSignalsNeverWaitForStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testContext()
		f := newLifecycleFixture(t)
		f.expectBegin("s1")
		release := make(chan struct{})
		sealed := portmocks.NewMockSealedSnapshot(t)
		sealed.EXPECT().Flush(mock.Anything).RunAndReturn(func(context.Context) error { <-release; return nil }).Once()
		f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()

		var settled atomic.Int32
		require.True(t, f.uc.LastWindowClosing(ctx, func() { settled.Add(1) }))
		require.False(t, f.uc.LastWindowClosing(ctx, func() { t.Error("nothing to settle") }))
		synctest.Wait()

		f.snapshots.EXPECT().Unseal().Once()
		f.uc.WindowOpening(ctx)
		require.Equal(t, entity.SessionID("s2"), f.uc.CurrentSessionID(), "the new ID does not wait")
		synctest.Wait()
		require.Zero(t, settled.Load())

		// The new session reaches the store only after the old one left it.
		ended := f.expectEnd("s1")
		f.journal.EXPECT().Starting(mock.Anything, sessionWithID("s2")).Once().NotBefore(ended)
		f.repo.EXPECT().Save(mock.Anything, sessionWithID("s2")).Return(nil).Once()
		f.journal.EXPECT().Started(mock.Anything, sessionWithID("s2")).Once()
		f.snapshots.EXPECT().SetReady(entity.SessionID("s2")).Once()
		close(release)
		synctest.Wait()
		require.EqualValues(t, 1, settled.Load())
	})
}

func TestBrowserSessionLifecycle_HungSettleIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testContext()
		f := newLifecycleFixture(t)
		f.expectBegin("s1")
		release := make(chan struct{})
		sealed := portmocks.NewMockSealedSnapshot(t)
		sealed.EXPECT().Flush(mock.Anything).RunAndReturn(func(context.Context) error { <-release; return nil }).Once()
		f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()

		start := time.Now()
		var settledAfter time.Duration
		require.True(t, f.uc.LastWindowClosing(ctx, func() { settledAfter = time.Since(start) }))
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, 5*time.Second, settledAfter, "expiry may proceed")

		start = time.Now()
		require.ErrorIs(t, f.uc.Close(ctx), context.DeadlineExceeded)
		require.Equal(t, 10*time.Second, time.Since(start), "exit does not wait forever")

		f.expectEnd("s1")
		close(release)
		synctest.Wait()
	})
}

func TestBrowserSessionLifecycle_QuittingSavesNowAndEndsAtClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testContext()
		f := newLifecycleFixture(t)
		sealed := portmocks.NewMockSealedSnapshot(t)
		f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
		started := f.expectBegin("s1") // Never saved before: its row comes first.
		sealed.EXPECT().Flush(mock.Anything).Return(nil).Once().NotBefore(started)

		f.uc.Quitting(ctx)
		f.uc.Quitting(ctx)
		synctest.Wait()
		sealed.AssertExpectations(t)
		require.Equal(t, entity.SessionID("s1"), f.uc.CurrentSessionID(), "not ended: a later crash must be detected")
		require.False(t, f.uc.Resume())

		f.expectEnd("s1")
		require.NoError(t, f.uc.Close(ctx))
	})
}

func TestBrowserSessionLifecycle_CloseSavesWhatQuittingCouldNot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testContext()
		f := newLifecycleFixture(t)
		sealed := portmocks.NewMockSealedSnapshot(t)
		f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
		f.expectBegin("s1")
		sealed.EXPECT().Flush(mock.Anything).Return(errors.New("database is locked")).Once()
		f.uc.Quitting(ctx)
		synctest.Wait()

		sealed.EXPECT().Flush(mock.Anything).Return(nil).Once()
		f.expectEnd("s1")
		require.NoError(t, f.uc.Close(ctx))
	})
}

func TestBrowserSessionLifecycle_WindowClosedWhileQuittingKeepsSealedState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testContext()
		f := newLifecycleFixture(t)
		sealed := portmocks.NewMockSealedSnapshot(t)
		f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(sealed).Once()
		f.expectBegin("s1")
		sealed.EXPECT().Flush(mock.Anything).Return(nil).Once()
		f.expectEnd("s1")
		f.uc.Quitting(ctx)
		require.True(t, f.uc.LastWindowClosing(ctx, func() {}))
		synctest.Wait()
		require.NoError(t, f.uc.Close(ctx))
	})
}

func TestBrowserSessionLifecycle_HungStoreAtQuitIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testContext()
		f := newLifecycleFixture(t)
		f.journal.EXPECT().Starting(mock.Anything, sessionWithID("s1")).Once()
		f.journal.EXPECT().Ended(mock.Anything, sessionWithID("s1")).Maybe()
		hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		f.repo.EXPECT().Save(mock.Anything, mock.Anything).
			RunAndReturn(func(ctx context.Context, _ *entity.Session) error { return hang(ctx) }).Once()
		f.repo.EXPECT().MarkEnded(mock.Anything, mock.Anything, mock.Anything).
			RunAndReturn(func(ctx context.Context, _ entity.SessionID, _ time.Time) error { return hang(ctx) }).Maybe()
		f.snapshots.EXPECT().Seal(entity.SessionID("s1")).Return(portmocks.NewMockSealedSnapshot(t)).Once()
		start := time.Now()
		f.uc.Quitting(ctx)
		require.Zero(t, time.Since(start), "the UI thread does not wait")
		synctest.Wait()
		_ = f.uc.Close(ctx)
		require.LessOrEqual(t, time.Since(start), 10*time.Second)
	})
}

func TestBrowserSessionLifecycle_SlowDatabaseOpenKeepsSessionSaved(t *testing.T) {
	for name, reopened := range map[string]bool{"startup": false, "reopen": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := testContext()
				f := newLifecycleFixture(t)
				id := entity.SessionID("s1")
				// Opening the database ignores the context; the write after it does not.
				slow := func(ctx context.Context, _ *entity.Session) error { time.Sleep(time.Minute); return ctx.Err() }
				if reopened {
					// The closed session was never saved: it takes the slow open.
					f.snapshots.EXPECT().Seal(id).Return(nil).Once()
					require.True(t, f.uc.Retire())
					f.snapshots.EXPECT().Unseal().Once()
					require.True(t, f.uc.Resume())
					f.expectEnd(id)
					f.journal.EXPECT().Starting(mock.Anything, sessionWithID(id)).Once()
					f.repo.EXPECT().Save(mock.Anything, sessionWithID(id)).RunAndReturn(slow).Once()
					f.journal.EXPECT().Started(mock.Anything, sessionWithID(id)).Once()
					id = "s2"
				}
				f.journal.EXPECT().Starting(mock.Anything, sessionWithID(id)).Once()
				f.repo.EXPECT().Save(mock.Anything, sessionWithID(id)).RunAndReturn(slow).Once()
				f.journal.EXPECT().Started(mock.Anything, sessionWithID(id)).Once()
				f.snapshots.EXPECT().SetReady(id).Once()
				require.NoError(t, f.uc.Activate(ctx))
			})
		})
	}
}
