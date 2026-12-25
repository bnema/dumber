package coordinator

import (
	"context"
	"testing"

	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	contentcoord "bnema.dev/dumber/internal/ui/coordinator/content"
)

// allocateWorkspace lays the workspace out at the given width, without a window.
func allocateWorkspace(wsView *component.WorkspaceView, width int) {
	widget := wsView.Widget().GtkWidget()
	var minimum, natural, minBaseline, natBaseline int
	widget.Measure(gtk.OrientationHorizontalValue, -1, &minimum, &natural, &minBaseline, &natBaseline)
	widget.Measure(gtk.OrientationVerticalValue, width, &minimum, &natural, &minBaseline, &natBaseline)
	widget.Allocate(width, 800, -1, nil)
}

func splitPopupInput(id entity.PaneID, placement string) contentcoord.InsertPopupInput {
	return contentcoord.InsertPopupInput{
		ParentPaneID:  "pane-1",
		PopupPane:     entity.NewPane(id),
		Behavior:      entity.PopupBehaviorSplit,
		Placement:     placement,
		MinSplitWidth: 1200,
	}
}

func TestWorkspaceCoordinator_InsertPopupSplitDependsOnWidth(t *testing.T) {
	tests := []struct {
		name      string
		width     int
		placement string
		wantStack bool
	}{
		{name: "wide pane splits", width: 1600, placement: "right"},
		{name: "narrow pane stacks", width: 1000, placement: "right", wantStack: true},
		{name: "narrow pane still splits downwards", width: 1000, placement: "bottom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			coord, ws := stackURLTestCoordinator(t, "")
			_, wsView := coord.getActiveWS()
			allocateWorkspace(wsView, tt.width)
			require.Equal(t, tt.width, splitAreaWidth(wsView, "pane-1"))

			popupWV := mocks.NewMockWebView(t)
			popupWV.EXPECT().ID().Return(port.WebViewID(7)).Maybe()
			popupWV.EXPECT().IsDestroyed().Return(false).Maybe()
			coord.contentCoord.RegisterPopupWebView("popup", popupWV)

			require.NoError(t, coord.InsertPopup(context.Background(), splitPopupInput("popup", tt.placement)))

			assert.Equal(t, tt.wantStack, ws.Root.IsStacked)
			assert.Equal(t, 2, ws.PaneCount())
			assert.Equal(t, entity.PaneID("popup"), ws.ActivePaneID)
		})
	}
}

func TestSplitAreaWidth_StackedPaneUsesItsWholeStack(t *testing.T) {
	coord, _ := stackURLTestCoordinator(t, "")
	_, wsView := coord.getActiveWS()
	require.NoError(t, coord.InsertPopup(context.Background(), backgroundPopupInput("hidden")))
	allocateWorkspace(wsView, 1600)

	assert.Equal(t, 1600, splitAreaWidth(wsView, "pane-1"))
	assert.Equal(t, 1600, splitAreaWidth(wsView, "hidden"), "a pane hidden in a stack has no width of its own")
	assert.Zero(t, splitAreaWidth(wsView, "missing"))
}
