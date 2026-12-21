package snapshot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
)

const (
	defaultSnapshotIntervalMs = 5000
	maxFKRetries              = 3
	fkRetryDelay              = 100 * time.Millisecond

	// runningCaptureWait bounds how long a final save waits for the capture of a save
	// that was running at the seal. A capture made while the windows existed is handed
	// over within moments; one still waiting for the UI thread can only miss them.
	runningCaptureWait = 100 * time.Millisecond
)

// Compile-time interface check.
var _ port.SnapshotService = (*Service)(nil)

// Compile-time drain boundary check.
var _ port.PersistenceDrain = (*Service)(nil)

// Compile-time session rotation check.
var _ port.SessionSnapshots = (*Service)(nil)

// Service handles debounced session state snapshots.
type Service struct {
	snapshotUC *usecase.SnapshotSessionUseCase
	provider   port.WindowStateProvider
	interval   time.Duration
	retries    int
	retryDelay time.Duration

	mu       sync.Mutex
	timer    *time.Timer
	timerGen uint64
	// stopped latches Stop: no new debounce work schedules afterwards.
	stopped bool
	dirty   bool
	ready   bool // true when session is persisted to DB and snapshots can be saved
	ctx     context.Context
	cancel  context.CancelFunc

	// sealed rejects changes while no session owns the windows. epoch moves
	// whenever the session does, so a save claimed for an earlier session can
	// tell that its capture may belong to another one.
	sealed bool
	epoch  uint64
	// writing holds one token and orders database writes: a save that passed its
	// epoch check finishes before the sealed snapshot of the same session is written.
	writing chan struct{}

	// Drain boundary for the residency quiescence contract. inflight
	// counts an executing capture/database save; lastErr records the
	// terminal failure of the most recent save while dirty is preserved
	// for reporting and later retry. Failed writes are settled-but-failed:
	// the drain terminates instead of looping forever on dirty.
	inflight  atomic.Int32
	running   []*runningSave // the saves counted by inflight, oldest first
	lastErr   error
	onSettled []func()
}

// NewService creates a new snapshot service.
func NewService(
	snapshotUC *usecase.SnapshotSessionUseCase,
	provider port.WindowStateProvider,
	intervalMs int,
) *Service {
	if intervalMs <= 0 {
		intervalMs = defaultSnapshotIntervalMs
	}
	return &Service{
		snapshotUC: snapshotUC,
		provider:   provider,
		interval:   time.Duration(intervalMs) * time.Millisecond,
		retries:    maxFKRetries,
		retryDelay: fkRetryDelay,
		writing:    make(chan struct{}, 1),
	}
}

// Start begins watching for dirty state.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.ctx, s.cancel = context.WithCancel(ctx)
	logging.FromContext(ctx).Debug().Dur("interval", s.interval).Msg("snapshot service started")
}

// SetReady marks the service as ready to save snapshots of the session.
// Call this after the session has been persisted to the database
// to avoid FK constraint violations. A late call for a session that is no
// longer the current one is ignored.
func (s *Service) SetReady(id entity.SessionID) {
	s.mu.Lock()
	if s.sealed || s.provider.GetSessionID() != id {
		s.mu.Unlock()
		return
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.ready = true
	dirty := s.dirty
	ctx := s.ctx
	s.mu.Unlock()

	if !dirty || ctx == nil {
		return
	}

	go func() {
		if err := s.saveSnapshot(ctx); err != nil {
			logging.FromContext(ctx).Error().Err(err).Msg("failed to save pending session snapshot after ready")
		}
	}()
}

// runningSave is a save between its claim and its end.
type runningSave struct {
	captured chan struct{}          // closed when input is final
	input    *usecase.SnapshotInput // nil when nothing usable was captured
	done     chan struct{}          // closed when the save ended
	saved    bool                   // set before done is closed
}

// Seal implements port.SessionSnapshots. Saves scheduled or running for the
// session are dropped, so the capture made here covers their changes. The windows
// may already be torn down, though. When their latest change is with a running save,
// a capture without tabs says nothing new: the state of that save stays the final one.
func (s *Service) Seal(id entity.SessionID) port.SealedSnapshot {
	s.mu.Lock()
	if s.sealed || s.stopped {
		s.mu.Unlock()
		return &sealedSnapshot{service: s}
	}
	dirty, running := s.dirty, slices.Clone(s.running)
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerGen++
	s.epoch++
	s.sealed = true
	s.dirty = false
	s.ready = false
	s.lastErr = nil
	s.mu.Unlock()

	if !dirty && len(running) == 0 {
		return &sealedSnapshot{service: s}
	}
	input, ok := s.capture(id)
	if !dirty && (!ok || !hasTabs(&input)) {
		return &sealedSnapshot{service: s, running: running}
	}
	if !ok {
		return &sealedSnapshot{service: s, err: port.ErrSnapshotUnavailable}
	}
	return &sealedSnapshot{service: s, input: &input}
}

// Unseal implements port.SessionSnapshots.
func (s *Service) Unseal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.sealed {
		return
	}
	s.epoch++
	s.sealed = false
}

// sealedSnapshot owns the final state of one session, so writing it never
// depends on the session the service follows by then.
type sealedSnapshot struct {
	service *Service
	input   *usecase.SnapshotInput
	running []*runningSave // holds the final state when input is nil
	err     error
}

// Flush implements port.SealedSnapshot. It does not count as service activity: the
// session lifecycle waits for it, with its own limit.
func (f *sealedSnapshot) Flush(ctx context.Context) error {
	if len(f.running) > 0 {
		return f.flushRunning(ctx)
	}
	if f.input == nil {
		return f.err
	}
	return f.write(ctx, f.input)
}

// flushRunning lets the newest running save that captured tabs finish, and writes its
// state again if that save failed or was dropped.
func (f *sealedSnapshot) flushRunning(ctx context.Context) error {
	waitCtx, cancel := context.WithTimeout(ctx, runningCaptureWait)
	defer cancel()
	for _, save := range slices.Backward(f.running) {
		select {
		case <-save.captured:
		case <-waitCtx.Done():
			// A newer save may have used up the wait: this one can still be ready.
			select {
			case <-save.captured:
			default:
				continue
			}
		}
		if !hasTabs(save.input) {
			continue
		}
		select {
		case <-save.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		if save.saved {
			return nil
		}
		return f.write(ctx, save.input)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return port.ErrSnapshotUnavailable
}

func (f *sealedSnapshot) write(ctx context.Context, input *usecase.SnapshotInput) error {
	s := f.service
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	return s.executeWithRetry(ctx, *input)
}

func hasTabs(input *usecase.SnapshotInput) bool {
	if input == nil {
		return false
	}
	if input.TabList != nil && input.TabList.Count() > 0 {
		return true
	}
	return slices.ContainsFunc(input.Windows, func(w entity.WindowTabListState) bool {
		return w.Tabs != nil && w.Tabs.Count() > 0
	})
}

// Stop stops the service. When the session was sealed, its final state is already
// captured and written by the session lifecycle: Stop returns at once, because a
// save still running may need the calling thread for its capture. Otherwise Stop
// saves the final state, then joins a running save within a bounded wait.
// Latching stopped also prevents any later debounce from scheduling work
// on the dead service.
func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.stopped = true
	sealed := s.sealed
	s.mu.Unlock()
	if sealed {
		return nil
	}

	// Final save on shutdown
	err := s.SaveNow(ctx)
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if waitErr := s.WaitSettled(drainCtx); waitErr != nil {
		logging.FromContext(ctx).Warn().Err(waitErr).Msg("snapshot drain did not settle before shutdown")
	}
	return err
}

// MarkDirty signals that state has changed.
// Debounces saves to avoid excessive DB writes. It is a no-op after Stop
// so shutdown never resurrects debounce work on the dead service.
func (s *Service) MarkDirty() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.markDirtyLocked()
}

// retryLater schedules another save unless the session changed since epoch.
func (s *Service) retryLater(epoch uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch == epoch {
		s.markDirtyLocked()
	}
}

func (s *Service) markDirtyLocked() {
	if s.stopped || s.sealed {
		return
	}
	s.dirty = true

	// Reset or create timer
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timerGen++
	gen := s.timerGen
	s.timer = time.AfterFunc(s.interval, func() {
		s.mu.Lock()
		// Retire the owning timer as it fires: a non-nil timer means
		// debounce work is outstanding, so leaving it set would strand
		// the drain after the save settles. The generation check keeps
		// a superseded timer from clearing its replacement, and a
		// superseded or stopped timer saves nothing: the replacement
		// timer or Stop's own final save owns that work.
		if s.timerGen != gen || s.stopped {
			if s.timerGen == gen {
				s.timer = nil
			}
			s.mu.Unlock()
			return
		}
		s.timer = nil
		ctx := s.ctx
		s.mu.Unlock()

		if ctx == nil {
			return
		}

		if err := s.saveSnapshot(ctx); err != nil {
			logging.FromContext(ctx).Error().Err(err).Msg("failed to save session snapshot")
		}
	})
}

// SaveNow forces immediate save (for shutdown).
func (s *Service) SaveNow(ctx context.Context) error {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	dirty := s.dirty
	s.mu.Unlock()

	if !dirty {
		return nil
	}

	return s.saveSnapshot(ctx)
}

func (s *Service) saveSnapshot(ctx context.Context) error {
	s.mu.Lock()
	ready := s.ready
	if !ready {
		// Don't clear dirty if not ready - keep pending snapshot for later
		s.mu.Unlock()
		return nil
	}
	// Claim the dirty work atomically: concurrent timer and SaveNow paths
	// serialize here, so exactly one save runs and shutdown joins rather
	// than duplicates the active save.
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	// Only clear dirty when we're actually going to save
	s.dirty = false
	s.lastErr = nil
	epoch := s.epoch
	save := &runningSave{captured: make(chan struct{}), done: make(chan struct{})}
	s.running = append(s.running, save)
	s.inflight.Add(1)
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.running = slices.DeleteFunc(s.running, func(r *runningSave) bool { return r == save })
		s.inflight.Add(-1)
		s.mu.Unlock()
		close(save.done)
		s.notifyIfSettled()
	}()

	sessionID, input, ok := s.captureRunning(epoch, save)
	if sessionID == "" {
		s.retryLater(epoch)
		return nil
	}
	if !ok {
		s.retryLater(epoch)
		logging.FromContext(ctx).Warn().Msg("window snapshot unavailable; keeping session snapshot dirty")
		return nil
	}

	if err := s.acquireWrite(ctx); err != nil {
		s.failSave(epoch, err)
		return err
	}
	defer s.releaseWrite()
	if !s.inEpoch(epoch) {
		logging.FromContext(ctx).Debug().Str("session_id", string(sessionID)).
			Msg("dropped snapshot of a session that no longer owns the windows")
		return nil
	}
	if err := s.executeWithRetry(ctx, input); err != nil {
		s.failSave(epoch, err)
		return err
	}
	save.saved = true

	return nil
}

// captureRunning captures the windows for a running save and hands the result to a
// seal made meanwhile. No window opens while the service is sealed, so the capture
// belongs to the save's session until the service is unsealed.
func (s *Service) captureRunning(epoch uint64, save *runningSave) (entity.SessionID, usecase.SnapshotInput, bool) {
	defer close(save.captured)
	sessionID := s.provider.GetSessionID()
	if sessionID == "" {
		return "", usecase.SnapshotInput{}, false
	}
	input, ok := s.capture(sessionID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok && (s.epoch == epoch || s.sealed && s.epoch == epoch+1) {
		save.input = &input
	}
	return sessionID, input, ok
}

func (s *Service) acquireWrite(ctx context.Context) error {
	select {
	case s.writing <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) releaseWrite() { <-s.writing }

func (s *Service) inEpoch(epoch uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch == epoch
}

// failSave keeps the work dirty for a later retry and records why it failed,
// unless the session changed meanwhile: its sealed snapshot owns that work.
func (s *Service) failSave(epoch uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != epoch {
		return
	}
	s.dirty = true
	s.lastErr = err
}

// capture reads the windows for one snapshot of the session. It reports false
// when they are truly unavailable, not merely empty: a nil window list with no
// active index.
func (s *Service) capture(sessionID entity.SessionID) (usecase.SnapshotInput, bool) {
	windows, activeWindowIndex := s.provider.GetWindowSnapshotState()
	if windows == nil && activeWindowIndex < 0 {
		return usecase.SnapshotInput{}, false
	}
	if windows == nil {
		windows = make([]entity.WindowTabListState, 0)
	}
	input := usecase.SnapshotInput{
		SessionID:         sessionID,
		Windows:           windows,
		ActiveWindowIndex: activeWindowIndex,
	}
	// single window with WindowID == "" is legacy v1 sentinel; populate TabList and clear Windows/ActiveWindowIndex.
	if len(windows) == 1 && windows[0].WindowID == "" {
		input.Windows = nil
		input.ActiveWindowIndex = 0
		input.TabList = windows[0].Tabs
	}
	return input, true
}

// Active reports whether snapshot work is outstanding: pending debounce,
// an armed timer, or an in-flight capture/database save. A terminally
// failed save is settled-but-failed: dirty is preserved for reporting and
// later retry while lastErr records it, so the drain always terminates and
// never loops forever merely because dirty remains set.
func (s *Service) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight.Load() > 0 {
		return true
	}
	if s.stopped {
		return false // Nothing can start a save anymore.
	}
	if s.timer != nil {
		return true
	}
	if !s.dirty {
		return false
	}
	return s.lastErr == nil
}

// LastError returns the terminal error of the most recent save, or nil.
// Dirty is preserved alongside it for reporting and later retry.
func (s *Service) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// OnSettled registers a callback invoked when the service reaches a
// settled state after a save completes. Callbacks run on the completing
// goroutine and must be non-blocking; the UI wraps them with GTK dispatch.
// There is no unsubscribe; services are process-lifetime owners.
func (s *Service) OnSettled(fn func()) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onSettled = append(s.onSettled, fn)
}

// WaitSettled blocks until no snapshot work is outstanding or ctx ends.
// It reports ctx.Err() on expiry so shutdown never waits forever. It must
// never be called on the GTK thread when capture dispatches there.
func (s *Service) WaitSettled(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !s.Active() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) notifyIfSettled() {
	if s.Active() {
		return
	}
	s.mu.Lock()
	callbacks := append([]func(){}, s.onSettled...)
	s.mu.Unlock()
	for _, fn := range callbacks {
		fn()
	}
}

func (s *Service) executeWithRetry(ctx context.Context, input usecase.SnapshotInput) error {
	log := logging.FromContext(ctx)
	maxAttempts := s.retries + 1

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := s.snapshotUC.Execute(ctx, input); err != nil {
			lastErr = err
			if !isTransientFKError(err) || attempt == maxAttempts {
				if attempt == maxAttempts && isTransientFKError(err) {
					log.Error().
						Err(err).
						Str("session_id", string(input.SessionID)).
						Int("attempts", maxAttempts).
						Msg("snapshot save retries exhausted after transient fk violation")
				}
				return err
			}

			log.Warn().
				Err(err).
				Str("session_id", string(input.SessionID)).
				Int("attempt", attempt).
				Int("max_attempts", maxAttempts).
				Dur("retry_delay", s.retryDelay).
				Msg("transient fk violation while saving snapshot; retrying")

			if waitErr := waitForRetry(ctx, s.retryDelay); waitErr != nil {
				return fmt.Errorf("waiting to retry snapshot save: %w", waitErr)
			}
			continue
		}

		return nil
	}

	return lastErr
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isTransientFKError(err error) bool {
	// SQLite-specific transient FK detection:
	// we match case-insensitive "foreign key" text from wrapped driver errors.
	// Message wording may vary across SQLite versions/wrappers; adjust this check
	// if transient FK retries stop matching expected failures in production logs.
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "foreign key")
}
