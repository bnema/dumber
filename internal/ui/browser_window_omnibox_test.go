package ui

import (
	"context"
	"testing"

	"bnema.dev/dumber/internal/application/port"
	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	contentcoord "bnema.dev/dumber/internal/ui/coordinator/content"
	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/dumber/internal/ui/layout"
	"github.com/stretchr/testify/assert"
)

func TestGTKReleaseTabWorkspaceClosesFindBarBeforeItsPage(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		tab := entity.NewTab("tab", "workspace", entity.NewPane("pane"))
		wsView := component.NewWorkspaceView(ctx, layout.NewGtkWidgetFactory())
		if err := wsView.SetWorkspace(ctx, tab.Workspace); err != nil {
			t.Error(err)
			return
		}
		released := false
		page := portmocks.NewMockWebView(t)
		page.EXPECT().ID().Return(port.WebViewID(1)).Maybe()
		page.EXPECT().Destroy().Run(func() {
			released = true
			assert.False(t, wsView.IsFindBarVisible(), "the find bar must let go of the page first")
		}).Once()
		app := &App{
			workspaceViews: map[entity.TabID]*component.WorkspaceView{tab.ID: wsView},
			contentCoord:   contentcoord.NewCoordinator(ctx, nil, nil, nil, nil, nil, nil, nil),
		}
		app.contentCoord.RegisterPopupWebView("pane", page)
		wsView.ShowFindBar(ctx)
		assert.True(t, wsView.IsFindBarVisible())

		app.releaseTabWorkspace(ctx, tab)

		assert.True(t, released)
	})
}

func TestGTKHidePaneOverlaysOnlyClosesThoseOfThePane(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		wsView := component.NewWorkspaceView(ctx, layout.NewGtkWidgetFactory())
		if err := wsView.SetWorkspace(ctx, entity.NewWorkspace("workspace", entity.NewPane("pane"))); err != nil {
			t.Error(err)
			return
		}
		wsView.ShowOmnibox(ctx, "")

		wsView.HidePaneOverlays("other")
		assert.True(t, wsView.IsOmniboxVisible())
		wsView.HidePaneOverlays("pane")
		assert.False(t, wsView.IsOmniboxVisible())
	})
}

func TestGTKReleaseTabWorkspaceClosesOpenOmnibox(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		tab := entity.NewTab("tab", "workspace", entity.NewPane("pane"))
		wsView := component.NewWorkspaceView(ctx, layout.NewGtkWidgetFactory())
		if err := wsView.SetWorkspace(ctx, tab.Workspace); err != nil {
			t.Error(err)
			return
		}
		app := &App{workspaceViews: map[entity.TabID]*component.WorkspaceView{tab.ID: wsView}}

		wsView.ShowOmnibox(ctx, "")
		omnibox := wsView.GetOmnibox()
		if !assert.NotNil(t, omnibox) {
			return
		}
		assert.True(t, omnibox.IsVisible())

		app.releaseTabWorkspace(ctx, tab)
		assert.False(t, omnibox.IsVisible(), "closing the tab hides the omnibox, which releases its rows")
		assert.Nil(t, wsView.GetOmnibox())
		assert.Empty(t, app.workspaceViews)
	})
}
