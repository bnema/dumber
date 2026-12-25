package usecase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/domain/entity"
)

func TestManagePanesUseCase_CloseAboveActivePaneKeepsItActive(t *testing.T) {
	uc := NewManagePanesUseCase(func() string { return "id" }, nil)
	source, first, second := leaf("source"), leaf("first"), leaf("second")
	stackNode := stack(source, first, second)
	stackNode.ActiveStackIndex = 1
	ws := &entity.Workspace{Root: stackNode, ActivePaneID: "first"}

	_, err := uc.Close(context.Background(), ws, source)
	require.NoError(t, err)

	assert.Equal(t, entity.PaneID("first"), ws.ActivePaneID)
	assert.Equal(t, 0, stackNode.ActiveStackIndex)
}

func TestManagePanesUseCase_ClosePopupReturnsToItsOpener(t *testing.T) {
	opener := entity.PaneID("source")
	tests := []struct {
		name        string
		activeIndex int
		want        entity.PaneID
	}{
		{name: "visible popup", activeIndex: 1, want: "source"},
		{name: "hidden popup", activeIndex: 2, want: "background"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uc := NewManagePanesUseCase(func() string { return "id" }, nil)
			source, popup, background := leaf("source"), leaf("popup"), leaf("background")
			popup.Pane.ParentPaneID = &opener
			stackNode := stack(source, popup, background)
			stackNode.ActiveStackIndex = tt.activeIndex
			ws := &entity.Workspace{Root: stackNode, ActivePaneID: stackNode.Children[tt.activeIndex].Pane.ID}

			_, err := uc.Close(context.Background(), ws, popup)
			require.NoError(t, err)

			assert.Equal(t, tt.want, ws.ActivePaneID)
			assert.Equal(t, tt.want, stackNode.Children[stackNode.ActiveStackIndex].Pane.ID)
		})
	}
}
