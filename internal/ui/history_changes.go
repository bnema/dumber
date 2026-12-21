package ui

import (
	"context"

	"bnema.dev/dumber/internal/application/dto"
	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/logging"
)

var _ port.HistoryChangeSink = (*historyChangeAdapter)(nil)

type historySidebarReloader interface {
	RequestReloadIfVisible(reason string)
}

type historyChangeAdapter struct {
	app *App
}

func newHistoryChangeAdapter(app *App) *historyChangeAdapter {
	return &historyChangeAdapter{app: app}
}

// OnHistoryChanged queues the refresh and returns at once: the GTK thread waits for the
// history recorder at shutdown, so the recorder must never wait for that thread. Nothing
// is refreshed once shutdown has started.
func (h *historyChangeAdapter) OnHistoryChanged(ctx context.Context, change dto.HistoryChange) {
	if h == nil || h.app == nil || h.app.shutdownStarted.Load() {
		return
	}
	app := h.app
	if app.postOnMainThread == nil {
		logging.FromContext(ctx).Warn().
			Msg("history sidebar refresh skipped: main-thread queue unavailable")
		return
	}
	app.postOnMainThread("ui.history_sidebar_refresh", func() {
		if !app.shutdownStarted.Load() {
			app.refreshVisibleHistorySidebars(change)
		}
	})
}

func (a *App) refreshVisibleHistorySidebars(change dto.HistoryChange) {
	if a == nil {
		return
	}
	reason := historyChangeReasonLabel(change)
	for _, bw := range a.browserWindows {
		if bw == nil || !bw.sidebarVisible {
			continue
		}
		reloader := bw.historySidebarReloader
		if reloader == nil {
			reloader = bw.historySidebar
		}
		if reloader == nil {
			continue
		}
		reloader.RequestReloadIfVisible(reason)
	}
}

func historyChangeReasonLabel(change dto.HistoryChange) string {
	if len(change.Reasons) == 0 {
		return "history-change"
	}
	return string(change.Reasons[0])
}
