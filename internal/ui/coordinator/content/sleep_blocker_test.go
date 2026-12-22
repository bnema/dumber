package content

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/domain/entity"
)

type sleepCapableWebView struct {
	*mocks.MockWebView
	*mocks.MockSleepCapable
}

func TestWorkspaceSleepBlocker(t *testing.T) {
	pane := entity.NewPane("pane-1")
	workspace := entity.NewWorkspace("workspace-1", pane)

	tests := []struct {
		name  string
		setup func(*testing.T, *Coordinator)
		want  port.SleepBlocker
	}{
		{name: "no webview", setup: func(*testing.T, *Coordinator) {}, want: port.SleepBlockerNone},
		{
			name: "destroyed webview",
			setup: func(t *testing.T, c *Coordinator) {
				wv := sleepTestWebView(t, 1, 1)
				wv.EXPECT().IsDestroyed().Return(true).Once()
				c.setWebViewLocked(pane.ID, wv)
			},
			want: port.SleepBlockerNone,
		},
		{
			name: "live view without capability",
			setup: func(t *testing.T, c *Coordinator) {
				wv := sleepTestWebView(t, 1, 1)
				wv.EXPECT().IsDestroyed().Return(false).Once()
				c.setWebViewLocked(pane.ID, wv)
			},
			want: port.SleepBlockerUnknown,
		},
		{
			name: "capable view allows sleep",
			setup: func(t *testing.T, c *Coordinator) {
				wv := newSleepCapableWebView(t, port.SleepBlockerNone)
				c.setWebViewLocked(pane.ID, wv)
			},
			want: port.SleepBlockerNone,
		},
		{
			name: "capable view reports blocker",
			setup: func(t *testing.T, c *Coordinator) {
				wv := newSleepCapableWebView(t, port.SleepBlockerAudio)
				c.setWebViewLocked(pane.ID, wv)
			},
			want: port.SleepBlockerAudio,
		},
		{
			name: "pending popup",
			setup: func(t *testing.T, c *Coordinator) {
				c.popups.pendingPopups[1] = &PendingPopup{ParentPaneID: pane.ID}
			},
			want: port.SleepBlockerPopup,
		},
		{
			name: "deferred popup",
			setup: func(t *testing.T, c *Coordinator) {
				c.popups.deferredPopups[1] = &deferredPendingPopup{PendingPopup: &PendingPopup{ParentPaneID: pane.ID}}
			},
			want: port.SleepBlockerPopup,
		},
		{
			name: "OAuth popup",
			setup: func(t *testing.T, c *Coordinator) {
				c.popups.popupOAuth[1] = &popupOAuthState{ParentPaneID: pane.ID}
			},
			want: port.SleepBlockerPopup,
		},
		{
			name: "popup for another pane does not block",
			setup: func(t *testing.T, c *Coordinator) {
				c.popups.popupOAuth[1] = &popupOAuthState{ParentPaneID: "another-pane"}
			},
			want: port.SleepBlockerNone,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			coordinator := newSleepTestCoordinator()
			tt.setup(t, coordinator)
			assert.Equal(t, tt.want, coordinator.WorkspaceSleepBlocker(workspace))
		})
	}
}

func TestWorkspaceSleepBlockerFirstPaneWins(t *testing.T) {
	first := entity.NewPane("pane-1")
	second := entity.NewPane("pane-2")
	workspace := &entity.Workspace{Root: &entity.PaneNode{ID: "split", Children: []*entity.PaneNode{
		{ID: "first", Pane: first},
		{ID: "second", Pane: second},
	}}}
	coordinator := newSleepTestCoordinator()
	coordinator.popups.popupOAuth[1] = &popupOAuthState{ParentPaneID: first.ID}
	wv := newSleepCapableWebView(t, port.SleepBlockerAudio)
	coordinator.setWebViewLocked(second.ID, wv)

	assert.Equal(t, port.SleepBlockerPopup, coordinator.WorkspaceSleepBlocker(workspace))
}

func TestWorkspaceSleepBlockerWebViewPrecedesPopupOnSamePane(t *testing.T) {
	pane := entity.NewPane("pane-1")
	workspace := entity.NewWorkspace("workspace-1", pane)
	coordinator := newSleepTestCoordinator()
	coordinator.popups.popupOAuth[1] = &popupOAuthState{ParentPaneID: pane.ID}
	wv := newSleepCapableWebView(t, port.SleepBlockerAudio)
	coordinator.setWebViewLocked(pane.ID, wv)

	assert.Equal(t, port.SleepBlockerAudio, coordinator.WorkspaceSleepBlocker(workspace))
}

func newSleepCapableWebView(t *testing.T, blocker port.SleepBlocker) *sleepCapableWebView {
	t.Helper()
	wv := &sleepCapableWebView{
		MockWebView:      sleepTestWebView(t, 1, 1),
		MockSleepCapable: mocks.NewMockSleepCapable(t),
	}
	wv.MockWebView.EXPECT().IsDestroyed().Return(false).Maybe()
	wv.MockSleepCapable.EXPECT().SleepBlocker().Return(blocker).Maybe()
	return wv
}
