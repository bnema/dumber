package ui

import (
	"context"

	"bnema.dev/dumber/internal/application/port"
)

// sessionSettleSource is the residency work source for a session being ended.
const sessionSettleSource = "browser-session"

// sessionWindows returns the port that follows the window transitions, or nil when
// the process exits with its last window: that exit ends the session itself.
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
	sessions := a.sessionWindows()
	if sessions == nil {
		return
	}
	if snapshots, ok := a.snapshotService.(port.SessionSnapshots); ok {
		sessions.BindSnapshots(snapshots)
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
func (a *App) noteWindowClosing(windowID string) {
	sessions := a.sessionWindows()
	if sessions == nil {
		return
	}
	for id := range a.browserWindows {
		if id != windowID {
			return
		}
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
