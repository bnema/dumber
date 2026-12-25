package content

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/rs/zerolog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/dto"
	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/domain/entity"
	domainerrors "bnema.dev/dumber/internal/domain/errors"
	"bnema.dev/dumber/internal/logging"
)

// ---------------------------------------------------------------------------
// DetectPopupType
// ---------------------------------------------------------------------------

func newPopupCreateCoordinatorForTest(t *testing.T, popupID port.WebViewID) (context.Context, entity.PaneID, *mocks.MockWebView, *mocks.MockWebView, *Coordinator) {
	t.Helper()

	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()

	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(popupID).Maybe()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, func() string { return "popup-pane" })

	return ctx, parentPaneID, parentWV, popupWV, c
}

func TestPopupFloatingWebKitLinkBlankNavigatesSourceAndDestroysCandidateExactlyOnce(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("floating")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()
	parentWV.EXPECT().LoadURI(mock.Anything, "https://example.com/new").Return(nil).Once()
	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().Destroy().Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()
	c := &Coordinator{popups: newPopupManager()}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: false}, func() string { return "detached-pane" })
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostFloating })
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		t.Fatal("floating request must not use workspace insertion")
		return nil
	})
	c.SetOnOpenBrowserWindow(func(context.Context, BrowserWindowInput) (BrowserWindowResult, error) {
		t.Fatal("featureless _blank must not open a browser window")
		return BrowserWindowResult{}, nil
	})

	got := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		Engine:            dto.BrowserEngineWebKit,
		TargetURI:         "https://example.com/new",
		FrameName:         "_blank",
		TargetDisposition: dto.WindowDispositionNewTab,
		PopupFeatures:     dto.PopupFeatures{State: dto.PopupFeaturesNone},
	})

	assert.Nil(t, got, "featureless link popup must be discarded after source navigation")
	decision, ok := popupWV.BrowsingContextHostDecision()
	require.True(t, ok)
	assert.Equal(t, dto.HostDecisionNavigateSource, decision.Kind)
}

func TestPopupFloatingMiddleClickNavigatesSourceWhenWorkspacePopupsDisabled(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("floating")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()
	parentWV.EXPECT().LoadURI(mock.Anything, "https://example.com/middle").Return(nil).Once()
	factory := mocks.NewMockWebViewFactory(t)
	c := &Coordinator{webViews: map[entity.PaneID]port.WebView{parentPaneID: parentWV}, popups: newPopupManager()}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: false}, func() string { return "detached-pane" })
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostFloating })
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		t.Fatal("floating middle-click must not use workspace insertion")
		return nil
	})
	c.SetOnOpenBrowserWindow(func(context.Context, BrowserWindowInput) (BrowserWindowResult, error) {
		t.Fatal("floating middle-click must not open a browser window")
		return BrowserWindowResult{}, nil
	})

	assert.True(t, c.handleLinkMiddleClick(ctx, parentPaneID, "https://example.com/middle"))
}

func TestPopupWorkspaceBlankRemainsBlockedWhenWorkspacePopupsDisabled(t *testing.T) {
	parentWV := mocks.NewMockWebView(t)
	factory := mocks.NewMockWebViewFactory(t)
	c := &Coordinator{popups: newPopupManager()}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: false}, nil)
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostWorkspace })

	got := c.handlePopupCreate(context.Background(), "workspace", parentWV, port.PopupRequest{TargetURI: "https://example.com/new"})

	assert.Nil(t, got)
}

func TestPopupWorkspaceMiddleClickRemainsBlockedWhenWorkspacePopupsDisabled(t *testing.T) {
	c := &Coordinator{popups: newPopupManager()}
	c.SetPopupConfig(mocks.NewMockWebViewFactory(t), &entity.BrowsingContextConfig{OpenInNewPane: false}, nil)
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostWorkspace })

	assert.False(t, c.handleLinkMiddleClick(context.Background(), "workspace", "https://example.com/middle"))
}

func TestPopupFloatingNamedContextReusesDetachedWindow(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("floating")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Twice()
	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(port.WebViewID(201)).Maybe()
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Once()
	popupWV.EXPECT().IsDestroyed().Return(false).Twice()
	popupWV.EXPECT().LoadURI(mock.Anything, "https://example.com/second").Return(nil).Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()
	c := &Coordinator{webViews: make(map[entity.PaneID]port.WebView), popups: newPopupManager()}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: false}, func() string { return "detached-pane" })
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostFloating })
	windowByPane := map[entity.PaneID]string{parentPaneID: "owner-window"}
	c.SetPopupWindowIDResolver(func(paneID entity.PaneID) (string, bool) {
		windowID, ok := windowByPane[paneID]
		return windowID, ok
	})
	hostCalls := 0
	c.SetOnOpenBrowserWindow(func(_ context.Context, input BrowserWindowInput) (BrowserWindowResult, error) {
		hostCalls++
		windowByPane[input.PopupPane.ID] = "detached-window"
		c.RegisterPopupWebView(input.PopupPane.ID, input.PopupWebView)
		return BrowserWindowResult{WindowID: "detached-window"}, nil
	})

	first := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		Engine: dto.BrowserEngineCEF, TargetURI: "https://example.com/first", FrameName: "shared",
		TargetDisposition: dto.WindowDispositionNewPopup, PopupFeatures: dto.PopupFeatures{State: dto.PopupFeaturesNone},
	})
	second := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		Engine: dto.BrowserEngineCEF, TargetURI: "https://example.com/second", FrameName: "shared",
		TargetDisposition: dto.WindowDispositionNewPopup, PopupFeatures: dto.PopupFeatures{State: dto.PopupFeaturesNone},
	})

	assert.Same(t, popupWV, first)
	assert.Nil(t, second, "CEF must block native creation after navigating the detached named context")
	assert.Equal(t, 1, hostCalls)
}

func TestPopupFloatingNoopenerDoesNotReuseDetachedNamedContext(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("floating")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Twice()
	firstWV := mocks.NewMockWebView(t)
	firstWV.EXPECT().ID().Return(port.WebViewID(201)).Maybe()
	firstWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	firstWV.EXPECT().SetCallbacks(mock.Anything).Once()
	secondWV := mocks.NewMockWebView(t)
	secondWV.EXPECT().ID().Return(port.WebViewID(202)).Maybe()
	secondWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	secondWV.EXPECT().SetCallbacks(mock.Anything).Once()
	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(firstWV, nil).Once()
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(secondWV, nil).Once()
	c := &Coordinator{popups: newPopupManager()}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: false}, func() string { return "detached-pane" })
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostFloating })
	hostCalls := 0
	c.SetOnOpenBrowserWindow(func(_ context.Context, _ BrowserWindowInput) (BrowserWindowResult, error) {
		hostCalls++
		return BrowserWindowResult{WindowID: "detached-window"}, nil
	})
	req := port.PopupRequest{
		Engine: dto.BrowserEngineCEF, FrameName: "shared", NoJavaScriptAccess: true,
		TargetDisposition: dto.WindowDispositionNewPopup, PopupFeatures: dto.PopupFeatures{State: dto.PopupFeaturesNone},
	}
	req.TargetURI = "https://example.com/first"
	first := c.handlePopupCreate(ctx, parentPaneID, parentWV, req)
	req.TargetURI = "https://example.com/second"
	second := c.handlePopupCreate(ctx, parentPaneID, parentWV, req)

	assert.Same(t, firstWV, first)
	assert.Same(t, secondWV, second)
	assert.Equal(t, 2, hostCalls)
}

func TestPopupFloatingBrowserHostFailureDestroysWebViewExactlyOnce(t *testing.T) {
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()
	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(port.WebViewID(201)).Maybe()
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Once()
	popupWV.EXPECT().Destroy().Once()
	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()
	c := &Coordinator{popups: newPopupManager()}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: false}, func() string { return "detached-pane" })
	c.SetPopupSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostFloating })
	c.SetOnOpenBrowserWindow(func(context.Context, BrowserWindowInput) (BrowserWindowResult, error) {
		return BrowserWindowResult{}, errors.New("host failed")
	})

	got := c.handlePopupCreate(context.Background(), "floating", parentWV, port.PopupRequest{
		Engine: dto.BrowserEngineCEF, TargetURI: "https://example.com/new", FrameName: "shared",
		TargetDisposition: dto.WindowDispositionNewPopup, PopupFeatures: dto.PopupFeatures{State: dto.PopupFeaturesNone},
	})

	assert.Nil(t, got)
}

func TestHandlePopupCreate_PrimesPopupNavigationCapability(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()

	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().ID().Return(port.WebViewID(149)).Maybe()
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:          "https://example.com/popup",
		FrameName:          "auth-popup",
		IsUserGesture:      true,
		NoJavaScriptAccess: true,
	})

	require.Same(t, popupWV, created)
	require.Equal(t, []string{"https://example.com/popup"}, popupWV.primed)
}

func TestHandlePopupCreate_RegistersPopupWebViewBeforeWorkspaceInsertion(t *testing.T) {
	ctx, parentPaneID, parentWV, popupWV, c := newPopupCreateCoordinatorForTest(t, port.WebViewID(150))
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Once()
	popupWV.EXPECT().IsLoading().Return(false).Once()
	popupWV.EXPECT().URI().Return("").Once()
	popupWV.EXPECT().LoadURI(mock.Anything, "https://example.com/popup").Return(nil).Once()

	c.UpdatePopupConfig(entity.BrowsingContextConfig{
		OpenInNewPane: true, Behavior: entity.PopupBehaviorSplit, MinSplitWidth: 900,
	})
	c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
		require.Equal(t, 900, input.MinSplitWidth)
		require.Equal(t, entity.PaneID("popup-pane"), input.PopupPane.ID)
		require.Same(t, popupWV, c.getWebViewLocked(input.PopupPane.ID))
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:          "https://example.com/popup",
		FrameName:          "auth-popup",
		IsUserGesture:      true,
		NoJavaScriptAccess: true,
	})

	require.Same(t, popupWV, created)
}

func TestHandlePopupCreate_CleansUpPreRegisteredPopupWebViewWhenInsertionFails(t *testing.T) {
	ctx, parentPaneID, parentWV, popupWV, c := newPopupCreateCoordinatorForTest(t, port.WebViewID(151))
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Once()
	popupWV.EXPECT().Destroy().Once()

	c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
		require.Same(t, popupWV, c.getWebViewLocked(input.PopupPane.ID))
		return assert.AnError
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:          "https://example.com/popup",
		FrameName:          "auth-popup",
		IsUserGesture:      true,
		NoJavaScriptAccess: true,
	})

	require.Nil(t, created)
	require.Nil(t, c.getWebViewLocked(entity.PaneID("popup-pane")))
}

func TestHandlePopupCreate_UsesRelatedWebViewWhenPopupDisablesJavaScriptAccess(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()

	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(port.WebViewID(150)).Maybe()
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Once()
	popupWV.EXPECT().IsLoading().Return(false).Once()
	popupWV.EXPECT().URI().Return("").Once()
	popupWV.EXPECT().LoadURI(mock.Anything, "https://example.com/noopener").Return(nil).Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
		assert.Equal(t, "https://example.com/noopener", input.TargetURI)
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:          "https://example.com/noopener",
		FrameName:          "auth-popup",
		IsUserGesture:      true,
		NoJavaScriptAccess: true,
	})

	require.Same(t, popupWV, created)
}

func TestHandlePopupCreate_DeniesWhenRelatedCreateIsUnsupported(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(nil, domainerrors.ErrRelatedWebViewUnsupported).Once()

	insertCalls := 0
	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
		insertCalls++
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:     "https://example.com/edit",
		FrameName:     "_blank",
		IsUserGesture: true,
	})

	require.Nil(t, created)
	assert.Equal(t, 0, insertCalls)
}

func TestHandlePopupCreate_DeniesWhenRelatedCreateFailsUnexpectedly(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(nil, errors.New("boom")).Once()

	insertCalls := 0
	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
		insertCalls++
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:     "https://example.com/edit",
		FrameName:     "_blank",
		IsUserGesture: true,
	})

	require.Nil(t, created)
	assert.Equal(t, 0, insertCalls)
}

func TestLinkOpenCallbacksPlacement(t *testing.T) {
	tests := []struct {
		configured string
		want       entity.PopupBehavior
	}{
		{"split", entity.PopupBehaviorSplit},
		{"stacked", entity.PopupBehaviorStacked},
		{"tabbed", entity.PopupBehaviorTabbed},
	}
	for _, tt := range tests {
		for _, middleClick := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/middle=%t", tt.configured, middleClick), func(t *testing.T) {
				ctx := context.Background()
				parentPaneID := entity.PaneID("parent-pane")
				parentWV := mocks.NewMockWebView(t)
				parentWV.EXPECT().ID().Return(port.WebViewID(101))
				parentWV.EXPECT().Generation().Return(uint64(1)).Maybe()
				var callbacks *port.WebViewCallbacks
				parentWV.EXPECT().SetCallbacks(mock.Anything).
					Run(func(cb *port.WebViewCallbacks) { callbacks = cb }).Once()

				newWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
				newWV.EXPECT().ID().Return(port.WebViewID(301)).Maybe()
				newWV.EXPECT().Generation().Return(uint64(1)).Maybe()
				newWV.EXPECT().SetCallbacks(mock.Anything).Maybe()
				newWV.EXPECT().LoadURI(mock.Anything, "https://example.com/link").Return(nil).Once()

				factory := mocks.NewMockWebViewFactory(t)
				factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(newWV, nil).Once()

				c := &Coordinator{
					webViews: map[entity.PaneID]port.WebView{parentPaneID: parentWV},
					popups:   newPopupManager(),
				}
				c.SetPopupConfig(factory, &entity.BrowsingContextConfig{
					OpenInNewPane:       true,
					BlankTargetBehavior: tt.configured,
					MinSplitWidth:       900,
				}, nil)
				var inputs []InsertPopupInput
				c.SetOnInsertPopup(func(_ context.Context, input InsertPopupInput) error {
					inputs = append(inputs, input)
					return nil
				})

				c.setupWebViewCallbacks(ctx, parentPaneID, parentWV)
				require.NotNil(t, callbacks)
				open, want := callbacks.OnLinkOpenNewPane, tt.want
				if middleClick {
					open, want = callbacks.OnLinkMiddleClick, entity.PopupBehaviorStacked
				}
				require.True(t, open("https://example.com/link"))

				require.Len(t, inputs, 1)
				assert.Equal(t, parentPaneID, inputs[0].ParentPaneID)
				require.NotNil(t, inputs[0].PopupPane.ParentPaneID, "closing the link must lead back to its source")
				assert.Equal(t, parentPaneID, *inputs[0].PopupPane.ParentPaneID)
				assert.Same(t, newWV, inputs[0].WebView)
				assert.Equal(t, want, inputs[0].Behavior)
				assert.Equal(t, middleClick, inputs[0].Background)
				assert.Equal(t, 900, inputs[0].MinSplitWidth)
				decision, ok := newWV.BrowsingContextHostDecision()
				require.True(t, ok)
				assert.Equal(t, dto.HostDecisionCreatePane, decision.Kind)
			})
		}
	}
}

func TestHandlePopupCreate_OpensNativePopupForAuthIntent(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()
	parentWV.EXPECT().URI().Return("https://x.com/i/flow/login").Once()

	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().ID().Return(port.WebViewID(401)).Maybe()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	insertCalls := 0
	nativeCalls := 0
	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: true, OAuthAutoClose: true}, nil)
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		insertCalls++
		return nil
	})
	c.SetOnOpenNativePopup(func(_ context.Context, input NativePopupInput) error {
		nativeCalls++
		assert.Equal(t, parentPaneID, input.ParentPaneID)
		assert.Equal(t, popupWV, input.PopupWebView)
		assert.Equal(t, "https://accounts.google.com/o/oauth2/v2/auth", input.TargetURI)
		assert.True(t, input.ObserveOAuthAutoClose)
		assert.False(t, input.AlreadyReadyToShow, "immediate popups wait for their own ready-to-show")
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:     "https://accounts.google.com/o/oauth2/v2/auth",
		FrameName:     "oauth-popup",
		IsUserGesture: true,
	})

	require.Equal(t, popupWV, created)
	assert.Equal(t, 0, insertCalls)
	assert.Equal(t, 1, nativeCalls)
	assert.Equal(t, []string{"https://accounts.google.com/o/oauth2/v2/auth"}, popupWV.primed)
}

func TestHandlePopupCreate_NativePopupDoesNotForceOAuthObservationWhenDisabled(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Once()

	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().ID().Return(port.WebViewID(402)).Maybe()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	insertCalls := 0
	nativeCalls := 0
	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, &entity.BrowsingContextConfig{OpenInNewPane: true, OAuthAutoClose: false}, nil)
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		insertCalls++
		return nil
	})
	c.SetOnOpenNativePopup(func(_ context.Context, input NativePopupInput) error {
		nativeCalls++
		assert.False(t, input.ObserveOAuthAutoClose)
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:     "https://accounts.google.com/o/oauth2/v2/auth",
		FrameName:     "oauth-popup",
		IsUserGesture: true,
	})

	require.Equal(t, popupWV, created)
	assert.Equal(t, 1, nativeCalls)
	assert.Equal(t, 0, insertCalls)
}

func TestPopupNativeAbortFallsBackOnceForNoOpenerVisualPopup(t *testing.T) {
	ctx := context.Background()
	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().ID().Return(port.WebViewID(701)).Once()
	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	pm := newPopupManager()
	pm.setConfig(factory, nil, nil)
	browserCalls := 0
	pm.setOnOpenBrowserWindow(func(_ context.Context, input BrowserWindowInput) (BrowserWindowResult, error) {
		browserCalls++
		assert.Same(t, popupWV, input.PopupWebView)
		assert.True(t, input.Ready)
		return BrowserWindowResult{WindowID: "fallback-window"}, nil
	})
	pm.setOnOpenNativePopup(func(ctx context.Context, input NativePopupInput) error {
		assert.True(t, input.AllowBrowserWindowFallback)
		assert.True(t, input.OnNativeHostAbort(ctx, input.PopupWebView))
		assert.True(t, input.OnNativeHostAbort(ctx, input.PopupWebView))
		return nil
	})

	got := pm.openNativePopup(ctx, popupCoordinatorHooks{}, "floating", 101, "", port.PopupRequest{
		TargetURI: "https://example.com/visual", NoJavaScriptAccess: true,
	}, dto.HostDecision{Kind: dto.HostDecisionCreateNativePopup})
	require.Same(t, popupWV, got)
	assert.Equal(t, 1, browserCalls)
}

func TestPopupNativeAbortFallsBackForOpenerCapableVisualPopup(t *testing.T) {
	ctx := context.Background()
	popupWV := &popupOpenerWebViewStub{popupNavigationWebViewStub: &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}}
	popupWV.EXPECT().ID().Return(port.WebViewID(703)).Once()
	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	pm := newPopupManager()
	pm.setConfig(factory, nil, nil)
	browserCalls := 0
	pm.setOnOpenBrowserWindow(func(_ context.Context, input BrowserWindowInput) (BrowserWindowResult, error) {
		browserCalls++
		assert.Same(t, popupWV, input.PopupWebView)
		return BrowserWindowResult{WindowID: "fallback-window"}, nil
	})
	pm.setOnOpenNativePopup(func(ctx context.Context, input NativePopupInput) error {
		assert.True(t, input.AllowBrowserWindowFallback)
		assert.True(t, input.OnNativeHostAbort(ctx, input.PopupWebView))
		return nil
	})

	got := pm.openNativePopup(ctx, popupCoordinatorHooks{}, "floating", 101, "", port.PopupRequest{
		TargetURI: "https://example.com/visual", NoJavaScriptAccess: false,
	}, dto.HostDecision{Kind: dto.HostDecisionCreateNativePopup})

	require.Same(t, popupWV, got)
	assert.Equal(t, 1, browserCalls)
}

func TestPopupNativeAbortDoesNotFallbackForAuthOrRequiredOpener(t *testing.T) {
	for _, tc := range []struct {
		name     string
		target   string
		decision dto.HostDecision
	}{
		{name: "auth", target: "https://accounts.google.com/o/oauth2/auth", decision: dto.HostDecision{Kind: dto.HostDecisionCreateNativePopup}},
		{name: "required opener", target: "https://example.com/opener", decision: dto.HostDecision{Kind: dto.HostDecisionCreateNativePopup, RequiresNativeOpener: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
			popupWV.EXPECT().Destroy().Once()
			factory := mocks.NewMockWebViewFactory(t)
			factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()
			pm := newPopupManager()
			pm.setConfig(factory, nil, nil)
			pm.setOnOpenBrowserWindow(func(context.Context, BrowserWindowInput) (BrowserWindowResult, error) {
				t.Fatal("auth/opener-required popup must not degrade to browser fallback")
				return BrowserWindowResult{}, nil
			})
			pm.setOnOpenNativePopup(func(ctx context.Context, input NativePopupInput) error {
				assert.False(t, input.AllowBrowserWindowFallback)
				if !input.OnNativeHostAbort(ctx, input.PopupWebView) {
					input.PopupWebView.Destroy()
				}
				return nil
			})

			got := pm.openNativePopup(context.Background(), popupCoordinatorHooks{}, "floating", 101, "", port.PopupRequest{
				TargetURI: tc.target, NoJavaScriptAccess: true,
			}, tc.decision)
			require.Same(t, popupWV, got)
		})
	}
}

func TestPopupNativeFallbackFailureLeavesDestructionToNativeHost(t *testing.T) {
	var output bytes.Buffer
	logger := zerolog.New(&output)
	ctx := logging.WithContext(context.Background(), logger)
	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().ID().Return(port.WebViewID(702)).Once()
	popupWV.EXPECT().Destroy().Once()
	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()
	pm := newPopupManager()
	pm.setConfig(factory, nil, nil)
	pm.setSourceHostResolver(func(entity.PaneID) dto.SourceHostKind { return dto.SourceHostFloating })
	pm.setOnOpenBrowserWindow(func(context.Context, BrowserWindowInput) (BrowserWindowResult, error) {
		return BrowserWindowResult{}, errors.New("fallback failed")
	})
	pm.setOnOpenNativePopup(func(ctx context.Context, input NativePopupInput) error {
		if !input.OnNativeHostAbort(ctx, input.PopupWebView) {
			input.PopupWebView.Destroy()
		}
		return nil
	})

	got := pm.openNativePopup(ctx, popupCoordinatorHooks{}, "floating", 101, "", port.PopupRequest{
		Engine: dto.BrowserEngineCEF, TargetURI: "https://example.com/visual", NoJavaScriptAccess: true,
		TargetDisposition: dto.WindowDispositionNewPopup,
	}, dto.HostDecision{Kind: dto.HostDecisionCreateNativePopup})
	require.Same(t, popupWV, got)
	record := decodeBrowsingContextLog(t, output.Bytes())
	assert.Equal(t, "cef", record["engine"])
	assert.Equal(t, "floating", record["source_host"])
	assert.Equal(t, "create-native-popup", record["decision"])
	assert.Equal(t, "new-popup", record["target_disposition"])
	assert.Equal(t, "fallback-failed", record["reason_code"])
}

func TestPopupNativeSetupFailureDestroysCoordinatorOwnedWebViewOnce(t *testing.T) {
	popupWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	popupWV.EXPECT().Destroy().Once()
	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()
	pm := newPopupManager()
	pm.setConfig(factory, nil, nil)
	pm.setOnOpenNativePopup(func(context.Context, NativePopupInput) error { return errors.New("setup failed") })

	got := pm.openNativePopup(context.Background(), popupCoordinatorHooks{}, "floating", 101, "", port.PopupRequest{
		TargetURI: "https://example.com/visual", NoJavaScriptAccess: true,
	}, dto.HostDecision{Kind: dto.HostDecisionCreateNativePopup})
	assert.Nil(t, got)
}

func TestHandlePopupCreate_DoesNotReuseNamedPopupWhenNoJavaScriptAccess(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Twice()

	firstWV := mocks.NewMockWebView(t)
	firstWV.EXPECT().ID().Return(port.WebViewID(501)).Maybe()
	firstWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	firstWV.EXPECT().SetCallbacks(mock.Anything).Maybe()
	firstWV.EXPECT().IsLoading().Return(false).Maybe()
	firstWV.EXPECT().URI().Return("").Maybe()
	firstWV.EXPECT().LoadURI(mock.Anything, "https://example.com/first").Return(nil).Maybe()

	secondWV := mocks.NewMockWebView(t)
	secondWV.EXPECT().ID().Return(port.WebViewID(502)).Maybe()
	secondWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	secondWV.EXPECT().SetCallbacks(mock.Anything).Maybe()
	secondWV.EXPECT().IsLoading().Return(false).Maybe()
	secondWV.EXPECT().URI().Return("").Maybe()
	secondWV.EXPECT().LoadURI(mock.Anything, "https://example.com/second").Return(nil).Maybe()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(firstWV, nil).Once()
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(secondWV, nil).Once()

	insertCalls := 0
	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetPopupWindowIDResolver(func(entity.PaneID) (string, bool) { return "window-1", true })
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		insertCalls++
		return nil
	})

	first := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:          "https://example.com/first",
		FrameName:          "shared-pane",
		IsUserGesture:      true,
		NoJavaScriptAccess: true,
	})
	second := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:          "https://example.com/second",
		FrameName:          "shared-pane",
		IsUserGesture:      true,
		NoJavaScriptAccess: true,
	})

	require.Same(t, firstWV, first)
	require.Same(t, secondWV, second)
	assert.Equal(t, 2, insertCalls)
}

func TestHandlePopupCreate_ReusesNamedPopup(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Twice()

	popupWV := mocks.NewMockWebView(t)
	popupWV.EXPECT().ID().Return(port.WebViewID(202)).Maybe()
	popupWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	popupWV.EXPECT().SetCallbacks(mock.Anything).Maybe()
	popupWV.EXPECT().IsLoading().Return(false).Maybe()
	currentURI := ""
	popupWV.EXPECT().URI().RunAndReturn(func() string { return currentURI }).Maybe()
	popupWV.EXPECT().IsDestroyed().Return(false).Maybe()
	popupWV.EXPECT().LoadURI(mock.Anything, "https://example.com/first").RunAndReturn(func(context.Context, string) error {
		currentURI = "https://example.com/first"
		return nil
	}).Once()
	popupWV.EXPECT().LoadURI(mock.Anything, "https://example.com/second").RunAndReturn(func(context.Context, string) error {
		currentURI = "https://example.com/second"
		return nil
	}).Once()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(popupWV, nil).Once()

	insertCalls := 0
	c := &Coordinator{
		webViews: make(map[entity.PaneID]port.WebView),
		popups:   newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetPopupWindowIDResolver(func(entity.PaneID) (string, bool) { return "window-1", true })
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		insertCalls++
		return nil
	})

	first := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		Engine:        dto.BrowserEngineWebKit,
		TargetURI:     "https://example.com/first",
		FrameName:     "shared-pane",
		IsUserGesture: true,
	})
	require.Same(t, popupWV, first)

	second := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		Engine:        dto.BrowserEngineWebKit,
		TargetURI:     "https://example.com/second",
		FrameName:     "shared-pane",
		IsUserGesture: true,
	})
	require.Nil(t, second, "WebKit must block native creation after navigating the named context")

	assert.Equal(t, 1, insertCalls)
	assert.Equal(t, "https://example.com/second", currentURI)
}

func TestHandlePopupCreate_FallsBackToNewPaneWhenNamedReuseBecomesUnavailable(t *testing.T) {
	ctx := context.Background()
	parentPaneID := entity.PaneID("parent-pane")
	stalePaneID := entity.PaneID("stale-pane")
	parentWV := mocks.NewMockWebView(t)
	parentWV.EXPECT().ID().Return(port.WebViewID(101)).Twice()

	staleWV := mocks.NewMockWebView(t)
	staleWV.EXPECT().IsDestroyed().Return(false).Once()
	staleWV.EXPECT().ID().Return(port.WebViewID(202)).Once()
	staleWV.EXPECT().IsDestroyed().Return(true).Once()

	newWV := &popupNavigationWebViewStub{MockWebView: mocks.NewMockWebView(t)}
	newWV.EXPECT().ID().Return(port.WebViewID(303)).Maybe()
	newWV.EXPECT().Generation().Return(uint64(1)).Maybe()
	newWV.EXPECT().SetCallbacks(mock.Anything).Maybe()

	factory := mocks.NewMockWebViewFactory(t)
	factory.EXPECT().CreateRelated(mock.Anything, port.WebViewID(101)).Return(newWV, nil).Once()

	insertCalls := 0
	c := &Coordinator{
		webViews: map[entity.PaneID]port.WebView{
			stalePaneID: staleWV,
		},
		popups: newPopupManager(),
	}
	c.SetPopupConfig(factory, nil, nil)
	c.SetPopupWindowIDResolver(func(entity.PaneID) (string, bool) { return "window-1", true })
	c.popups.namedContexts.Register("window-1", "window-1", "shared-pane", stalePaneID, port.WebViewID(202))
	c.SetOnInsertPopup(func(context.Context, InsertPopupInput) error {
		insertCalls++
		return nil
	})

	created := c.handlePopupCreate(ctx, parentPaneID, parentWV, port.PopupRequest{
		TargetURI:     "https://example.com/replacement",
		FrameName:     "shared-pane",
		IsUserGesture: true,
	})

	require.Same(t, newWV, created)
	assert.Equal(t, 1, insertCalls)
	decision, hasDecision := newWV.BrowsingContextHostDecision()
	require.True(t, hasDecision)
	assert.Equal(t, dto.HostDecisionCreatePane, decision.Kind)
	assert.Empty(t, decision.ReuseContextName)
	assert.Equal(t, "shared-pane", decision.BrowsingContextName)
}

// ---------------------------------------------------------------------------
// trackOAuthPopup / capturePopupOAuthState
// ---------------------------------------------------------------------------
