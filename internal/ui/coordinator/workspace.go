package coordinator

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	domainurl "bnema.dev/dumber/internal/domain/url"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/component"
	"bnema.dev/dumber/internal/ui/coordinator/content"
	"bnema.dev/dumber/internal/ui/focus"
	"bnema.dev/dumber/internal/ui/layout"
	"github.com/rs/zerolog"
)

const (
	defaultPaneTitle = "Untitled"
	nilString        = "nil"
)

// WorkspaceCoordinator manages pane operations within a workspace.
type WorkspaceCoordinator struct {
	panesUC        *usecase.ManagePanesUseCase
	focusMgr       *focus.Manager
	stackedPaneMgr *component.StackedPaneManager
	widgetFactory  layout.WidgetFactory
	contentCoord   *content.Coordinator

	// Config-derived values (injected to avoid direct config dependency)
	newPaneURL           string
	resizeStepPercent    float64
	resizeMinPanePercent float64

	// Callbacks to avoid circular dependencies
	getActiveWS      func() (*entity.Workspace, *component.WorkspaceView)
	getWSForPane     func(entity.PaneID) (*entity.Workspace, *component.WorkspaceView)
	generateID       func() string
	onCloseLastPane  func(ctx context.Context, paneID entity.PaneID) error
	onCreatePopupTab func(ctx context.Context, input content.InsertPopupInput) error // For tabbed popup behavior
	onStateChanged   func()                                                          // For session snapshots
	onPaneClosed     func(paneID entity.PaneID)                                      // For pane-specific cleanup hooks
}

// WorkspaceCoordinatorConfig holds configuration for WorkspaceCoordinator.
type WorkspaceCoordinatorConfig struct {
	PanesUC        *usecase.ManagePanesUseCase
	FocusMgr       *focus.Manager
	StackedPaneMgr *component.StackedPaneManager
	WidgetFactory  layout.WidgetFactory
	ContentCoord   *content.Coordinator
	GetActiveWS    func() (*entity.Workspace, *component.WorkspaceView)
	// GetWSForPane finds the workspace of a pane, whichever tab it is in.
	// Only the active workspace is searched when it is nil.
	GetWSForPane         func(entity.PaneID) (*entity.Workspace, *component.WorkspaceView)
	GenerateID           func() string
	NewPaneURL           string
	ResizeStepPercent    float64
	ResizeMinPanePercent float64
}

type splitContext struct {
	ws             *entity.Workspace
	wsView         *component.WorkspaceView
	activePane     *entity.PaneNode
	existingWidget layout.Widget
	isStackSplit   bool
}

type stackPaneContext struct {
	ws            *entity.Workspace
	wsView        *component.WorkspaceView
	activeNode    *entity.PaneNode
	activePaneID  entity.PaneID
	originalTitle string
}

const (
	defaultResizeStepPercent    = 0.05
	defaultResizeMinPanePercent = 0.1
)

func widgetAllocation(widget layout.Widget) (int, int) {
	if widget == nil {
		return 0, 0
	}
	return widget.GetAllocatedWidth(), widget.GetAllocatedHeight()
}

// clampResizeStep clamps resizeStepPercent to (0, 0.5], returning the default (0.05) if out of range.
func clampResizeStep(v float64) float64 {
	if v <= 0 || v > 0.5 {
		return defaultResizeStepPercent
	}
	return v
}

// clampResizeMin clamps resizeMinPanePercent to (0, 0.5), returning the default (0.1) if out of range.
func clampResizeMin(v float64) float64 {
	if v <= 0 || v >= 0.5 {
		return defaultResizeMinPanePercent
	}
	return v
}

// NewWorkspaceCoordinator creates a new WorkspaceCoordinator.
func NewWorkspaceCoordinator(ctx context.Context, cfg WorkspaceCoordinatorConfig) *WorkspaceCoordinator {
	log := logging.FromContext(ctx)
	log.Debug().Msg("creating workspace coordinator")

	return &WorkspaceCoordinator{
		panesUC:              cfg.PanesUC,
		focusMgr:             cfg.FocusMgr,
		stackedPaneMgr:       cfg.StackedPaneMgr,
		widgetFactory:        cfg.WidgetFactory,
		contentCoord:         cfg.ContentCoord,
		getActiveWS:          cfg.GetActiveWS,
		getWSForPane:         cfg.GetWSForPane,
		generateID:           cfg.GenerateID,
		newPaneURL:           cfg.NewPaneURL,
		resizeStepPercent:    clampResizeStep(cfg.ResizeStepPercent),
		resizeMinPanePercent: clampResizeMin(cfg.ResizeMinPanePercent),
	}
}

// SetOnCloseLastPane sets the callback for when the last pane of a tab, given
// by its ID, is closed.
func (c *WorkspaceCoordinator) SetOnCloseLastPane(fn func(ctx context.Context, paneID entity.PaneID) error) {
	c.onCloseLastPane = fn
}

// SetOnStateChanged sets the callback for when workspace state changes (for session snapshots).
func (c *WorkspaceCoordinator) SetOnStateChanged(fn func()) {
	c.onStateChanged = fn
}

// SetOnPaneClosed sets a callback invoked after a pane is successfully closed.
func (c *WorkspaceCoordinator) SetOnPaneClosed(fn func(paneID entity.PaneID)) {
	c.onPaneClosed = fn
}

// notifyStateChanged triggers the state changed callback if set.
func (c *WorkspaceCoordinator) notifyStateChanged() {
	if c.onStateChanged != nil {
		c.onStateChanged()
	}
}

// setupPaneViewHover configures hover-to-focus behavior on a PaneView.
func setupPaneViewHover(ctx context.Context, pv *component.PaneView, wsView *component.WorkspaceView) {
	pv.SetOnHover(func(paneID entity.PaneID) {
		// Skip if this pane is already active
		if wsView.GetActivePaneID() == paneID {
			return
		}

		// Activate the hovered pane and grab focus
		if err := wsView.SetActivePaneID(paneID); err == nil {
			wsView.FocusPane(paneID)
		}
	})

	pv.AttachHoverHandler(ctx)
}

// Split splits the active pane in the given direction.
func (c *WorkspaceCoordinator) Split(ctx context.Context, direction usecase.SplitDirection) error {
	return c.splitWithInitialURL(ctx, direction, c.newPaneURL, true)
}

// SplitWithURL splits the active pane in the given direction and loads initialURL.
func (c *WorkspaceCoordinator) SplitWithURL(ctx context.Context, direction usecase.SplitDirection, initialURL string) error {
	return c.splitWithInitialURL(ctx, direction, initialURL, true)
}

// SplitWithURLWithoutOmnibox splits the active pane without opening the omnibox.
func (c *WorkspaceCoordinator) SplitWithURLWithoutOmnibox(ctx context.Context, direction usecase.SplitDirection, initialURL string) error {
	return c.splitWithInitialURL(ctx, direction, initialURL, false)
}

func (c *WorkspaceCoordinator) splitWithInitialURL(
	ctx context.Context,
	direction usecase.SplitDirection,
	initialURL string,
	notifyNewPane bool,
) error {
	log := logging.FromContext(ctx)

	splitCtx, err := c.prepareSplit(ctx, direction)
	if err != nil {
		return err
	}

	output, err := c.panesUC.Split(ctx, usecase.SplitPaneInput{
		Workspace:  splitCtx.ws,
		TargetPane: splitCtx.activePane,
		Direction:  direction,
		InitialURL: initialURL,
	})
	if err != nil {
		log.Error().Err(err).Str("direction", string(direction)).Msg("failed to split pane")
		return err
	}

	// Remember old active pane before changing
	oldActivePaneID := splitCtx.activePane.Pane.ID

	// Set the new pane as active
	splitCtx.ws.ActivePaneID = output.NewPaneNode.Pane.ID

	// Update the workspace view
	if splitCtx.wsView != nil {
		if err := c.applySplitToView(
			ctx, splitCtx.wsView, splitCtx.ws, output, direction,
			splitCtx.existingWidget, splitCtx.isStackSplit, oldActivePaneID,
		); err != nil {
			if rollbackErr := c.ClosePaneByID(ctx, output.NewPaneNode.Pane.ID); rollbackErr != nil {
				log.Warn().Err(rollbackErr).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to roll back split pane")
			}
			splitCtx.ws.ActivePaneID = oldActivePaneID
			c.notifyStateChanged()
			return err
		}
		if notifyNewPane {
			splitCtx.wsView.NotifyNewPaneCreated(ctx)
		}
	}

	// Notify state change for session snapshots
	c.notifyStateChanged()

	log.Info().Str("direction", string(direction)).Str("new_pane_id", string(output.NewPaneNode.Pane.ID)).Msg("pane split completed")

	return nil
}

// ToggleSystemViewRight focuses an existing system view pane, closes it if it is
// already active, or opens it in a right split when no matching pane exists.
func (c *WorkspaceCoordinator) ToggleSystemViewRight(ctx context.Context, targetURL string) error {
	log := logging.FromContext(ctx)
	targetURL = domainurl.Normalize(targetURL)
	if targetURL == "" {
		return fmt.Errorf("system view URL is required")
	}
	if c.getActiveWS == nil {
		log.Warn().Str("url", targetURL).Msg("active workspace provider not configured")
		return fmt.Errorf("system view toggle: active workspace provider not configured")
	}

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Str("url", targetURL).Msg("no active workspace for system view toggle")
		return fmt.Errorf("system view toggle: no active workspace")
	}

	activePane := ws.ActivePane()
	if paneMatchesURL(activePane, targetURL) {
		if ws.PaneCount() <= 1 {
			log.Debug().Str("url", targetURL).Msg("system view is active in the last pane; leaving it open")
			return nil
		}
		log.Debug().Str("url", targetURL).Msg("system view already active; closing pane")
		return c.ClosePane(ctx)
	}

	if existing := findPaneByURL(ws, targetURL); existing != nil {
		log.Debug().Str("url", targetURL).Str("pane_id", string(existing.ID)).Msg("focusing existing system view pane")
		c.focusExistingPane(ctx, ws, wsView, existing.ID)
		return nil
	}

	log.Debug().Str("url", targetURL).Msg("opening system view in right split")
	return c.SplitWithURL(ctx, usecase.SplitRight, targetURL)
}

func paneMatchesURL(node *entity.PaneNode, targetURL string) bool {
	return node != nil && node.Pane != nil && comparablePaneURL(node.Pane.URI) == comparablePaneURL(targetURL)
}

func findPaneByURL(ws *entity.Workspace, targetURL string) *entity.Pane {
	if ws == nil {
		return nil
	}
	targetURL = comparablePaneURL(targetURL)
	for _, pane := range ws.AllPanes() {
		if pane != nil && comparablePaneURL(pane.URI) == targetURL {
			return pane
		}
	}
	return nil
}

func comparablePaneURL(raw string) string {
	normalized := domainurl.Normalize(raw)
	parsed, err := url.Parse(normalized)
	if err != nil || !strings.EqualFold(parsed.Scheme, "dumb") {
		return normalized
	}
	page := parsed.Host
	if page == "" {
		page = parsed.Opaque
	}
	if page == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return normalized
	}
	return "dumb:" + page
}

// FocusPaneByID makes an existing pane the active pane of ws, revealing it in
// its stack when needed and giving it keyboard focus in wsView.
func (c *WorkspaceCoordinator) FocusPaneByID(
	ctx context.Context,
	ws *entity.Workspace,
	wsView *component.WorkspaceView,
	paneID entity.PaneID,
) {
	if ws == nil || ws.FindPane(paneID) == nil {
		return
	}
	c.focusExistingPane(ctx, ws, wsView, paneID)
}

func (c *WorkspaceCoordinator) focusExistingPane(
	ctx context.Context,
	ws *entity.Workspace,
	wsView *component.WorkspaceView,
	paneID entity.PaneID,
) {
	oldActivePaneID := ws.ActivePaneID
	ws.ActivePaneID = paneID
	paneNode := ws.FindPane(paneID)
	if paneNode != nil && paneNode.Parent != nil && paneNode.Parent.IsStacked {
		setActiveStackIndexForChild(paneNode.Parent, paneNode)
	}

	if wsView != nil {
		wsView.CancelAllPendingHovers()
		wsView.SuppressHover(component.KeyboardFocusSuppressDuration)
		if oldActivePaneID != "" && oldActivePaneID != paneID {
			wsView.DeactivatePane(oldActivePaneID)
		}
		if err := wsView.SetActivePaneID(paneID); err != nil {
			logging.FromContext(ctx).Warn().Err(err).Str("pane_id", string(paneID)).Msg("failed to focus existing pane in view")
		} else {
			wsView.FocusPane(paneID)
		}
		if paneNode != nil && paneNode.Parent != nil && paneNode.Parent.IsStacked {
			c.syncStackedViewActive(ctx, wsView, paneNode)
		}
	}

	c.notifyStateChanged()
}

func setActiveStackIndexForChild(parent, child *entity.PaneNode) {
	if parent == nil || child == nil {
		return
	}
	for i, candidate := range parent.Children {
		if candidate == child {
			parent.ActiveStackIndex = i
			return
		}
	}
}

func (c *WorkspaceCoordinator) prepareSplit(
	ctx context.Context,
	direction usecase.SplitDirection,
) (*splitContext, error) {
	log := logging.FromContext(ctx)
	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil, fmt.Errorf("panes use case not available")
	}
	if c.getActiveWS == nil {
		log.Warn().Msg("active workspace provider not configured")
		return nil, fmt.Errorf("active workspace provider not configured")
	}

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil, fmt.Errorf("no active workspace")
	}

	activePane := ws.ActivePane()
	if activePane == nil || activePane.Pane == nil {
		log.Warn().Msg("no active pane to split")
		return nil, fmt.Errorf("no active pane to split")
	}

	// Check if active pane is inside a stack
	isInStack := activePane.Parent != nil && activePane.Parent.IsStacked
	// isStackSplit is only true for horizontal splits - these use a special code path
	isStackSplit := (direction == usecase.SplitLeft || direction == usecase.SplitRight) && isInStack

	var existingWidget layout.Widget
	if wsView != nil {
		existingWidget = c.resolveSplitWidget(wsView, activePane, isInStack)
	}

	return &splitContext{
		ws:             ws,
		wsView:         wsView,
		activePane:     activePane,
		existingWidget: existingWidget,
		isStackSplit:   isStackSplit,
	}, nil
}

func (c *WorkspaceCoordinator) resolveSplitWidget(
	wsView *component.WorkspaceView,
	activePane *entity.PaneNode,
	isInStack bool,
) layout.Widget {
	if wsView == nil {
		return nil
	}

	// When splitting from inside a stack (any direction), we need the stack widget
	// because the domain model promotes the split to happen around the stack container
	if isInStack {
		tr := wsView.TreeRenderer()
		if tr == nil {
			return nil
		}

		stackedView := tr.GetStackedViewForPane(string(activePane.Pane.ID))
		if stackedView == nil {
			return nil
		}

		return stackedView.Widget()
	}

	return wsView.GetRootWidget()
}

func (c *WorkspaceCoordinator) applySplitToView(
	ctx context.Context,
	wsView *component.WorkspaceView,
	ws *entity.Workspace,
	output *usecase.SplitPaneOutput,
	direction usecase.SplitDirection,
	existingWidget layout.Widget,
	isStackSplit bool,
	oldActivePaneID entity.PaneID,
) error {
	log := logging.FromContext(ctx)
	needsAttach := false

	if existingWidget != nil {
		var splitErr error
		if isStackSplit {
			splitErr = c.doIncrementalStackSplit(ctx, wsView, output, direction, existingWidget, oldActivePaneID)
		} else {
			splitErr = c.doIncrementalSplit(ctx, wsView, ws, output, direction, existingWidget, oldActivePaneID)
		}

		if splitErr != nil {
			log.Warn().Err(splitErr).Msg("incremental split failed, falling back to rebuild")
			if err := wsView.Rebuild(ctx); err != nil {
				log.Error().Err(err).Msg("failed to rebuild workspace view")
				return fmt.Errorf("rebuild workspace view after split: %w", err)
			}
			needsAttach = true
		}
	} else {
		if err := wsView.Rebuild(ctx); err != nil {
			log.Error().Err(err).Msg("failed to rebuild workspace view")
			return fmt.Errorf("rebuild workspace view after split: %w", err)
		}
		needsAttach = true
	}

	if needsAttach {
		c.contentCoord.AttachToWorkspace(ctx, ws, wsView)
		c.SetupStackedPaneCallbacks(ctx, ws, wsView)
	}
	if err := wsView.SetActivePaneID(ws.ActivePaneID); err != nil {
		log.Warn().Err(err).Msg("failed to set active pane in workspace view")
		return fmt.Errorf("activate split pane: %w", err)
	}
	wsView.FocusPane(ws.ActivePaneID)
	return nil
}

// doIncrementalStackSplit performs an incremental split around an existing stacked pane.
func (c *WorkspaceCoordinator) doIncrementalStackSplit(
	ctx context.Context,
	wsView *component.WorkspaceView,
	output *usecase.SplitPaneOutput,
	direction usecase.SplitDirection,
	existingStackWidget layout.Widget,
	oldActivePaneID entity.PaneID,
) error {
	log := logging.FromContext(ctx)
	factory := wsView.Factory()

	log.Debug().
		Str("direction", string(direction)).
		Str("new_pane_id", string(output.NewPaneNode.Pane.ID)).
		Str("old_active_pane_id", string(oldActivePaneID)).
		Msg("performing incremental stack split")

	// 1. Deactivate the old active pane (in the stack)
	if oldPaneView := wsView.GetPaneView(oldActivePaneID); oldPaneView != nil {
		oldPaneView.SetActive(false)
	}

	// 2. Determine if this is a root split or non-root split
	// The grandparent of the new split node tells us where the stack currently sits
	grandparentNode := output.ParentNode.Parent
	isRootSplit := grandparentNode == nil

	log.Debug().
		Bool("is_root_split", isRootSplit).
		Str("grandparent_id", func() string {
			if grandparentNode != nil {
				return grandparentNode.ID
			}
			return nilString
		}()).
		Msg("stack split: determined split type")

	// 3. Create new PaneView for the new pane (without WebView - will attach later)
	newPaneView := component.NewPaneView(ctx, factory, output.NewPaneNode.Pane.ID, nil)
	setupPaneViewHover(ctx, newPaneView, wsView)

	// 4. Wrap the new PaneView in a StackedView
	newStackedView := layout.NewStackedView(factory)
	newStackedView.AddPane(ctx, string(output.NewPaneNode.Pane.ID), output.NewPaneNode.Pane.Title, "", newPaneView.Widget())

	tr := wsView.TreeRenderer()

	// 5. Handle root vs non-root split differently
	if isRootSplit {
		// Root split: stack is direct child of container
		wsView.ClearRootWidgetRef()
		wsView.Container().Remove(existingStackWidget)

		// Create a SplitView with the appropriate orientation and child placement
		var splitView *layout.SplitView
		if direction == usecase.SplitLeft {
			splitView = layout.NewSplitView(ctx, factory, layout.OrientationHorizontal,
				newStackedView.Widget(), existingStackWidget, output.SplitRatio)
		} else {
			splitView = layout.NewSplitView(ctx, factory, layout.OrientationHorizontal,
				existingStackWidget, newStackedView.Widget(), output.SplitRatio)
		}
		c.wireSplitRatioPersistence(ctx, splitView, output.ParentNode.ID)

		wsView.SetRootWidgetDirect(splitView.Widget())

		if tr != nil {
			tr.RegisterSplit(output.ParentNode.ID, splitView.Widget(), layout.OrientationHorizontal)
		}
	} else {
		// Non-root split: stack is inside another split, need to replace in grandparent
		if tr == nil {
			return fmt.Errorf("tree renderer not available for non-root stack split")
		}

		grandparentWidget := tr.Lookup(grandparentNode.ID)
		if grandparentWidget == nil {
			log.Warn().Str("grandparent_id", grandparentNode.ID).Msg("grandparent widget not found")
			return fmt.Errorf("grandparent widget not found")
		}

		panedWidget, ok := grandparentWidget.(layout.PanedWidget)
		if !ok {
			log.Warn().Msg("grandparent widget is not a PanedWidget")
			return fmt.Errorf("grandparent is not a PanedWidget")
		}

		// Determine if the stack's parent (the new split node) is start or end child
		isStartChild := grandparentNode.Left() == output.ParentNode

		log.Debug().
			Bool("is_start_child", isStartChild).
			Msg("stack split: determined position in grandparent")

		// Clear the position first to unparent the stack widget
		if isStartChild {
			panedWidget.SetStartChild(nil)
		} else {
			panedWidget.SetEndChild(nil)
		}

		// Create the new split view
		var splitView *layout.SplitView
		if direction == usecase.SplitLeft {
			splitView = layout.NewSplitView(ctx, factory, layout.OrientationHorizontal,
				newStackedView.Widget(), existingStackWidget, output.SplitRatio)
		} else {
			splitView = layout.NewSplitView(ctx, factory, layout.OrientationHorizontal,
				existingStackWidget, newStackedView.Widget(), output.SplitRatio)
		}
		c.wireSplitRatioPersistence(ctx, splitView, output.ParentNode.ID)

		// Put the new split view in the grandparent's slot
		if isStartChild {
			panedWidget.SetStartChild(splitView.Widget())
		} else {
			panedWidget.SetEndChild(splitView.Widget())
		}

		tr.RegisterSplit(output.ParentNode.ID, splitView.Widget(), layout.OrientationHorizontal)

		log.Debug().
			Bool("was_start_child", isStartChild).
			Msg("stack split: replaced stack in grandparent with new split view")
	}

	// 6. Register the new pane in tracking maps and activate it
	wsView.RegisterPaneView(output.NewPaneNode.Pane.ID, newPaneView)
	newPaneView.SetActive(true)

	if tr != nil {
		tr.RegisterPaneInStack(string(output.NewPaneNode.Pane.ID), newStackedView)
	}

	// 7. Attach WebView only for the new pane
	wv, err := c.ensureNewPaneWebView(ctx, output.NewPaneNode.Pane)
	if err != nil {
		log.Warn().Err(err).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to ensure webview for new pane")
		if rollbackErr := c.ClosePaneByID(ctx, output.NewPaneNode.Pane.ID); rollbackErr != nil {
			log.Warn().Err(rollbackErr).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to roll back stack split pane")
		}
		if ws := wsView.Workspace(); ws != nil {
			ws.ActivePaneID = oldActivePaneID
		}
		c.notifyStateChanged()
		return err
	}

	widget := c.contentCoord.WrapWidget(ctx, wv)
	if widget != nil {
		if err := wsView.SetWebViewWidget(output.NewPaneNode.Pane.ID, widget); err != nil {
			log.Warn().Err(err).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to attach webview widget for stack split")
		}
	}

	log.Debug().Msg("incremental stack split completed successfully")
	return nil
}

// doIncrementalSplit performs an incremental split by reusing the existing widget tree.
// This avoids rebuilding the entire tree which would destroy existing WebView widgets.
func (c *WorkspaceCoordinator) doIncrementalSplit(
	ctx context.Context,
	wsView *component.WorkspaceView,
	ws *entity.Workspace,
	output *usecase.SplitPaneOutput,
	direction usecase.SplitDirection,
	existingRootWidget layout.Widget,
	oldActivePaneID entity.PaneID,
) error {
	log := logging.FromContext(ctx)
	factory := wsView.Factory()

	log.Debug().
		Str("direction", string(direction)).
		Str("new_pane_id", string(output.NewPaneNode.Pane.ID)).
		Str("old_active_pane_id", string(oldActivePaneID)).
		Int("pane_count", ws.PaneCount()).
		Msg("performing incremental split")

	// 1. Deactivate the old active pane
	if oldPaneView := wsView.GetPaneView(oldActivePaneID); oldPaneView != nil {
		oldPaneView.SetActive(false)
	}

	// 2. Get the active pane's StackedView widget (what we're actually splitting)
	tr := wsView.TreeRenderer()
	if tr == nil {
		return fmt.Errorf("tree renderer not available")
	}

	activeStackedView := tr.GetStackedViewForPane(string(oldActivePaneID))
	if activeStackedView == nil {
		log.Warn().Msg("no stacked view found for active pane")
		return fmt.Errorf("no stacked view found for active pane")
	}
	activePaneWidget := activeStackedView.Widget()
	activeStackWidth, activeStackHeight := widgetAllocation(activePaneWidget)
	log.Debug().
		Str("old_active_pane_id", string(oldActivePaneID)).
		Int("active_stack_widget_alloc_width", activeStackWidth).
		Int("active_stack_widget_alloc_height", activeStackHeight).
		Msg("incremental split: active stacked view before replacement")

	// 3. Determine if this is a root split by checking domain tree
	// output.ParentNode is the NEW split node (h0)
	// output.ParentNode's parent in domain tree is the ORIGINAL parent (f0) or nil if root
	grandparentNode := output.ParentNode.Parent
	isRootSplit := grandparentNode == nil

	log.Debug().
		Bool("is_root_split", isRootSplit).
		Str("grandparent_id", func() string {
			if grandparentNode != nil {
				return grandparentNode.ID
			}
			return nilString
		}()).
		Msg("determined split type")

	// 4. Create new PaneView for the new pane
	newPaneView := component.NewPaneView(ctx, factory, output.NewPaneNode.Pane.ID, nil)
	setupPaneViewHover(ctx, newPaneView, wsView)

	// 5. Wrap the new PaneView in a StackedView
	newStackedView := layout.NewStackedView(factory)
	newStackedView.AddPane(ctx, string(output.NewPaneNode.Pane.ID), output.NewPaneNode.Pane.Title, "", newPaneView.Widget())

	orientation, existingFirst, ok := splitOrientation(direction)
	if !ok {
		return fmt.Errorf("unsupported split direction: %s", direction)
	}

	// 7. Handle root vs non-root split differently
	if isRootSplit {
		if err := c.replaceRootSplit(
			ctx,
			wsView,
			tr,
			factory,
			existingRootWidget,
			newStackedView,
			output,
			orientation,
			existingFirst,
			oldActivePaneID,
		); err != nil {
			return err
		}
	} else {
		if err := c.replaceNonRootSplit(
			ctx,
			tr,
			factory,
			grandparentNode,
			output,
			activePaneWidget,
			newStackedView,
			orientation,
			existingFirst,
			oldActivePaneID,
		); err != nil {
			return err
		}
	}

	// 8. Register the new pane in tracking maps and activate it
	wsView.RegisterPaneView(output.NewPaneNode.Pane.ID, newPaneView)
	newPaneView.SetActive(true)

	// Register the new pane's StackedView mapping
	tr.RegisterPaneInStack(string(output.NewPaneNode.Pane.ID), newStackedView)

	// 9. Attach WebView only for the new pane
	wv, err := c.ensureNewPaneWebView(ctx, output.NewPaneNode.Pane)
	if err != nil {
		log.Warn().Err(err).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to ensure webview for new pane")
		if rollbackErr := c.ClosePaneByID(ctx, output.NewPaneNode.Pane.ID); rollbackErr != nil {
			log.Warn().Err(rollbackErr).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to roll back incremental split pane")
		}
		ws.ActivePaneID = oldActivePaneID
		c.notifyStateChanged()
		return err
	}

	widget := c.contentCoord.WrapWidget(ctx, wv)
	if widget != nil {
		if err := wsView.SetWebViewWidget(output.NewPaneNode.Pane.ID, widget); err != nil {
			log.Warn().Err(err).Str("pane_id", string(output.NewPaneNode.Pane.ID)).Msg("failed to attach webview widget for split")
		}
	}

	log.Debug().Msg("incremental split completed successfully")
	return nil
}

// ensureNewPaneWebView returns the WebView of a pane that was just created and
// starts loading its page. A popup already has a WebView, which the popup
// manager navigates: loading it here too would send the request twice.
func (c *WorkspaceCoordinator) ensureNewPaneWebView(ctx context.Context, pane *entity.Pane) (port.WebView, error) {
	existing := c.contentCoord.GetWebView(pane.ID)
	wv, err := c.contentCoord.EnsureWebView(ctx, pane.ID)
	if err != nil {
		return nil, err
	}
	if wv != existing && pane.URI != "" {
		if err := wv.LoadURI(ctx, pane.URI); err != nil {
			logging.FromContext(ctx).Warn().Err(err).Str("uri", pane.URI).Msg("failed to load URI for new pane")
		}
	}
	return wv, nil
}

func splitOrientation(direction usecase.SplitDirection) (layout.Orientation, bool, bool) {
	switch direction {
	case usecase.SplitRight:
		return layout.OrientationHorizontal, true, true
	case usecase.SplitLeft:
		return layout.OrientationHorizontal, false, true
	case usecase.SplitDown:
		return layout.OrientationVertical, true, true
	case usecase.SplitUp:
		return layout.OrientationVertical, false, true
	default:
		return layout.OrientationHorizontal, false, false
	}
}

func (c *WorkspaceCoordinator) wireSplitRatioPersistence(ctx context.Context, splitView *layout.SplitView, splitNodeID string) {
	if c == nil || splitView == nil || splitNodeID == "" {
		return
	}

	splitView.SetOnRatioChanged(func(ratio float64) {
		if err := c.SetSplitRatio(ctx, splitNodeID, ratio); err != nil {
			logging.FromContext(ctx).Warn().Err(err).Str("split_node_id", splitNodeID).Msg("failed to persist split ratio")
		}
	})
}

func (c *WorkspaceCoordinator) replaceRootSplit(
	ctx context.Context,
	wsView *component.WorkspaceView,
	tr *layout.TreeRenderer,
	factory layout.WidgetFactory,
	existingRootWidget layout.Widget,
	newStackedView *layout.StackedView,
	output *usecase.SplitPaneOutput,
	orientation layout.Orientation,
	existingFirst bool,
	oldActivePaneID entity.PaneID,
) error {
	wsView.ClearRootWidgetRef()
	wsView.Container().Remove(existingRootWidget)

	var splitView *layout.SplitView
	if existingFirst {
		splitView = layout.NewSplitView(ctx, factory, orientation,
			existingRootWidget, newStackedView.Widget(), output.SplitRatio)
	} else {
		splitView = layout.NewSplitView(ctx, factory, orientation,
			newStackedView.Widget(), existingRootWidget, output.SplitRatio)
	}
	c.wireSplitRatioPersistence(ctx, splitView, output.ParentNode.ID)

	wsView.SetRootWidgetDirect(splitView.Widget())
	tr.RegisterSplit(output.ParentNode.ID, splitView.Widget(), orientation)
	newSplitWidth, newSplitHeight := widgetAllocation(splitView.Widget())
	logging.FromContext(ctx).Debug().
		Str("old_active_pane_id", string(oldActivePaneID)).
		Int("new_split_widget_alloc_width", newSplitWidth).
		Int("new_split_widget_alloc_height", newSplitHeight).
		Str("orientation", orientationString(orientation)).
		Msg("incremental split: replaced root with new split view")

	return nil
}

func (c *WorkspaceCoordinator) replaceNonRootSplit(
	ctx context.Context,
	tr *layout.TreeRenderer,
	factory layout.WidgetFactory,
	grandparentNode *entity.PaneNode,
	output *usecase.SplitPaneOutput,
	activePaneWidget layout.Widget,
	newStackedView *layout.StackedView,
	orientation layout.Orientation,
	existingFirst bool,
	oldActivePaneID entity.PaneID,
) error {
	log := logging.FromContext(ctx)
	grandparentWidget := tr.Lookup(grandparentNode.ID)
	if grandparentWidget == nil {
		log.Warn().Str("grandparent_id", grandparentNode.ID).Msg("grandparent widget not found in TreeRenderer")
		return fmt.Errorf("grandparent widget not found")
	}

	panedWidget, ok := grandparentWidget.(layout.PanedWidget)
	if !ok {
		log.Warn().Msg("grandparent widget is not a PanedWidget, falling back")
		return fmt.Errorf("grandparent is not a PanedWidget")
	}

	isStartChild := grandparentNode.Left() == output.ParentNode

	log.Debug().
		Bool("is_start_child", isStartChild).
		Str("grandparent_left_id", func() string {
			if grandparentNode.Left() != nil {
				return grandparentNode.Left().ID
			}
			return nilString
		}()).
		Str("new_parent_id", output.ParentNode.ID).
		Msg("determined position in grandparent")

	if isStartChild {
		panedWidget.SetStartChild(nil)
	} else {
		panedWidget.SetEndChild(nil)
	}

	var splitView *layout.SplitView
	if existingFirst {
		splitView = layout.NewSplitView(ctx, factory, orientation,
			activePaneWidget, newStackedView.Widget(), output.SplitRatio)
	} else {
		splitView = layout.NewSplitView(ctx, factory, orientation,
			newStackedView.Widget(), activePaneWidget, output.SplitRatio)
	}
	c.wireSplitRatioPersistence(ctx, splitView, output.ParentNode.ID)

	if isStartChild {
		panedWidget.SetStartChild(splitView.Widget())
	} else {
		panedWidget.SetEndChild(splitView.Widget())
	}

	tr.RegisterSplit(output.ParentNode.ID, splitView.Widget(), orientation)
	newSplitWidth, newSplitHeight := widgetAllocation(splitView.Widget())
	log.Debug().
		Str("old_active_pane_id", string(oldActivePaneID)).
		Bool("was_start_child", isStartChild).
		Int("new_split_widget_alloc_width", newSplitWidth).
		Int("new_split_widget_alloc_height", newSplitHeight).
		Str("orientation", orientationString(orientation)).
		Msg("incremental split: replaced pane in grandparent with new split view")

	return nil
}

func orientationString(orientation layout.Orientation) string {
	if orientation == layout.OrientationHorizontal {
		return "horizontal"
	}
	return "vertical"
}

// ClosePane closes the active pane.
func (c *WorkspaceCoordinator) ClosePane(ctx context.Context) error {
	log := logging.FromContext(ctx)

	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil
	}

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil
	}

	activePane := ws.ActivePane()
	if activePane == nil {
		log.Warn().Msg("no active pane to close")
		return nil
	}
	closingPaneID := activePane.Pane.ID

	log.Debug().Str("pane_id", string(closingPaneID)).Msg("closing pane")

	// Don't close the last pane - close the tab instead
	if ws.PaneCount() <= 1 {
		if c.onCloseLastPane != nil {
			return c.onCloseLastPane(ctx, closingPaneID)
		}
		return nil
	}

	// BEFORE domain changes: capture incremental close context.
	closeCtx := c.captureIncrementalCloseContext(wsView, activePane)

	// Now do domain changes
	_, err := c.panesUC.Close(ctx, ws, activePane)
	if err != nil {
		log.Error().Err(err).Msg("failed to close pane")
		return err
	}

	c.finalizePaneClose(
		ctx,
		wsView,
		ws,
		closingPaneID,
		closeCtx,
	)
	if c.onPaneClosed != nil {
		c.onPaneClosed(closingPaneID)
	}

	// Notify state change for session snapshots
	c.notifyStateChanged()

	log.Info().Msg("pane closed")
	return nil
}

// workspaceForPane returns the workspace holding paneID and its view. The pane
// may be in a tab that is not shown.
func (c *WorkspaceCoordinator) workspaceForPane(paneID entity.PaneID) (*entity.Workspace, *component.WorkspaceView) {
	if c.getWSForPane != nil {
		if ws, wsView := c.getWSForPane(paneID); ws != nil {
			return ws, wsView
		}
	}
	return c.getActiveWS()
}

// ClosePaneByID closes a specific pane by ID, whichever tab it is in.
// This is used for closing popup panes when window.close() is called.
func (c *WorkspaceCoordinator) ClosePaneByID(ctx context.Context, paneID entity.PaneID) error {
	log := logging.FromContext(ctx)

	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil
	}

	ws, wsView := c.workspaceForPane(paneID)
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil
	}

	// Find the pane node
	paneNode := ws.FindPane(paneID)
	if paneNode == nil {
		log.Warn().Str("pane_id", string(paneID)).Msg("pane not found")
		return nil
	}

	log.Debug().Str("pane_id", string(paneID)).Msg("closing pane by ID")

	// Don't close the last pane - close the tab instead
	if ws.PaneCount() <= 1 {
		if c.onCloseLastPane != nil {
			return c.onCloseLastPane(ctx, paneID)
		}
		return nil
	}

	// BEFORE domain changes: capture incremental close context.
	closeCtx := c.captureIncrementalCloseContext(wsView, paneNode)

	// Now do domain changes
	_, err := c.panesUC.Close(ctx, ws, paneNode)
	if err != nil {
		log.Error().Err(err).Msg("failed to close pane")
		return err
	}

	c.finalizePaneClose(
		ctx,
		wsView,
		ws,
		paneID,
		closeCtx,
	)
	if c.onPaneClosed != nil {
		c.onPaneClosed(paneID)
	}

	// Notify state change for session snapshots
	c.notifyStateChanged()

	log.Info().Str("pane_id", string(paneID)).Msg("pane closed by ID")
	return nil
}

// doIncrementalClose performs incremental close by promoting sibling without rebuild.
func (c *WorkspaceCoordinator) doIncrementalClose(
	ctx context.Context,
	wsView *component.WorkspaceView,
	closingPaneID entity.PaneID,
	siblingNode *entity.PaneNode,
	parentNode *entity.PaneNode,
	grandparentNode *entity.PaneNode,
	parentWidget layout.Widget,
	siblingIsStartChild bool, // true if sibling is start/left child in parent
	parentIsStartInGrand bool, // true if parent is start/left child in grandparent
) error {
	log := logging.FromContext(ctx)
	if parentNode == nil {
		return fmt.Errorf("parent node missing")
	}
	if siblingNode == nil {
		return fmt.Errorf("sibling node missing")
	}
	if parentWidget == nil {
		return fmt.Errorf("parent widget missing")
	}

	tr := wsView.TreeRenderer()
	if tr == nil {
		return fmt.Errorf("tree renderer not available")
	}

	log.Debug().
		Str("closing_pane", string(closingPaneID)).
		Str("sibling_id", siblingNode.ID).
		Bool("sibling_is_leaf", siblingNode.IsLeaf()).
		Bool("sibling_is_start", siblingIsStartChild).
		Bool("parent_is_start_in_grand", parentIsStartInGrand).
		Msg("performing incremental close")

	// Get sibling's widget
	var siblingWidget layout.Widget
	if siblingNode.IsLeaf() && siblingNode.Pane != nil {
		stackedView := tr.GetStackedViewForPane(string(siblingNode.Pane.ID))
		if stackedView != nil {
			siblingWidget = stackedView.Widget()
		}
	} else {
		// Sibling is a split node
		siblingWidget = tr.Lookup(siblingNode.ID)
	}

	if siblingWidget == nil {
		return fmt.Errorf("sibling widget not found")
	}

	// Cast parent widget to PanedWidget
	panedWidget, ok := parentWidget.(layout.PanedWidget)
	if !ok {
		return fmt.Errorf("parent widget is not a PanedWidget")
	}

	// Remove BOTH children from parent paned before any reparenting
	// This is critical - GTK requires widgets to be unparented before reparenting
	// Order: unparent closing pane first, then sibling
	if siblingIsStartChild {
		// Sibling is start, closing pane is end
		panedWidget.SetEndChild(nil)   // Unparent closing pane
		panedWidget.SetStartChild(nil) // Unparent sibling
	} else {
		// Sibling is end, closing pane is start
		panedWidget.SetStartChild(nil) // Unparent closing pane
		panedWidget.SetEndChild(nil)   // Unparent sibling
	}

	if grandparentNode == nil {
		// Sibling becomes new root
		// Remove the old root (parent paned) from container manually since
		// ClearRootWidgetRef only clears the reference, not the actual widget
		wsView.Container().Remove(parentWidget)
		wsView.ClearRootWidgetRef()

		// Grab focus on sibling before reparenting to avoid GTK focus warnings
		siblingWidget.GrabFocus()

		// Ensure sibling expands to fill container (was constrained by paned before)
		siblingWidget.SetHexpand(true)
		siblingWidget.SetVexpand(true)

		wsView.SetRootWidgetDirect(siblingWidget)

		log.Debug().Msg("sibling promoted to root")
	} else {
		// Replace parent with sibling in grandparent
		grandparentWidget := tr.Lookup(grandparentNode.ID)
		if grandparentWidget == nil {
			return fmt.Errorf("grandparent widget not found")
		}

		grandPaned, ok := grandparentWidget.(layout.PanedWidget)
		if !ok {
			return fmt.Errorf("grandparent widget is not a PanedWidget")
		}

		// Grab focus on sibling before reparenting to avoid GTK focus warnings
		siblingWidget.GrabFocus()

		// Remove parent from grandparent using known position from domain tree
		if parentIsStartInGrand {
			grandPaned.SetStartChild(nil)
		} else {
			grandPaned.SetEndChild(nil)
		}

		// Insert sibling at same position
		if parentIsStartInGrand {
			grandPaned.SetStartChild(siblingWidget)
		} else {
			grandPaned.SetEndChild(siblingWidget)
		}

		log.Debug().Bool("was_start_child", parentIsStartInGrand).Msg("sibling promoted in grandparent")
	}

	// Clean up tracking
	tr.UnregisterWidget(parentNode.ID)
	wsView.UnregisterPaneView(closingPaneID)
	tr.UnregisterPane(string(closingPaneID))

	// Release the closing pane's webview
	c.contentCoord.ReleaseWebView(ctx, closingPaneID)

	// Activate sibling
	if siblingNode.IsLeaf() && siblingNode.Pane != nil {
		if siblingPaneView := wsView.GetPaneView(siblingNode.Pane.ID); siblingPaneView != nil {
			siblingPaneView.SetActive(true)
		}
	}

	log.Debug().Msg("incremental close completed successfully")
	return nil
}

func (c *WorkspaceCoordinator) finalizePaneClose(
	ctx context.Context,
	wsView *component.WorkspaceView,
	ws *entity.Workspace,
	paneID entity.PaneID,
	closeCtx incrementalCloseContext,
) {
	if wsView == nil {
		return
	}

	log := logging.FromContext(ctx)

	if closeCtx.parentNode != nil {
		var closeErr error

		if closeCtx.parentNode.IsStacked {
			closeErr = c.doIncrementalStackClose(ctx, wsView, paneID, closeCtx.parentNode)
		} else if closeCtx.precheckReason != "" {
			closeErr = fmt.Errorf("incremental close precheck failed: %s", closeCtx.precheckReason)
		} else if closeCtx.siblingNode != nil && closeCtx.parentWidget != nil {
			closeErr = c.doIncrementalClose(
				ctx,
				wsView,
				paneID,
				closeCtx.siblingNode,
				closeCtx.parentNode,
				closeCtx.grandparentNode,
				closeCtx.parentWidget,
				closeCtx.siblingIsStartChild,
				closeCtx.parentIsStartInGrand,
			)
		} else {
			closeErr = fmt.Errorf("missing context for incremental close")
		}

		if closeErr != nil {
			fallbackLog := log.Warn().Err(closeErr).
				Str("pane_id", string(paneID)).
				Str("parent_id", paneNodeID(closeCtx.parentNode)).
				Str("sibling_id", paneNodeID(closeCtx.siblingNode)).
				Str("grandparent_id", paneNodeID(closeCtx.grandparentNode)).
				Bool("has_parent_widget", closeCtx.parentWidget != nil)
			if closeCtx.precheckReason != "" {
				fallbackLog = fallbackLog.Str("precheck_reason", closeCtx.precheckReason)
			}
			fallbackLog.Msg("incremental close failed, falling back to rebuild")
			if err := wsView.Rebuild(ctx); err != nil {
				log.Error().Err(err).Msg("failed to rebuild workspace view")
			}
			c.contentCoord.ReleaseWebView(ctx, paneID)
			c.contentCoord.AttachToWorkspace(ctx, ws, wsView)
			c.SetupStackedPaneCallbacks(ctx, ws, wsView)
		}
	} else {
		if err := wsView.Rebuild(ctx); err != nil {
			log.Error().Err(err).Msg("failed to rebuild workspace view")
		}
		c.contentCoord.ReleaseWebView(ctx, paneID)
		c.contentCoord.AttachToWorkspace(ctx, ws, wsView)
		c.SetupStackedPaneCallbacks(ctx, ws, wsView)
	}

	if err := wsView.SetActivePaneID(ws.ActivePaneID); err != nil {
		log.Warn().Err(err).Msg("failed to set active pane in workspace view")
	}
	wsView.FocusPane(ws.ActivePaneID)
}

func (c *WorkspaceCoordinator) captureIncrementalCloseContext(
	wsView *component.WorkspaceView,
	closingPane *entity.PaneNode,
) incrementalCloseContext {
	closeCtx, err := deriveIncrementalCloseTreeContext(closingPane)
	if err != nil {
		closeCtx.precheckReason = err.Error()
		return closeCtx
	}

	if closeCtx.parentNode == nil || closeCtx.parentNode.IsStacked {
		return closeCtx
	}

	if wsView == nil {
		closeCtx.precheckReason = "workspace view unavailable"
		return closeCtx
	}

	tr := wsView.TreeRenderer()
	if tr == nil {
		closeCtx.precheckReason = "tree renderer unavailable"
		return closeCtx
	}

	closeCtx.parentWidget = tr.Lookup(closeCtx.parentNode.ID)
	if closeCtx.parentWidget == nil {
		closeCtx.precheckReason = "parent widget missing"
	}

	return closeCtx
}

// doIncrementalStackClose removes a pane from a stack without rebuilding the entire tree.
func (c *WorkspaceCoordinator) doIncrementalStackClose(
	ctx context.Context,
	wsView *component.WorkspaceView,
	closingPaneID entity.PaneID,
	stackNode *entity.PaneNode,
) error {
	log := logging.FromContext(ctx)
	tr := wsView.TreeRenderer()
	if tr == nil {
		return fmt.Errorf("tree renderer not available")
	}

	log.Debug().
		Str("closing_pane", string(closingPaneID)).
		Str("stack_node", stackNode.ID).
		Int("stack_children", len(stackNode.Children)).
		Msg("performing incremental stack close")

	// Get the StackedView for this pane
	stackedView := tr.GetStackedViewForPane(string(closingPaneID))
	if stackedView == nil {
		return fmt.Errorf("stacked view not found for pane %s", closingPaneID)
	}

	// Find the index of the closing pane in the StackedView UI
	closingIndex := stackedView.FindPaneIndex(string(closingPaneID))
	if closingIndex < 0 {
		return fmt.Errorf("pane %s not found in stacked view", closingPaneID)
	}

	// Show the pane chosen by the use case first, so that no other one is
	// displayed, and loaded, in between.
	if active := stackNode.ActiveStackIndex; active >= 0 && active < len(stackNode.Children) {
		if pane := stackNode.Children[active].Pane; pane != nil && pane.ID != closingPaneID {
			if err := stackedView.SetActive(ctx, stackedView.FindPaneIndex(string(pane.ID))); err != nil {
				return fmt.Errorf("failed to show the remaining pane: %w", err)
			}
		}
	}

	// Remove the pane from the StackedView widget
	if err := stackedView.RemovePane(ctx, closingIndex); err != nil {
		return fmt.Errorf("failed to remove pane from stacked view: %w", err)
	}

	// Clean up tracking
	wsView.UnregisterPaneView(closingPaneID)
	tr.UnregisterPane(string(closingPaneID))

	// Release the closing pane's webview
	c.contentCoord.ReleaseWebView(ctx, closingPaneID)

	// Sync remaining title bars with current titles from content.Coordinator.
	// The domain model (stackNode.Children) has already been updated by the use case,
	// so we iterate the remaining children and update their titles in the UI.
	c.syncStackedPaneTitles(ctx, stackedView, stackNode)

	log.Debug().
		Int("removed_index", closingIndex).
		Msg("incremental stack close completed successfully")
	return nil
}

// syncStackedPaneTitles updates all title bars in a StackedView with current titles.
func (c *WorkspaceCoordinator) syncStackedPaneTitles(ctx context.Context, stackedView *layout.StackedView, stackNode *entity.PaneNode) {
	log := logging.FromContext(ctx)

	if stackedView == nil || stackNode == nil {
		return
	}

	// Get UI pane count to avoid index out of bounds when domain and UI are out of sync
	uiPaneCount := stackedView.Count()

	for i, child := range stackNode.Children {
		if child.Pane == nil {
			continue
		}

		// Skip if index exceeds UI pane count (domain/UI desync)
		if i >= uiPaneCount {
			log.Debug().
				Int("index", i).
				Int("ui_count", uiPaneCount).
				Str("pane_id", string(child.Pane.ID)).
				Msg("skipping title sync: index exceeds UI pane count")
			continue
		}

		title := c.contentCoord.GetTitle(child.Pane.ID)
		if title == "" {
			title = child.Pane.Title
		}
		if title == "" {
			title = defaultPaneTitle
		}

		if err := stackedView.UpdateTitle(i, title); err != nil {
			log.Warn().
				Err(err).
				Int("index", i).
				Str("pane_id", string(child.Pane.ID)).
				Msg("failed to sync title bar")
		}
	}
}

// FocusPane navigates focus to an adjacent pane.
func (c *WorkspaceCoordinator) FocusPane(ctx context.Context, direction usecase.NavigateDirection) error {
	log := logging.FromContext(ctx)

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil
	}

	if wsView == nil {
		log.Warn().Msg("no active workspace view")
		return nil
	}

	// Save old active pane ID before navigation updates the domain model
	oldActivePaneID := ws.ActivePaneID

	// Use geometric navigation if focus manager is available
	var newPane *entity.PaneNode
	var err error

	if c.focusMgr != nil {
		newPane, err = c.focusMgr.NavigateGeometric(ctx, ws, wsView, direction)
	} else if c.panesUC != nil {
		// Fallback to structural navigation
		newPane, err = c.panesUC.NavigateFocus(ctx, ws, direction)
	} else {
		log.Warn().Msg("no navigation manager available")
		return nil
	}

	if err != nil {
		log.Error().Err(err).Str("direction", string(direction)).Msg("failed to navigate focus")
		return err
	}

	if newPane == nil {
		log.Debug().Str("direction", string(direction)).Msg("no pane in that direction")
		return nil
	}

	// Cancel pending hover timers and suppress future hover focus (Issue #89)
	wsView.CancelAllPendingHovers()
	wsView.SuppressHover(component.KeyboardFocusSuppressDuration)

	// Deactivate old pane explicitly (domain model already updated by NavigateGeometric)
	if oldActivePaneID != "" && oldActivePaneID != newPane.Pane.ID {
		wsView.DeactivatePane(oldActivePaneID)
	}

	// Update the workspace view's active pane
	if err := wsView.SetActivePaneID(newPane.Pane.ID); err != nil {
		log.Warn().Err(err).Msg("failed to update active pane in view")
	} else {
		wsView.FocusPane(newPane.Pane.ID)
	}

	// Sync StackedView visibility if new pane is in a stack
	if newPane.Parent != nil && newPane.Parent.IsStacked {
		c.syncStackedViewActive(ctx, wsView, newPane)
	}

	log.Debug().Str("direction", string(direction)).Str("new_pane_id", newPane.ID).Msg("focus navigated")

	return nil
}

// syncStackedViewActive updates the StackedView's visibility to match the domain model.
func (c *WorkspaceCoordinator) syncStackedViewActive(ctx context.Context, wsView *component.WorkspaceView, paneNode *entity.PaneNode) {
	log := logging.FromContext(ctx)

	if paneNode == nil || paneNode.Parent == nil || !paneNode.Parent.IsStacked {
		return
	}

	tr := wsView.TreeRenderer()
	if tr == nil {
		return
	}

	// Get the StackedView for this pane
	stackedView := tr.GetStackedViewForPane(string(paneNode.Pane.ID))
	if stackedView == nil {
		log.Warn().Str("pane_id", string(paneNode.Pane.ID)).Msg("stacked view not found for pane")
		return
	}

	// Use the parent's ActiveStackIndex which was set by the focus manager
	stackIndex := paneNode.Parent.ActiveStackIndex

	log.Debug().
		Str("pane_id", string(paneNode.Pane.ID)).
		Int("stack_index", stackIndex).
		Msg("syncing stacked view visibility")

	if err := stackedView.SetActive(ctx, stackIndex); err != nil {
		log.Warn().Err(err).Msg("failed to set stacked view active index")
	}
}

// StackPane adds a new pane stacked on top of the active pane.
// Uses CreateStack use case for new stacks, AddToStack for existing stacks.
func (c *WorkspaceCoordinator) StackPane(ctx context.Context) error {
	return c.stackPaneWithURL(ctx, c.newPaneURL, true)
}

// StackPaneWithURL adds a new pane containing initialURL to the active stack.
func (c *WorkspaceCoordinator) StackPaneWithURL(ctx context.Context, initialURL string) error {
	return c.stackPaneWithURL(ctx, initialURL, true)
}

// StackPaneWithURLWithoutOmnibox adds a stacked pane without opening the omnibox.
func (c *WorkspaceCoordinator) StackPaneWithURLWithoutOmnibox(ctx context.Context, initialURL string) error {
	return c.stackPaneWithURL(ctx, initialURL, false)
}

func (c *WorkspaceCoordinator) stackPaneWithURL(ctx context.Context, initialURL string, notifyNewPane bool) error {
	log := logging.FromContext(ctx)

	stackCtx, err := c.prepareStackPane(ctx)
	if err != nil {
		return err
	}

	stackNode, newPane, needsFirstPaneTitleUpdate, err := c.createOrAddStackPane(ctx, stackCtx, initialURL)
	if err != nil {
		return err
	}
	newPaneID := newPane.ID

	// Create PaneView for the new pane
	newPaneView := component.NewPaneView(ctx, c.widgetFactory, newPaneID, nil)
	setupPaneViewHover(ctx, newPaneView, stackCtx.wsView)
	stackCtx.wsView.RegisterPaneView(newPaneID, newPaneView)

	// Add to the UI StackedView
	addErr := c.stackedPaneMgr.AddPaneToStack(ctx, stackCtx.wsView, stackCtx.activePaneID, newPaneView, defaultPaneTitle)
	if addErr != nil {
		log.Error().Err(addErr).Msg("failed to add pane to stack")
		c.rollbackStackPane(ctx, stackCtx, newPaneID)
		return addErr
	}

	// Update the first pane's title if we just converted from leaf to stacked
	if needsFirstPaneTitleUpdate {
		c.updateFirstStackTitle(ctx, stackCtx.wsView, stackCtx.activePaneID, stackCtx.originalTitle)
	}

	// Get WebView and attach
	wv, err := c.contentCoord.EnsureWebView(ctx, newPaneID)
	if err != nil {
		c.rollbackStackPane(ctx, stackCtx, newPaneID)
		return err
	}
	widget := c.contentCoord.WrapWidget(ctx, wv)
	if widget == nil {
		err := fmt.Errorf("wrap webview for stacked pane")
		c.rollbackStackPane(ctx, stackCtx, newPaneID)
		return err
	}
	if err := stackCtx.wsView.SetWebViewWidget(newPaneID, widget); err != nil {
		log.Warn().Err(err).Str("pane_id", string(newPaneID)).Msg("failed to attach webview widget for stacked pane")
		c.rollbackStackPane(ctx, stackCtx, newPaneID)
		return err
	}
	// Loading failures leave the attached pane available for a later navigation.
	if err := wv.LoadURI(ctx, newPane.URI); err != nil {
		log.Warn().Err(err).Str("uri_host", logging.SafeURLHost(newPane.URI)).Msg("failed to load initial page")
	}

	// Update workspace view
	if err := stackCtx.wsView.SetActivePaneID(newPaneID); err != nil {
		log.Warn().Err(err).Msg("failed to set active pane")
		c.rollbackStackPane(ctx, stackCtx, newPaneID)
		return err
	}
	stackCtx.wsView.FocusPane(newPaneID)

	if notifyNewPane {
		stackCtx.wsView.NotifyNewPaneCreated(ctx)
	}

	// Set up title bar click and close callbacks
	tr := stackCtx.wsView.TreeRenderer()
	if tr != nil {
		stackedView := tr.GetStackedViewForPane(string(stackCtx.activePaneID))
		if stackedView != nil {
			capturedStackNode := stackNode
			stackedView.SetOnActivate(func(index int) {
				c.onTitleBarClick(ctx, capturedStackNode, stackedView, index)
			})
			stackedView.SetOnClosePane(func(paneID string) {
				c.onStackedPaneClose(ctx, entity.PaneID(paneID))
			})
		}
	}

	// Notify state change for session snapshots
	c.notifyStateChanged()

	log.Info().
		Str("original_pane", string(stackCtx.activePaneID)).
		Str("new_pane", string(newPaneID)).
		Int("stack_size", len(stackNode.Children)).
		Msg("stacked new pane")

	return nil
}

func (c *WorkspaceCoordinator) rollbackStackPane(ctx context.Context, stackCtx *stackPaneContext, paneID entity.PaneID) {
	if err := c.ClosePaneByID(ctx, paneID); err != nil {
		logging.FromContext(ctx).Warn().Err(err).Str("pane_id", string(paneID)).
			Msg("failed to roll back stacked pane")
	}
	stackCtx.ws.ActivePaneID = stackCtx.activePaneID
	c.notifyStateChanged()
}

func (c *WorkspaceCoordinator) createOrAddStackPane(
	ctx context.Context,
	stackCtx *stackPaneContext,
	initialURL string,
) (*entity.PaneNode, *entity.Pane, bool, error) {
	log := logging.FromContext(ctx)
	stackNode := stackCtx.activeNode
	if stackNode.Parent != nil && stackNode.Parent.IsStacked {
		stackNode = stackNode.Parent
	}
	if stackNode.IsStacked {
		output, err := c.panesUC.AddToStack(ctx, stackCtx.ws, stackNode, nil, initialURL)
		if err != nil {
			log.Error().Err(err).Msg("failed to add pane to stack via use case")
			return nil, nil, false, err
		}
		newPane := output.NewPaneNode.Pane
		newPane.Title = defaultPaneTitle
		log.Debug().Int("stack_size", len(stackNode.Children)).Int("insert_index", output.StackIndex).
			Msg("added to stack via use case")
		return stackNode, newPane, false, nil
	}

	output, err := c.panesUC.CreateStack(ctx, stackCtx.ws, stackCtx.activeNode, initialURL)
	if err != nil {
		log.Error().Err(err).Msg("failed to create stack via use case")
		return nil, nil, false, err
	}
	output.NewPane.Title = defaultPaneTitle
	if output.OriginalNode != nil && output.OriginalNode.Pane != nil {
		output.OriginalNode.Pane.Title = stackCtx.originalTitle
	}
	log.Debug().Int("stack_size", len(output.StackNode.Children)).Msg("created new stack via use case")
	return output.StackNode, output.NewPane, true, nil
}

func (c *WorkspaceCoordinator) prepareStackPane(
	ctx context.Context,
) (*stackPaneContext, error) {
	log := logging.FromContext(ctx)
	if c.stackedPaneMgr == nil {
		log.Warn().Msg("stacked pane manager not available")
		return nil, fmt.Errorf("stacked pane manager not available")
	}
	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil, fmt.Errorf("panes use case not available")
	}
	if c.contentCoord == nil {
		log.Warn().Msg("content coordinator not available")
		return nil, fmt.Errorf("content coordinator not available")
	}
	if c.widgetFactory == nil {
		log.Warn().Msg("widget factory not available")
		return nil, fmt.Errorf("widget factory not available")
	}
	if c.getActiveWS == nil {
		log.Warn().Msg("active workspace provider not configured")
		return nil, fmt.Errorf("active workspace provider not configured")
	}

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil, fmt.Errorf("no active workspace")
	}

	activeNode := ws.ActivePane()
	if activeNode == nil || activeNode.Pane == nil {
		log.Warn().Msg("no active pane")
		return nil, fmt.Errorf("no active pane")
	}

	if wsView == nil {
		log.Warn().Msg("no workspace view")
		return nil, fmt.Errorf("no workspace view")
	}

	activePaneID := activeNode.Pane.ID
	originalTitle := c.contentCoord.GetTitle(activePaneID)
	if originalTitle == "" {
		originalTitle = activeNode.Pane.Title
	}
	if originalTitle == "" {
		originalTitle = defaultPaneTitle
	}

	return &stackPaneContext{
		ws:            ws,
		wsView:        wsView,
		activeNode:    activeNode,
		activePaneID:  activePaneID,
		originalTitle: originalTitle,
	}, nil
}

func (c *WorkspaceCoordinator) updateFirstStackTitle(
	ctx context.Context,
	wsView *component.WorkspaceView,
	activePaneID entity.PaneID,
	originalTitle string,
) {
	log := logging.FromContext(ctx)
	tr := wsView.TreeRenderer()
	if tr == nil {
		return
	}
	stackedView := tr.GetStackedViewForPane(string(activePaneID))
	if stackedView == nil {
		return
	}
	if err := stackedView.UpdateTitle(0, originalTitle); err != nil {
		log.Warn().Err(err).Str("title", originalTitle).Msg("failed to update first pane title")
		return
	}
	log.Debug().Str("title", originalTitle).Msg("updated first pane title in StackedView")
}

// NavigateStack navigates up or down within a stacked pane container.
func (c *WorkspaceCoordinator) NavigateStack(ctx context.Context, direction string) error {
	log := logging.FromContext(ctx)

	if c.panesUC == nil {
		return nil
	}

	ws, wsView := c.getActiveWS()
	if ws == nil || wsView == nil || wsView.TreeRenderer() == nil {
		return nil
	}

	activePane := ws.ActivePane()
	if activePane == nil || activePane.Pane == nil {
		return nil
	}

	currentPaneID := activePane.Pane.ID

	// Check if we're actually in a multi-pane stack
	stackNode := activePane.Parent
	stackedView := wsView.TreeRenderer().GetStackedViewForPane(string(currentPaneID))
	if stackNode == nil || !stackNode.IsStacked || len(stackNode.Children) <= 1 || stackedView == nil {
		log.Debug().Msg("current pane is not in a multi-pane stack")
		return nil
	}

	// Navigate within the stack, then bring the view and the active pane along
	target, err := c.panesUC.NavigateStack(ctx, stackNode, usecase.NavigateDirection(direction))
	if err != nil {
		log.Warn().Err(err).Str("direction", direction).Msg("failed to navigate stack")
		return err
	}
	c.onTitleBarClick(ctx, stackNode, stackedView, stackNode.ActiveStackIndex)
	wsView.FocusPane(target.ID)

	log.Debug().
		Str("direction", direction).
		Str("current_pane", string(currentPaneID)).
		Msg("navigated stack")

	return nil
}

// onTitleBarClick handles clicks on title bars to switch the active pane in a stack.
func (c *WorkspaceCoordinator) onTitleBarClick(ctx context.Context, stackNode *entity.PaneNode, sv *layout.StackedView, clickedIndex int) {
	log := logging.FromContext(ctx)

	if stackNode == nil || sv == nil {
		return
	}

	// Validate index
	if clickedIndex < 0 || clickedIndex >= len(stackNode.Children) {
		log.Warn().Int("index", clickedIndex).Int("children", len(stackNode.Children)).Msg("invalid stack index clicked")
		return
	}

	// Get the current active index
	currentIndex := sv.ActiveIndex()
	if clickedIndex == currentIndex {
		log.Debug().Int("index", clickedIndex).Msg("clicked pane is already active")
		return
	}

	// Update the outgoing pane's title bar with its current webpage title
	if currentIndex >= 0 && currentIndex < len(stackNode.Children) {
		outgoingChild := stackNode.Children[currentIndex]
		if outgoingChild.Pane != nil {
			outgoingPaneID := outgoingChild.Pane.ID
			outgoingTitle := c.contentCoord.GetTitle(outgoingPaneID)
			if outgoingTitle == "" {
				outgoingTitle = outgoingChild.Pane.Title
			}
			if outgoingTitle != "" {
				if err := sv.UpdateTitle(currentIndex, outgoingTitle); err != nil {
					log.Warn().Err(err).Msg("failed to update outgoing pane title")
				}
			}
		}
	}

	// Get the pane ID at the clicked index
	clickedChild := stackNode.Children[clickedIndex]
	if clickedChild.Pane == nil {
		log.Warn().Int("index", clickedIndex).Msg("clicked child has no pane")
		return
	}
	clickedPaneID := clickedChild.Pane.ID

	// Sync the incoming pane's title bar with its current WebView title
	// to avoid showing a stale title after navigation occurred while hidden.
	incomingTitle := c.contentCoord.GetTitle(clickedPaneID)
	if incomingTitle == "" {
		incomingTitle = clickedChild.Pane.Title
	}
	if incomingTitle != "" {
		if err := sv.UpdateTitle(clickedIndex, incomingTitle); err != nil {
			log.Warn().Err(err).Msg("failed to update incoming pane title")
		}
	}

	// Update StackedView active index
	if err := sv.SetActive(ctx, clickedIndex); err != nil {
		log.Warn().Err(err).Int("index", clickedIndex).Msg("failed to set active pane in stack")
		return
	}

	// Update domain model
	stackNode.ActiveStackIndex = clickedIndex

	// Update workspace view (also updates domain model)
	_, wsView := c.getActiveWS()
	if wsView != nil {
		// Cancel pending hover timers and suppress future hover focus (Issue #89)
		wsView.CancelAllPendingHovers()
		wsView.SuppressHover(component.KeyboardFocusSuppressDuration)

		if err := wsView.SetActivePaneID(clickedPaneID); err != nil {
			log.Warn().Err(err).Msg("failed to set active pane in workspace view")
		}
	}

	log.Info().
		Int("from_index", currentIndex).
		Int("to_index", clickedIndex).
		Str("pane_id", string(clickedPaneID)).
		Msg("switched active pane via title bar click")
}

// onStackedPaneClose handles close button clicks on stacked pane title bars.
func (c *WorkspaceCoordinator) onStackedPaneClose(ctx context.Context, paneID entity.PaneID) {
	log := logging.FromContext(ctx)

	log.Debug().Str("pane_id", string(paneID)).Msg("closing stacked pane via close button")

	if err := c.ClosePaneByID(ctx, paneID); err != nil {
		log.Error().Err(err).Str("pane_id", string(paneID)).Msg("failed to close stacked pane")
	}
}

// SetupStackedPaneCallbacks sets up title bar click and close callbacks for all stacked panes.
// This must be called after Rebuild() to restore callbacks on newly created StackedView instances.
func (c *WorkspaceCoordinator) SetupStackedPaneCallbacks(ctx context.Context, ws *entity.Workspace, wsView *component.WorkspaceView) {
	log := logging.FromContext(ctx)

	if ws == nil || ws.Root == nil || wsView == nil {
		return
	}

	tr := wsView.TreeRenderer()
	if tr == nil {
		return
	}

	// Walk the tree and set up callbacks for all stacked nodes
	ws.Root.Walk(func(node *entity.PaneNode) bool {
		if !node.IsStacked || len(node.Children) == 0 {
			return true
		}

		// Get the StackedView for any pane in this stack
		firstChild := node.Children[0]
		if firstChild.Pane == nil {
			return true
		}

		stackedView := tr.GetStackedViewForPane(string(firstChild.Pane.ID))
		if stackedView == nil {
			return true
		}

		capturedStackNode := node
		stackedView.SetOnActivate(func(index int) {
			c.onTitleBarClick(ctx, capturedStackNode, stackedView, index)
		})
		stackedView.SetOnClosePane(func(paneID string) {
			c.onStackedPaneClose(ctx, entity.PaneID(paneID))
		})

		// Populate stacked title bar favicons from cache.
		// When panes are stacked (split → stack conversion) or restored from session,
		// the title bars are created with default icons. We need to apply any cached
		// favicon textures so they display correctly without waiting for a new navigation.
		if fa := c.contentCoord.FaviconAdapter(); fa != nil {
			for i, child := range node.Children {
				if child.Pane == nil {
					continue
				}
				// Try to get the pane's current URI from its WebView
				uri := child.Pane.URI
				if wv := c.contentCoord.GetWebView(child.Pane.ID); wv != nil {
					if currentURI := wv.URI(); currentURI != "" {
						uri = currentURI
					}
				}
				if uri == "" {
					continue
				}
				if texture := fa.GetTextureByURL(uri); texture != nil {
					if err := stackedView.UpdateFaviconTexture(i, texture); err == nil {
						log.Debug().
							Str("pane_id", string(child.Pane.ID)).
							Str("domain", domainurl.ExtractDomain(uri)).
							Msg("populated stacked title bar favicon from cache")
					}
				}
			}
		}

		log.Debug().
			Str("stack_id", node.ID).
			Int("stack_size", len(node.Children)).
			Msg("set up stacked pane callbacks")

		return true
	})
}

// --- Popup Insertion ---

// SetOnCreatePopupTab sets the callback for creating popup tabs.
// This is used when popup behavior is "tabbed".
func (c *WorkspaceCoordinator) SetOnCreatePopupTab(fn func(ctx context.Context, input content.InsertPopupInput) error) {
	c.onCreatePopupTab = fn
}

// InsertPopup inserts a popup pane into the workspace based on the specified behavior.
// Supports split, stacked, and tabbed behaviors.
func (c *WorkspaceCoordinator) InsertPopup(ctx context.Context, input content.InsertPopupInput) error {
	log := logging.FromContext(ctx)

	log.Debug().
		Str("parent_pane", string(input.ParentPaneID)).
		Str("popup_pane", string(input.PopupPane.ID)).
		Str("behavior", string(input.Behavior)).
		Str("placement", input.Placement).
		Str("popup_type", input.PopupType.String()).
		Msg("inserting popup into workspace")

	switch input.Behavior {
	case entity.PopupBehaviorSplit:
		return c.insertPopupSplit(ctx, input)
	case entity.PopupBehaviorStacked:
		return c.insertPopupStacked(ctx, input)
	case entity.PopupBehaviorTabbed:
		return c.insertPopupTabbed(ctx, input)
	default:
		// Default to split right
		return c.insertPopupSplit(ctx, input)
	}
}

// insertPopupSplit inserts a popup as a split pane adjacent to the parent, or as
// a stacked pane when the parent area is too narrow to be split.
func (c *WorkspaceCoordinator) insertPopupSplit(ctx context.Context, input content.InsertPopupInput) error {
	log := logging.FromContext(ctx)

	ws, wsView := c.getActiveWS()
	if ws == nil {
		return fmt.Errorf("no active workspace")
	}

	// Find parent pane node
	parentNode := ws.FindPane(input.ParentPaneID)
	if parentNode == nil {
		return fmt.Errorf("parent pane not found: %s", input.ParentPaneID)
	}

	direction := resolvePopupSplitDirection(input.Placement)

	if width := splitAreaWidth(wsView, input.ParentPaneID); !usecase.SplitFits(direction, width, input.MinSplitWidth) {
		log.Debug().
			Int("width", width).
			Int("min_width", input.MinSplitWidth).
			Msg("area too narrow to split, stacking popup")
		return c.insertPopupStacked(ctx, input)
	}

	// Check if parent is in a stack - if so, split around the stack
	isStackSplit := (direction == usecase.SplitLeft || direction == usecase.SplitRight) &&
		parentNode.Parent != nil && parentNode.Parent.IsStacked

	// Get existing widget before domain changes
	existingWidget := c.resolvePopupSplitWidget(wsView, parentNode, isStackSplit)

	// Perform the split with pre-created pane
	output, err := c.panesUC.Split(ctx, usecase.SplitPaneInput{
		Workspace:  ws,
		TargetPane: parentNode,
		Direction:  direction,
		NewPane:    input.PopupPane,
	})
	if err != nil {
		return fmt.Errorf("split for popup: %w", err)
	}

	// Set popup as active
	previousActive := ws.ActivePaneID
	ws.ActivePaneID = input.PopupPane.ID

	// Update UI
	if wsView != nil {
		if err := c.applySplitToView(ctx, wsView, ws, output, direction, existingWidget, isStackSplit, input.ParentPaneID); err != nil {
			if rollbackErr := c.ClosePaneByID(ctx, input.PopupPane.ID); rollbackErr != nil {
				log.Warn().Err(rollbackErr).Str("pane_id", string(input.PopupPane.ID)).Msg("failed to roll back popup split pane")
			}
			restoreActivePane(ctx, ws, wsView, previousActive)
			c.notifyStateChanged()
			return err
		}
		if ws.FindPane(input.PopupPane.ID) == nil {
			// The split was undone on the way: the popup got no WebView.
			restoreActivePane(ctx, ws, wsView, previousActive)
			c.notifyStateChanged()
			return fmt.Errorf("popup pane %s was removed during split", input.PopupPane.ID)
		}
		c.attachPopupWebView(ctx, wsView, input)
		activatePopup(ctx, ws, wsView, previousActive, input.PopupPane.ID)
	}

	c.notifyStateChanged()

	log.Info().
		Str("popup_pane", string(input.PopupPane.ID)).
		Str("direction", string(direction)).
		Msg("popup inserted as split pane")

	return nil
}

// restoreActivePane goes back to the pane that was active before a failed split,
// whose rollback may have activated and focused another one.
func restoreActivePane(ctx context.Context, ws *entity.Workspace, wsView *component.WorkspaceView, paneID entity.PaneID) {
	if err := wsView.SetActivePaneID(paneID); err != nil {
		ws.ActivePaneID = paneID
		logging.FromContext(ctx).Warn().Err(err).Msg("failed to restore active pane in workspace view")
		return
	}
	wsView.FocusPane(paneID)
}

// activatePopup makes the popup the active pane of the view. The use cases have
// already activated it in the workspace, where the view reads the pane to leave:
// put that one back so that the view notices the change.
func activatePopup(
	ctx context.Context, ws *entity.Workspace, wsView *component.WorkspaceView, previousActive, popupID entity.PaneID,
) {
	ws.ActivePaneID = previousActive
	if err := wsView.SetActivePaneID(popupID); err != nil {
		ws.ActivePaneID = popupID
		logging.FromContext(ctx).Warn().Err(err).Msg("failed to set active pane in workspace view")
	}
}

// splitAreaWidth returns the width of the area a split next to paneID would
// divide: its whole stack when stacked, else the pane. It is 0 when unknown.
func splitAreaWidth(wsView *component.WorkspaceView, paneID entity.PaneID) int {
	if wsView == nil {
		return 0
	}
	if tr := wsView.TreeRenderer(); tr != nil {
		if stackedView := tr.GetStackedViewForPane(string(paneID)); stackedView != nil {
			width, _ := widgetAllocation(stackedView.Widget())
			return width
		}
	}
	if paneView := wsView.GetPaneView(paneID); paneView != nil {
		width, _ := paneView.GetContentDimensions()
		return width
	}
	return 0
}

func resolvePopupSplitDirection(placement string) usecase.SplitDirection {
	switch placement {
	case string(usecase.SplitLeft):
		return usecase.SplitLeft
	case string(usecase.SplitRight):
		return usecase.SplitRight
	case "top", string(usecase.SplitUp):
		return usecase.SplitUp
	case "bottom", string(usecase.SplitDown):
		return usecase.SplitDown
	default:
		return usecase.SplitRight
	}
}

func (c *WorkspaceCoordinator) resolvePopupSplitWidget(
	wsView *component.WorkspaceView,
	parentNode *entity.PaneNode,
	isStackSplit bool,
) layout.Widget {
	if wsView == nil {
		return nil
	}

	if !isStackSplit {
		return wsView.GetRootWidget()
	}

	tr := wsView.TreeRenderer()
	if tr == nil {
		return nil
	}

	stackedView := tr.GetStackedViewForPane(string(parentNode.Pane.ID))
	if stackedView == nil {
		return nil
	}

	return stackedView.Widget()
}

func (c *WorkspaceCoordinator) attachPopupWebView(
	ctx context.Context,
	wsView *component.WorkspaceView,
	input content.InsertPopupInput,
) {
	if wsView == nil || input.WebView == nil {
		return
	}

	widget := c.contentCoord.WrapWidget(ctx, input.WebView)
	if widget == nil {
		return
	}

	if err := wsView.SetWebViewWidget(input.PopupPane.ID, widget); err != nil {
		logging.FromContext(ctx).Warn().Err(err).Str("pane_id", string(input.PopupPane.ID)).Msg("failed to attach popup webview widget")
	}
}

// insertPopupStacked inserts a popup as a stacked pane on top of the parent, or
// below it without activating it when input.Background is set.
func (c *WorkspaceCoordinator) insertPopupStacked(ctx context.Context, input content.InsertPopupInput) error {
	log := logging.FromContext(ctx)

	ws, wsView := c.getActiveWS()
	if ws == nil {
		return fmt.Errorf("no active workspace")
	}

	parentNode := ws.FindPane(input.ParentPaneID)
	if parentNode == nil {
		return fmt.Errorf("parent pane not found: %s", input.ParentPaneID)
	}

	previousActive := ws.ActivePaneID
	stackNode, revert, err := c.addPopupToStack(ctx, ws, parentNode, input)
	if err != nil {
		return err
	}

	if wsView == nil {
		// No workspace view to update; domain model already updated by use case.
		return nil
	}

	if err := c.attachPopupPaneView(ctx, input, wsView, stackNode, log); err != nil {
		// UI update failed - rollback domain changes to maintain consistency
		log.Warn().Err(err).Msg("rolling back domain changes due to UI failure")

		revert()
		c.notifyStateChanged()

		return err
	}
	if !input.Background {
		activatePopup(ctx, ws, wsView, previousActive, input.PopupPane.ID)
	}

	c.notifyStateChanged()

	log.Info().
		Str("popup_pane", string(input.PopupPane.ID)).
		Int("stack_size", len(stackNode.Children)).
		Msg("popup inserted as stacked pane")

	return nil
}

// addPopupToStack puts the popup pane in the parent's stack in the domain tree.
// It returns that stack and a function undoing the insertion.
func (c *WorkspaceCoordinator) addPopupToStack(
	ctx context.Context,
	ws *entity.Workspace,
	parentNode *entity.PaneNode,
	input content.InsertPopupInput,
) (*entity.PaneNode, func(), error) {
	log := logging.FromContext(ctx)

	if input.Background {
		// A CEF page only starts loading once shown: name it by its address until then.
		if input.PopupPane.Title == "" {
			input.PopupPane.Title = input.TargetURI
		}
		out, err := c.panesUC.AddToStackInBackground(
			ctx, ws, parentNode, input.PopupPane, c.stackSourceTitle(parentNode.Pane))
		if err != nil {
			return nil, nil, fmt.Errorf("failed to add popup to stack: %w", err)
		}
		return out.StackNode, out.Revert, nil
	}

	// Resolve or create stack node (track conversion for potential rollback)
	stackNode, conversionInfo := c.resolveOrCreateStackNode(ctx, parentNode)

	previousActive, previousIndex := ws.ActivePaneID, stackNode.ActiveStackIndex

	// Add popup pane to stack using use case
	if _, err := c.panesUC.AddToStack(ctx, ws, stackNode, input.PopupPane, ""); err != nil {
		// Rollback stack conversion if we created a new stack
		conversionInfo.revert()
		return nil, nil, fmt.Errorf("failed to add popup to stack: %w", err)
	}

	return stackNode, func() {
		// Remove popup pane from stack
		if err := c.panesUC.RemoveFromStack(ctx, stackNode, input.PopupPane.ID); err != nil {
			log.Error().Err(err).Msg("failed to rollback popup pane addition")
		}
		// AddToStack activated the popup pane
		ws.ActivePaneID = previousActive
		stackNode.ActiveStackIndex = previousIndex
		// Revert stack conversion if we created a new stack
		conversionInfo.revert()
	}, nil
}

// stackSourceTitle returns the title of a pane's title bar once it is stacked.
func (c *WorkspaceCoordinator) stackSourceTitle(pane *entity.Pane) string {
	if title := c.contentCoord.GetTitle(pane.ID); title != "" {
		return title
	}
	if pane.Title != "" {
		return pane.Title
	}
	return defaultPaneTitle
}

// stackConversionInfo holds state needed to revert a leaf-to-stack conversion.
type stackConversionInfo struct {
	wasConverted bool             // true if resolveOrCreateStackNode converted a leaf to a stack
	originalPane *entity.Pane     // the pane that was in the node before conversion
	node         *entity.PaneNode // the node that was converted
}

// revert undoes a leaf-to-stack conversion.
func (info *stackConversionInfo) revert() {
	if !info.wasConverted || info.node == nil {
		return
	}

	// Restore node to leaf state
	info.node.Pane = info.originalPane
	info.node.IsStacked = false
	info.node.ActiveStackIndex = 0
	info.node.Children = nil
}

// resolveOrCreateStackNode finds an existing stack or creates one for popup insertion.
// Note: For popups, we can't use CreateStack use case since it creates a new pane,
// but we already have the popup pane. This conversion is a special case.
// Returns the stack node and conversion info for potential rollback.
func (c *WorkspaceCoordinator) resolveOrCreateStackNode(
	ctx context.Context,
	parentNode *entity.PaneNode,
) (*entity.PaneNode, stackConversionInfo) {
	log := logging.FromContext(ctx)

	// Check if parent is already in a stack
	if parentNode.Parent != nil && parentNode.Parent.IsStacked {
		log.Debug().
			Str("stack_id", parentNode.Parent.ID).
			Msg("using existing parent stack for popup")
		return parentNode.Parent, stackConversionInfo{}
	}

	// Check if parent is already a stack container
	if parentNode.IsStacked {
		log.Debug().
			Str("stack_id", parentNode.ID).
			Msg("parent is already a stack container")
		return parentNode, stackConversionInfo{}
	}

	// Need to convert leaf to stack for popup insertion.
	// We can't use CreateStack use case since it creates a new pane,
	// but we already have the popup pane to insert.
	originalPane := parentNode.Pane
	originalPane.Title = c.stackSourceTitle(originalPane)

	// Create child node for the original pane
	originalPaneChild := &entity.PaneNode{
		ID:     parentNode.ID + "_0",
		Pane:   originalPane,
		Parent: parentNode,
	}

	// Convert parentNode to stack container
	parentNode.Pane = nil
	parentNode.IsStacked = true
	parentNode.ActiveStackIndex = 0
	parentNode.Children = []*entity.PaneNode{originalPaneChild}

	log.Debug().
		Str("node_id", parentNode.ID).
		Str("original_pane", string(originalPane.ID)).
		Msg("converted leaf to stacked node for popup")

	return parentNode, stackConversionInfo{
		wasConverted: true,
		originalPane: originalPane,
		node:         parentNode,
	}
}

func (c *WorkspaceCoordinator) attachPopupPaneView(
	ctx context.Context,
	input content.InsertPopupInput,
	wsView *component.WorkspaceView,
	stackNode *entity.PaneNode,
	log *zerolog.Logger,
) error {
	if wsView == nil {
		return nil
	}
	newPaneView := component.NewPaneView(ctx, c.widgetFactory, input.PopupPane.ID, nil)
	setupPaneViewHover(ctx, newPaneView, wsView)
	wsView.RegisterPaneView(input.PopupPane.ID, newPaneView)

	addPane := c.stackedPaneMgr.AddPaneToStack
	if input.Background {
		addPane = c.stackedPaneMgr.AddPaneToStackInBackground
	}
	if err := addPane(ctx, wsView, input.ParentPaneID, newPaneView, input.PopupPane.Title); err != nil {
		wsView.UnregisterPaneView(input.PopupPane.ID)
		log.Error().Err(err).Msg("failed to add popup pane to stack")
		return err
	}

	if input.WebView != nil {
		widget := c.contentCoord.WrapWidget(ctx, input.WebView)
		if widget != nil {
			if err := wsView.SetWebViewWidget(input.PopupPane.ID, widget); err != nil {
				log.Warn().Err(err).Str("pane_id", string(input.PopupPane.ID)).Msg("failed to attach stacked popup webview widget")
			}
		}
	}

	tr := wsView.TreeRenderer()
	if tr != nil {
		stackedView := tr.GetStackedViewForPane(string(input.ParentPaneID))
		if stackedView != nil {
			capturedStackNode := stackNode
			stackedView.SetOnActivate(func(index int) {
				c.onTitleBarClick(ctx, capturedStackNode, stackedView, index)
			})
			stackedView.SetOnClosePane(func(paneID string) {
				c.onStackedPaneClose(ctx, entity.PaneID(paneID))
			})
			if input.Background {
				c.applyCachedStackFavicon(stackedView, input.PopupPane.ID, input.TargetURI)
			}
		}
	}
	return nil
}

// applyCachedStackFavicon gives a title bar the favicon already known for uri,
// without waiting for the page to load.
func (c *WorkspaceCoordinator) applyCachedStackFavicon(sv *layout.StackedView, paneID entity.PaneID, uri string) {
	fa := c.contentCoord.FaviconAdapter()
	if fa == nil {
		return
	}
	if texture := fa.GetTextureByURL(uri); texture != nil {
		// The pane was just inserted, so only an index race could fail here.
		_ = sv.UpdateFaviconTexture(sv.FindPaneIndex(string(paneID)), texture)
	}
}

// insertPopupTabbed creates a new tab for the popup.
func (c *WorkspaceCoordinator) insertPopupTabbed(ctx context.Context, input content.InsertPopupInput) error {
	log := logging.FromContext(ctx)

	if c.onCreatePopupTab == nil {
		log.Warn().Msg("tabbed popup behavior requested but no tab handler configured, falling back to split")
		return c.insertPopupSplit(ctx, input)
	}

	// Delegate to tab coordinator via callback
	if err := c.onCreatePopupTab(ctx, input); err != nil {
		return fmt.Errorf("create popup tab: %w", err)
	}

	log.Info().
		Str("popup_pane", string(input.PopupPane.ID)).
		Msg("popup inserted as new tab")

	return nil
}

func (c *WorkspaceCoordinator) ConsumeOrExpelPane(ctx context.Context, direction usecase.ConsumeOrExpelDirection) error {
	log := logging.FromContext(ctx)

	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil
	}

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil
	}

	activeNode := ws.ActivePane()
	if activeNode == nil {
		log.Warn().Msg("no active pane")
		return nil
	}

	result, err := c.panesUC.ConsumeOrExpel(ctx, ws, activeNode, direction)
	if err != nil {
		return err
	}
	if result != nil && result.ErrorMessage != "" {
		c.ShowToastOnActivePane(ctx, result.ErrorMessage, component.ToastWarning)
		return nil
	}

	if wsView != nil {
		if err := wsView.Rebuild(ctx); err != nil {
			log.Warn().Err(err).Msg("failed to rebuild workspace view")
		}
		c.contentCoord.AttachToWorkspace(ctx, ws, wsView)
		c.SetupStackedPaneCallbacks(ctx, ws, wsView)
		if err := wsView.SetActivePaneID(ws.ActivePaneID); err != nil {
			log.Warn().Err(err).Msg("failed to set active pane in workspace view")
		}
		wsView.FocusPane(ws.ActivePaneID)
	}

	c.notifyStateChanged()
	return nil
}

// ShowZoomToast displays a zoom level toast on the active pane.
func (c *WorkspaceCoordinator) ShowZoomToast(ctx context.Context, zoomPercent int) {
	_, wsView := c.getActiveWS()
	if wsView == nil {
		return
	}

	paneView := wsView.GetActivePaneView()
	if paneView != nil {
		paneView.ShowZoomToast(ctx, zoomPercent)
	}
}

// ShowToastOnActivePane displays a toast notification on the active pane.
func (c *WorkspaceCoordinator) ShowToastOnActivePane(ctx context.Context, message string, level component.ToastLevel) {
	_, wsView := c.getActiveWS()
	if wsView == nil {
		return
	}

	paneView := wsView.GetActivePaneView()
	if paneView != nil {
		paneView.ShowToast(ctx, message, level)
	}
}

// Resize updates the active split ratio and applies it to GTK widgets.
func (c *WorkspaceCoordinator) Resize(ctx context.Context, dir usecase.ResizeDirection) error {
	log := logging.FromContext(ctx)

	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil
	}

	ws, wsView := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil
	}

	target := ws.ActivePane()
	if target == nil {
		return nil
	}

	err := c.panesUC.Resize(ctx, ws, target, dir, c.resizeStepPercent, c.resizeMinPanePercent)
	if errors.Is(err, usecase.ErrNothingToResize) {
		c.ShowToastOnActivePane(ctx, "Nothing to resize", component.ToastInfo)
		return nil
	}
	if err != nil {
		return err
	}

	if wsView != nil {
		c.updateSplitPositions(wsView, ws)
	}

	c.notifyStateChanged()
	return nil
}

func (c *WorkspaceCoordinator) SetSplitRatio(ctx context.Context, splitNodeID string, ratio float64) error {
	log := logging.FromContext(ctx)

	if c.panesUC == nil {
		log.Warn().Msg("panes use case not available")
		return nil
	}

	ws, _ := c.getActiveWS()
	if ws == nil {
		log.Warn().Msg("no active workspace")
		return nil
	}

	err := c.panesUC.SetSplitRatio(ctx, usecase.SetSplitRatioInput{
		Workspace:      ws,
		SplitNodeID:    splitNodeID,
		Ratio:          ratio,
		MinPanePercent: c.resizeMinPanePercent,
	})
	if err != nil {
		return err
	}

	c.notifyStateChanged()
	return nil
}

func (c *WorkspaceCoordinator) updateSplitPositions(wsView *component.WorkspaceView, ws *entity.Workspace) {
	if wsView == nil || ws == nil || ws.Root == nil {
		return
	}

	tr := wsView.TreeRenderer()
	if tr == nil {
		return
	}

	ws.Root.Walk(func(node *entity.PaneNode) bool {
		if node.IsSplit() {
			_ = tr.UpdateSplitRatio(node.ID, node.SplitRatio)
		}
		return true
	})
}
