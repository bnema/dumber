// Package component provides UI components for the browser.
package component

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/layout"
	"bnema.dev/puregotk/v4/glib"
	"github.com/rs/zerolog"
)

// ErrNilWorkspace is returned when attempting to set a nil workspace.
var ErrNilWorkspace = errors.New("workspace is nil")

// ErrPaneNotFound is returned when a pane ID cannot be found.
var ErrPaneNotFound = errors.New("pane not found")

// WorkspaceView is the top-level container that renders a workspace's pane tree.
// It manages the widget tree and handles active pane state.
type WorkspaceView struct {
	factory      layout.WidgetFactory
	treeRenderer *layout.TreeRenderer
	container    layout.BoxWidget
	overlay      layout.OverlayWidget // Wraps container for mode borders
	rootWidget   layout.Widget        // Current root widget for removal on rebuild
	logger       zerolog.Logger

	// Mode border overlay slot
	modeBorderWidget layout.Widget

	// Omnibox lifecycle
	omnibox       *Omnibox      // Current omnibox (nil if not shown)
	omniboxWidget layout.Widget // Wrapped omnibox widget for overlay
	omniboxPaneID entity.PaneID // Which pane has the omnibox
	omniboxCfg    OmniboxConfig // Stored config for creating omniboxes

	// Find bar lifecycle
	findBar       *FindBar      // Current find bar (nil if not shown)
	findBarWidget layout.Widget // Wrapped find bar widget for overlay
	findBarPaneID entity.PaneID // Which pane has the find bar
	findBarCfg    FindBarConfig // Stored config for creating find bars

	workspace *entity.Workspace
	paneViews map[entity.PaneID]*PaneView

	onPaneFocused       func(paneID entity.PaneID)
	onActivePaneChanged func(paneID entity.PaneID)
	onWebViewAttached   func(paneID entity.PaneID)
	onSplitRatioDragged func(nodeID string, ratio float64)
	onRebuilt           func()

	// Hover suppression for keyboard navigation (Issue #89)
	// Prevents hover focus from overriding keyboard-initiated focus changes
	hoverSuppressedUntil time.Time
	hoverFocusLocked     atomic.Bool

	// newPaneFocusLock suppresses hover focus after a new pane is created.
	// Rule: new pane creation always wins focus. Hover focus is blocked
	// until the user intentionally moves the mouse (motion event), at which
	// point normal hover-follows-mouse behavior resumes. This prevents
	// GTK's synthetic enter events (fired on widget rearrangement) from
	// stealing focus away from a freshly created pane.
	newPaneFocusLock atomic.Bool

	// Auto-open omnibox on new pane creation
	autoOpenOnNewPane bool

	mu sync.RWMutex
}

// SetPaneViewsForTest injects pane views into the workspace view for testing.
// This is a narrow testability seam; production code populates pane views via
// SetWorkspace and the tree renderer. The workspace field must be set
// separately on the entity if the tests exercise code paths that read it.
func (wv *WorkspaceView) SetPaneViewsForTest(paneViews map[entity.PaneID]*PaneView) {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.paneViews = paneViews
}

// paneViewFactoryAdapter adapts WorkspaceView to the PaneViewFactory interface
// so TreeRenderer can create PaneViews.
type paneViewFactoryAdapter struct {
	wv  *WorkspaceView
	ctx context.Context
}

func (a *paneViewFactoryAdapter) CreatePaneView(node *entity.PaneNode) layout.Widget {
	if node == nil || node.Pane == nil {
		return nil
	}

	// Create PaneView without WebView widget for now
	// WebView will be attached later by the application layer
	pv := NewPaneView(a.ctx, a.wv.factory, node.Pane.ID, nil)

	// Store in map for later lookup
	// Note: Caller (SetWorkspace) already holds the lock, so we access directly
	a.wv.paneViews[node.Pane.ID] = pv

	// Set up focus callback
	pv.SetOnFocusIn(func(paneID entity.PaneID) {
		a.wv.mu.RLock()
		callback := a.wv.onPaneFocused
		a.wv.mu.RUnlock()

		if callback != nil {
			callback(paneID)
		}
	})

	// Clear new-pane focus lock on intentional mouse motion.
	// This allows hover-follows-mouse to resume after the user moves the
	// mouse, while keeping focus on the new pane until that happens.
	pv.SetOnMouseMotion(func() {
		a.wv.newPaneFocusLock.Store(false)
	})

	// Set up hover callback for focus-follows-mouse
	pv.SetOnHover(func(paneID entity.PaneID) {
		// Skip if hover is suppressed (keyboard navigation just happened)
		if a.wv.IsHoverSuppressed() {
			return
		}

		if a.wv.IsHoverFocusLocked() {
			return
		}

		// Skip if new pane was just created — focus stays on new pane
		// until the user intentionally moves the mouse (see SetOnMouseMotion).
		if a.wv.newPaneFocusLock.Load() {
			return
		}

		// Skip if this pane is already active
		if a.wv.GetActivePaneID() == paneID {
			return
		}

		// Activate the hovered pane and grab focus
		if err := a.wv.SetActivePaneID(paneID); err == nil {
			a.wv.FocusPane(paneID)
		}
	})

	// Attach hover handler with debouncing
	pv.AttachHoverHandler(a.ctx)

	return pv.Widget()
}

// NewWorkspaceView creates a new workspace view.
func NewWorkspaceView(ctx context.Context, factory layout.WidgetFactory) *WorkspaceView {
	log := logging.FromContext(ctx)

	container := factory.NewBox(layout.OrientationVertical, 0)
	container.SetHexpand(true)
	container.SetVexpand(true)
	container.SetVisible(true)

	// Wrap container in overlay for mode borders
	overlay := factory.NewOverlay()
	overlay.SetHexpand(true)
	overlay.SetVexpand(true)
	overlay.SetChild(container)
	overlay.SetVisible(true)

	wv := &WorkspaceView{
		factory:   factory,
		container: container,
		overlay:   overlay,
		logger:    log.With().Str("component", "workspace-view").Logger(),
		paneViews: make(map[entity.PaneID]*PaneView),
	}

	// Create tree renderer with our adapter as the pane view factory
	wv.treeRenderer = layout.NewTreeRenderer(ctx, factory, &paneViewFactoryAdapter{wv: wv, ctx: ctx})
	wv.treeRenderer.SetOnSplitRatioChanged(func(nodeID string, ratio float64) {
		wv.mu.RLock()
		cb := wv.onSplitRatioDragged
		wv.mu.RUnlock()
		if cb != nil {
			cb(nodeID, ratio)
		}
	})

	return wv
}

// SetWorkspace sets the workspace to render and builds the widget tree.
func (wv *WorkspaceView) SetWorkspace(ctx context.Context, ws *entity.Workspace) (buildErr error) {
	if ws == nil {
		return ErrNilWorkspace
	}

	wv.mu.Lock()
	defer func() {
		callback := wv.onRebuilt
		wv.mu.Unlock()
		if buildErr == nil && callback != nil {
			callback()
		}
	}()

	// Release previous views before dropping their ownership. This also detaches
	// hover controllers and callback closures before their widgets are rebuilt.
	for _, pv := range wv.paneViews {
		if pv != nil {
			pv.Cleanup()
		}
	}

	// Clear previous state
	wv.workspace = ws
	wv.paneViews = make(map[entity.PaneID]*PaneView)

	// Remove old root widget from container before building new tree
	if wv.rootWidget != nil {
		wv.container.Remove(wv.rootWidget)
		wv.rootWidget = nil
	}

	// Build new tree
	if ws.Root != nil {
		widget, err := wv.treeRenderer.Build(ctx, ws.Root)
		if err != nil {
			return err
		}

		if widget != nil {
			widget.SetVisible(true)
			wv.container.Append(widget)
			wv.rootWidget = widget
		}
	}

	// Set initial active pane. A persisted workspace can contain a stale active
	// pane ID after restore/rebuild; choose a valid fallback instead of leaving
	// later active-pane logic pointing at a missing pane.
	wv.restoreActivePaneInternal()

	// Update single-pane mode based on pane count
	wv.updateSinglePaneModeInternal()

	return nil
}

// SetActivePaneID updates which pane is visually marked as active.
func (wv *WorkspaceView) SetActivePaneID(paneID entity.PaneID) error {
	wv.mu.Lock()
	currentActiveID := wv.getActivePaneIDInternal()
	err := wv.setActivePaneIDInternal(paneID)
	callback := wv.onActivePaneChanged
	wv.mu.Unlock()
	if err != nil {
		return err
	}
	if currentActiveID != paneID && callback != nil {
		callback(paneID)
	}
	return nil
}

// restoreActivePaneInternal restores the active pane after building paneViews.
// Must be called with the lock held.
func (wv *WorkspaceView) restoreActivePaneInternal() {
	if wv.workspace == nil {
		return
	}

	paneID := wv.workspace.ActivePaneID
	if paneID != "" {
		if pv, ok := wv.paneViews[paneID]; ok && pv != nil {
			_ = wv.setActivePaneIDInternal(paneID)
			return
		}
		wv.logger.Debug().Str("pane_id", string(paneID)).Msg("stale active pane ignored")
		wv.workspace.ActivePaneID = ""
	}

	if fallbackID, ok := wv.firstPaneIDInTreeInternal(); ok {
		_ = wv.setActivePaneIDInternal(fallbackID)
	}
}

func (wv *WorkspaceView) firstPaneIDInTreeInternal() (entity.PaneID, bool) {
	if wv.workspace == nil {
		return "", false
	}
	return wv.firstPaneIDInNodeInternal(wv.workspace.Root)
}

func (wv *WorkspaceView) firstPaneIDInNodeInternal(node *entity.PaneNode) (entity.PaneID, bool) {
	if node == nil {
		return "", false
	}
	if node.Pane != nil {
		paneID := node.Pane.ID
		pv, ok := wv.paneViews[paneID]
		return paneID, ok && pv != nil
	}
	for _, child := range node.Children {
		if paneID, ok := wv.firstPaneIDInNodeInternal(child); ok {
			return paneID, true
		}
	}
	return "", false
}

// setActivePaneIDInternal updates active pane without locking.
// Updates the domain model as the single source of truth.
func (wv *WorkspaceView) setActivePaneIDInternal(paneID entity.PaneID) error {
	currentActiveID := wv.getActivePaneIDInternal()

	wv.logger.Debug().
		Str("from_pane", string(currentActiveID)).
		Str("to_pane", string(paneID)).
		Msg("active pane changing")

	// Validate the target pane before mutating UI state. Invalid/stale IDs
	// should leave the current active pane styling and overlays untouched.
	newPV, ok := wv.paneViews[paneID]
	if !ok || newPV == nil {
		return ErrPaneNotFound
	}

	// Destroy find bar if active pane is changing
	if currentActiveID != paneID && wv.findBar != nil {
		wv.hideFindBarInternal()
	}

	// Hide omnibox if active pane is changing
	if currentActiveID != paneID && wv.omnibox != nil {
		wv.hideOmniboxInternal()
	}

	// Deactivate current active pane
	if currentActiveID != "" {
		if oldPV, ok := wv.paneViews[currentActiveID]; ok && oldPV != nil {
			oldPV.SetActive(false)
		}
	}

	newPV.SetActive(true)

	// Update domain model - single source of truth
	if wv.workspace != nil {
		wv.workspace.ActivePaneID = paneID
	}

	return nil
}

// GetActivePaneID returns the ID of the currently active pane.
// Reads from the domain model as the single source of truth.
func (wv *WorkspaceView) GetActivePaneID() entity.PaneID {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	return wv.getActivePaneIDInternal()
}

// getActivePaneIDInternal returns the active pane ID without locking.
// Must be called with at least a read lock held.
func (wv *WorkspaceView) getActivePaneIDInternal() entity.PaneID {
	if wv.workspace == nil {
		return ""
	}
	return wv.workspace.ActivePaneID
}

// GetPaneView returns the PaneView for a given pane ID.
// Returns nil if not found.
func (wv *WorkspaceView) GetPaneView(paneID entity.PaneID) *PaneView {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	return wv.paneViews[paneID]
}

// GetPaneIDs returns all pane IDs in this workspace view.
func (wv *WorkspaceView) GetPaneIDs() []entity.PaneID {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	ids := make([]entity.PaneID, 0, len(wv.paneViews))
	for id := range wv.paneViews {
		ids = append(ids, id)
	}
	return ids
}

// PaneCount returns the number of panes in the workspace view.
func (wv *WorkspaceView) PaneCount() int {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	return len(wv.paneViews)
}

// singlePaneClass is used to hide the active pane border when only one visible area exists.
const singlePaneClass = "single-pane"

// updateSinglePaneModeInternal adds/removes the single-pane CSS class on the container.
// Uses VisibleAreaCount from the domain model: stacked panes count as 1 visible area.
// Must be called with the lock held.
func (wv *WorkspaceView) updateSinglePaneModeInternal() {
	if wv.container == nil {
		return
	}

	visibleAreas := 0
	if wv.workspace != nil {
		visibleAreas = wv.workspace.VisibleAreaCount()
	}

	if visibleAreas <= 1 {
		wv.container.AddCssClass(singlePaneClass)
	} else {
		wv.container.RemoveCssClass(singlePaneClass)
	}
}

// SetOnPaneFocused sets the callback for when a pane receives focus.
func (wv *WorkspaceView) SetOnPaneFocused(fn func(paneID entity.PaneID)) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.onPaneFocused = fn
}

// SetOnActivePaneChanged sets the callback invoked after the active pane changes.
func (wv *WorkspaceView) SetOnActivePaneChanged(fn func(paneID entity.PaneID)) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.onActivePaneChanged = fn
}

// SetOnWebViewAttached sets the callback invoked after a pane receives a WebView widget.
func (wv *WorkspaceView) SetOnWebViewAttached(fn func(paneID entity.PaneID)) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.onWebViewAttached = fn
}

func (wv *WorkspaceView) SetOnSplitRatioDragged(fn func(nodeID string, ratio float64)) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.onSplitRatioDragged = fn
}

// SetOnRebuilt notifies visual overlays when their target widget was replaced.
func (wv *WorkspaceView) SetOnRebuilt(fn func()) {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.onRebuilt = fn
}

// Rebuild rebuilds the widget tree from the current workspace.
// Use this after structural changes like splits or closes.
func (wv *WorkspaceView) Rebuild(ctx context.Context) error {
	wv.mu.RLock()
	ws := wv.workspace
	wv.mu.RUnlock()

	if ws == nil {
		return ErrNilWorkspace
	}

	return wv.SetWorkspace(ctx, ws)
}

// FocusPane attempts to give focus to a specific pane.
// Returns true if focus was successfully grabbed.
func (wv *WorkspaceView) FocusPane(paneID entity.PaneID) bool {
	wv.mu.RLock()
	pv, ok := wv.paneViews[paneID]
	wv.mu.RUnlock()

	if !ok || pv == nil {
		return false
	}

	return pv.GrabFocus()
}

// DeactivatePane removes the active visual indicator from a pane.
// This is used when keyboard navigation overrides mouse hover focus.
func (wv *WorkspaceView) DeactivatePane(paneID entity.PaneID) {
	wv.mu.RLock()
	pv, ok := wv.paneViews[paneID]
	wv.mu.RUnlock()

	if ok && pv != nil {
		pv.SetActive(false)
	}
}

// SetWebViewWidget attaches a not-yet-revealed WebView widget to a specific pane.
// Call AttachWebViewWidget when the content coordinator has explicit reveal state.
func (wv *WorkspaceView) SetWebViewWidget(paneID entity.PaneID, widget layout.Widget) error {
	return wv.AttachWebViewWidget(paneID, widget, false)
}

// AttachWebViewWidget attaches a WebView widget with the content coordinator's
// explicit reveal state. A WorkspaceView rebuild can unparent a live widget, so
// widget parentage cannot determine whether its loading skeleton is still needed.
func (wv *WorkspaceView) AttachWebViewWidget(paneID entity.PaneID, widget layout.Widget, revealed bool) error {
	wv.mu.RLock()
	pv, ok := wv.paneViews[paneID]
	callback := wv.onWebViewAttached
	wv.mu.RUnlock()

	if !ok || pv == nil {
		return ErrPaneNotFound
	}

	pv.AttachWebViewWidget(widget, revealed)
	if widget != nil && callback != nil {
		callback(paneID)
	}
	return nil
}

// Widget returns the overlay widget for embedding in the UI.
// The overlay wraps the pane container and allows mode borders to be displayed.
func (wv *WorkspaceView) Widget() layout.Widget {
	return wv.overlay
}

// Container returns the underlying BoxWidget for direct access.
func (wv *WorkspaceView) Container() layout.BoxWidget {
	return wv.container
}

// TreeRenderer returns the underlying tree renderer.
func (wv *WorkspaceView) TreeRenderer() *layout.TreeRenderer {
	return wv.treeRenderer
}

// Workspace returns the current workspace.
func (wv *WorkspaceView) Workspace() *entity.Workspace {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	return wv.workspace
}

// RegisterPaneView adds a PaneView to the tracking map without rebuilding.
// Use this for incremental operations like stacked panes.
func (wv *WorkspaceView) RegisterPaneView(paneID entity.PaneID, pv *PaneView) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.paneViews[paneID] = pv
	wv.updateSinglePaneModeInternal()
}

// UnregisterPaneView removes a PaneView from the tracking map and cleans it up.
// This must be called when closing a pane to properly release GTK resources
// before destroying the WebView.
func (wv *WorkspaceView) UnregisterPaneView(paneID entity.PaneID) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	// Call Cleanup on the PaneView to unparent widgets and clear callbacks
	// This must happen before WebView.Destroy() is called
	if pv, ok := wv.paneViews[paneID]; ok && pv != nil {
		pv.Cleanup()
	}

	delete(wv.paneViews, paneID)
	wv.updateSinglePaneModeInternal()
}

// HidePaneOverlays closes the find bar and the omnibox shown in a pane. Call it
// before the WebView they act on is released.
func (wv *WorkspaceView) HidePaneOverlays(paneID entity.PaneID) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	if wv.findBar != nil && wv.findBarPaneID == paneID {
		wv.hideFindBarInternal()
	}
	if wv.omnibox != nil && wv.omniboxPaneID == paneID {
		wv.hideOmniboxInternal()
	}
}

// GetRootWidget returns the current root widget of the workspace.
// This is useful for incremental operations that need to modify the tree.
func (wv *WorkspaceView) GetRootWidget() layout.Widget {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	return wv.rootWidget
}

// SetRootWidgetDirect replaces the root widget without rebuilding the entire tree.
// Use this for incremental operations when converting to/from stacked panes.
func (wv *WorkspaceView) SetRootWidgetDirect(widget layout.Widget) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	// Remove old root if present
	if wv.rootWidget != nil {
		wv.container.Remove(wv.rootWidget)
	}

	// Add new root
	if widget != nil {
		widget.SetVisible(true)
		wv.container.Append(widget)
	}

	wv.rootWidget = widget
}

// ClearRootWidgetRef clears the stored root widget reference without removing it.
// Use this before SetRootWidgetDirect when the old root has already been removed
// through other means (e.g., GTK paned operations).
func (wv *WorkspaceView) ClearRootWidgetRef() {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.rootWidget = nil
}

// Factory returns the widget factory used by this workspace view.
func (wv *WorkspaceView) Factory() layout.WidgetFactory {
	return wv.factory
}

// SetModeBorderOverlay attaches a mode border overlay widget.
// The widget will be displayed on top of the pane container when modes are active.
func (wv *WorkspaceView) SetModeBorderOverlay(widget layout.Widget) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	// Remove old overlay if present
	if wv.modeBorderWidget != nil && wv.overlay != nil {
		wv.overlay.RemoveOverlay(wv.modeBorderWidget)
	}

	wv.modeBorderWidget = widget

	// Add new overlay
	if widget != nil && wv.overlay != nil {
		wv.overlay.AddOverlay(widget)
		// Don't clip or measure the overlay - it should fill the entire area
		wv.overlay.SetClipOverlay(widget, false)
		wv.overlay.SetMeasureOverlay(widget, false)
	}
}

// WorkspaceOverlayWidget returns the workspace-level overlay.
func (wv *WorkspaceView) WorkspaceOverlayWidget() layout.OverlayWidget {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.overlay
}

// AddWorkspaceOverlayWidget adds a widget to the workspace-level overlay safely.
func (wv *WorkspaceView) AddWorkspaceOverlayWidget(widget layout.Widget) {
	if widget == nil {
		return
	}

	wv.mu.Lock()
	defer wv.mu.Unlock()
	if wv.overlay == nil {
		return
	}

	if parent := widget.GetParent(); parent != nil {
		if parent == wv.overlay {
			return
		}

		parentGTK := parent.GtkWidget()
		overlayGTK := wv.overlay.GtkWidget()
		if parentGTK != nil && overlayGTK != nil && parentGTK.GoPointer() == overlayGTK.GoPointer() {
			return
		}
		widget.Unparent()
	}

	wv.overlay.AddOverlay(widget)
	wv.overlay.SetClipOverlay(widget, false)
	wv.overlay.SetMeasureOverlay(widget, false)
}

// RemoveWorkspaceOverlayWidget removes a widget from the workspace-level overlay safely.
func (wv *WorkspaceView) RemoveWorkspaceOverlayWidget(widget layout.Widget) {
	if widget == nil {
		return
	}

	wv.mu.Lock()
	defer wv.mu.Unlock()
	if wv.overlay == nil {
		return
	}

	if parent := widget.GetParent(); parent == wv.overlay {
		wv.overlay.RemoveOverlay(widget)
	} else if parent != nil {
		widget.Unparent()
	}
}

// GetPaneWidget returns the widget for a pane ID.
// Implements focus.PaneGeometryProvider.
func (wv *WorkspaceView) GetPaneWidget(paneID entity.PaneID) layout.Widget {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	pv, ok := wv.paneViews[paneID]
	if !ok || pv == nil {
		return nil
	}
	return pv.Widget()
}

// GetStackContainerWidget returns the stack container widget for a stacked pane.
// Returns nil if the pane is not in a stack.
// Implements focus.PaneGeometryProvider.
func (wv *WorkspaceView) GetStackContainerWidget(paneID entity.PaneID) layout.Widget {
	if wv.treeRenderer == nil {
		return nil
	}

	stackedView := wv.treeRenderer.GetStackedViewForPane(string(paneID))
	if stackedView == nil {
		return nil
	}

	return stackedView.Widget()
}

// ContainerWidget returns the container widget for relative positioning.
// Implements focus.PaneGeometryProvider.
func (wv *WorkspaceView) ContainerWidget() layout.Widget {
	return wv.container
}

// SetOmniboxConfig stores the omnibox configuration for later use.
func (wv *WorkspaceView) SetOmniboxConfig(cfg OmniboxConfig) {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.omniboxCfg = cfg
}

// SetOmniboxUIScale updates current and future omniboxes on the GTK main thread.
func (wv *WorkspaceView) SetOmniboxUIScale(scale float64) {
	scale = normalizeUIScale(scale)
	wv.mu.Lock()
	wv.omniboxCfg.UIScale = scale
	omnibox := wv.omnibox
	wv.mu.Unlock()
	if omnibox != nil {
		omnibox.SetUIScale(scale)
	}
}

// SetFindBarConfig stores the find bar configuration for later use.
func (wv *WorkspaceView) SetFindBarConfig(cfg FindBarConfig) {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.findBarCfg = cfg
}

// SetAutoOpenOnNewPane configures whether to show omnibox when a new pane is created.
func (wv *WorkspaceView) SetAutoOpenOnNewPane(enabled bool) {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.autoOpenOnNewPane = enabled
}

// NotifyNewPaneCreated handles new pane creation events.
// Suppresses hover focus to keep focus on the new pane, and optionally shows omnibox.
func (wv *WorkspaceView) NotifyNewPaneCreated(ctx context.Context) {
	// Lock hover focus until the user intentionally moves the mouse.
	// New pane creation always wins focus; hover-follows-mouse resumes
	// only after real mouse motion (cleared by PaneView.SetOnMouseMotion).
	wv.newPaneFocusLock.Store(true)
	wv.SuppressHover(KeyboardFocusSuppressDuration)
	wv.CancelAllPendingHovers()

	wv.mu.RLock()
	autoOpen := wv.autoOpenOnNewPane
	wv.mu.RUnlock()

	if !autoOpen {
		return
	}

	// Defer omnibox show until after GTK layout allocation completes
	cb := glib.SourceFunc(func(uintptr) bool {
		wv.ShowOmnibox(ctx, "")
		return false
	})
	glib.IdleAdd(&cb, 0)
}

// ShowOmnibox creates and shows the omnibox in the active pane.
func (wv *WorkspaceView) ShowOmnibox(ctx context.Context, query string) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	// Get the active pane view
	activePaneID := wv.getActivePaneIDInternal()
	pv := wv.paneViews[activePaneID]
	if pv == nil {
		wv.logger.Warn().Str("paneID", string(activePaneID)).Msg("cannot show omnibox: active pane not found")
		return
	}

	// If omnibox exists but on different pane, destroy and recreate on active pane
	if wv.omnibox != nil {
		if wv.omniboxPaneID != activePaneID {
			wv.logger.Debug().
				Str("old_pane", string(wv.omniboxPaneID)).
				Str("new_pane", string(activePaneID)).
				Msg("omnibox pane changed, recreating")
			wv.hideOmniboxInternal()
		} else {
			wv.logger.Debug().Str("pane", string(activePaneID)).Msg("showing existing omnibox")
			wv.omnibox.Show(ctx, query)
			return
		}
	}

	// Create omnibox with pane-specific toast callback
	cfg := wv.omniboxCfg
	cfg.OnToast = func(toastCtx context.Context, message string, level ToastLevel) {
		pv.ShowToast(toastCtx, message, level)
	}
	omnibox := NewOmnibox(ctx, cfg)
	if omnibox == nil {
		wv.logger.Error().Msg("failed to create omnibox")
		return
	}

	// Set parent overlay for sizing
	omnibox.SetParentOverlay(pv.Overlay())

	// Wrap widget for layout system
	omniboxWidget := omnibox.WidgetAsLayout(wv.factory)
	if omniboxWidget == nil {
		wv.logger.Error().Msg("failed to wrap omnibox widget")
		return
	}

	// Add to pane overlay
	pv.AddOverlayWidget(omniboxWidget)

	// Store references
	wv.omnibox = omnibox
	wv.omniboxWidget = omniboxWidget
	wv.omniboxPaneID = activePaneID

	// Show the omnibox
	omnibox.Show(ctx, query)

	wv.logger.Debug().Str("paneID", string(activePaneID)).Msg("omnibox shown")
}

// HideOmnibox hides and destroys the current omnibox.
func (wv *WorkspaceView) HideOmnibox() {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.hideOmniboxInternal()
}

// hideOmniboxInternal destroys the omnibox without locking.
func (wv *WorkspaceView) hideOmniboxInternal() {
	if wv.omnibox == nil {
		return
	}

	// Hide the omnibox first (use Background context since this is internal cleanup)
	wv.omnibox.Hide(context.Background())

	// Remove from pane overlay
	if pv := wv.paneViews[wv.omniboxPaneID]; pv != nil && wv.omniboxWidget != nil {
		// The omnibox widget may have been reparented during a rebuild/move.
		// Avoid GTK criticals by only removing from the overlay that owns it.
		if parent := wv.omniboxWidget.GetParent(); parent == pv.Overlay() {
			pv.RemoveOverlayWidget(wv.omniboxWidget)
		} else if parent != nil {
			wv.omniboxWidget.Unparent()
		}
	}

	// Clear references
	wv.omnibox = nil
	wv.omniboxWidget = nil
	wv.omniboxPaneID = ""

	wv.logger.Debug().Msg("omnibox hidden and destroyed")
}

// ShowFindBar creates and shows the find bar in the active pane.
func (wv *WorkspaceView) ShowFindBar(ctx context.Context) {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	// If find bar already exists, just show it
	if wv.findBar != nil {
		wv.findBar.Show()
		return
	}

	activePaneID := wv.getActivePaneIDInternal()
	pv := wv.paneViews[activePaneID]
	if pv == nil {
		wv.logger.Warn().Str("paneID", string(activePaneID)).Msg("cannot show find bar: active pane not found")
		return
	}

	cfg := wv.findBarCfg
	cfg.OnClose = func() {
		wv.HideFindBar()
	}
	findBar := NewFindBar(ctx, cfg)
	if findBar == nil {
		wv.logger.Error().Msg("failed to create find bar")
		return
	}

	findBarWidget := findBar.WidgetAsLayout(wv.factory)
	if findBarWidget == nil {
		wv.logger.Error().Msg("failed to wrap find bar widget")
		return
	}

	pv.AddOverlayWidget(findBarWidget)

	if cfg.GetFindController != nil {
		controller := cfg.GetFindController(activePaneID)
		findBar.SetFindController(controller)
	}

	wv.findBar = findBar
	wv.findBarWidget = findBarWidget
	wv.findBarPaneID = activePaneID

	findBar.Show()

	wv.logger.Debug().Str("paneID", string(activePaneID)).Msg("find bar shown")
}

// HideFindBar hides and destroys the current find bar.
func (wv *WorkspaceView) HideFindBar() {
	wv.mu.Lock()
	defer wv.mu.Unlock()

	wv.hideFindBarInternal()
}

// FindNext triggers the next match in the find bar if available.
func (wv *WorkspaceView) FindNext() {
	wv.mu.RLock()
	findBar := wv.findBar
	wv.mu.RUnlock()

	if findBar != nil {
		findBar.FindNext()
	}
}

// FindPrevious triggers the previous match in the find bar if available.
func (wv *WorkspaceView) FindPrevious() {
	wv.mu.RLock()
	findBar := wv.findBar
	wv.mu.RUnlock()

	if findBar != nil {
		findBar.FindPrevious()
	}
}

// IsFindBarVisible returns whether the find bar is currently visible.
func (wv *WorkspaceView) IsFindBarVisible() bool {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.findBar != nil && wv.findBar.IsVisible()
}

// hideFindBarInternal destroys the find bar without locking.
func (wv *WorkspaceView) hideFindBarInternal() {
	if wv.findBar == nil {
		return
	}

	wv.findBar.Hide()

	if pv := wv.paneViews[wv.findBarPaneID]; pv != nil && wv.findBarWidget != nil {
		if parent := wv.findBarWidget.GetParent(); parent == pv.Overlay() {
			pv.RemoveOverlayWidget(wv.findBarWidget)
		} else if parent != nil {
			wv.findBarWidget.Unparent()
		}
	}

	wv.findBar = nil
	wv.findBarWidget = nil
	wv.findBarPaneID = ""

	wv.logger.Debug().Msg("find bar hidden and destroyed")
}

// GetOmnibox returns the current omnibox if visible.
func (wv *WorkspaceView) GetOmnibox() *Omnibox {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.omnibox
}

// IsOmniboxVisible returns whether the omnibox is currently visible.
func (wv *WorkspaceView) IsOmniboxVisible() bool {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.omnibox != nil && wv.omnibox.IsVisible()
}

// GetActivePaneView returns the PaneView for the current active pane.
func (wv *WorkspaceView) GetActivePaneView() *PaneView {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.paneViews[wv.getActivePaneIDInternal()]
}

// KeyboardFocusSuppressDuration is the time to suppress hover focus after keyboard navigation.
const KeyboardFocusSuppressDuration = 300 * time.Millisecond

// SuppressHover temporarily blocks hover focus changes after keyboard navigation.
// This prevents the race condition where a pending hover timer overrides
// an explicit keyboard focus change (Issue #89).
func (wv *WorkspaceView) SuppressHover(duration time.Duration) {
	wv.mu.Lock()
	wv.hoverSuppressedUntil = time.Now().Add(duration)
	wv.mu.Unlock()
}

// IsHoverSuppressed returns true if hover focus is temporarily suppressed.
func (wv *WorkspaceView) IsHoverSuppressed() bool {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return time.Now().Before(wv.hoverSuppressedUntil)
}

// SetHoverFocusLocked enables or disables hover-to-focus behavior.
func (wv *WorkspaceView) SetHoverFocusLocked(locked bool) {
	wv.hoverFocusLocked.Store(locked)
}

// IsHoverFocusLocked returns whether hover-to-focus is currently locked.
func (wv *WorkspaceView) IsHoverFocusLocked() bool {
	return wv.hoverFocusLocked.Load()
}

// CancelAllPendingHovers cancels any pending hover timers on all pane views.
// Called when keyboard navigation occurs to ensure hover doesn't override keyboard focus.
func (wv *WorkspaceView) CancelAllPendingHovers() {
	wv.mu.RLock()
	defer wv.mu.RUnlock()

	for _, pv := range wv.paneViews {
		if pv != nil {
			pv.CancelPendingHover()
		}
	}
}
