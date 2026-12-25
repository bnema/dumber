package coordinator

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	contentcoord "bnema.dev/dumber/internal/ui/coordinator/content"
	"bnema.dev/dumber/internal/ui/layout"
)

func foregroundPopupInput() contentcoord.InsertPopupInput {
	opener := entity.PaneID("pane-1")
	pane := entity.NewPane("popup")
	pane.ParentPaneID = &opener
	return contentcoord.InsertPopupInput{
		ParentPaneID: opener,
		PopupPane:    pane,
		Behavior:     entity.PopupBehaviorStacked,
	}
}

// assertStackInSync checks that the tree and the view agree on the panes of the
// stack, on the visible one and on the active one.
func assertStackInSync(
	t *testing.T, ws *entity.Workspace, wsView *component.WorkspaceView, active entity.PaneID, order ...entity.PaneID,
) {
	t.Helper()
	require.Len(t, ws.Root.Children, len(order))
	sv := wsView.TreeRenderer().GetStackedViewForPane(string(active))
	require.NotNil(t, sv)
	assert.Equal(t, active, ws.ActivePaneID)
	assert.Equal(t, ws.Root.ActiveStackIndex, sv.ActiveIndex())
	for i, id := range order {
		assert.Equal(t, id, ws.Root.Children[i].Pane.ID, "domain index %d", i)
		assert.Equal(t, i, sv.FindPaneIndex(string(id)), "view index of %s", id)
		container, err := sv.GetContainer(i)
		require.NoError(t, err)
		assert.Equal(t, id == active, container.IsVisible(), "visibility of %s", id)
		assert.Equal(t, id == active, wsView.GetPaneView(id).IsActive(), "active state of %s", id)
	}
}

func TestWorkspaceCoordinator_PopupAfterClosingPaneAboveActive(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("first")))
	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("second")))
	require.NoError(t, coord.NavigateStack(ctx, "down"))
	assertStackInSync(t, ws, wsView, "second", "pane-1", "second", "first")

	require.NoError(t, coord.ClosePaneByID(ctx, "pane-1"))
	assertStackInSync(t, ws, wsView, "second", "second", "first")

	popup := foregroundPopupInput()
	popup.ParentPaneID = "second"
	require.NoError(t, coord.InsertPopup(ctx, popup))
	assertStackInSync(t, ws, wsView, "popup", "second", "popup", "first")
}

func TestWorkspaceCoordinator_BackgroundPaneGoesBelowInactiveSource(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("first")))
	require.NoError(t, coord.NavigateStack(ctx, "down"))

	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("second")))

	assertStackInSync(t, ws, wsView, "first", "pane-1", "second", "first")
}

func TestWorkspaceCoordinator_SplitLoadsItsPageOnce(t *testing.T) {
	const pageURL = "https://example.com/new"
	ctx := context.Background()
	coord, _ := stackURLTestCoordinator(t, "")
	wv := mocks.NewMockWebView(t)
	wv.EXPECT().ID().Return(port.WebViewID(8)).Maybe()
	wv.EXPECT().Generation().Return(uint64(1)).Maybe()
	wv.EXPECT().SetCallbacks(mock.Anything).Maybe()
	wv.EXPECT().LoadURI(mock.Anything, pageURL).Return(nil).Once()
	pool := mocks.NewMockWebViewPool(t)
	pool.EXPECT().Acquire(mock.Anything).Return(wv, nil).Once()
	coord.contentCoord = contentcoord.NewCoordinator(ctx, pool, nil, coord.widgetFactory, nil, nil, nil, nil)

	require.NoError(t, coord.SplitWithURLWithoutOmnibox(ctx, usecase.SplitRight, pageURL))
}

func TestWorkspaceCoordinator_FailedSplitPopupKeepsOtherPaneActive(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	otherWV := mocks.NewMockWebView(t)
	otherWV.EXPECT().ID().Return(port.WebViewID(9)).Maybe()
	otherWV.EXPECT().IsDestroyed().Return(false).Maybe()
	coord.contentCoord.RegisterPopupWebView("other", otherWV)
	require.NoError(t, coord.InsertPopup(ctx, splitPopupInput("other", "right")))

	require.Error(t, coord.InsertPopup(ctx, splitPopupInput("popup", "right")))

	assert.Equal(t, entity.PaneID("other"), ws.ActivePaneID)
	assert.True(t, wsView.GetPaneView("other").IsActive())
	assert.False(t, wsView.GetPaneView("pane-1").IsActive())
}

func TestWorkspaceCoordinator_ClosePopupInHiddenTab(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	require.NoError(t, coord.InsertPopup(ctx, foregroundPopupInput()))

	// Another tab is shown when the popup closes itself.
	shown := entity.NewWorkspace("ws-shown", entity.NewPane("shown"))
	shownView := component.NewWorkspaceView(ctx, layout.NewGtkWidgetFactory())
	require.NoError(t, shownView.SetWorkspace(ctx, shown))
	coord.getActiveWS = func() (*entity.Workspace, *component.WorkspaceView) { return shown, shownView }
	coord.getWSForPane = func(id entity.PaneID) (*entity.Workspace, *component.WorkspaceView) {
		if ws.FindPane(id) != nil {
			return ws, wsView
		}
		return nil, nil
	}
	var emptied []entity.PaneID
	coord.SetOnCloseLastPane(func(_ context.Context, id entity.PaneID) error { emptied = append(emptied, id); return nil })

	require.NoError(t, coord.ClosePaneByID(ctx, "popup"))

	assert.Equal(t, 1, ws.PaneCount())
	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
	assert.Nil(t, wsView.GetPaneView("popup"))
	assert.Equal(t, entity.PaneID("shown"), shown.ActivePaneID)
	assert.Empty(t, emptied)

	require.NoError(t, coord.ClosePaneByID(ctx, "pane-1"))
	assert.Equal(t, []entity.PaneID{"pane-1"}, emptied, "the tab to close is the one of the pane")
}

func TestWorkspaceCoordinator_CloseInactivePaneKeepsOneActive(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	for i, id := range []entity.PaneID{"second", "third"} {
		wv := mocks.NewMockWebView(t)
		wv.EXPECT().ID().Return(port.WebViewID(10 + i)).Maybe()
		wv.EXPECT().Generation().Return(uint64(1)).Maybe()
		wv.EXPECT().IsDestroyed().Return(false).Maybe()
		wv.EXPECT().SetCallbacks(mock.Anything).Maybe()
		wv.EXPECT().Destroy().Maybe()
		coord.contentCoord.RegisterPopupWebView(id, wv)
	}
	second, third := splitPopupInput("second", "right"), splitPopupInput("third", "right")
	third.ParentPaneID = "second"
	require.NoError(t, coord.InsertPopup(ctx, second))
	require.NoError(t, coord.InsertPopup(ctx, third))
	require.NoError(t, wsView.SetActivePaneID("pane-1"))

	require.NoError(t, coord.ClosePaneByID(ctx, "third"))

	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
	assert.True(t, wsView.GetPaneView("pane-1").IsActive())
	assert.False(t, wsView.GetPaneView("second").IsActive())
}

func TestWorkspaceCoordinator_CloseActivePaneClosesItsFindBar(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	released := false
	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(port.WebViewID(12)).Maybe()
	popupWV.EXPECT().Destroy().Run(func() {
		released = true
		assert.False(t, wsView.IsFindBarVisible(), "the find bar must let go of the page first")
	}).Once()
	coord.contentCoord.RegisterPopupWebView("popup", popupWV)
	require.NoError(t, coord.InsertPopup(ctx, foregroundPopupInput()))
	wsView.ShowFindBar(ctx)
	require.True(t, wsView.IsFindBarVisible())
	var activated []entity.PaneID
	wsView.SetOnActivePaneChanged(func(id entity.PaneID) { activated = append(activated, id) })

	require.NoError(t, coord.ClosePaneByID(ctx, "popup"))

	assert.True(t, released)
	assert.False(t, wsView.IsFindBarVisible())
	assert.Equal(t, []entity.PaneID{"pane-1"}, activated)
	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
}

func TestWorkspaceCoordinator_ClosePopupReturnsToOpener(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("background")))
	var activated []entity.PaneID
	wsView.SetOnActivePaneChanged(func(id entity.PaneID) { activated = append(activated, id) })

	require.NoError(t, coord.InsertPopup(ctx, foregroundPopupInput()))
	assertStackInSync(t, ws, wsView, "popup", "pane-1", "popup", "background")
	assert.Equal(t, []entity.PaneID{"popup"}, activated)

	require.NoError(t, coord.ClosePaneByID(ctx, "popup"))
	assertStackInSync(t, ws, wsView, "pane-1", "pane-1", "background")
}

func TestWorkspaceCoordinator_ForegroundPopupRollbackRestoresStack(t *testing.T) {
	ctx := context.Background()
	coord, ws := stackURLTestCoordinator(t, "")
	require.NoError(t, coord.InsertPopup(ctx, backgroundPopupInput("background")))
	emptyView := component.NewWorkspaceView(ctx, layout.NewGtkWidgetFactory())
	coord.getActiveWS = func() (*entity.Workspace, *component.WorkspaceView) { return ws, emptyView }

	require.ErrorIs(t, coord.InsertPopup(ctx, foregroundPopupInput()), component.ErrStackNotFound)

	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
	assert.Equal(t, 0, ws.Root.ActiveStackIndex)
	assert.Len(t, ws.Root.Children, 2)
}

func TestWorkspaceCoordinator_SplitPopupWithoutWebViewKeepsSourceActive(t *testing.T) {
	coord, ws := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()

	// No WebView is registered for the popup and there is no pool to get one from.
	require.Error(t, coord.InsertPopup(context.Background(), splitPopupInput("popup", "right")))

	assert.Equal(t, 1, ws.PaneCount())
	assert.NotNil(t, ws.ActivePane())
	assert.Equal(t, entity.PaneID("pane-1"), ws.ActivePaneID)
	assert.True(t, wsView.GetPaneView("pane-1").IsActive())
}

func TestWorkspaceCoordinator_SplitPopupIsNotLoadedTwice(t *testing.T) {
	coord, _ := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	var activated []entity.PaneID
	wsView.SetOnActivePaneChanged(func(id entity.PaneID) { activated = append(activated, id) })
	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(port.WebViewID(7)).Maybe()
	popupWV.EXPECT().IsDestroyed().Return(false).Maybe()
	loads := 0
	popupWV.EXPECT().LoadURI(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, string) error { loads++; return nil }).Maybe()
	coord.contentCoord.RegisterPopupWebView("popup", popupWV)

	input := splitPopupInput("popup", "right")
	input.PopupPane.URI = "https://example.com/once"
	require.NoError(t, coord.InsertPopup(context.Background(), input))

	assert.Zero(t, loads, "the popup manager navigates the popup")
	assert.Equal(t, []entity.PaneID{"popup"}, activated)
	assert.False(t, wsView.GetPaneView("pane-1").IsActive())
}
