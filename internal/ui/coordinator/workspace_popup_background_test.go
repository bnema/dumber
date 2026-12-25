package coordinator

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	contentcoord "bnema.dev/dumber/internal/ui/coordinator/content"
	"bnema.dev/dumber/internal/ui/layout"
)

func backgroundPopupInput(parent, id entity.PaneID) contentcoord.InsertPopupInput {
	return contentcoord.InsertPopupInput{
		ParentPaneID: parent,
		PopupPane:    entity.NewPane(id),
		Behavior:     entity.PopupBehaviorStacked,
		TargetURI:    "https://example.com/" + string(id),
		Background:   true,
	}
}

func TestWorkspaceCoordinator_InsertPopupInBackgroundKeepsSourceActive(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()

	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("pane-1", "first")))
	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("pane-1", "second")))

	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
	stack := ws.Root
	require.True(t, stack.IsStacked)
	require.Len(t, stack.Children, 3)
	assert.Equal(t, 0, stack.ActiveStackIndex)

	sv := wsView.TreeRenderer().GetStackedViewForPane("pane-1")
	require.NotNil(t, sv)
	assert.Equal(t, 0, sv.ActiveIndex())
	for i, id := range []entity.PaneID{"pane-1", "second", "first"} {
		assert.Equal(t, id, stack.Children[i].Pane.ID, "domain index %d", i)
		assert.Equal(t, i, sv.FindPaneIndex(string(id)), "view index of %s", id)
		container, err := sv.GetContainer(i)
		require.NoError(t, err)
		assert.Equal(t, i == 0, container.IsVisible(), "visibility of %s", id)
	}
	assert.True(t, wsView.GetPaneView("pane-1").IsActive())
	assert.False(t, wsView.GetPaneView("second").IsActive())
	assert.Equal(t, "https://example.com/second", stack.Children[1].Pane.Title)
}

func TestWorkspaceCoordinator_InsertPopupInBackgroundRollsBackOnUIFailure(t *testing.T) {
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	// A view without a rendered tree has no stack to add the pane to.
	emptyView := component.NewWorkspaceView(context.Background(), layout.NewGtkWidgetFactory())
	coord.getActiveWS = func() (*entity.Workspace, *component.WorkspaceView) { return ws, emptyView }

	err := coord.InsertPopup(context.Background(), backgroundPopupInput("pane-1", "new"))

	require.ErrorIs(t, err, component.ErrStackNotFound)
	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
	assert.False(t, ws.Root.IsStacked)
	assert.Equal(t, 1, ws.PaneCount())
	assert.Nil(t, emptyView.GetPaneView("new"))
	assert.NotNil(t, wsView.GetPaneView("pane-1"))
}
