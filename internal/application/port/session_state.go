package port

import (
	"context"

	"bnema.dev/dumber/internal/domain/entity"
)

// WindowStateProvider provides window-scoped browser state for v2 snapshots.
// Implemented by the UI layer and consumed by the snapshot service.
type WindowStateProvider interface {
	// GetWindowSnapshotState returns the ordered window tab lists and active window index atomically.
	GetWindowSnapshotState() ([]entity.WindowTabListState, int)
	// GetWindowTabLists returns the ordered list of windows with their tab lists.
	// For consistent reads alongside GetActiveWindowIndex, prefer GetWindowSnapshotState.
	GetWindowTabLists() []entity.WindowTabListState
	// GetActiveWindowIndex returns the index of the currently focused window.
	// For consistent reads alongside GetWindowTabLists, prefer GetWindowSnapshotState.
	GetActiveWindowIndex() int
	// GetSessionID returns the current session ID.
	GetSessionID() entity.SessionID
}

// SnapshotService manages debounced session-state snapshots.
type SnapshotService interface {
	// Start begins the snapshot service with the given context.
	Start(ctx context.Context)
	// Stop stops the service and saves the final state.
	Stop(ctx context.Context) error
	// SetReady marks the service as ready to save snapshots of the session.
	// Call this after the session has been persisted to the database. It is
	// ignored when that session is no longer the current one.
	SetReady(id entity.SessionID)
	// MarkDirty signals that session state has changed and should be saved.
	MarkDirty()
	// SaveNow forces an immediate save (e.g. for shutdown).
	SaveNow(ctx context.Context) error
}
