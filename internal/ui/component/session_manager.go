package component

import (
	"context"
	"sync"
	"time"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/adapter"
	"bnema.dev/dumber/internal/ui/layout"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gobject"
	"bnema.dev/puregotk/v4/gtk"
	"bnema.dev/puregotk/v4/pango"
)

const (
	sessionRowBoxSpacing       = 8
	sessionPageIconSize        = 16
	sessionBottomGap           = 24 // space kept below the modal in short windows
	sessionSideGap             = 8  // space kept on each side in narrow windows
	sessionGenericIcon         = "web-browser-symbolic"
	sessionLayoutMaxFrameCount = 6
)

// sessionRowRefs contains the widgets owned by one populated session row.
type sessionRowRefs struct {
	row          *gtk.ListBoxRow
	details      *gtk.Box
	detailsBuilt bool
}

// sessionLoadRequest describes why a load was started. deletedIndex and
// selectionRevision are captured when deletion starts, on the GTK thread.
type sessionLoadRequest struct {
	fresh             bool
	deletedIndex      int
	selectionRevision uint64
}

type sessionReloadDecision struct {
	selectedIndex   int
	expandedSession entity.SessionID
}

// SessionManager is a modal overlay for managing sessions.
type SessionManager struct {
	outerBox       *gtk.Box
	mainBox        *gtk.Box
	headerBox      *gtk.Box
	titleLabel     *gtk.Label
	scrolledWindow *gtk.ScrolledWindow
	listBox        *gtk.ListBox
	footerBox      *gtk.Box

	mu                sync.RWMutex
	visible           bool
	destroyed         bool
	loadGeneration    uint64
	cancelLoad        context.CancelFunc // stops the running load, if any
	selectionRevision uint64
	lifecycleVersion  uint64
	sessions          []entity.SessionInfo
	selectedIndex     int
	expandedSession   entity.SessionID
	sessionToListRow  []int
	listRowToSession  []int
	sessionRows       map[entity.SessionID]*sessionRowRefs
	populatingList    bool

	// GTK-main-thread only: one pending post-layout scroll callback.
	scrollTickID            uint
	scrollTickCallback      *gtk.TickCallback
	scrollFrameCount        int
	scrollLastHeight        int
	scrollLastNaturalHeight int
	scrollLastUpper         float64
	scrollLastPageSize      float64

	listSessionsUC  *usecase.ListSessionsUseCase
	deleteSessionUC *usecase.DeleteSessionUseCase
	currentSession  func() entity.SessionID
	favicons        func() *adapter.FaviconAdapter

	// Hosting overlay, used to keep the modal inside the window.
	hostOverlay       *gtk.Overlay
	positionHandlerID uint
	fittedWidth       int // overlay size used by the last resizeForContent
	fittedHeight      int
	refitPending      bool
	appliedListHeight int
	appliedWidth      int
	appliedHostWidth  int
	appliedHostHeight int
	appliedScale      float64

	onClose func()
	onOpen  func(sessionID entity.SessionID)
	onToast func(ctx context.Context, message string, level ToastLevel)

	retainedCallbacks []any

	uiScale float64
	style   string
	ctx     context.Context
}

// SessionManagerConfig holds configuration for creating a SessionManager.
type SessionManagerConfig struct {
	ListSessionsUC  *usecase.ListSessionsUseCase
	DeleteSessionUC *usecase.DeleteSessionUseCase
	CurrentSession  func() entity.SessionID // read at each use: it changes with the session
	// Favicons is read at each use: the first window exists before the adapter.
	Favicons func() *adapter.FaviconAdapter
	// HostOverlay is the overlay showing the modal; its height caps the list.
	HostOverlay *gtk.Overlay
	UIScale     float64
	Style       string
	OnClose     func()
	OnOpen      func(sessionID entity.SessionID)
	OnToast     func(ctx context.Context, message string, level ToastLevel)
}

func (sm *SessionManager) currentSessionID() entity.SessionID {
	if sm.currentSession == nil {
		return ""
	}
	return sm.currentSession()
}

// NewSessionManager creates a new SessionManager component.
func NewSessionManager(ctx context.Context, cfg SessionManagerConfig) *SessionManager {
	log := logging.FromContext(ctx)
	sm := &SessionManager{
		ctx:             ctx,
		listSessionsUC:  cfg.ListSessionsUC,
		deleteSessionUC: cfg.DeleteSessionUC,
		currentSession:  cfg.CurrentSession,
		favicons:        cfg.Favicons,
		hostOverlay:     cfg.HostOverlay,
		onClose:         cfg.OnClose,
		onOpen:          cfg.OnOpen,
		onToast:         cfg.OnToast,
		selectedIndex:   -1,
		sessionRows:     make(map[entity.SessionID]*sessionRowRefs),
		uiScale:         normalizeUIScale(cfg.UIScale),
		style:           cfg.Style,
	}
	if err := sm.createWidgets(); err != nil {
		log.Error().Err(err).Msg("failed to create session manager widgets")
		return nil
	}
	sm.attachKeyController()
	sm.followHostSize()
	log.Debug().Msg("session manager created")
	return sm
}

// WidgetAsLayout returns the session manager's outer widget as a layout.Widget.
func (sm *SessionManager) WidgetAsLayout(factory layout.WidgetFactory) layout.Widget {
	if sm.outerBox == nil {
		return nil
	}
	return factory.WrapWidget(&sm.outerBox.Widget)
}

// Widget returns the session manager widget for embedding in an overlay.
func (sm *SessionManager) Widget() *gtk.Widget {
	if sm.outerBox == nil {
		return nil
	}
	return &sm.outerBox.Widget
}

// Show displays the session manager and loads sessions.
func (sm *SessionManager) Show(ctx context.Context) {
	log := logging.FromContext(ctx)
	log.Debug().Msg("showing session manager")
	sm.mu.Lock()
	if sm.visible {
		sm.mu.Unlock()
		return
	}
	if sm.destroyed {
		sm.mu.Unlock()
		return
	}
	sm.visible = true
	sm.resetAppliedListHeightLocked()
	sm.lifecycleVersion++
	sm.sessions = nil
	sm.selectedIndex = -1
	sm.expandedSession = ""
	sm.selectionRevision++
	sm.mu.Unlock()

	sm.resizeAndCenter()
	sm.outerBox.SetVisible(true)
	sm.startSessionLoad(sessionLoadRequest{fresh: true})
	if sm.listBox != nil {
		sm.listBox.GrabFocus()
	}
}

// Hide hides the session manager.
func (sm *SessionManager) Hide(ctx context.Context) {
	log := logging.FromContext(ctx)
	log.Debug().Msg("hiding session manager")
	sm.cancelScrollTick()
	sm.mu.Lock()
	wasVisible := sm.visible
	sm.visible = false
	sm.invalidateLoadLocked()
	sm.lifecycleVersion++
	sm.clearSessionListLocked()
	sm.resetAppliedListHeightLocked()
	sm.mu.Unlock()
	if !wasVisible {
		return
	}

	// Widget teardown is only needed for a visible opening; decoded state was
	// already cleared above for every Hide call.
	if sm.outerBox != nil {
		sm.outerBox.SetVisible(false)
	}
	if sm.listBox != nil {
		sm.listBox.RemoveAll()
	}
	if sm.onClose != nil {
		sm.onClose()
	}
}

// IsVisible returns whether the session manager is visible.
func (sm *SessionManager) IsVisible() bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.visible
}

// Toggle shows if hidden, hides if visible.
func (sm *SessionManager) Toggle(ctx context.Context) {
	sm.mu.RLock()
	visible := sm.visible
	sm.mu.RUnlock()
	if visible {
		sm.Hide(ctx)
	} else {
		sm.Show(ctx)
	}
}

// SetUIScale updates modal geometry on the GTK main thread.
func (sm *SessionManager) SetUIScale(scale float64) {
	scale = normalizeUIScale(scale)
	if sm.uiScale == scale {
		return
	}
	sm.uiScale = scale
	sm.resetAppliedListHeight()
	sm.resizeAndCenter()
	if sm.IsVisible() {
		sm.mu.RLock()
		expandedID := sm.expandedSession
		sm.mu.RUnlock()
		sm.populateList()
		sm.restoreExpandedSession(expandedID)
	} else {
		sm.resizeForContent()
	}
}

func (sm *SessionManager) requestedDimensions() (width, marginTop int) {
	width, _ = CalculateModalDimensionsWithScale(nil, SessionManagerSizeDefaults, sm.uiScale)
	hostWidth, hostHeight := 0, 0
	if sm.hostOverlay != nil {
		hostWidth = sm.hostOverlay.GetAllocatedWidth()
		hostHeight = sm.hostOverlay.GetAllocatedHeight()
		width = sessionModalWidth(width, hostWidth, ScaleValue(sessionSideGap, sm.uiScale))
	}
	marginTop = sessionTopMargin(hostHeight, SessionManagerSizeDefaults.FallbackHeight,
		SessionManagerSizeDefaults.TopMarginPct, sm.chromeHeight(width), ScaleValue(DefaultRowHeights.Standard, sm.uiScale))
	return width, marginTop
}

func (sm *SessionManager) chromeHeight(width int) int {
	chrome := ScaleValue(sessionBottomGap, sm.uiScale)
	if sm.headerBox != nil {
		chrome += MeasureWidgetHeight(&sm.headerBox.Widget, width)
	}
	if sm.footerBox != nil {
		chrome += MeasureWidgetHeight(&sm.footerBox.Widget, width)
	}
	return chrome
}

func (sm *SessionManager) clearSessionListLocked() {
	sm.sessions = nil
	sm.selectedIndex = -1
	sm.sessionToListRow = nil
	sm.listRowToSession = nil
	sm.expandedSession = ""
	sm.sessionRows = make(map[entity.SessionID]*sessionRowRefs)
}

func (sm *SessionManager) resetAppliedListHeight() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.resetAppliedListHeightLocked()
}

func (sm *SessionManager) resetAppliedListHeightLocked() {
	sm.appliedListHeight = 0
	sm.appliedWidth = 0
	sm.appliedHostWidth = 0
	sm.appliedHostHeight = 0
	sm.appliedScale = 0
}

func (sm *SessionManager) resizeAndCenter() {
	if sm.outerBox == nil || sm.mainBox == nil {
		return
	}
	width, marginTop := sm.requestedDimensions()
	sm.mainBox.SetSizeRequest(width, -1)
	sm.outerBox.SetMarginTop(marginTop)
}

func (sm *SessionManager) createWidgets() error {
	sm.outerBox = gtk.NewBox(gtk.OrientationVerticalValue, 0)
	if sm.outerBox == nil {
		return errNilWidget("sessionOuterBox")
	}
	sm.outerBox.AddCssClass("session-manager-outer")
	sm.outerBox.SetOverflow(gtk.OverflowVisibleValue)
	sm.outerBox.SetHalign(gtk.AlignCenterValue)
	sm.outerBox.SetValign(gtk.AlignStartValue)
	sm.outerBox.SetVisible(false)

	sm.mainBox = gtk.NewBox(gtk.OrientationVerticalValue, 0)
	if sm.mainBox == nil {
		return errNilWidget("sessionMainBox")
	}
	sm.mainBox.AddCssClass("session-manager-container")
	sm.mainBox.AddCssClass(modalStyleClass(sm.style))
	if err := sm.initHeader(); err != nil {
		return err
	}
	if err := sm.initList(); err != nil {
		return err
	}
	if err := sm.initFooter(); err != nil {
		return err
	}
	sm.mainBox.Append(&sm.headerBox.Widget)
	sm.mainBox.Append(&sm.scrolledWindow.Widget)
	sm.mainBox.Append(&sm.footerBox.Widget)
	sm.outerBox.Append(&sm.mainBox.Widget)
	return nil
}

func (sm *SessionManager) initHeader() error {
	sm.headerBox = gtk.NewBox(gtk.OrientationHorizontalValue, 0)
	if sm.headerBox == nil {
		return errNilWidget("sessionHeaderBox")
	}
	sm.headerBox.AddCssClass("session-manager-header")
	title := "Sessions"
	sm.titleLabel = gtk.NewLabel(&title)
	if sm.titleLabel == nil {
		return errNilWidget("sessionTitleLabel")
	}
	sm.titleLabel.AddCssClass("session-manager-title")
	sm.titleLabel.SetHalign(gtk.AlignStartValue)
	sm.titleLabel.SetHexpand(true)
	sm.headerBox.Append(&sm.titleLabel.Widget)
	shortcutText := "Ctrl+O"
	shortcutLabel := gtk.NewLabel(&shortcutText)
	if shortcutLabel != nil {
		shortcutLabel.AddCssClass("omnibox-shortcut-badge")
		sm.headerBox.Append(&shortcutLabel.Widget)
	}
	return nil
}

func (sm *SessionManager) initList() error {
	sm.scrolledWindow = gtk.NewScrolledWindow()
	if sm.scrolledWindow == nil {
		return errNilWidget("sessionScrolledWindow")
	}
	sm.scrolledWindow.AddCssClass("session-manager-scrolled")
	sm.scrolledWindow.SetPolicy(gtk.PolicyNeverValue, gtk.PolicyAutomaticValue)
	sm.scrolledWindow.SetPropagateNaturalHeight(false)
	sm.listBox = gtk.NewListBox()
	if sm.listBox == nil {
		return errNilWidget("sessionListBox")
	}
	sm.listBox.AddCssClass("session-manager-list")
	sm.listBox.SetSelectionMode(gtk.SelectionSingleValue)
	rowSelectedCb := func(_ gtk.ListBox, rowPtr uintptr) {
		if rowPtr == 0 {
			return
		}
		row := gtk.ListBoxRowNewFromInternalPtr(rowPtr)
		if row == nil {
			return
		}
		listRowIdx := listBoxRowIndex(row)
		selectionChanged := false
		sm.mu.Lock()
		if sm.populatingList {
			sm.mu.Unlock()
			return
		}
		if listRowIdx >= 0 && listRowIdx < len(sm.listRowToSession) {
			if sessionIdx := sm.listRowToSession[listRowIdx]; sessionIdx >= 0 {
				if sessionIdx != sm.selectedIndex {
					selectionChanged = true
					sm.selectedIndex = sessionIdx
					sm.selectionRevision++
				}
			}
		}
		sm.mu.Unlock()
		if selectionChanged {
			sm.cancelScrollTick()
		}
	}
	sm.retainedCallbacks = append(sm.retainedCallbacks, rowSelectedCb)
	sm.listBox.ConnectRowSelected(&rowSelectedCb)
	sm.scrolledWindow.SetChild(&sm.listBox.Widget)
	return nil
}

func (sm *SessionManager) initFooter() error {
	sm.footerBox = gtk.NewBox(gtk.OrientationHorizontalValue, sessionRowBoxSpacing)
	if sm.footerBox == nil {
		return errNilWidget("sessionFooterBox")
	}
	sm.footerBox.AddCssClass("session-manager-footer")
	for _, shortcut := range [][2]string{{"↑↓", "navigate"}, {"Enter", "restore"}, {"Space", "details"}, {"x", "delete"}, {"Esc", "close"}} {
		group := gtk.NewBox(gtk.OrientationHorizontalValue, 4)
		key := gtk.NewLabel(&shortcut[0])
		label := gtk.NewLabel(&shortcut[1])
		if group == nil || key == nil || label == nil {
			return errNilWidget("sessionFooterShortcut")
		}
		key.AddCssClass("session-manager-key")
		group.Append(&key.Widget)
		group.Append(&label.Widget)
		sm.footerBox.Append(&group.Widget)
	}
	return nil
}

func (sm *SessionManager) attachKeyController() {
	controller := gtk.NewEventControllerKey()
	if controller == nil {
		return
	}
	controller.SetPropagationPhase(gtk.PhaseCaptureValue)
	keyPressedCb := func(_ gtk.EventControllerKey, keyval uint, _ uint, state gdk.ModifierType) bool {
		return sm.handleKeyPress(keyval, state)
	}
	sm.retainedCallbacks = append(sm.retainedCallbacks, keyPressedCb)
	controller.ConnectKeyPressed(&keyPressedCb)
	sm.outerBox.AddController(&controller.EventController)
}

func (sm *SessionManager) handleKeyPress(keyval uint, _ gdk.ModifierType) bool {
	switch keyval {
	case uint(gdk.KEY_Escape):
		sm.Hide(sm.ctx)
		return true
	case uint(gdk.KEY_Up), uint(gdk.KEY_k):
		sm.selectPrevious()
		return true
	case uint(gdk.KEY_Down), uint(gdk.KEY_j):
		sm.selectNext()
		return true
	case uint(gdk.KEY_space), uint(gdk.KEY_Tab):
		sm.toggleExpanded()
		return true
	case uint(gdk.KEY_Return), uint(gdk.KEY_KP_Enter), uint(gdk.KEY_r), uint(gdk.KEY_o):
		sm.openSelected()
		return true
	case uint(gdk.KEY_x), uint(gdk.KEY_d), uint(gdk.KEY_Delete):
		sm.deleteSelected()
		return true
	}
	return false
}

// invalidateLoadLocked stops the running load and rejects its queued result.
func (sm *SessionManager) invalidateLoadLocked() {
	sm.loadGeneration++
	if sm.cancelLoad != nil {
		sm.cancelLoad()
		sm.cancelLoad = nil
	}
}

// startSessionLoad takes a generation on the GTK thread before starting I/O.
func (sm *SessionManager) startSessionLoad(request sessionLoadRequest) {
	currentID := sm.currentSessionID()
	sm.mu.Lock()
	if sm.destroyed || !sm.visible {
		sm.mu.Unlock()
		return
	}
	sm.invalidateLoadLocked()
	generation := sm.loadGeneration
	listUC := sm.listSessionsUC
	if listUC == nil {
		sm.mu.Unlock()
		logging.FromContext(sm.ctx).Warn().Msg("listSessionsUC is nil")
		return
	}
	ctx, cancel := context.WithCancel(sm.ctx)
	sm.cancelLoad = cancel
	sm.mu.Unlock()
	go func() {
		defer cancel()
		sm.loadSessions(ctx, listUC, generation, request, currentID)
	}()
}

func (sm *SessionManager) loadSessions(
	ctx context.Context,
	listUC *usecase.ListSessionsUseCase,
	generation uint64,
	request sessionLoadRequest,
	currentID entity.SessionID,
) {
	log := logging.FromContext(ctx)
	output, err := listUC.Execute(ctx, currentID, SessionManagerListDefaults.MaxResults)
	if ctx.Err() != nil {
		return // superseded, hidden or destroyed
	}
	if err != nil {
		log.Error().Err(err).Msg("failed to list sessions")
		return
	}
	// output and request remain local to this load until the idle callback.
	cb := glib.SourceFunc(func(_ uintptr) bool {
		sm.mu.Lock()
		if !sessionLoadIsCurrent(generation, sm.loadGeneration, sm.visible, sm.destroyed) {
			sm.mu.Unlock()
			return false
		}
		decision := decideSessionReload(
			output.Sessions,
			request,
			sm.selectedIndex,
			sm.selectedSessionIDLocked(),
			sm.selectionRevision,
			sm.expandedSession,
		)
		sm.sessions = output.Sessions
		sm.selectedIndex = decision.selectedIndex
		sm.expandedSession = decision.expandedSession
		expandedSession := decision.expandedSession
		sm.mu.Unlock()
		sm.populateList()
		sm.restoreExpandedSession(expandedSession)
		return false
	})
	glib.IdleAdd(&cb, 0)
}

func sessionLoadIsCurrent(generation, currentGeneration uint64, visible, destroyed bool) bool {
	return generation == currentGeneration && visible && !destroyed
}

func decideSessionReload(
	next []entity.SessionInfo,
	request sessionLoadRequest,
	selectedIndex int,
	selectedID entity.SessionID,
	selectionRevision uint64,
	expandedSession entity.SessionID,
) sessionReloadDecision {
	if request.fresh {
		return sessionReloadDecision{selectedIndex: clampSessionIndex(0, len(next))}
	}

	decision := sessionReloadDecision{selectedIndex: clampSessionIndex(selectedIndex, len(next))}
	if index := sessionIndexByID(next, selectedID); selectedID != "" && index >= 0 {
		decision.selectedIndex = index
	} else if selectionRevision == request.selectionRevision {
		// The deleted row's successor now occupies its old index. If it was
		// last, the new last row is its predecessor.
		decision.selectedIndex = clampSessionIndex(request.deletedIndex, len(next))
	}
	if expandedSession != "" && sessionIndexByID(next, expandedSession) >= 0 {
		decision.expandedSession = expandedSession
	}
	return decision
}

func clampSessionIndex(index, length int) int {
	if length == 0 {
		return -1
	}
	if index < 0 {
		return 0
	}
	if index >= length {
		return length - 1
	}
	return index
}

func (sm *SessionManager) selectedSessionIDLocked() entity.SessionID {
	if sm.selectedIndex < 0 || sm.selectedIndex >= len(sm.sessions) || sm.sessions[sm.selectedIndex].Session == nil {
		return ""
	}
	return sm.sessions[sm.selectedIndex].Session.ID
}

func sessionIndexByID(sessions []entity.SessionInfo, sessionID entity.SessionID) int {
	for i, info := range sessions {
		if info.Session != nil && info.Session.ID == sessionID {
			return i
		}
	}
	return -1
}

func (sm *SessionManager) populateList() {
	sm.cancelScrollTick()
	sm.mu.Lock()
	sessions := append([]entity.SessionInfo(nil), sm.sessions...)
	selectedIndex := sm.selectedIndex
	sm.populatingList = true
	sm.sessionToListRow = make([]int, len(sessions))
	for i := range sm.sessionToListRow {
		sm.sessionToListRow[i] = -1
	}
	sm.listRowToSession = nil
	sm.sessionRows = make(map[entity.SessionID]*sessionRowRefs)
	sm.mu.Unlock()
	if sm.listBox == nil {
		sm.mu.Lock()
		sm.populatingList = false
		sm.mu.Unlock()
		return
	}

	sm.listBox.RemoveAll()
	entries := buildSessionListEntries(sessions, time.Now())
	for _, entry := range entries {
		if entry.SessionIndex < 0 {
			if divider := sm.createDividerRow(entry.Header); divider != nil {
				sm.listBox.Append(&divider.Widget)
				sm.mu.Lock()
				sm.listRowToSession = append(sm.listRowToSession, -1)
				sm.mu.Unlock()
			}
			continue
		}

		i := entry.SessionIndex
		info := sessions[i]
		refs := sm.createSessionRow(info)
		if refs == nil {
			continue
		}
		sm.listBox.Append(&refs.row.Widget)
		listRowIdx := listBoxRowIndex(refs.row)
		sm.mu.Lock()
		sm.sessionToListRow[i] = listRowIdx
		sm.listRowToSession = append(sm.listRowToSession, i)
		if info.Session != nil {
			sm.sessionRows[info.Session.ID] = refs
		}
		sm.mu.Unlock()
	}
	// Keep populatingList set through SelectRow so programmatic restoration is
	// not recorded as a user selection change.
	sm.selectBySessionIndex(selectedIndex)
	sm.mu.Lock()
	sm.populatingList = false
	sm.mu.Unlock()
	sm.resizeForContent()
}

func (sm *SessionManager) selectBySessionIndex(sessionIdx int) {
	sm.mu.RLock()
	if sessionIdx < 0 || sessionIdx >= len(sm.sessionToListRow) {
		sm.mu.RUnlock()
		return
	}
	listRow := sm.sessionToListRow[sessionIdx]
	sm.mu.RUnlock()
	if listRow < 0 || sm.listBox == nil {
		return
	}
	row := sm.listBox.GetRowAtIndex(listRow)
	if row == nil {
		return
	}
	sm.listBox.SelectRow(row)
	row.GrabFocus()
}

// followHostSize refits the open modal when the window size changes. The
// overlay asks for child positions during allocation, where sizes must not
// change, so the refit runs from an idle callback.
func (sm *SessionManager) followHostSize() {
	if sm.hostOverlay == nil || sm.outerBox == nil {
		return
	}
	cb := func(_ gtk.Overlay, widgetPtr uintptr, _ *uintptr) bool {
		if sm.outerBox == nil || widgetPtr != sm.outerBox.GoPointer() || sm.refitPending ||
			(sm.hostOverlay.GetAllocatedWidth() == sm.fittedWidth && sm.hostOverlay.GetAllocatedHeight() == sm.fittedHeight) {
			return false
		}
		sm.refitPending = true
		idle := glib.SourceFunc(func(uintptr) bool {
			sm.refitPending = false
			if sm.IsVisible() {
				sm.resizeAndCenter()
				sm.resizeForContent()
				sm.keepSelectedRowVisibleAfterLayout()
			}
			return false
		})
		glib.IdleAdd(&idle, 0)
		return false // keep GTK's default position
	}
	sm.positionHandlerID = sm.hostOverlay.ConnectGetChildPosition(&cb)
}

// resizeForContent fits the real list content, capped to the scaled row budget.
func (sm *SessionManager) resizeForContent() {
	if sm.outerBox == nil || sm.scrolledWindow == nil || sm.listBox == nil {
		return
	}
	width, marginTop := sm.requestedDimensions()
	contentHeight := MeasureWidgetHeight(&sm.listBox.Widget, width)
	maxHeight := SessionManagerListDefaults.MaxVisibleRows*ScaleValue(DefaultRowHeights.Standard, sm.uiScale) +
		ScaleValue(DefaultRowHeights.Divider, sm.uiScale)
	hostWidth, hostHeight := 0, 0
	if sm.hostOverlay != nil {
		hostWidth = sm.hostOverlay.GetAllocatedWidth()
		hostHeight = sm.hostOverlay.GetAllocatedHeight()
		sm.fittedWidth = hostWidth
		sm.fittedHeight = hostHeight
		chrome := marginTop + sm.chromeHeight(width)
		maxHeight = sessionMaxListHeight(maxHeight, hostHeight, chrome, ScaleValue(DefaultRowHeights.Standard, sm.uiScale))
	}
	contentHeight = sessionContentHeight(contentHeight, maxHeight)
	if sessionListHeightNeedsApply(contentHeight, width, hostWidth, hostHeight, sm.uiScale,
		sm.appliedListHeight, sm.appliedWidth, sm.appliedHostWidth, sm.appliedHostHeight, sm.appliedScale) {
		SetScrolledWindowHeight(sm.scrolledWindow, contentHeight)
		sm.outerBox.QueueResize()
		sm.appliedListHeight = contentHeight
		sm.appliedWidth = width
		sm.appliedHostWidth = hostWidth
		sm.appliedHostHeight = hostHeight
		sm.appliedScale = sm.uiScale
	}
}

func (sm *SessionManager) createDividerRow(text string) *gtk.ListBoxRow {
	row := gtk.NewListBoxRow()
	if row == nil {
		return nil
	}
	row.SetSelectable(false)
	row.SetActivatable(false)
	label := gtk.NewLabel(&text)
	if label == nil {
		return nil
	}
	label.AddCssClass("session-divider")
	label.SetHalign(gtk.AlignStartValue)
	row.SetChild(&label.Widget)
	return row
}

// createPageIcon returns a generic page icon, replaced by the page's favicon once loaded.
func (sm *SessionManager) createPageIcon(uri string) *gtk.Image {
	image := gtk.NewImage()
	if image == nil {
		return nil
	}
	iconName := sessionGenericIcon
	image.SetFromIconName(&iconName)
	image.SetPixelSize(ScaleValue(sessionPageIconSize, sm.uiScale))
	image.AddCssClass("session-favicon")
	if sm.favicons != nil {
		loadFaviconInto(sm.ctx, sm.favicons(), image, uri)
	}
	return image
}

func (sm *SessionManager) createSessionRow(info entity.SessionInfo) *sessionRowRefs {
	model := newSessionRowPresentation(info)
	row := gtk.NewListBoxRow()
	if row == nil {
		return nil
	}
	row.AddCssClass("session-manager-row-wrapper")
	container := gtk.NewBox(gtk.OrientationVerticalValue, 0)
	summary := gtk.NewBox(gtk.OrientationHorizontalValue, sessionRowBoxSpacing)
	details := gtk.NewBox(gtk.OrientationVerticalValue, 0)
	if container == nil || summary == nil || details == nil {
		return nil
	}
	summary.AddCssClass("session-manager-row")
	details.AddCssClass("session-details")
	details.SetVisible(false)

	if icon := sm.createPageIcon(model.ActiveURI); icon != nil {
		icon.SetValign(gtk.AlignCenterValue)
		summary.Append(&icon.Widget)
	}

	infoBox := gtk.NewBox(gtk.OrientationVerticalValue, 0)
	if infoBox == nil {
		return nil
	}
	infoBox.SetHexpand(true)
	infoBox.SetValign(gtk.AlignCenterValue)
	appendSessionSummaryText(infoBox, model)
	summary.Append(&infoBox.Widget)
	appendSessionStatus(summary, model)
	container.Append(&summary.Widget)
	container.Append(&details.Widget)
	row.SetChild(&container.Widget)
	return &sessionRowRefs{row: row, details: details}
}

func newSessionRowPresentation(info entity.SessionInfo) sessionRowModel {
	relativeTime := ""
	if !info.UpdatedAt.IsZero() {
		relativeTime = usecase.GetRelativeTime(info.UpdatedAt)
	}
	return newSessionRowModel(info, relativeTime)
}

func appendSessionSummaryText(box *gtk.Box, model sessionRowModel) {
	if label := newSessionEllipsizedLabel(model.Title, "session-title"); label != nil {
		box.Append(&label.Widget)
	}
	if model.Subtitle != "" {
		if label := newSessionEllipsizedLabel(model.Subtitle, "session-subtitle"); label != nil {
			box.Append(&label.Widget)
		}
	}
}

func appendSessionStatus(summary *gtk.Box, model sessionRowModel) {
	if model.Status == "" {
		return
	}
	class := "session-time"
	if model.Current {
		class = "session-state"
	}
	label := gtk.NewLabel(&model.Status)
	if label == nil {
		return
	}
	label.AddCssClass(class)
	if model.Current {
		label.AddCssClass("session-state-current")
	}
	label.SetValign(gtk.AlignCenterValue)
	label.SetHalign(gtk.AlignEndValue)
	summary.Append(&label.Widget)
}

func newSessionEllipsizedLabel(text, class string) *gtk.Label {
	label := gtk.NewLabel(&text)
	if label == nil {
		return nil
	}
	label.AddCssClass(class)
	label.SetHalign(gtk.AlignStartValue)
	label.SetHexpand(true)
	label.SetXalign(0)
	label.SetEllipsize(pango.EllipsizeEndValue)
	return label
}

func (sm *SessionManager) buildSessionDetails(details *gtk.Box, state *entity.SessionState) {
	model := newSessionDetailModel(state)
	for _, page := range model.Pages {
		for _, heading := range []string{page.WindowHeading, page.TabHeading} {
			if heading == "" {
				continue
			}
			if label := newSessionEllipsizedLabel(heading, "session-detail-heading"); label != nil {
				details.Append(&label.Widget)
			}
		}
		row := gtk.NewBox(gtk.OrientationHorizontalValue, sessionRowBoxSpacing)
		if row == nil {
			continue
		}
		row.AddCssClass("session-detail-row")
		if icon := sm.createPageIcon(page.URI); icon != nil {
			row.Append(&icon.Widget)
		}
		if title := newSessionEllipsizedLabel(page.Title, "session-detail-title"); title != nil {
			row.Append(&title.Widget)
		}
		if page.Host != "" {
			host := page.Host
			if label := gtk.NewLabel(&host); label != nil {
				label.AddCssClass("session-detail-host")
				label.SetHalign(gtk.AlignEndValue)
				label.SetEllipsize(pango.EllipsizeEndValue)
				row.Append(&label.Widget)
			}
		}
		details.Append(&row.Widget)
	}
}

func (sm *SessionManager) selectPrevious() {
	sm.cancelScrollTick()
	sm.mu.Lock()
	maxIndex := len(sm.sessions) - 1
	if maxIndex < 0 {
		sm.mu.Unlock()
		return
	}
	sm.selectedIndex--
	if sm.selectedIndex < 0 {
		sm.selectedIndex = maxIndex
	}
	sm.selectionRevision++
	idx := sm.selectedIndex
	sm.mu.Unlock()
	sm.selectBySessionIndex(idx)
}

func (sm *SessionManager) selectNext() {
	sm.cancelScrollTick()
	sm.mu.Lock()
	maxIndex := len(sm.sessions) - 1
	if maxIndex < 0 {
		sm.mu.Unlock()
		return
	}
	sm.selectedIndex++
	if sm.selectedIndex > maxIndex {
		sm.selectedIndex = 0
	}
	sm.selectionRevision++
	idx := sm.selectedIndex
	sm.mu.Unlock()
	sm.selectBySessionIndex(idx)
}

func (sm *SessionManager) restoreExpandedSession(sessionID entity.SessionID) {
	if sessionID == "" {
		return
	}
	sm.mu.Lock()
	if sm.destroyed || !sm.visible {
		sm.mu.Unlock()
		return
	}
	index := sessionIndexByID(sm.sessions, sessionID)
	if index < 0 {
		sm.mu.Unlock()
		return
	}
	refs := sm.sessionRows[sessionID]
	info := sm.sessions[index]
	selectedID := sm.selectedSessionIDLocked()
	selected := sm.sessionRows[selectedID]
	sm.mu.Unlock()
	if refs == nil || refs.details == nil {
		return
	}
	if !refs.detailsBuilt {
		sm.buildSessionDetails(refs.details, info.State)
		refs.detailsBuilt = true
	}
	refs.details.SetVisible(true)
	sm.resizeForContent()
	// The expanded session may not be the selected one: follow the selection.
	if selected != nil {
		sm.keepRowVisibleAfterLayout(selectedID, selected.row)
	}
}

func (sm *SessionManager) toggleExpanded() {
	sm.cancelScrollTick()
	sm.mu.Lock()
	if sm.selectedIndex < 0 || sm.selectedIndex >= len(sm.sessions) {
		sm.mu.Unlock()
		return
	}
	info := sm.sessions[sm.selectedIndex]
	if info.Session == nil {
		sm.mu.Unlock()
		return
	}
	sessionID := info.Session.ID
	previousID := sm.expandedSession
	if previousID == sessionID {
		sm.expandedSession = ""
	} else {
		sm.expandedSession = sessionID
	}
	previous := sm.sessionRows[previousID]
	selected := sm.sessionRows[sessionID]
	sm.mu.Unlock()

	if previous != nil && previous != selected && previous.details != nil {
		previous.details.SetVisible(false)
	}
	if selected == nil || selected.details == nil {
		sm.resizeForContent()
		return
	}
	expanded := previousID != sessionID
	if expanded && !selected.detailsBuilt {
		sm.buildSessionDetails(selected.details, info.State)
		selected.detailsBuilt = true
	}
	selected.details.SetVisible(expanded)
	sm.resizeForContent()
	// Expansion and collapse can both change the viewport. Follow the selected
	// row in either case; the correction is a no-op when it is already visible.
	sm.keepSelectedRowVisibleAfterLayout()
}

func (sm *SessionManager) keepSelectedRowVisibleAfterLayout() {
	sm.mu.RLock()
	selectedID := sm.selectedSessionIDLocked()
	selected := sm.sessionRows[selectedID]
	visible := sm.visible && !sm.destroyed
	sm.mu.RUnlock()
	if !visible || selected == nil {
		return
	}
	sm.keepRowVisibleAfterLayout(selectedID, selected.row)
}

// keepRowVisibleAfterLayout reveals the selected session's row, but only after
// GTK has allocated newly visible details. It never changes selection or focus.
func (sm *SessionManager) keepRowVisibleAfterLayout(sessionID entity.SessionID, row *gtk.ListBoxRow) {
	if row == nil || sm.listBox == nil {
		return
	}
	sm.cancelScrollTick()
	sm.scrollFrameCount = 0
	sm.scrollLastHeight = 0
	sm.scrollLastNaturalHeight = 0
	sm.scrollLastUpper = 0
	sm.scrollLastPageSize = 0
	callback := new(gtk.TickCallback)
	*callback = func(_, _, _ uintptr) bool {
		keepRunning := sm.correctRowAfterLayout(sessionID, row)
		if !keepRunning {
			if sm.scrollTickCallback == callback {
				sm.scrollTickCallback = nil
				sm.scrollTickID = 0
			}
			// GTK removes a false-returning tick itself; release its purego slot.
			_ = glib.UnrefCallback(callback)
		}
		return keepRunning
	}
	tickID := sm.listBox.AddTickCallback(callback, 0, nil)
	if tickID == 0 {
		_ = glib.UnrefCallback(callback)
		return
	}
	sm.scrollTickID = tickID
	sm.scrollTickCallback = callback
}

func (sm *SessionManager) correctRowAfterLayout(sessionID entity.SessionID, row *gtk.ListBoxRow) bool {
	sm.mu.RLock()
	stillSelected := sm.visible && !sm.destroyed && sm.selectedSessionIDLocked() == sessionID
	currentRefs := sm.sessionRows[sessionID]
	sm.mu.RUnlock()
	if !stillSelected || currentRefs == nil || currentRefs.row != row || sm.scrolledWindow == nil {
		return false
	}
	// Compare the row's allocation with its current natural content size, then
	// apply the content-driven viewport size before sampling the adjustment.
	naturalHeight := MeasureWidgetHeight(&row.Widget, sm.listBox.GetAllocatedWidth())
	sm.resizeForContent()
	adjustment := sm.scrolledWindow.GetVadjustment()
	if adjustment == nil {
		return false
	}
	defer adjustment.Unref()
	current := sessionLayoutGeometry{
		rowHeight:     row.GetAllocatedHeight(),
		naturalHeight: naturalHeight,
		upper:         adjustment.GetUpper(),
		pageSize:      adjustment.GetPageSize(),
	}
	previous := sessionLayoutGeometry{
		rowHeight:     sm.scrollLastHeight,
		naturalHeight: sm.scrollLastNaturalHeight,
		upper:         sm.scrollLastUpper,
		pageSize:      sm.scrollLastPageSize,
	}
	sm.scrollFrameCount++
	frameLimitReached := sm.scrollFrameCount >= sessionLayoutMaxFrameCount
	settled := sessionLayoutSettled(previous, current, sm.scrollFrameCount, sessionLayoutMaxFrameCount)
	sm.scrollLastHeight = current.rowHeight
	sm.scrollLastNaturalHeight = current.naturalHeight
	sm.scrollLastUpper = current.upper
	sm.scrollLastPageSize = current.pageSize
	if !settled && !frameLimitReached {
		return true
	}
	canApply := sm.scrollSelectedRowIntoView(row, adjustment)
	// A stale upper must not silently clamp the desired position. Keep waiting
	// for allocation unless the bounded frame limit requires us to stop.
	return !canApply && !frameLimitReached
}

func (sm *SessionManager) cancelScrollTick() {
	callback := sm.scrollTickCallback
	tickID := sm.scrollTickID
	sm.scrollTickCallback = nil
	sm.scrollTickID = 0
	sm.scrollFrameCount = 0
	if callback == nil {
		return
	}
	if tickID != 0 && sm.listBox != nil {
		sm.listBox.RemoveTickCallback(tickID)
	}
	_ = glib.UnrefCallback(callback)
}

func (sm *SessionManager) scrollSelectedRowIntoView(row *gtk.ListBoxRow, adjustment *gtk.Adjustment) bool {
	if row == nil || adjustment == nil || sm.listBox == nil {
		return true
	}
	rowHeight := row.GetAllocatedHeight()
	pageSize := adjustment.GetPageSize()
	if rowHeight <= 0 || pageSize <= 0 {
		return false
	}
	var destX, rowTop float64
	if !row.TranslateCoordinates(&sm.listBox.Widget, 0, 0, &destX, &rowTop) {
		return false
	}
	value, representable := sessionExpandedScrollTarget(
		adjustment.GetValue(), pageSize, rowTop, float64(rowHeight), adjustment.GetUpper(),
	)
	if representable && value != adjustment.GetValue() {
		adjustment.SetValue(value)
	}
	return representable
}

func (sm *SessionManager) openSelected() {
	sm.mu.RLock()
	if sm.selectedIndex < 0 || sm.selectedIndex >= len(sm.sessions) {
		sm.mu.RUnlock()
		return
	}
	info := sm.sessions[sm.selectedIndex]
	sm.mu.RUnlock()
	log := logging.FromContext(sm.ctx)
	if info.IsCurrent {
		log.Debug().Msg("cannot open current session")
		if sm.onToast != nil {
			sm.onToast(sm.ctx, "Session already open", ToastWarning)
		}
		return
	}
	log.Info().Str("session_id", string(info.Session.ID)).Msg("opening session")
	sm.Hide(sm.ctx)
	if sm.onOpen != nil {
		sm.onOpen(info.Session.ID)
	}
}

func (sm *SessionManager) deleteSelected() {
	sm.mu.RLock()
	if sm.selectedIndex < 0 || sm.selectedIndex >= len(sm.sessions) {
		sm.mu.RUnlock()
		return
	}
	info := sm.sessions[sm.selectedIndex]
	sm.mu.RUnlock()
	log := logging.FromContext(sm.ctx)
	if info.IsCurrent || info.IsActive {
		log.Debug().Msg("cannot delete current or active session")
		if sm.onToast != nil {
			sm.onToast(sm.ctx, "Cannot delete active session", ToastWarning)
		}
		return
	}
	if sm.deleteSessionUC == nil {
		log.Error().Msg("delete session use case not available")
		return
	}
	sessionID := info.Session.ID
	log.Info().Str("session_id", string(sessionID)).Msg("deleting session")
	sm.mu.RLock()
	request := sessionLoadRequest{
		deletedIndex:      sm.selectedIndex,
		selectionRevision: sm.selectionRevision,
	}
	lifecycleVersion := sm.lifecycleVersion
	deleteUC := sm.deleteSessionUC
	sm.mu.RUnlock()
	go func() {
		err := deleteUC.Execute(sm.ctx, usecase.DeleteSessionInput{
			SessionID:        sessionID,
			CurrentSessionID: sm.currentSessionID(),
		})
		cb := glib.SourceFunc(func(_ uintptr) bool {
			sm.mu.RLock()
			sameOpening := sm.visible && !sm.destroyed && sm.lifecycleVersion == lifecycleVersion
			sm.mu.RUnlock()
			if err != nil {
				log.Error().Err(err).Msg("failed to delete session")
				if sameOpening && sm.onToast != nil {
					sm.onToast(sm.ctx, "Failed to delete session", ToastError)
				}
				return false
			}
			if sameOpening && sm.onToast != nil {
				sm.onToast(sm.ctx, "Session deleted", ToastSuccess)
			}
			// Reload even if the modal was reopened meanwhile: its list may have
			// been read before the deletion. It is a no-op while hidden, and the
			// outdated selection revision keeps the new opening's selection.
			// startSessionLoad takes the next generation here on the GTK thread;
			// the database query itself runs in a new goroutine.
			sm.startSessionLoad(request)
			return false
		})
		glib.IdleAdd(&cb, 0)
	}()
}

// Destroy cleans up session manager resources. It is safe to call repeatedly.
func (sm *SessionManager) Destroy() {
	sm.mu.Lock()
	if sm.destroyed {
		sm.mu.Unlock()
		return
	}
	sm.destroyed = true
	sm.visible = false
	sm.invalidateLoadLocked()
	sm.lifecycleVersion++
	sm.clearSessionListLocked()
	sm.sessionRows = nil
	sm.retainedCallbacks = nil
	callback := sm.scrollTickCallback
	tickID := sm.scrollTickID
	sm.scrollTickCallback = nil
	sm.scrollTickID = 0
	listBox := sm.listBox
	outerBox := sm.outerBox
	sm.outerBox = nil
	hostOverlay := sm.hostOverlay
	sm.hostOverlay = nil
	sm.mu.Unlock()
	if hostOverlay != nil && sm.positionHandlerID != 0 {
		gobject.SignalHandlerDisconnect(gobject.ObjectNewFromInternalPtr(hostOverlay.GoPointer()), sm.positionHandlerID)
		sm.positionHandlerID = 0
	}
	if callback != nil {
		if tickID != 0 && listBox != nil {
			listBox.RemoveTickCallback(tickID)
		}
		_ = glib.UnrefCallback(callback)
	}
	if outerBox != nil {
		outerBox.Unparent()
	}
}
