package port

import (
	"context"
	"errors"

	"bnema.dev/dumber/internal/domain/entity"
)

// CurrentSessionProvider names the browser session that owns the open windows.
// The answer changes while the process runs: ask again instead of keeping it.
type CurrentSessionProvider interface {
	// CurrentSessionID returns "" while no session is active.
	CurrentSessionID() entity.SessionID
}

// BrowserSessionWindows follows the windows of the process: it saves the browser
// session at quit, and moves a process that outlives its last window from one session
// to the next. The UI reports window transitions on its own thread;
// neither call waits for the database.
type BrowserSessionWindows interface {
	// BindSnapshots attaches the snapshot service, which is created after the
	// first session.
	BindSnapshots(snapshots SessionSnapshots)
	// WindowOpening is called before a window opens while none is open.
	WindowOpening(ctx context.Context)
	// LastWindowClosing is called while the last window still has its tabs. It
	// returns false when no session is left to end. Otherwise settled is called
	// once, from another goroutine, when the session is ended or has taken too
	// long.
	LastWindowClosing(ctx context.Context, settled func()) bool
	// Quitting captures the unsaved state of the current session and saves it in the
	// background. The session stays current until the process ends it. Later changes
	// are ignored.
	Quitting(ctx context.Context)
	// AwaitSettled waits, for a limited time, until the closed sessions are ended,
	// so they can be restored. It fails when one could not be ended. It must not run
	// on the UI thread.
	AwaitSettled(ctx context.Context) error
}

// SessionSnapshots is the part of the snapshot service that follows the browser
// session from one session to the next.
type SessionSnapshots interface {
	// Seal captures the unsaved state of the session and stops every other write
	// for it, including saves already scheduled or running. It does no database
	// work. Call it on the UI thread while the session's windows still exist.
	Seal(id entity.SessionID) SealedSnapshot
	// Unseal accepts changes for a new session. They are kept until SetReady.
	Unseal()
	// SetReady allows saves for the session once its row exists. It is ignored
	// when that session is no longer the current one.
	SetReady(id entity.SessionID)
}

// ErrSnapshotUnavailable means the final state of a session could not be captured.
// Trying to write it again cannot succeed.
var ErrSnapshotUnavailable = errors.New("window state unavailable for the final session snapshot")

// SealedSnapshot is the final state of a session that no longer has windows.
type SealedSnapshot interface {
	// Flush writes the captured state, if any. It must not run on the UI thread.
	// After an error other than ErrSnapshotUnavailable it can be called again.
	Flush(ctx context.Context) error
}

// BrowserSessionJournal keeps the records that live beside the session row: its
// log file, its process marker and its crash reports.
type BrowserSessionJournal interface {
	// Starting runs before the session is saved.
	Starting(ctx context.Context, session *entity.Session)
	// Started runs once the session is saved.
	Started(ctx context.Context, session *entity.Session)
	// Ended runs after the session was ended.
	Ended(ctx context.Context, session *entity.Session)
}
