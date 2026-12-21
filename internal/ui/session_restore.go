package ui

import (
	"context"
	"errors"
	"fmt"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
)

// restoreSessionInNewWindows imports a snapshot into the current live session.
// Unlike startup restoration it never clears or reuses existing windows.
func (a *App) restoreSessionInNewWindows(ctx context.Context, id entity.SessionID) error {
	if a.deps == nil || a.deps.SessionRepo == nil || a.deps.SessionStateRepo == nil {
		return fmt.Errorf("session restoration unavailable")
	}
	uc := usecase.NewRestoreSessionUseCase(a.deps.SessionStateRepo, a.deps.SessionRepo)
	output, err := uc.ExecuteImport(ctx, usecase.RestoreInput{SessionID: id}, a.GetSessionID())
	if err != nil {
		return err
	}
	return a.openSessionState(ctx, output.State, nil)
}

// openSessionState opens the windows of a snapshot in the current session. The first
// one uses shell, an open window without tabs, when given. On error shell stays open
// and empty.
func (a *App) openSessionState(ctx context.Context, state *entity.SessionState, shell *browserWindow) error {
	restored := entity.WindowTabListsFromSnapshot(state, a.generateID)
	if len(restored) == 0 {
		if state.Version < entity.SessionStateVersion {
			return fmt.Errorf("restored session contains no windows")
		}
		restored = []entity.WindowTabListState{{Tabs: entity.NewTabList()}}
	}
	windows := make([]*browserWindow, 0, len(restored))
	if shell != nil {
		windows = append(windows, shell)
	}
	for i := len(windows); i < len(restored); i++ {
		bw, createErr := a.createBrowserWindow(ctx, "")
		if createErr != nil {
			a.discardSessionWindows(ctx, windows, shell)
			return fmt.Errorf("create restored window %d: %w", i+1, createErr)
		}
		windows = append(windows, bw)
	}
	a.assignRuntimeWindowTabLists(windows, restored, shell != nil)
	active := windows[safeWindowIndex(state.ActiveWindowIndex, len(windows))]
	for _, bw := range windows {
		for _, tab := range bw.tabs.Tabs {
			a.syncDerivedGlobalTabMirror(tab)
		}
	}
	previousFocus := a.lastFocusedBrowserWindow()
	if err := a.buildRestoredWindowUI(ctx, windows); err != nil {
		a.discardSessionWindows(ctx, windows, shell)
		a.activateBrowserWindow(previousFocus)
		return err
	}
	a.activateBrowserWindow(active)
	a.showRestoredRuntimeWindows(windows)
	if a.snapshotService != nil {
		a.snapshotService.MarkDirty()
	}
	return nil
}

func (a *App) discardSessionWindows(ctx context.Context, windows []*browserWindow, shell *browserWindow) {
	if shell != nil {
		a.clearRuntimeWindowUI([]*browserWindow{shell})
		a.releaseBrowserWindowTabs(ctx, shell.id, shell)
		shell.tabs = entity.NewTabList()
		windows = windows[1:]
	}
	a.cleanupCreatedBrowserWindows(windows)
}

// RestoreSession accepts external restore intent and runs it on the GTK main thread.
// It must not be called from that thread.
func (a *App) RestoreSession(ctx context.Context, id entity.SessionID) error {
	a.awaitSessionsSettled()
	return a.dispatchWindowURLWork(ctx, "ui.restore_session", "", func(ctx context.Context) error {
		requester := a.lastFocusedBrowserWindow()
		err := a.restoreSessionInNewWindows(ctx, id)
		message, level := "Session restored", component.ToastSuccess
		if errors.Is(err, usecase.ErrSessionAlreadyOpen) {
			message, level = "Session already open", component.ToastWarning
		} else if err != nil {
			message, level = "Session restore failed: "+err.Error(), component.ToastWarning
		}
		if requester != nil && requester.appToaster != nil {
			requester.appToaster.Show(ctx, message, level)
		}
		return err
	})
}

// rollbackStartupRestore leaves one empty shell for createInitialTab's fallback.
func (a *App) rollbackStartupRestore(ctx context.Context, windows []*browserWindow) {
	a.clearRuntimeWindowUI(windows)
	for _, bw := range windows {
		a.releaseBrowserWindowTabs(ctx, bw.id, bw)
		bw.tabs = entity.NewTabList()
	}
	a.cleanupCreatedBrowserWindows(windows[1:])
	first := windows[0]
	a.tabs.ReplaceFrom(entity.NewTabList())
	a.activateBrowserWindow(first)
}
