package usecase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/domain/entity"
)

func backgroundStack(activeIndex int, ids ...string) *entity.PaneNode {
	stack := &entity.PaneNode{ID: "stack", IsStacked: true, ActiveStackIndex: activeIndex}
	for _, id := range ids {
		stack.Children = append(stack.Children, &entity.PaneNode{ID: id, Pane: entity.NewPane(entity.PaneID(id)), Parent: stack})
	}
	return stack
}

func stackPaneIDs(stack *entity.PaneNode) []entity.PaneID {
	ids := make([]entity.PaneID, 0, len(stack.Children))
	for _, child := range stack.Children {
		ids = append(ids, child.Pane.ID)
	}
	return ids
}

func TestAddToStackInBackgroundConvertsLeafAndKeepsSourceActive(t *testing.T) {
	source := entity.NewPane("source")
	root := &entity.PaneNode{ID: "root", Pane: source}
	ws := &entity.Workspace{Root: root, ActivePaneID: "source"}

	out, err := (&ManagePanesUseCase{}).AddToStackInBackground(
		context.Background(), ws, root, entity.NewPane("new"), "Source title")
	require.NoError(t, err)

	assert.Same(t, root, out.StackNode)
	assert.True(t, root.IsStacked)
	assert.Equal(t, []entity.PaneID{"source", "new"}, stackPaneIDs(root))
	assert.Equal(t, 0, root.ActiveStackIndex)
	assert.Equal(t, 1, out.StackIndex)
	assert.Equal(t, entity.PaneID("source"), ws.ActivePaneID)
	assert.Equal(t, "Source title", source.Title)

	out.Revert()
	assert.False(t, root.IsStacked)
	assert.Same(t, source, root.Pane)
	assert.Empty(t, root.Children)
}

func TestAddToStackInBackgroundInStack(t *testing.T) {
	tests := []struct {
		name       string
		active     int
		source     int
		activePane entity.PaneID
		want       []entity.PaneID
		wantActive int
	}{
		{"source is active", 1, 1, "b", []entity.PaneID{"a", "b", "new", "c"}, 1},
		{"insertion before active pane", 2, 0, "c", []entity.PaneID{"a", "new", "b", "c"}, 3},
		{"insertion after active pane", 0, 2, "a", []entity.PaneID{"a", "b", "c", "new"}, 0},
		{"active pane outside the stack", 0, 1, "elsewhere", []entity.PaneID{"a", "b", "new", "c"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stack := backgroundStack(tt.active, "a", "b", "c")
			ws := &entity.Workspace{Root: stack, ActivePaneID: tt.activePane}

			out, err := (&ManagePanesUseCase{}).AddToStackInBackground(
				context.Background(), ws, stack.Children[tt.source], entity.NewPane("new"), "")
			require.NoError(t, err)

			assert.Equal(t, tt.want, stackPaneIDs(stack))
			assert.Equal(t, tt.wantActive, stack.ActiveStackIndex)
			assert.Equal(t, tt.activePane, ws.ActivePaneID)

			out.Revert()
			assert.Equal(t, []entity.PaneID{"a", "b", "c"}, stackPaneIDs(stack))
			assert.Equal(t, tt.active, stack.ActiveStackIndex)
		})
	}
}
