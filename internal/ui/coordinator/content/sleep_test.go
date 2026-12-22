package content

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	"bnema.dev/dumber/internal/ui/layout"
	layoutmocks "bnema.dev/dumber/internal/ui/layout/mocks"
)

func TestSleepWorkspace_ReleasesLiveWebViewsAndPreservesPanes(t *testing.T) {
	ctx := context.Background()
	first := entity.NewPane("pane-1")
	first.URI = "https://one.example/"
	first.Title = "First title"
	second := entity.NewPane("pane-2")
	second.URI = "https://two.example/"
	second.Title = "Second title"
	withoutWebView := entity.NewPane("pane-3")
	withoutWebView.URI = "https://three.example/"
	withoutWebView.Title = "Third title"
	workspace := &entity.Workspace{
		ID: "workspace-1",
		Root: &entity.PaneNode{ID: "split", Children: []*entity.PaneNode{
			{ID: "node-1", Pane: first},
			{ID: "node-2", Pane: second},
			{ID: "node-3", Pane: withoutWebView},
		}},
	}

	factory := layoutmocks.NewMockWidgetFactory(t)
	firstWidget := layoutmocks.NewMockWidget(t)
	secondWidget := layoutmocks.NewMockWidget(t)
	thirdWidget := layoutmocks.NewMockWidget(t)
	firstFixture := newSleepPaneView(t, ctx, factory, first.ID, firstWidget)
	secondFixture := newSleepPaneView(t, ctx, factory, second.ID, secondWidget)
	thirdFixture := newSleepPaneView(t, ctx, factory, withoutWebView.ID, thirdWidget)
	firstView, firstOverlay := firstFixture.view, firstFixture.overlay
	secondView, secondOverlay := secondFixture.view, secondFixture.overlay
	thirdView := thirdFixture.view
	wsView := &component.WorkspaceView{}
	wsView.SetPaneViewsForTest(map[entity.PaneID]*component.PaneView{
		first.ID: firstView, second.ID: secondView, withoutWebView.ID: thirdView,
	})
	secondOverlay.EXPECT().SetChild(nil).Once()

	firstWV := sleepTestWebView(t, 101, 1)
	firstWV.EXPECT().IsDestroyed().Return(false).Once()
	secondWV := sleepTestWebView(t, 102, 1)
	secondWV.EXPECT().IsDestroyed().Return(false).Once()
	pool := mocks.NewMockWebViewPool(t)
	coordinator := newSleepTestCoordinator()
	coordinator.pool = pool
	coordinator.setWebViewLocked(first.ID, firstWV)
	coordinator.setWebViewLocked(second.ID, secondWV)
	coordinator.paneTitles[first.ID] = first.Title
	coordinator.paneTitles[second.ID] = second.Title
	firstDetach := firstOverlay.EXPECT().SetChild(nil).Once()
	firstRelease := pool.EXPECT().Release(firstWV).Run(func(port.WebView) {
		coordinator.sleepMu.RLock()
		_, alreadyTracked := coordinator.sleepingPanes[first.ID]
		coordinator.sleepMu.RUnlock()
		assert.False(t, alreadyTracked, "sleep entry is installed after ReleaseWebView cleanup")
	}).Once().NotBefore(firstDetach)
	pool.EXPECT().Release(secondWV).Once().NotBefore(firstRelease)

	coordinator.SleepWorkspace(ctx, workspace, wsView)

	assert.Nil(t, coordinator.GetWebView(first.ID))
	assert.Nil(t, coordinator.GetWebView(second.ID))
	assert.Nil(t, coordinator.GetWebView(withoutWebView.ID))
	assert.Nil(t, firstView.WebViewWidget())
	assert.Nil(t, secondView.WebViewWidget())
	assert.Same(t, thirdWidget, thirdView.WebViewWidget(), "pane without a WebView is untouched")
	assert.True(t, coordinator.WorkspaceAsleep(workspace))
	assert.Equal(t, "https://one.example/", first.URI)
	assert.Equal(t, "First title", first.Title)
	assert.Equal(t, "https://two.example/", second.URI)
	assert.Equal(t, "Second title", second.Title)
	assert.Equal(t, "https://three.example/", withoutWebView.URI)
	assert.Equal(t, "Third title", withoutWebView.Title)
	assert.Equal(t, first.Title, coordinator.GetTitle(first.ID))
	assert.Equal(t, second.Title, coordinator.GetTitle(second.ID))
	assert.Same(t, firstView, wsView.GetPaneView(first.ID))
	assert.Same(t, secondView, wsView.GetPaneView(second.ID))
	assert.Same(t, thirdView, wsView.GetPaneView(withoutWebView.ID))
	coordinator.sleepMu.RLock()
	assert.Equal(t, map[entity.PaneID]string{first.ID: first.URI, second.ID: second.URI}, coordinator.sleepingPanes)
	coordinator.sleepMu.RUnlock()
}

type sleepPopupWebView struct {
	*mocks.MockWebView
	*mocks.MockPopupLifecycleCapable
}

func TestSleepWorkspace_ClearsPopupCloseHook(t *testing.T) {
	ctx := context.Background()
	pane := entity.NewPane("popup")
	workspace := entity.NewWorkspace("workspace-1", pane)
	fixture := newSleepPaneView(t, ctx, layoutmocks.NewMockWidgetFactory(t), pane.ID, layoutmocks.NewMockWidget(t))
	fixture.overlay.EXPECT().SetChild(nil).Once()
	wsView := &component.WorkspaceView{}
	wsView.SetPaneViewsForTest(map[entity.PaneID]*component.PaneView{pane.ID: fixture.view})

	base := sleepTestWebView(t, 101, 1)
	base.EXPECT().IsDestroyed().Return(false).Once()
	wv := &sleepPopupWebView{MockWebView: base, MockPopupLifecycleCapable: mocks.NewMockPopupLifecycleCapable(t)}
	cleared := wv.MockPopupLifecycleCapable.EXPECT().SetOnClose(mock.MatchedBy(func(fn func()) bool { return fn == nil })).Once()
	pool := mocks.NewMockWebViewPool(t)
	pool.EXPECT().Release(wv).Once().NotBefore(cleared)
	coordinator := newSleepTestCoordinator()
	coordinator.pool = pool
	coordinator.setWebViewLocked(pane.ID, wv)

	coordinator.SleepWorkspace(ctx, workspace, wsView)

	assert.True(t, coordinator.WorkspaceAsleep(workspace))
}

func TestSleepWorkspace_CountWakeAsVisitKeepsAPaneThatDidNotWake(t *testing.T) {
	coordinator := newSleepTestCoordinator()
	coordinator.sleepingPanes["pane-1"] = "https://example.com/"
	coordinator.CountWakeAsVisit("pane-1")
	assert.True(t, coordinator.WorkspaceAsleep(entity.NewWorkspace("workspace-1", entity.NewPane("pane-1"))))
}

func TestSleepWorkspace_CountWakeAsVisitRecordsTheSamePage(t *testing.T) {
	const uri = "https://example.com/"
	coordinator := newSleepTestCoordinator()
	coordinator.setWebViewLocked("pane-1", sleepTestWebView(t, 101, 1))
	coordinator.sleepingPanes["pane-1"] = uri
	var recorded []string
	coordinator.SetOnHistoryRecord(func(_ context.Context, _ entity.PaneID, uri string) { recorded = append(recorded, uri) })

	coordinator.CountWakeAsVisit("pane-1")
	coordinator.recordHistory(context.Background(), "pane-1", uri)

	assert.Equal(t, []string{uri}, recorded)
}

func TestSleepWorkspace_EnsureWebViewMakesPaneAwake(t *testing.T) {
	pane := entity.NewPane("pane-1")
	workspace := entity.NewWorkspace("workspace-1", pane)
	coordinator := newSleepTestCoordinator()
	coordinator.sleepingPanes[pane.ID] = pane.URI
	require.True(t, coordinator.WorkspaceAsleep(workspace))

	wv := sleepTestWebView(t, 101, 1)
	wv.EXPECT().SetCallbacks(mock.Anything).Once()
	wv.EXPECT().IsDestroyed().Return(false).Maybe()
	pool := mocks.NewMockWebViewPool(t)
	pool.EXPECT().Acquire(mock.Anything).Return(wv, nil)
	coordinator.pool = pool
	_, err := coordinator.EnsureWebView(context.Background(), pane.ID)
	require.NoError(t, err)

	assert.False(t, coordinator.WorkspaceAsleep(workspace))
	coordinator.sleepMu.RLock()
	_, retainedForWakeCommit := coordinator.sleepingPanes[pane.ID]
	coordinator.sleepMu.RUnlock()
	assert.True(t, retainedForWakeCommit, "history suppression survives until the first real commit")
}

func TestSleepWorkspaceLoadCommitAfterWake(t *testing.T) {
	const sleptURI = "https://example.com/original"
	tests := []struct {
		name       string
		commits    []string
		wantRecord []string
		wantReplay []string
	}{
		{name: "same URI first commit suppressed and second recorded", commits: []string{sleptURI, sleptURI}, wantRecord: []string{sleptURI}, wantReplay: []string{sleptURI}},
		{name: "different URI recorded", commits: []string{"https://example.com/redirected"}, wantRecord: []string{"https://example.com/redirected"}},
		{name: "intermediate about blank does not consume entry", commits: []string{aboutBlankURI, sleptURI, sleptURI}, wantRecord: []string{sleptURI}, wantReplay: []string{sleptURI}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			pane := entity.NewPane("pane-1")
			pane.URI = sleptURI
			workspace := entity.NewWorkspace("workspace-1", pane)
			wv := sleepTestWebView(t, 101, 1)
			coordinator := newSleepTestCoordinator()
			coordinator.setWebViewLocked(pane.ID, wv)
			coordinator.sleepingPanes[pane.ID] = sleptURI
			coordinator.getActiveWS = func() (*entity.Workspace, *component.WorkspaceView) { return workspace, nil }
			coordinator.setWebViewVisible = func(port.WebView) {}
			var recorded []string
			coordinator.SetOnHistoryRecord(func(_ context.Context, _ entity.PaneID, uri string) {
				recorded = append(recorded, uri)
			})
			var replayed []string
			coordinator.SetOnPageReplayed(func(_ entity.PaneID, uri string) { replayed = append(replayed, uri) })
			identity, ok := identityForWebView(wv)
			require.True(t, ok)

			for _, uri := range tt.commits {
				wv.EXPECT().URI().Return(uri).Once()
				if uri == aboutBlankURI {
					coordinator.onLoadCommitted(ctx, pane.ID, wv, identity)
					continue
				}
				wv.EXPECT().ResetBackgroundToDefault().Once()
				wv.EXPECT().IsDestroyed().Return(false).Twice()
				wv.EXPECT().URI().Return(uri).Once()
				wv.EXPECT().Title().Return("").Once()
				coordinator.onLoadCommitted(ctx, pane.ID, wv, identity)
			}

			assert.Equal(t, tt.wantRecord, recorded)
			assert.Equal(t, tt.wantReplay, replayed)
		})
	}
}

func TestSleepWorkspaceSPANavigationAfterWakeUsesHistoryGate(t *testing.T) {
	const sleptURI = "https://example.com/original"
	paneID := entity.PaneID("pane-1")
	wv := sleepTestWebView(t, 101, 1)
	coordinator := newSleepTestCoordinator()
	coordinator.setWebViewLocked(paneID, wv)
	coordinator.sleepingPanes[paneID] = sleptURI
	var recorded []string
	var updated []string
	coordinator.SetOnHistoryRecord(func(_ context.Context, _ entity.PaneID, uri string) {
		recorded = append(recorded, uri)
	})
	coordinator.onPaneURIUpdated = func(_ entity.PaneID, uri string) {
		updated = append(updated, uri)
	}

	coordinator.onSPANavigation(context.Background(), paneID, sleptURI)
	coordinator.onSPANavigation(context.Background(), paneID, sleptURI+"#section")

	assert.Equal(t, []string{sleptURI + "#section"}, recorded)
	assert.Equal(t, []string{sleptURI, sleptURI + "#section"}, updated)
}

func TestSleepWorkspace_ReleaseWithoutWebViewForgetsSleepingPane(t *testing.T) {
	paneID := entity.PaneID("pane-1")
	workspace := entity.NewWorkspace("workspace-1", entity.NewPane(paneID))
	coordinator := newSleepTestCoordinator()
	coordinator.sleepingPanes[paneID] = "https://example.com/"
	require.True(t, coordinator.WorkspaceAsleep(workspace))

	coordinator.ReleaseWebView(context.Background(), paneID)

	assert.False(t, coordinator.WorkspaceAsleep(workspace))
	coordinator.sleepMu.RLock()
	_, retained := coordinator.sleepingPanes[paneID]
	coordinator.sleepMu.RUnlock()
	assert.False(t, retained)
}

func TestSleepWorkspace_AttachToWorkspaceWakesWithLoadingSkeleton(t *testing.T) {
	ctx := context.Background()
	pane := entity.NewPane("pane-1")
	pane.URI = "https://example.com/"
	pane.Title = "Preserved title"
	workspace := entity.NewWorkspace("workspace-1", pane)
	factory := layoutmocks.NewMockWidgetFactory(t)
	fixture := newSleepPaneView(t, ctx, factory, pane.ID, nil)
	paneView, overlay, loading, spinner := fixture.view, fixture.overlay, fixture.loading, fixture.spinner
	wsView := &component.WorkspaceView{}
	wsView.SetPaneViewsForTest(map[entity.PaneID]*component.PaneView{pane.ID: paneView})

	base := sleepTestWebView(t, 201, 3)
	base.EXPECT().SetCallbacks(mock.Anything).Maybe()
	base.EXPECT().URI().Return("").Once()
	base.EXPECT().LoadURI(ctx, pane.URI).Return(nil).Once()
	base.EXPECT().IsDestroyed().Return(false).Maybe()
	wv := &nativeLifecycleWebView{WebView: base, widget: 0x351}
	pool := mocks.NewMockWebViewPool(t)
	pool.EXPECT().Acquire(mock.Anything).Return(wv, nil).Once()
	wrapped := layoutmocks.NewMockWidget(t)
	factory.EXPECT().WrapNativeWidget(uintptr(0x351)).Return(wrapped).Once()
	wrapped.EXPECT().GtkWidget().Return(nil).Once()
	wrapped.EXPECT().GetAllocatedWidth().Return(0).Times(3)
	wrapped.EXPECT().GetAllocatedHeight().Return(0).Times(3)
	wrapped.EXPECT().GetParent().Return(nil).Once()
	wrapped.EXPECT().IsVisible().Return(true).Once()
	overlay.EXPECT().GetAllocatedWidth().Return(0).Twice()
	overlay.EXPECT().GetAllocatedHeight().Return(0).Twice()
	overlay.EXPECT().SetChild(wrapped).Once()
	loading.EXPECT().SetVisible(true).Once()
	spinner.EXPECT().Start().Once()

	coordinator := newSleepTestCoordinator()
	coordinator.widgetFactory = factory
	coordinator.pool = pool
	coordinator.sleepingPanes[pane.ID] = pane.URI
	require.True(t, coordinator.WorkspaceAsleep(workspace))

	coordinator.AttachToWorkspace(ctx, workspace, wsView)

	assert.False(t, coordinator.WorkspaceAsleep(workspace))
	assert.Same(t, wrapped, paneView.WebViewWidget())
	assert.Same(t, wv, coordinator.GetWebView(pane.ID))
	assert.Equal(t, "https://example.com/", pane.URI)
	assert.Equal(t, "Preserved title", pane.Title)
}

func newSleepTestCoordinator() *Coordinator {
	coordinator := newRevealTestCoordinator()
	coordinator.sleepingPanes = make(map[entity.PaneID]string)
	coordinator.popups = newPopupManager()
	return coordinator
}

func sleepTestWebView(t *testing.T, id port.WebViewID, generation uint64) *mocks.MockWebView {
	t.Helper()
	wv := mocks.NewMockWebView(t)
	wv.EXPECT().ID().Return(id).Maybe()
	wv.EXPECT().Generation().Return(generation).Maybe()
	return wv
}

type sleepPaneViewFixture struct {
	view    *component.PaneView
	overlay *layoutmocks.MockOverlayWidget
	loading *layoutmocks.MockBoxWidget
	spinner *layoutmocks.MockSpinnerWidget
}

func newSleepPaneView(
	t *testing.T,
	ctx context.Context,
	factory *layoutmocks.MockWidgetFactory,
	paneID entity.PaneID,
	widget layout.Widget,
) sleepPaneViewFixture {
	t.Helper()
	overlay := layoutmocks.NewMockOverlayWidget(t)
	if widget != nil {
		overlay.EXPECT().SetChild(widget).Once()
	}
	loading := layoutmocks.NewMockBoxWidget(t)
	content := layoutmocks.NewMockBoxWidget(t)
	spinner := layoutmocks.NewMockSpinnerWidget(t)
	logo := layoutmocks.NewMockImageWidget(t)
	version := layoutmocks.NewMockLabelWidget(t)
	border := layoutmocks.NewMockBoxWidget(t)

	factory.EXPECT().NewOverlay().Return(overlay).Once()
	overlay.EXPECT().SetHexpand(true).Once()
	overlay.EXPECT().SetVexpand(true).Once()
	overlay.EXPECT().SetVisible(true).Once()
	overlay.EXPECT().AddCssClass("pane-overlay").Once()
	factory.EXPECT().NewBox(layout.OrientationVertical, 0).Return(loading).Once()
	loading.EXPECT().SetHexpand(true).Once()
	loading.EXPECT().SetVexpand(true).Once()
	loading.EXPECT().SetHalign(mock.Anything).Once()
	loading.EXPECT().SetValign(mock.Anything).Once()
	loading.EXPECT().SetCanFocus(false).Times(2)
	loading.EXPECT().SetCanTarget(false).Times(2)
	loading.EXPECT().AddCssClass("loading-skeleton").Once()
	factory.EXPECT().NewBox(layout.OrientationVertical, 6).Return(content).Once()
	content.EXPECT().SetHalign(mock.Anything).Once()
	content.EXPECT().SetValign(mock.Anything).Once()
	content.EXPECT().SetCanFocus(false).Once()
	content.EXPECT().SetCanTarget(false).Once()
	content.EXPECT().AddCssClass("loading-skeleton-content").Once()
	factory.EXPECT().NewImage().Return(logo).Once()
	logo.EXPECT().SetHalign(mock.Anything).Once()
	logo.EXPECT().SetValign(mock.Anything).Once()
	logo.EXPECT().SetCanFocus(false).Once()
	logo.EXPECT().SetCanTarget(false).Once()
	logo.EXPECT().SetSizeRequest(256, 256).Once()
	logo.EXPECT().SetPixelSize(256).Once()
	logo.EXPECT().AddCssClass("loading-skeleton-logo").Once()
	logo.EXPECT().SetFromPaintable(mock.Anything).Maybe()
	factory.EXPECT().NewSpinner().Return(spinner).Once()
	spinner.EXPECT().SetHalign(mock.Anything).Once()
	spinner.EXPECT().SetValign(mock.Anything).Once()
	spinner.EXPECT().SetCanFocus(false).Once()
	spinner.EXPECT().SetCanTarget(false).Once()
	spinner.EXPECT().SetSizeRequest(32, 32).Once()
	spinner.EXPECT().AddCssClass("loading-skeleton-spinner").Once()
	factory.EXPECT().NewLabel(mock.Anything).Return(version).Once()
	version.EXPECT().SetHalign(mock.Anything).Once()
	version.EXPECT().SetValign(mock.Anything).Once()
	version.EXPECT().SetCanFocus(false).Once()
	version.EXPECT().SetCanTarget(false).Once()
	version.EXPECT().SetMaxWidthChars(mock.Anything).Once()
	version.EXPECT().SetEllipsize(mock.Anything).Once()
	version.EXPECT().AddCssClass("loading-skeleton-version").Once()
	content.EXPECT().Append(logo).Once()
	content.EXPECT().Append(spinner).Once()
	content.EXPECT().Append(version).Once()
	loading.EXPECT().Append(content).Once()
	loading.EXPECT().SetVisible(true).Once()
	spinner.EXPECT().Start().Once()
	overlay.EXPECT().AddOverlay(loading).Once()
	overlay.EXPECT().SetClipOverlay(loading, false).Once()
	overlay.EXPECT().SetMeasureOverlay(loading, false).Once()
	factory.EXPECT().NewBox(layout.OrientationVertical, 0).Return(border).Once()
	border.EXPECT().SetCanFocus(false).Once()
	border.EXPECT().SetCanTarget(false).Once()
	border.EXPECT().AddCssClass("pane-border").Once()
	border.EXPECT().SetHexpand(true).Once()
	border.EXPECT().SetVexpand(true).Once()
	overlay.EXPECT().AddOverlay(border).Once()
	overlay.EXPECT().SetClipOverlay(border, false).Once()
	overlay.EXPECT().SetMeasureOverlay(border, false).Once()
	overlay.EXPECT().GtkWidget().Return(nil).Maybe()

	return sleepPaneViewFixture{
		view:    component.NewPaneView(ctx, factory, paneID, widget),
		overlay: overlay,
		loading: loading,
		spinner: spinner,
	}
}
