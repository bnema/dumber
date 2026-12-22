package ui

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	"bnema.dev/dumber/internal/ui/coordinator"
	contentcoord "bnema.dev/dumber/internal/ui/coordinator/content"
	"bnema.dev/dumber/internal/ui/layout/mocks"
)

type appTabSleepClock struct{ now time.Time }

func (c *appTabSleepClock) Now() time.Time          { return c.now }
func (c *appTabSleepClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

type appSleepCapableWebView struct {
	*portmocks.MockWebView
	*portmocks.MockSleepCapable
}

func (wv *appSleepCapableWebView) ID() port.WebViewID { return wv.MockWebView.ID() }
func (wv *appSleepCapableWebView) SleepBlocker() port.SleepBlocker {
	return wv.MockSleepCapable.SleepBlocker()
}

type appNativeSleepWebView struct {
	*appSleepCapableWebView
	ptr uintptr
}

func (wv *appNativeSleepWebView) NativeWidget() uintptr { return wv.ptr }

type appTabSleepHarness struct {
	blockers  map[entity.TabID]port.SleepBlocker
	app       *App
	window    *browserWindow
	pool      *portmocks.MockWebViewPool
	factory   *mocks.MockWidgetFactory
	clock     *appTabSleepClock
	webviews  map[entity.TabID]port.WebView
	paneViews map[entity.TabID]*component.PaneView
	overlays  map[entity.TabID]*mocks.MockOverlayWidget
}

func newAppTabSleepHarness(t *testing.T, tabIDs ...entity.TabID) *appTabSleepHarness {
	t.Helper()
	ctx := context.Background()
	clock := &appTabSleepClock{now: time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC)}
	pool := portmocks.NewMockWebViewPool(t)
	factory := mocks.NewMockWidgetFactory(t)
	contentCoordinator := contentcoord.NewCoordinator(ctx, pool, nil, factory, nil, nil, nil, nil)
	tabs := entity.NewTabList()
	h := &appTabSleepHarness{
		pool: pool, factory: factory, clock: clock,
		blockers: make(map[entity.TabID]port.SleepBlocker),
		webviews: make(map[entity.TabID]port.WebView), paneViews: make(map[entity.TabID]*component.PaneView),
		overlays: make(map[entity.TabID]*mocks.MockOverlayWidget),
	}
	workspaceViews := make(map[entity.TabID]*component.WorkspaceView)
	for i, id := range tabIDs {
		pane := entity.NewPane(entity.PaneID("pane-" + string(id)))
		pane.URI = "https://" + string(id) + ".example/"
		pane.Title = "Title " + string(id)
		tab := entity.NewTab(id, entity.WorkspaceID("ws-"+string(id)), pane)
		tabs.Add(tab)
		widget := mocks.NewMockWidget(t)
		pv, overlay := createTestPaneView(t, factory, pane.ID)
		expectAttachTestWidget(widget, overlay)
		pv.AttachWebViewWidget(widget, true)
		h.paneViews[id] = pv
		h.overlays[id] = overlay
		overlay.EXPECT().SetChild(nil).Maybe()
		wsView := &component.WorkspaceView{}
		wsView.SetPaneViewsForTest(map[entity.PaneID]*component.PaneView{pane.ID: pv})
		workspaceViews[id] = wsView
		wv := newAppSleepCapableWebView(t, port.WebViewID(100+i), func() port.SleepBlocker { return h.blockers[id] })
		h.webviews[id] = wv
		contentCoordinator.RegisterPopupWebView(pane.ID, wv)
	}
	bw := &browserWindow{id: "window-1", tabs: tabs}
	h.window = bw
	h.app = &App{
		runtimeConfig: runtimeConfigStateFromSnapshotForTest(entity.RuntimeConfigSnapshot{UI: entity.RuntimeUIConfig{
			TabSleep: entity.TabSleepConfig{Enabled: true, DelayMinutes: 30, KeepRecent: 1},
		}}),
		contentCoord:       contentCoordinator,
		tabSleepUC:         usecase.NewTabSleepUseCase(clock.Now),
		browserWindows:     map[string]*browserWindow{bw.id: bw},
		browserWindowOrder: []string{bw.id},
		windowForTab:       make(map[entity.TabID]*browserWindow),
		workspaceViews:     workspaceViews,
		floatingSessions:   make(floatingSessionRegistry),
		tabs:               entity.NewTabList(),
	}
	for _, tab := range tabs.Tabs {
		h.app.windowForTab[tab.ID] = bw
		h.app.tabs.Add(tab)
	}
	tabs.SetActive(tabIDs[0])
	return h
}

func expectAttachTestWidget(widget *mocks.MockWidget, overlay *mocks.MockOverlayWidget) {
	widget.EXPECT().GetAllocatedWidth().Return(0).Maybe()
	widget.EXPECT().GetAllocatedHeight().Return(0).Maybe()
	widget.EXPECT().GetParent().Return(nil).Maybe()
	widget.EXPECT().IsVisible().Return(true).Maybe()
	overlay.EXPECT().GetAllocatedWidth().Return(0).Maybe()
	overlay.EXPECT().GetAllocatedHeight().Return(0).Maybe()
	overlay.EXPECT().SetChild(widget).Maybe()
}

func (h *appTabSleepHarness) setBlocker(id entity.TabID, blocker port.SleepBlocker) {
	h.blockers[id] = blocker
}

func newAppSleepCapableWebView(t *testing.T, id port.WebViewID, blocker func() port.SleepBlocker) *appSleepCapableWebView {
	t.Helper()
	wv := &appSleepCapableWebView{
		MockWebView:      portmocks.NewMockWebView(t),
		MockSleepCapable: portmocks.NewMockSleepCapable(t),
	}
	wv.MockWebView.EXPECT().ID().Return(id).Maybe()
	wv.MockWebView.EXPECT().Generation().Return(uint64(1)).Maybe()
	wv.MockWebView.EXPECT().IsDestroyed().Return(false).Maybe()
	wv.MockWebView.EXPECT().IsFullscreen().Return(false).Maybe()
	wv.MockWebView.EXPECT().IsPlayingAudio().Return(false).Maybe()
	wv.MockSleepCapable.EXPECT().SleepBlocker().RunAndReturn(blocker).Maybe()
	return wv
}

func (h *appTabSleepHarness) workspace(id entity.TabID) *entity.Workspace {
	return h.window.tabs.Find(id).Workspace
}

func (h *appTabSleepHarness) makeOld(id entity.TabID) {
	h.app.runtimeConfig.snapshot.UI.TabSleep.KeepRecent = 0
	h.app.tabSleepUC.TabUsed(id)
	h.clock.Advance(31 * time.Minute)
}

func TestAppCheckTabSleepDueTabSleepsAndNeighborsStayAwake(t *testing.T) {
	h := newAppTabSleepHarness(t, "visible", "due", "recent")
	h.app.runtimeConfig.snapshot.UI.TabSleep.KeepRecent = 1
	h.app.tabSleepUC.TabUsed("due")
	h.clock.Advance(time.Minute)
	h.app.tabSleepUC.TabUsed("recent")
	h.clock.Advance(30 * time.Minute)
	h.pool.EXPECT().Release(mock.MatchedBy(func(wv port.WebView) bool {
		return wv.ID() == port.WebViewID(101)
	})).Once()

	h.app.checkTabSleep(context.Background())

	assert.True(t, h.app.contentCoord.WorkspaceAsleep(h.app.windowForTab["due"].tabs.Find("due").Workspace))
	assert.Nil(t, h.app.contentCoord.GetWebView(h.app.windowForTab["due"].tabs.Find("due").Workspace.ActivePaneID))
	assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.app.windowForTab["visible"].tabs.Find("visible").Workspace))
	assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.app.windowForTab["recent"].tabs.Find("recent").Workspace))
	assert.NotNil(t, h.app.contentCoord.GetWebView(h.app.windowForTab["visible"].tabs.Find("visible").Workspace.ActivePaneID))
	assert.NotNil(t, h.app.contentCoord.GetWebView(h.app.windowForTab["recent"].tabs.Find("recent").Workspace.ActivePaneID))
}

func TestAppCheckTabSleepHonorsBlockersAndFloatingSessions(t *testing.T) {
	t.Run("engine blocker", func(t *testing.T) {
		h := newAppTabSleepHarness(t, "visible", "blocked")
		h.setBlocker("blocked", port.SleepBlockerAudio)
		h.makeOld("blocked")
		h.app.checkTabSleep(context.Background())
		assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("blocked")))
		assert.NotNil(t, h.app.contentCoord.GetWebView(h.workspace("blocked").ActivePaneID))
	})

	t.Run("view without sleep capability", func(t *testing.T) {
		h := newAppTabSleepHarness(t, "visible", "unknown")
		plain := portmocks.NewMockWebView(t)
		plain.EXPECT().ID().Return(port.WebViewID(200)).Maybe()
		plain.EXPECT().Generation().Return(uint64(1)).Maybe()
		plain.EXPECT().IsDestroyed().Return(false).Maybe()
		h.app.contentCoord.RegisterPopupWebView(h.workspace("unknown").ActivePaneID, plain)
		h.makeOld("unknown")
		h.app.checkTabSleep(context.Background())
		assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("unknown")))
		assert.Same(t, plain, h.app.contentCoord.GetWebView(h.workspace("unknown").ActivePaneID))
	})

	t.Run("floating session", func(t *testing.T) {
		h := newAppTabSleepHarness(t, "visible", "floating")
		h.app.floatingSessions[floatingSessionKey{tabID: "floating", sessionID: "session"}] = &floatingWorkspaceSession{}
		h.makeOld("floating")
		h.app.checkTabSleep(context.Background())
		assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("floating")))
		assert.NotNil(t, h.app.contentCoord.GetWebView(h.workspace("floating").ActivePaneID))
	})
}

func TestAppCheckTabSleepKeepsVisibleVimPageInteraction(t *testing.T) {
	h := newAppTabSleepHarness(t, "visible", "hidden")
	h.window.keyboardHandler = newKeyboardHandlerInVimMode(t)
	h.window.keyboardHandler.SetPageKeyCapture(func(string) {})
	h.window.vimPageInteractionWebView = h.webviews["visible"]
	h.makeOld("hidden")
	h.pool.EXPECT().Release(mock.Anything).Once()

	h.app.checkTabSleep(context.Background())

	assert.True(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("hidden")))
	assert.Same(t, h.webviews["visible"], h.window.vimPageInteractionWebView)
	assert.True(t, h.window.keyboardHandler.PageKeyCaptureActive())
}

func TestAppCheckTabSleepSessionSnapshotKeepsURIAndTitle(t *testing.T) {
	h := newAppTabSleepHarness(t, "visible", "sleeping")
	h.makeOld("sleeping")
	h.pool.EXPECT().Release(mock.Anything).Once()
	h.app.checkTabSleep(context.Background())
	requireSleepingWorkspace(t, h.app, h.workspace("sleeping"))

	windows, active := h.app.GetWindowSnapshotState()
	state := entity.SnapshotFromWindowTabLists("session", windows, active, h.clock.now)
	var saved *entity.PaneSnapshot
	for _, window := range state.Windows {
		for _, tab := range window.Tabs {
			if tab.ID == "sleeping" {
				saved = tab.Workspace.Root.Pane
			}
		}
	}
	require.NotNil(t, saved)
	assert.Equal(t, "https://sleeping.example/", saved.URI)
	assert.Equal(t, "Title sleeping", saved.Title)
}

func TestAppNoteTabShownWakesSleepingTab(t *testing.T) {
	ctx := context.Background()
	h := newAppTabSleepHarness(t, "visible", "sleeping")
	h.makeOld("sleeping")
	h.pool.EXPECT().Release(mock.Anything).Once()
	h.app.checkTabSleep(ctx)
	requireSleepingWorkspace(t, h.app, h.workspace("sleeping"))

	base := newAppSleepCapableWebView(t, 201, func() port.SleepBlocker { return port.SleepBlockerNone })
	base.MockWebView.EXPECT().SetCallbacks(mock.Anything).Once()
	base.MockWebView.EXPECT().URI().Return("").Once()
	base.MockWebView.EXPECT().LoadURI(ctx, "https://sleeping.example/").Return(nil).Once()
	wv := &appNativeSleepWebView{appSleepCapableWebView: base, ptr: 0x1234}
	h.pool.EXPECT().Acquire(mock.Anything).Return(wv, nil).Once()
	wrapped := mocks.NewMockWidget(t)
	h.factory.EXPECT().WrapNativeWidget(uintptr(0x1234)).Return(wrapped).Once()
	wrapped.EXPECT().GtkWidget().Return(nil).Once()
	expectAttachTestWidget(wrapped, h.overlays["sleeping"])

	h.app.noteTabShown(ctx, "sleeping")

	assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("sleeping")))
	assert.Same(t, wv, h.app.contentCoord.GetWebView(h.workspace("sleeping").ActivePaneID))
	assert.Same(t, wrapped, h.paneViews["sleeping"].WebViewWidget())
}

func TestAppRelayReusesSleepingPane(t *testing.T) {
	ctx := context.Background()
	h := newAppTabSleepHarness(t, "visible", "relay")
	tab := h.window.tabs.Find("relay")
	paneID := tab.Workspace.ActivePaneID
	const url = "https://relay.example/callback"
	tab.Workspace.ActivePane().Pane.URI = url
	h.app.externalRelayPanes.Now = h.clock.Now
	h.makeOld("relay")
	h.pool.EXPECT().Release(mock.Anything).Once()
	h.app.checkTabSleep(ctx)
	requireSleepingWorkspace(t, h.app, tab.Workspace)
	h.app.externalRelayPanes.Record(url, paneID)
	h.app.navCoord = coordinator.NewNavigationCoordinator(ctx, nil, h.app.contentCoord)

	base := newAppSleepCapableWebView(t, 301, func() port.SleepBlocker { return port.SleepBlockerNone })
	base.MockWebView.EXPECT().SetCallbacks(mock.Anything).Once()
	base.MockWebView.EXPECT().URI().Return("").Once()
	base.MockWebView.EXPECT().LoadURI(ctx, url).Return(nil).Twice()
	wv := &appNativeSleepWebView{appSleepCapableWebView: base, ptr: 0x5678}
	h.pool.EXPECT().Acquire(mock.Anything).Return(wv, nil).Once()
	wrapped := mocks.NewMockWidget(t)
	h.factory.EXPECT().WrapNativeWidget(uintptr(0x5678)).Return(wrapped).Once()
	wrapped.EXPECT().GtkWidget().Return(nil).Once()
	wrapped.EXPECT().GrabFocus().Return(true).Once()
	expectAttachTestWidget(wrapped, h.overlays["relay"])

	reused := h.app.reuseRelayPane(ctx, url)

	assert.True(t, reused)
	assert.Same(t, wv, h.app.contentCoord.GetWebView(paneID))
	assert.False(t, h.app.contentCoord.WorkspaceAsleep(tab.Workspace))
	assert.Len(t, h.window.tabs.Tabs, 2, "relay must not open a replacement tab")
}

func TestAppCheckTabSleepWakesVisibleSleepingTab(t *testing.T) {
	ctx := context.Background()
	h := newAppTabSleepHarness(t, "visible")
	tab := h.window.tabs.ActiveTab()
	h.pool.EXPECT().Release(mock.Anything).Once()
	h.app.contentCoord.SleepWorkspace(ctx, tab.Workspace, h.app.workspaceViews[tab.ID])
	requireSleepingWorkspace(t, h.app, tab.Workspace)

	base := newAppSleepCapableWebView(t, 401, func() port.SleepBlocker { return port.SleepBlockerNone })
	base.MockWebView.EXPECT().SetCallbacks(mock.Anything).Once()
	base.MockWebView.EXPECT().URI().Return("").Once()
	base.MockWebView.EXPECT().LoadURI(ctx, tab.Workspace.ActivePane().Pane.URI).Return(nil).Once()
	wv := &appNativeSleepWebView{appSleepCapableWebView: base, ptr: 0x9999}
	h.pool.EXPECT().Acquire(mock.Anything).Return(wv, nil).Once()
	wrapped := mocks.NewMockWidget(t)
	h.factory.EXPECT().WrapNativeWidget(uintptr(0x9999)).Return(wrapped).Once()
	wrapped.EXPECT().GtkWidget().Return(nil).Once()
	expectAttachTestWidget(wrapped, h.overlays[tab.ID])

	h.app.checkTabSleep(ctx)

	assert.False(t, h.app.contentCoord.WorkspaceAsleep(tab.Workspace))
	assert.Same(t, wv, h.app.contentCoord.GetWebView(tab.Workspace.ActivePaneID))
}

func TestAppTabSleepTimerFollowsConfig(t *testing.T) {
	ctx := context.Background()
	h := newAppTabSleepHarness(t, "visible")
	starts := 0
	stops := 0
	h.app.startTabSleepTimerFunc = func(context.Context) uint {
		starts++
		return uint(starts)
	}
	h.app.stopTabSleepTimerFunc = func(uint) { stops++ }

	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = false
	h.app.syncTabSleepTimer(ctx)
	assert.Zero(t, starts, "disabled config must never start the timer")
	assert.Zero(t, stops)

	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = true
	h.app.syncTabSleepTimer(ctx)
	h.app.syncTabSleepTimer(ctx)
	assert.Equal(t, 1, starts, "repeated enabled notifications are idempotent")
	assert.NotNil(t, h.app.tabSleepTimerCallback)

	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = false
	h.app.syncTabSleepTimer(ctx)
	assert.Equal(t, 1, stops)
	assert.Zero(t, h.app.tabSleepTimerTag)
	assert.Nil(t, h.app.tabSleepTimerCallback)
	h.app.syncTabSleepTimer(ctx)
	assert.Equal(t, 1, stops, "stopping an already stopped timer is a no-op")

	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = true
	h.app.syncTabSleepTimer(ctx)
	assert.Equal(t, 2, starts, "timer restarts when re-enabled")
	h.app.stopTabSleepTimer()
	assert.Equal(t, 2, stops, "shutdown uses the same stop helper")
	h.app.shutdownStarted.Store(true)
	h.app.syncTabSleepTimer(ctx)
	assert.Equal(t, 2, starts, "a late config change must not restart it")
}

func TestAppTabSleepEnabledLateStartsDelay(t *testing.T) {
	ctx := context.Background()
	h := newAppTabSleepHarness(t, "visible", "hidden")
	h.app.runtimeConfig.snapshot.UI.TabSleep = entity.TabSleepConfig{DelayMinutes: 30}
	h.app.noteTabShown(ctx, "hidden")
	h.clock.Advance(2 * time.Hour)

	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = true
	h.app.checkTabSleep(ctx)

	assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("hidden")), "the delay starts when the feature is enabled")
}

func TestAppTabSleepDisableThenEnableRestartsDelay(t *testing.T) {
	ctx := context.Background()
	h := newAppTabSleepHarness(t, "visible", "hidden")
	h.makeOld("hidden")
	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = false
	h.app.syncTabSleepTimer(ctx)
	h.app.runtimeConfig.snapshot.UI.TabSleep.Enabled = true
	h.app.checkTabSleep(ctx)
	assert.False(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("hidden")), "old usage must have been forgotten")
	h.clock.Advance(30 * time.Minute)
	h.pool.EXPECT().Release(mock.Anything).Once()
	h.app.checkTabSleep(ctx)
	assert.True(t, h.app.contentCoord.WorkspaceAsleep(h.workspace("hidden")))
}

func requireSleepingWorkspace(t *testing.T, app *App, workspace *entity.Workspace) {
	t.Helper()
	require.True(t, app.contentCoord.WorkspaceAsleep(workspace))
}
