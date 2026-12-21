package usecase

import (
	"context"
	"fmt"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
)

// RestoreReopenedSessionUseCase finds what auto-restore shows when a window opens
// again in a process that outlived its last window.
type RestoreReopenedSessionUseCase struct {
	windows port.BrowserSessionWindows
	current port.CurrentSessionProvider
	last    *GetLastRestorableSessionUseCase
}

// NewRestoreReopenedSessionUseCase creates a RestoreReopenedSessionUseCase.
func NewRestoreReopenedSessionUseCase(
	windows port.BrowserSessionWindows,
	current port.CurrentSessionProvider,
	last *GetLastRestorableSessionUseCase,
) *RestoreReopenedSessionUseCase {
	return &RestoreReopenedSessionUseCase{windows: windows, current: current, last: last}
}

// Execute waits until the closed session is ended, then returns the state of the
// last restorable session, or nil when there is none. When the closed session cannot
// be ended it fails rather than restoring an older one. It must not run on the UI
// thread.
func (uc *RestoreReopenedSessionUseCase) Execute(ctx context.Context) (*entity.SessionState, error) {
	if err := uc.windows.AwaitSettled(ctx); err != nil {
		return nil, fmt.Errorf("end the previous session: %w", err)
	}
	output, err := uc.last.Execute(ctx, GetLastRestorableSessionInput{
		ExcludeSessionID:  uc.current.CurrentSessionID(),
		IncludeWindowTabs: true,
	})
	if err != nil {
		return nil, fmt.Errorf("find the last session: %w", err)
	}
	return output.State, nil
}
