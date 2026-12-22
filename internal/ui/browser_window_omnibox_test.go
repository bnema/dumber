package ui

import (
	"context"
	"testing"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/dumber/internal/ui/layout"
	"github.com/stretchr/testify/assert"
)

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
