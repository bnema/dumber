package usecase

import (
	"context"
	"errors"
	"sync"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
)

// BrowserSessionLifecycleUseCase decides which browser session is current while
// one process may serve several of them in turn.
//
// Retire and Resume are the window transitions. They only change memory, so the
// UI thread can call them. Activate, Settle and Close do the database work, one
// at a time, and always finish the retired sessions before starting another.
type BrowserSessionLifecycleUseCase struct {
	lifetime   *BrowserSessionLifetimeUseCase
	journal    port.BrowserSessionJournal
	newSession func() *entity.Session

	// transitions orders Retire, Resume and Close. It is held while calling the
	// snapshot service; mu never is, because that service reads the current ID.
	transitions sync.Mutex
	// work serializes everything that touches the session store.
	work sync.Mutex

	mu        sync.RWMutex
	snapshots port.SessionSnapshots
	current   *managedSession
	retired   []*managedSession
	closed    bool
}

var _ port.CurrentSessionProvider = (*BrowserSessionLifecycleUseCase)(nil)

// managedSession is one session of this process. session, sealed and endedAt are
// set under mu before the store work reads them; the rest belongs to that work.
type managedSession struct {
	session *entity.Session
	sealed  port.SealedSnapshot
	endedAt time.Time

	begun    bool
	beginErr error
	lease    *BrowserSessionLease
	flushed  bool
	recorded bool
}

// NewBrowserSessionLifecycleUseCase starts with first as the current session; its
// row is written by the first Activate. newSession builds each later session.
func NewBrowserSessionLifecycleUseCase(
	lifetime *BrowserSessionLifetimeUseCase,
	journal port.BrowserSessionJournal,
	first *entity.Session,
	newSession func() *entity.Session,
) *BrowserSessionLifecycleUseCase {
	return &BrowserSessionLifecycleUseCase{
		lifetime:   lifetime,
		journal:    journal,
		newSession: newSession,
		current:    &managedSession{session: first},
	}
}

// BindSnapshots attaches the snapshot service, which the UI creates later than
// the first session.
func (uc *BrowserSessionLifecycleUseCase) BindSnapshots(snapshots port.SessionSnapshots) {
	uc.mu.Lock()
	defer uc.mu.Unlock()
	uc.snapshots = snapshots
}

// CurrentSessionID implements port.CurrentSessionProvider.
func (uc *BrowserSessionLifecycleUseCase) CurrentSessionID() entity.SessionID {
	uc.mu.RLock()
	defer uc.mu.RUnlock()
	if uc.current == nil {
		return ""
	}
	return uc.current.session.ID
}

// Retire closes the current session to further changes. Call it on the UI thread
// just before the last window is torn down, then run Settle in the background.
// It does nothing when no session is current.
func (uc *BrowserSessionLifecycleUseCase) Retire() {
	uc.transitions.Lock()
	defer uc.transitions.Unlock()

	uc.mu.RLock()
	current, snapshots, closed := uc.current, uc.snapshots, uc.closed
	uc.mu.RUnlock()
	if current == nil || closed {
		return
	}
	var sealed port.SealedSnapshot
	if snapshots != nil {
		sealed = snapshots.Seal(current.session.ID)
	}

	uc.mu.Lock()
	defer uc.mu.Unlock()
	current.sealed = sealed
	current.endedAt = time.Now()
	uc.retired = append(uc.retired, current)
	uc.current = nil
}

// Resume makes sure a session is current and returns its ID. Call it before a new
// window can change any state, then run Activate in the background. It returns ""
// once the process is closing.
func (uc *BrowserSessionLifecycleUseCase) Resume() entity.SessionID {
	uc.transitions.Lock()
	defer uc.transitions.Unlock()

	uc.mu.Lock()
	if uc.closed {
		uc.mu.Unlock()
		return ""
	}
	if uc.current != nil {
		id := uc.current.session.ID
		uc.mu.Unlock()
		return id
	}
	session := uc.newSession()
	uc.current = &managedSession{session: session}
	snapshots := uc.snapshots
	uc.mu.Unlock()

	if snapshots != nil {
		snapshots.Unseal()
	}
	return session.ID
}

// Activate settles the retired sessions, then saves the current one and lets its
// snapshots be written. A session is saved once: later calls return the first
// result. When saving fails, no snapshot is written for that session.
func (uc *BrowserSessionLifecycleUseCase) Activate(ctx context.Context) error {
	uc.work.Lock()
	defer uc.work.Unlock()
	// A session that could not be ended is logged and kept for a later try: it must
	// not prevent the next one from starting.
	_ = uc.settleRetired(ctx)

	uc.mu.RLock()
	current, snapshots := uc.current, uc.snapshots
	uc.mu.RUnlock()
	if current == nil {
		return nil
	}
	if err := uc.begin(ctx, current); err != nil {
		return err
	}
	if snapshots != nil {
		snapshots.SetReady(current.session.ID)
	}
	return nil
}

// Settle writes the final snapshot of each retired session and ends it. A session
// that could not be ended is tried again by the next Activate, Settle or Close.
func (uc *BrowserSessionLifecycleUseCase) Settle(ctx context.Context) error {
	uc.work.Lock()
	defer uc.work.Unlock()
	return uc.settleRetired(ctx)
}

// Close ends every session of the process. No session can start afterwards.
func (uc *BrowserSessionLifecycleUseCase) Close(ctx context.Context) error {
	uc.transitions.Lock()
	uc.mu.Lock()
	uc.closed = true
	if uc.current != nil {
		uc.current.endedAt = time.Now()
		uc.retired = append(uc.retired, uc.current)
		uc.current = nil
	}
	uc.mu.Unlock()
	uc.transitions.Unlock()

	return uc.Settle(ctx)
}

func (uc *BrowserSessionLifecycleUseCase) settleRetired(ctx context.Context) error {
	uc.mu.Lock()
	pending := uc.retired
	uc.retired = nil
	uc.mu.Unlock()

	var failed []*managedSession
	var errs []error
	for _, s := range pending {
		if err := uc.end(ctx, s); err != nil {
			logging.FromContext(ctx).Error().Err(err).
				Str("session_id", string(s.session.ID)).Msg("failed to end browser session")
			failed = append(failed, s)
			errs = append(errs, err)
		}
	}

	uc.mu.Lock()
	uc.retired = append(failed, uc.retired...)
	uc.mu.Unlock()
	return errors.Join(errs...)
}

func (uc *BrowserSessionLifecycleUseCase) begin(ctx context.Context, s *managedSession) error {
	if s.begun {
		return s.beginErr
	}
	s.begun = true
	// The only attempt to save the session must survive a caller that gives up.
	ctx = context.WithoutCancel(ctx)
	uc.journal.Starting(ctx, s.session)
	s.lease, s.beginErr = uc.lifetime.Begin(ctx, s.session)
	if s.beginErr == nil {
		uc.journal.Started(ctx, s.session)
	}
	return s.beginErr
}

// end records a session that never reached the store first, so a very short run
// still appears in the history.
func (uc *BrowserSessionLifecycleUseCase) end(ctx context.Context, s *managedSession) error {
	if uc.begin(ctx, s) == nil && s.sealed != nil && !s.flushed {
		if err := s.sealed.Flush(ctx); err != nil {
			logging.FromContext(ctx).Error().Err(err).
				Str("session_id", string(s.session.ID)).Msg("failed to save final session snapshot")
		} else {
			s.flushed = true
		}
	}
	err := uc.lifetime.End(ctx, s.session.ID, s.lease, s.endedAt)
	s.lease = nil
	if !s.recorded {
		s.recorded = true
		uc.journal.Ended(ctx, s.session)
	}
	return err
}
