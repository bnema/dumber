package ui

import (
	"context"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/puregotk/v4/glib"
)

const tabSleepCheckIntervalSeconds = 60

type appTabSleepCandidate struct {
	tab       *entity.Tab
	candidate usecase.TabSleepCandidate
}

// checkTabSleep applies the tab-sleep policy to every window. It runs only on
// the GTK thread, like the rest of App's workspace and WebView lifecycle.
func (a *App) checkTabSleep(ctx context.Context) {
	if a == nil || a.contentCoord == nil || a.tabSleepUC == nil {
		return
	}
	all := a.tabSleepCandidates()
	candidates := make([]usecase.TabSleepCandidate, len(all))
	byID := make(map[entity.TabID]*entity.Tab, len(all))
	for i := range all {
		candidates[i] = all[i].candidate
		byID[all[i].tab.ID] = all[i].tab
	}
	due := a.tabSleepUC.Due(a.runtimeConfigSnapshot().UI.TabSleep, candidates)
	for _, id := range due {
		tab := byID[id]
		if tab == nil {
			continue
		}
		wsView := a.workspaceViews[id]
		if wsView == nil {
			continue
		}
		a.endVimPageInteractionForTab(ctx, id)
		a.contentCoord.SleepWorkspace(ctx, tab.Workspace, wsView)
		logging.FromContext(ctx).Debug().Str("tab_id", string(id)).Msg("tab put to sleep")
	}
	// A visible tab must never remain asleep, including after a config change
	// or a workspace rebuilt outside the ordinary switch callback.
	for _, item := range all {
		if item.candidate.Visible && item.candidate.Asleep {
			a.wakeTab(ctx, item.tab)
		}
	}
}

func (a *App) tabSleepCandidates() []appTabSleepCandidate {
	var all []appTabSleepCandidate
	for _, id := range a.browserWindowOrder {
		bw := a.browserWindows[id]
		if bw == nil || bw.tabs == nil {
			continue
		}
		for _, tab := range bw.tabs.Tabs {
			if tab == nil || tab.Workspace == nil {
				continue
			}
			uris := make([]string, 0, tab.Workspace.PaneCount())
			for _, pane := range tab.Workspace.AllPanes() {
				if pane != nil {
					uris = append(uris, pane.URI)
				}
			}
			blocked := a.contentCoord.WorkspaceSleepBlocker(tab.Workspace) != "" || a.tabHasFloatingSession(tab.ID)
			all = append(all, appTabSleepCandidate{
				tab: tab,
				candidate: usecase.TabSleepCandidate{
					ID:      tab.ID,
					Visible: bw.tabs.ActiveTabID == tab.ID,
					Asleep:  a.contentCoord.WorkspaceAsleep(tab.Workspace),
					Blocked: blocked,
					URIs:    uris,
				},
			})
		}
	}
	return all
}

func (a *App) tabHasFloatingSession(tabID entity.TabID) bool {
	for range a.floatingSessions.forTab(tabID) {
		return true
	}
	return false
}

func (a *App) endVimPageInteractionForTab(ctx context.Context, tabID entity.TabID) {
	bw := a.browserWindowForTab(tabID)
	if bw != nil && bw.vimPageInteractionWebView != nil {
		a.endVimPageInteraction(ctx, bw, a.vimModeActiveForBrowserWindow(bw))
	}
}

// wakeTab recreates a sleeping tab's WebViews before its content is shown.
func (a *App) wakeTab(ctx context.Context, tab *entity.Tab) {
	if a == nil || tab == nil || tab.Workspace == nil || a.contentCoord == nil || !a.contentCoord.WorkspaceAsleep(tab.Workspace) {
		return
	}
	if wsView := a.workspaceViews[tab.ID]; wsView != nil {
		a.contentCoord.AttachToWorkspace(ctx, tab.Workspace, wsView)
	}
}

func (a *App) tabForSleepWake(tabID entity.TabID) *entity.Tab {
	if bw := a.browserWindowForTab(tabID); bw != nil && bw.tabs != nil {
		return bw.tabs.Find(tabID)
	}
	if a.tabs != nil {
		return a.tabs.Find(tabID)
	}
	return nil
}

func (a *App) noteTabShown(ctx context.Context, tabID entity.TabID) {
	if a.tabSleepUC != nil && a.runtimeConfigSnapshot().UI.TabSleep.Enabled {
		a.tabSleepUC.TabUsed(tabID)
	}
	a.wakeTab(ctx, a.tabForSleepWake(tabID))
}

func (a *App) syncTabSleepTimer(ctx context.Context) {
	if a == nil {
		return
	}
	cfg := a.runtimeConfigSnapshot().UI.TabSleep
	if cfg.Enabled {
		a.startTabSleepTimer(ctx)
		return
	}
	a.stopTabSleepTimer()
	if a.tabSleepUC != nil {
		a.tabSleepUC.Due(cfg, nil) // Forgets when each tab was used.
	}
}

func (a *App) startTabSleepTimer(ctx context.Context) {
	if a.tabSleepTimerTag != 0 {
		return
	}
	callback := glib.SourceFunc(func(_ uintptr) bool {
		a.checkTabSleep(ctx)
		return true
	})
	a.tabSleepTimerCallback = &callback
	if a.startTabSleepTimerFunc != nil {
		a.tabSleepTimerTag = a.startTabSleepTimerFunc(ctx)
		return
	}
	a.tabSleepTimerTag = glib.TimeoutAddSeconds(tabSleepCheckIntervalSeconds, a.tabSleepTimerCallback, 0)
}

func (a *App) stopTabSleepTimer() {
	if a == nil {
		return
	}
	tag := a.tabSleepTimerTag
	a.tabSleepTimerTag = 0
	a.tabSleepTimerCallback = nil
	if tag == 0 {
		return
	}
	if a.stopTabSleepTimerFunc != nil {
		a.stopTabSleepTimerFunc(tag)
	} else {
		glib.SourceRemove(tag)
	}
}
