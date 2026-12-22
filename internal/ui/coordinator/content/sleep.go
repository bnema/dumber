package content

import (
	"context"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/component"
)

// SleepWorkspace releases the live WebViews of a workspace while preserving
// the pane entities and their workspace views for a later AttachToWorkspace.
func (c *Coordinator) SleepWorkspace(ctx context.Context, ws *entity.Workspace, wsView *component.WorkspaceView) {
	if ws == nil || wsView == nil {
		return
	}
	for _, pane := range ws.AllPanes() {
		if pane == nil {
			continue
		}
		wv := c.GetWebView(pane.ID)
		if wv == nil || wv.IsDestroyed() {
			continue
		}
		if err := wsView.SetWebViewWidget(pane.ID, nil); err != nil {
			logging.FromContext(ctx).Warn().Err(err).Str("pane_id", string(pane.ID)).Msg("failed to detach sleeping pane widget")
		}
		if lifecycle, ok := wv.(port.PopupLifecycleCapable); ok {
			lifecycle.SetOnClose(nil) // It would close the tab of an adopted popup.
		}
		c.ReleaseWebView(ctx, pane.ID)
		// ReleaseWebView clears title tracking for a close; sleeping is not a close.
		c.titleMu.Lock()
		if c.paneTitles == nil {
			c.paneTitles = make(map[entity.PaneID]string)
		}
		c.paneTitles[pane.ID] = pane.Title
		c.titleMu.Unlock()
		c.sleepMu.Lock()
		if c.sleepingPanes == nil {
			c.sleepingPanes = make(map[entity.PaneID]string)
		}
		c.sleepingPanes[pane.ID] = pane.URI
		c.sleepMu.Unlock()
	}
}

// WorkspaceSleepBlocker returns the first reason a workspace must stay awake.
// Live views without SleepCapable are conservatively treated as unknown.
func (c *Coordinator) WorkspaceSleepBlocker(ws *entity.Workspace) port.SleepBlocker {
	if ws == nil {
		return port.SleepBlockerNone
	}
	pm := c.ensurePopupManager()
	for _, pane := range ws.AllPanes() {
		if pane == nil {
			continue
		}
		wv := c.GetWebView(pane.ID)
		if wv != nil && !wv.IsDestroyed() {
			capable, ok := wv.(port.SleepCapable)
			if !ok {
				return port.SleepBlockerUnknown
			}
			if blocker := capable.SleepBlocker(); blocker != port.SleepBlockerNone {
				return blocker
			}
		}
		if popupManagerHasPendingForPane(pm, pane.ID) {
			return port.SleepBlockerPopup
		}
	}
	return port.SleepBlockerNone
}

func popupManagerHasPendingForPane(pm *popupManager, paneID entity.PaneID) bool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	for _, pending := range pm.pendingPopups {
		if pending != nil && pending.ParentPaneID == paneID {
			return true
		}
	}
	for _, pending := range pm.deferredPopups {
		if pending != nil && pending.ParentPaneID == paneID {
			return true
		}
	}
	for _, pending := range pm.popupOAuth {
		if pending != nil && pending.ParentPaneID == paneID {
			return true
		}
	}
	return false
}

// CountWakeAsVisit makes the next page of a woken pane count as a visit: the user asked
// for it, unlike the page that a wake loads again.
func (c *Coordinator) CountWakeAsVisit(paneID entity.PaneID) {
	if c.GetWebView(paneID) == nil {
		return // Still asleep: the pane must stay known as such.
	}
	c.forgetSleepingPane(paneID)
}

func (c *Coordinator) forgetSleepingPane(paneID entity.PaneID) {
	c.sleepMu.Lock()
	delete(c.sleepingPanes, paneID)
	c.sleepMu.Unlock()
}

// WorkspaceAsleep reports whether at least one workspace pane is asleep. A
// recreated WebView makes the pane awake even before its first navigation
// commit consumes the history-suppression entry.
func (c *Coordinator) WorkspaceAsleep(ws *entity.Workspace) bool {
	if ws == nil {
		return false
	}
	c.sleepMu.RLock()
	defer c.sleepMu.RUnlock()
	for _, pane := range ws.AllPanes() {
		if pane == nil {
			continue
		}
		if _, sleeping := c.sleepingPanes[pane.ID]; sleeping && c.GetWebView(pane.ID) == nil {
			return true
		}
	}
	return false
}

// recordHistory applies the one-shot wake replay suppression before recording
// a navigation commit. Intermediate about:blank commits leave the entry intact.
func (c *Coordinator) recordHistory(ctx context.Context, paneID entity.PaneID, uri string) {
	c.sleepMu.Lock()
	sleptURI, tracked := c.sleepingPanes[paneID]
	hasWebView := c.GetWebView(paneID) != nil
	if tracked && hasWebView && uri != aboutBlankURI {
		delete(c.sleepingPanes, paneID)
	}
	c.sleepMu.Unlock()
	if tracked && hasWebView && uri == sleptURI {
		if c.onPageReplayed != nil {
			c.onPageReplayed(paneID, uri)
		}
		return
	}
	if c.onHistoryRecord != nil {
		c.onHistoryRecord(ctx, paneID, uri)
	}
}
