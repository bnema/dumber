package usecase

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
)

const (
	// sessionSettleLimit bounds how long ending a session may delay idle expiry.
	sessionSettleLimit = 5 * time.Second
	// sessionCloseWait bounds how long process exit waits for the store, and how long
	// the only attempt to save a session row may take at quit.
	sessionCloseWait = 10 * time.Second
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
	// work holds one token: its owner is the only one touching the session store.
	work chan struct{}

	mu        sync.RWMutex
	snapshots port.SessionSnapshots
	current   *managedSession
	retired   []*managedSession
	closed    bool
}

var (
	_ port.CurrentSessionProvider = (*BrowserSessionLifecycleUseCase)(nil)
	_ port.BrowserSessionWindows  = (*BrowserSessionLifecycleUseCase)(nil)
)

// managedSession is one session of this process. session never changes, sealed is
// guarded by mu, and endedAt is set under mu before the session is retired. The rest
// belongs to the store work.
type managedSession struct {
	session *entity.Session
	sealed  port.SealedSnapshot
	endedAt time.Time

	begun    bool
	beginErr error
	lease    *BrowserSessionLease
	flushed  bool
	ended    bool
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
		work:       make(chan struct{}, 1),
		current:    &managedSession{session: first},
	}
}

// BindSnapshots implements port.BrowserSessionWindows.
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

// WindowOpening implements port.BrowserSessionWindows.
func (uc *BrowserSessionLifecycleUseCase) WindowOpening(ctx context.Context) {
	if !uc.Resume() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		if err := uc.Activate(ctx); err != nil {
			logging.FromContext(ctx).Error().Err(err).
				Msg("failed to start a browser session for the reopened window; it will not be saved")
		}
	}()
}

// LastWindowClosing implements port.BrowserSessionWindows.
func (uc *BrowserSessionLifecycleUseCase) LastWindowClosing(ctx context.Context, settled func()) bool {
	if !uc.Retire() {
		return false
	}
	settleCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), sessionSettleLimit)
	context.AfterFunc(settleCtx, func() {
		if errors.Is(settleCtx.Err(), context.DeadlineExceeded) {
			logging.FromContext(ctx).Warn().Dur("limit", sessionSettleLimit).
				Msg("ending the browser session takes too long; it is tried again at exit")
		}
		settled()
	})
	go func() {
		defer finish()
		_ = uc.Settle(settleCtx) // Logged per session, and kept for a later try.
	}()
	return true
}

// Quitting implements port.BrowserSessionWindows. The session is not ended here: a
// crash during the rest of the shutdown must still be detected at the next start.
func (uc *BrowserSessionLifecycleUseCase) Quitting(ctx context.Context) {
	if !uc.sealCurrent() {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionSettleLimit)
	go func() {
		defer cancel()
		if err := uc.saveCurrent(ctx); err != nil {
			logging.FromContext(ctx).Warn().Err(err).Msg("final session snapshot not saved yet; it is tried again at exit")
		}
	}()
}

// sealCurrent takes the final state of the current session and reports whether it
// did. The session stays current.
func (uc *BrowserSessionLifecycleUseCase) sealCurrent() bool {
	uc.transitions.Lock()
	defer uc.transitions.Unlock()

	uc.mu.RLock()
	current, snapshots, closed := uc.current, uc.snapshots, uc.closed
	uc.mu.RUnlock()
	if current == nil || snapshots == nil || closed || current.sealed != nil {
		return false
	}
	sealed := snapshots.Seal(current.session.ID)

	uc.mu.Lock()
	defer uc.mu.Unlock()
	current.sealed = sealed
	return true
}

func (uc *BrowserSessionLifecycleUseCase) saveCurrent(ctx context.Context) error {
	uc.mu.RLock()
	current := uc.current
	uc.mu.RUnlock()
	if current == nil {
		return nil // Close already owns it.
	}
	if err := uc.acquireWork(ctx); err != nil {
		return err
	}
	defer uc.releaseWork()
	if err := uc.begin(ctx, current, sessionCloseWait); err != nil {
		return err
	}
	return uc.flushSealed(ctx, current)
}

// AwaitSettled implements port.BrowserSessionWindows.
func (uc *BrowserSessionLifecycleUseCase) AwaitSettled(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, sessionSettleLimit)
	defer cancel()
	return uc.Settle(ctx)
}

// Retire closes the current session to further changes and reports whether there
// was one. Call it on the UI thread just before the last window is torn down, then
// run Settle in the background.
func (uc *BrowserSessionLifecycleUseCase) Retire() bool {
	uc.transitions.Lock()
	defer uc.transitions.Unlock()

	uc.mu.RLock()
	current, snapshots, closed := uc.current, uc.snapshots, uc.closed
	uc.mu.RUnlock()
	if current == nil || closed {
		return false
	}
	sealed := current.sealed // Set when the process is quitting.
	if sealed == nil && snapshots != nil {
		sealed = snapshots.Seal(current.session.ID)
	}

	uc.mu.Lock()
	defer uc.mu.Unlock()
	current.sealed = sealed
	current.endedAt = time.Now()
	uc.retired = append(uc.retired, current)
	uc.current = nil
	return true
}

// Resume makes sure a session is current and reports whether it had to create one.
// Call it before a new window can change any state, then run Activate in the
// background. No session is created once the process is closing.
func (uc *BrowserSessionLifecycleUseCase) Resume() bool {
	uc.transitions.Lock()
	defer uc.transitions.Unlock()

	uc.mu.Lock()
	if uc.closed || uc.current != nil {
		uc.mu.Unlock()
		return false
	}
	uc.current = &managedSession{session: uc.newSession()}
	snapshots := uc.snapshots
	uc.mu.Unlock()

	if snapshots != nil {
		snapshots.Unseal()
	}
	return true
}

// Activate settles the retired sessions, then saves the current one and lets its
// snapshots be written. A session is saved once: later calls return the first
// result. When saving fails, no snapshot is written for that session.
func (uc *BrowserSessionLifecycleUseCase) Activate(ctx context.Context) error {
	if err := uc.acquireWork(ctx); err != nil {
		return err
	}
	defer uc.releaseWork()
	// A session that could not be ended is logged and kept for a later try: it must
	// not prevent the next one from starting.
	_ = uc.settleRetired(ctx, 0)

	uc.mu.RLock()
	current, snapshots := uc.current, uc.snapshots
	uc.mu.RUnlock()
	if current == nil {
		return nil
	}
	if err := uc.begin(ctx, current, 0); err != nil {
		return err
	}
	if snapshots != nil {
		snapshots.SetReady(current.session.ID)
	}
	return nil
}

// Settle writes the final snapshot of each retired session and ends it. A session
// that could not be saved or ended is tried again by the next Activate, Settle or Close.
func (uc *BrowserSessionLifecycleUseCase) Settle(ctx context.Context) error {
	if err := uc.acquireWork(ctx); err != nil {
		return err
	}
	defer uc.releaseWork()
	return uc.settleRetired(ctx, 0)
}

// acquireWork takes the store token. A free token is taken even when ctx is done,
// so a caller that gave up still records its session.
func (uc *BrowserSessionLifecycleUseCase) acquireWork(ctx context.Context) error {
	select {
	case uc.work <- struct{}{}:
		return nil
	default:
	}
	select {
	case uc.work <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (uc *BrowserSessionLifecycleUseCase) releaseWork() { <-uc.work }

// Close ends every session of the process. No session can start afterwards. A store
// that hangs cannot hold the process: Close then gives up, and the next start finds
// the session abandoned, as after a crash.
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

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCloseWait)
	defer cancel()
	if err := uc.acquireWork(ctx); err != nil {
		logging.FromContext(ctx).Error().Err(err).Msg("browser session left open: earlier work did not finish")
		return err
	}
	defer uc.releaseWork()
	return uc.settleRetired(ctx, sessionCloseWait)
}

// settleRetired ends the retired sessions. beginLimit is the one of begin.
func (uc *BrowserSessionLifecycleUseCase) settleRetired(ctx context.Context, beginLimit time.Duration) error {
	uc.mu.Lock()
	pending := uc.retired
	uc.retired = nil
	uc.mu.Unlock()

	var failed []*managedSession
	var errs []error
	for _, s := range pending {
		if err := uc.end(ctx, s, beginLimit); err != nil {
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

// begin saves the session row, in a single attempt. Opening the database for the first
// time may be slow, and without a row no tab is saved for the whole run: only work done
// at quit sets a limit.
func (uc *BrowserSessionLifecycleUseCase) begin(ctx context.Context, s *managedSession, limit time.Duration) error {
	if s.begun {
		return s.beginErr
	}
	s.begun = true
	// The only attempt to save the session must survive a caller that gives up.
	ctx = context.WithoutCancel(ctx)
	uc.journal.Starting(ctx, s.session)
	saveCtx := ctx
	if limit > 0 {
		var cancel context.CancelFunc
		saveCtx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	s.lease, s.beginErr = uc.lifetime.Begin(saveCtx, s.session)
	if s.beginErr == nil {
		uc.journal.Started(ctx, s.session)
	}
	return s.beginErr
}

// end records a session that never reached the store first, so a very short run
// still appears in the history. After an error it can be called again: it holds the
// only copy of the final snapshot, and repeats only the steps that failed.
func (uc *BrowserSessionLifecycleUseCase) end(ctx context.Context, s *managedSession, beginLimit time.Duration) error {
	var flushErr error
	if uc.begin(ctx, s, beginLimit) == nil {
		flushErr = uc.flushSealed(ctx, s)
	}
	var endErr error
	if !s.ended {
		endErr = uc.lifetime.End(ctx, s.session.ID, s.lease, s.endedAt)
		s.lease = nil
		s.ended = endErr == nil
	}
	if !s.recorded {
		s.recorded = true
		uc.journal.Ended(ctx, s.session)
	}
	return errors.Join(flushErr, endErr)
}

func (uc *BrowserSessionLifecycleUseCase) flushSealed(ctx context.Context, s *managedSession) error {
	uc.mu.RLock()
	sealed := s.sealed
	uc.mu.RUnlock()
	if sealed == nil || s.flushed {
		return nil
	}
	err := sealed.Flush(ctx)
	if errors.Is(err, port.ErrSnapshotUnavailable) {
		// Nothing was captured: the last regular snapshot stays the final one.
		logging.FromContext(ctx).Error().Err(err).
			Str("session_id", string(s.session.ID)).Msg("final session snapshot lost")
		err = nil
	}
	if err != nil {
		return fmt.Errorf("save final session snapshot: %w", err)
	}
	s.flushed = true
	return nil
}
