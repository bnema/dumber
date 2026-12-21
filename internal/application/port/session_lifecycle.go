package port

import (
	"context"

	"bnema.dev/dumber/internal/domain/entity"
)

// CurrentSessionProvider names the browser session that owns the open windows.
// The answer changes while the process runs: ask again instead of keeping it.
type CurrentSessionProvider interface {
	// CurrentSessionID returns "" while no session is active.
	CurrentSessionID() entity.SessionID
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

// SealedSnapshot is the final state of a session that no longer has windows.
type SealedSnapshot interface {
	// Flush writes the captured state, if any. It must not run on the UI thread.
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
