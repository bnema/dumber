package usecase

import (
	"context"
	"fmt"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
)

// AutoRestoreSessionUseCase finds the session that auto-restore shows, when the
// browser starts and when a window opens again in a process that outlived its last one.
type AutoRestoreSessionUseCase struct {
	windows port.BrowserSessionWindows
	current port.CurrentSessionProvider
	cleanup *CleanupSessionsUseCase
	last    *GetLastRestorableSessionUseCase
	profile entity.BrowserProfile
}

// NewAutoRestoreSessionUseCase creates an AutoRestoreSessionUseCase. Only sessions of
// profile, the one of this process, are considered.
func NewAutoRestoreSessionUseCase(
	windows port.BrowserSessionWindows,
	current port.CurrentSessionProvider,
	cleanup *CleanupSessionsUseCase,
	last *GetLastRestorableSessionUseCase,
	profile entity.BrowserProfile,
) *AutoRestoreSessionUseCase {
	return &AutoRestoreSessionUseCase{windows: windows, current: current, cleanup: cleanup, last: last, profile: profile}
}

// Execute returns the state of the last restorable session, or nil when there is none.
// It first waits until the sessions this process closed are ended, and ends those of
// crashed processes, so that the latest one is found. When that fails it returns an
// error rather than an older session. It must not run on the UI thread of an open window.
func (uc *AutoRestoreSessionUseCase) Execute(ctx context.Context) (*entity.SessionState, error) {
	if !uc.profile.AllowsAutoRestore() {
		return nil, nil
	}
	if err := uc.windows.AwaitSettled(ctx); err != nil {
		return nil, fmt.Errorf("end the previous session: %w", err)
	}
	current := uc.current.CurrentSessionID()
	if _, err := uc.cleanup.ReconcileActiveBrowserSessions(ctx, ReconcileActiveBrowserSessionsInput{
		CurrentSessionID: current,
	}); err != nil {
		return nil, fmt.Errorf("end crashed sessions: %w", err)
	}
	output, err := uc.last.Execute(ctx, GetLastRestorableSessionInput{
		ExcludeSessionID: current,
		Profile:          uc.profile,
	})
	if err != nil {
		return nil, fmt.Errorf("find the last session: %w", err)
	}
	return output.State, nil
}
