package ui

import (
	"context"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
	domainurl "bnema.dev/dumber/internal/domain/url"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/component"
)

// sessionSettleSource is the residency work source for a session being ended.
const sessionSettleSource = "browser-session"

// sessionWindows returns the port for the moves from one session to the next, or nil
// when the process exits with its last window: that exit ends the session itself.
func (a *App) sessionWindows() port.BrowserSessionWindows {
	if a == nil || a.deps == nil || !a.residency.Enabled() {
		return nil
	}
	return a.deps.SessionWindows
}

func (a *App) sessionContext() context.Context {
	if a.deps.Ctx != nil {
		return a.deps.Ctx
	}
	return context.Background()
}

func (a *App) bindSessionSnapshots() {
	if a.deps.SessionWindows == nil {
		return
	}
	if snapshots, ok := a.snapshotService.(port.SessionSnapshots); ok {
		a.deps.SessionWindows.BindSnapshots(snapshots)
	}
}

// noteQuitting captures the session before its windows are torn down, with or without
// residency. Only the first report captures it.
func (a *App) noteQuitting() {
	if a.deps != nil && a.deps.SessionWindows != nil {
		a.deps.SessionWindows.Quitting(a.sessionContext())
	}
}

// noteWindowOpening reports a window about to open when no other one is open.
func (a *App) noteWindowOpening() {
	if sessions := a.sessionWindows(); sessions != nil && len(a.browserWindows) == 0 {
		sessions.WindowOpening(a.sessionContext())
	}
}

// noteWindowClosing reports the loss of the last window, before its tabs are
// released. windowID is empty for a window that was never registered. Idle expiry
// waits until the session is settled. Repeated reports are harmless.
//
// Without residency the process exits with its last window, so the session is captured
// for the quit. A window that was never registered is left out: the process may go on
// without it, and that capture stops every later save.
func (a *App) noteWindowClosing(windowID string) {
	for id := range a.browserWindows {
		if id != windowID {
			return
		}
	}
	sessions := a.sessionWindows()
	if sessions == nil {
		if windowID != "" {
			a.noteQuitting()
		}
		return
	}
	started := sessions.LastWindowClosing(a.sessionContext(), func() {
		a.residency.DispatchToGTK(func() {
			a.settlingSessions--
			a.residency.SetNativeBusy(sessionSettleSource, a.settlingSessions > 0)
		})
	})
	if started {
		a.settlingSessions++
		a.residency.SetNativeBusy(sessionSettleSource, true)
	}
}

// awaitSessionsSettled lets a session closed a moment ago become restorable. A
// session that cannot be ended is already logged, and must not block restoring
// another one. It must not run on the GTK thread.
func (a *App) awaitSessionsSettled() {
	if sessions := a.sessionWindows(); sessions != nil {
		_ = sessions.AwaitSettled(a.sessionContext())
	}
}

// afterSessionsSettled runs fn on the GTK thread, at once unless a closed session is
// still being ended.
func (a *App) afterSessionsSettled(fn func()) {
	if a.settlingSessions == 0 {
		fn()
		return
	}
	go func() {
		a.awaitSessionsSettled()
		a.postMain("ui.sessions_settled", fn)
	}()
}

// restoresOnReopen reports whether a window about to open must show the last session:
// no window is open, auto-restore is on, and the launch asked for no particular page.
func (a *App) restoresOnReopen(url string) bool {
	if a.sessionWindows() == nil || a.deps.AutoRestoreUC == nil || a.tabCoord == nil || len(a.browserWindows) > 0 {
		return false
	}
	cfg := a.runtimeConfigSnapshot().UI
	return cfg.Session.AutoRestore && domainurl.OpensStartupPage(url, cfg.Workspace.StartupURL)
}

// restoreIntoReopenedWindow shows shell at once and fills it when the last session is
// loaded, or with url when there is nothing to restore.
func (a *App) restoreIntoReopenedWindow(shell *browserWindow, url string) {
	if shell.mainWindow != nil {
		shell.mainWindow.Show()
	}
	a.activateBrowserWindow(shell)
	ctx := a.sessionContext()
	go func() {
		state, err := a.deps.AutoRestoreUC.Execute(ctx)
		a.postMain("ui.restore_reopened_window", func() {
			a.finishReopenedWindow(ctx, shell, url, state, err)
		})
	}()
}

func (a *App) finishReopenedWindow(ctx context.Context, shell *browserWindow, url string, state *entity.SessionState, err error) {
	log := logging.FromContext(ctx)
	if err != nil {
		log.Error().Err(err).Msg("auto-restore: could not load the last session; opening a normal window")
	}
	if !a.hasBrowserWindow(shell) {
		return // Closed while loading.
	}
	inUse := a.tabCountForBrowserWindow(shell) > 0
	if state != nil {
		target := shell
		if inUse {
			target = nil
		}
		restoreErr := a.openSessionState(ctx, state, target)
		if restoreErr == nil {
			a.showToastOnLastFocusedBrowserWindow(ctx, "Session restored", component.ToastSuccess)
			return
		}
		log.Error().Err(restoreErr).Msg("auto-restore: could not restore the last session; opening a normal window")
		err = restoreErr
	}
	if err != nil {
		a.showToastOnLastFocusedBrowserWindow(ctx, "Session restore failed", component.ToastWarning)
	}
	if inUse {
		return
	}
	if openErr := a.openFreshWindowWithTabCoord(ctx, url, shell); openErr != nil {
		log.Error().Err(openErr).Msg("failed to open the startup page in the reopened window")
		return
	}
	a.activateBrowserWindow(shell)
}
