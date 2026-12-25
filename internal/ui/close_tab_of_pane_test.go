package ui

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	contentcoord "bnema.dev/dumber/internal/ui/coordinator/content"
	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/dumber/internal/ui/input"
	"bnema.dev/dumber/internal/ui/layout"
)

func newTabbedWindow(id string, tabIDs ...string) *browserWindow {
	tabs := entity.NewTabList()
	for _, tabID := range tabIDs {
		tabs.Add(entity.NewTab(entity.TabID(tabID), entity.WorkspaceID("ws-"+tabID), entity.NewPane(entity.PaneID("pane-"+tabID))))
	}
	return &browserWindow{id: id, tabs: tabs}
}

// newBackgroundCloseApp has a focused window, and another one showing a tab that
// is not next to its first one.
func newBackgroundCloseApp() (app *App, focused, other *browserWindow) {
	focused, other = newTabbedWindow("focused", "a"), newTabbedWindow("other", "first", "second", "shown", "last")
	other.tabs.SetActive("shown")
	app = &App{
		browserWindows:      map[string]*browserWindow{"focused": focused, "other": other},
		windowForTab:        map[entity.TabID]*browserWindow{"a": focused, "first": other, "second": other, "shown": other, "last": other},
		workspaceViews:      map[entity.TabID]*component.WorkspaceView{},
		lastFocusedWindowID: "focused",
		tabsUC:              usecase.NewManageTabsUseCase(func() string { return "id" }, nil),
	}
	app.initTabCoordinator(context.Background())
	app.activateBrowserWindow(focused)
	return app, focused, other
}

func TestApp_CloseTabInBackgroundWindow(t *testing.T) {
	ctx := context.Background()
	closers := map[string]func(*App, *browserWindow, string) error{
		"last pane": func(app *App, _ *browserWindow, tab string) error {
			return app.closeTabOfPane(ctx, entity.PaneID("pane-"+tab))
		},
		"adopted popup": func(app *App, bw *browserWindow, tab string) error {
			app.closeAdoptedPopupTab(ctx, bw, entity.TabID(tab))
			return nil
		},
	}
	tests := []struct {
		tab       string
		wantShown entity.TabID
	}{
		{tab: "first", wantShown: "shown"},
		{tab: "shown", wantShown: "last"},
	}
	for name, closeTab := range closers {
		for _, tt := range tests {
			t.Run(name+"/"+tt.tab, func(t *testing.T) {
				app, focused, other := newBackgroundCloseApp()

				require.NoError(t, closeTab(app, other, tt.tab))

				assert.Nil(t, other.tabs.Find(entity.TabID(tt.tab)))
				assert.Equal(t, tt.wantShown, other.tabs.ActiveTabID)
				assert.Equal(t, 1, focused.tabs.Count())
				assert.Same(t, focused, app.lastFocusedBrowserWindow())
				assert.Same(t, focused.tabs, app.tabCoord.CurrentTarget().Tabs)
			})
		}
	}
}

func TestApp_CloseTabOfUnknownPane(t *testing.T) {
	app, focused, _ := newBackgroundCloseApp()
	require.Error(t, app.closeTabOfPane(context.Background(), "missing"))
	assert.Equal(t, 1, focused.tabs.Count())
}

func TestApp_ReleaseTabForgetsItsPanes(t *testing.T) {
	app, _, other := newBackgroundCloseApp()
	app.contentCoord = contentcoord.NewCoordinator(context.Background(), nil, nil, nil, nil, nil, nil, nil)
	app.setPageEditableFocused("pane-first", true)

	require.NoError(t, app.closeTabInPlace(context.Background(), other, "first"))

	assert.False(t, app.pageEditableFocused("pane-first"))
}

// closablePopupWebView is a popup WebView with its close signal.
type closablePopupWebView struct {
	*portmocks.MockWebView
	*portmocks.MockPopupLifecycleCapable
}

// TestApp_ClosePopupPaneInBackground opens a popup from a page and lets it close
// itself, through the wiring used by the engines.
func TestApp_ClosePopupPaneInBackground(t *testing.T) {
	gtktest.RequireDisplay(t)
	ctx := context.Background()
	tests := []struct {
		name     string
		shown    entity.TabID
		editable bool
		wantMode input.Mode
	}{
		{name: "in a hidden tab", shown: "shown", editable: true, wantMode: input.ModeVim},
		{name: "in the shown tab", shown: "first", wantMode: input.ModeVim},
		{name: "over a text field", shown: "first", editable: true, wantMode: input.ModeNormal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shown, editable := tt.shown, tt.editable
			app, focused, other := newBackgroundCloseApp()
			other.tabs.SetActive("first")
			tab := other.tabs.Find("first")

			var pageCallbacks *port.WebViewCallbacks
			page := portmocks.NewMockWebView(t)
			page.EXPECT().ID().Return(port.WebViewID(1)).Maybe()
			page.EXPECT().Generation().Return(uint64(1)).Maybe()
			page.EXPECT().IsDestroyed().Return(false).Maybe()
			page.EXPECT().URI().Return("https://example.com").Maybe()
			page.EXPECT().SetCallbacks(mock.Anything).Run(func(cb *port.WebViewCallbacks) { pageCallbacks = cb }).Maybe()
			pool := portmocks.NewMockWebViewPool(t)
			pool.EXPECT().Acquire(mock.Anything).Return(page, nil).Once()

			var closePopup func()
			popup := &closablePopupWebView{portmocks.NewMockWebView(t), portmocks.NewMockPopupLifecycleCapable(t)}
			popup.MockWebView.EXPECT().ID().Return(port.WebViewID(2)).Maybe()
			popup.MockWebView.EXPECT().Generation().Return(uint64(1)).Maybe()
			popup.MockWebView.EXPECT().IsDestroyed().Return(false).Maybe()
			popup.MockWebView.EXPECT().URI().Return("https://example.com/report").Maybe()
			popup.MockWebView.EXPECT().IsLoading().Return(false).Maybe()
			popup.MockWebView.EXPECT().SetCallbacks(mock.Anything).Maybe()
			popup.MockPopupLifecycleCapable.EXPECT().PrimePopupNavigation(mock.Anything).Maybe()
			popup.MockPopupLifecycleCapable.EXPECT().SetOnReadyToShow(mock.Anything).Maybe()
			popup.MockPopupLifecycleCapable.EXPECT().SetOnClose(mock.Anything).Run(func(fn func()) { closePopup = fn }).Once()
			pool.EXPECT().Release(popup).Once()
			factory := portmocks.NewMockWebViewFactory(t)
			factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(1)).Return(popup, nil).Once()

			app.widgetFactory = layout.NewGtkWidgetFactory()
			app.stackedPaneMgr = component.NewStackedPaneManager(app.widgetFactory)
			app.panesUC = usecase.NewManagePanesUseCase(func() string { return "id" }, nil)
			app.contentCoord = contentcoord.NewCoordinator(ctx, pool, nil, app.widgetFactory, nil, nil, nil, nil)
			app.contentCoord.SetPopupConfig(factory, &entity.BrowsingContextConfig{
				OpenInNewPane: true, BlankTargetBehavior: "stacked",
			}, func() string { return "popup" })
			app.initWorkspaceCoordinator(ctx, func() (*entity.Workspace, *component.WorkspaceView) {
				return tab.Workspace, app.workspaceViews[tab.ID]
			})
			app.contentCoord.SetOnInsertPopup(app.wsCoord.InsertPopup)
			require.True(t, app.createWorkspaceViewWithoutAttach(ctx, tab))
			shownPage := portmocks.NewMockWebView(t)
			shownPage.EXPECT().ID().Return(port.WebViewID(3)).Maybe()
			shownPage.EXPECT().Generation().Return(uint64(1)).Maybe()
			shownPage.EXPECT().IsDestroyed().Return(false).Maybe()
			app.contentCoord.RegisterPopupWebView("pane-shown", shownPage)
			require.True(t, app.createWorkspaceViewWithoutAttach(ctx, other.tabs.Find("shown")))
			_, err := app.contentCoord.EnsureWebView(ctx, "pane-first")
			require.NoError(t, err)
			require.NotNil(t, pageCallbacks)
			require.NotNil(t, pageCallbacks.OnCreate(port.PopupRequest{
				TargetURI: "https://example.com/report", FrameName: "_blank", NoJavaScriptAccess: true, IsUserGesture: true,
			}))
			require.Equal(t, entity.PaneID("popup"), tab.Workspace.ActivePaneID)

			// The popup closes while another window has the focus.
			app.initWorkspaceCoordinator(ctx, func() (*entity.Workspace, *component.WorkspaceView) {
				return app.activeWorkspace(), app.activeWorkspaceView()
			})
			other.tabs.SetActive(shown)
			other.keyboardHandler = newKeyboardHandlerInVimMode(t)
			other.vimModePaneID = "popup"
			other.keyboardHandler.SetOnModeChange(func(_, _ input.Mode) { app.activateBrowserWindow(other) })
			// Going back to a page with a focused text field leaves Vim mode.
			app.setPageEditableFocused("pane-first", editable)
			closePopup()

			assert.Equal(t, 1, tab.Workspace.PaneCount())
			assert.Equal(t, entity.PaneID("pane-first"), tab.Workspace.ActivePaneID)
			assert.Equal(t, shown, other.tabs.ActiveTabID)
			assert.Same(t, focused, app.lastFocusedBrowserWindow())
			assert.Equal(t, tt.wantMode, other.keyboardHandler.Mode())
			if tt.wantMode == input.ModeVim {
				// Vim mode belongs to the shown tab: a hidden one must not move it.
				wantOwner := entity.PaneID("popup")
				if shown == "first" {
					wantOwner = "pane-first"
				}
				assert.Equal(t, wantOwner, other.vimModePaneID)
			}
		})
	}
}

func TestApp_KeepingFocusedWindow(t *testing.T) {
	t.Run("change activates another window", func(t *testing.T) {
		app, focused, other := newBackgroundCloseApp()
		app.contentCoord = contentcoord.NewCoordinator(context.Background(), nil, nil, nil, nil, nil, nil, nil)
		floating := &floatingWorkspaceSession{
			paneID: "floating", pane: component.NewFloatingPane(nil, component.FloatingPaneOptions{}),
		}
		floating.pane.Show()
		app.floatingSessions = floatingSessionRegistry{{tabID: "a", sessionID: floatingSessionIDDefault}: floating}
		app.syncFloatingFocus()

		// Showing another tab does both.
		require.NoError(t, app.keepingFocusedWindow(func() error {
			app.activateBrowserWindow(other)
			app.syncFloatingFocus()
			return nil
		}))

		assert.Same(t, focused, app.lastFocusedBrowserWindow())
		override, ok := app.contentCoord.ActivePaneOverrideID()
		assert.True(t, ok, "the floating pane of the focused window keeps the input")
		assert.Equal(t, floating.paneID, override)
	})
	t.Run("change closes the focused window", func(t *testing.T) {
		app, focused, _ := newBackgroundCloseApp()
		require.NoError(t, app.keepingFocusedWindow(func() error { app.removeBrowserWindow(focused.id); return nil }))
		assert.NotEqual(t, focused.id, app.lastFocusedWindowID, "a closed window cannot be focused again")
	})
}
