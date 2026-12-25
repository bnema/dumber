package usecase

import (
	"context"
	"fmt"
	"slices"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
)

// AddToStackInBackgroundOutput contains the result of a background stack insertion.
type AddToStackInBackgroundOutput struct {
	StackNode  *entity.PaneNode // The stack now holding the new pane
	StackIndex int              // Index of the new pane in the stack

	revert func()
}

// Revert restores the tree as it was before the insertion, for callers whose UI
// update failed.
func (o *AddToStackInBackgroundOutput) Revert() {
	if o != nil && o.revert != nil {
		o.revert()
	}
}

// AddToStackInBackground inserts pane right below the source pane without
// activating it: the workspace active pane and the stack's visible pane stay the
// same. A source that is not stacked yet becomes a stack with the source
// visible, and takes sourceTitle as its title when one is given.
//
//nolint:revive // receiver required for interface consistency
func (uc *ManagePanesUseCase) AddToStackInBackground(
	ctx context.Context,
	ws *entity.Workspace,
	sourceNode *entity.PaneNode,
	pane *entity.Pane,
	sourceTitle string,
) (*AddToStackInBackgroundOutput, error) {
	if ws == nil {
		return nil, fmt.Errorf("workspace is required")
	}
	if sourceNode == nil || sourceNode.Pane == nil {
		return nil, fmt.Errorf("source pane node is required")
	}
	if pane == nil {
		return nil, fmt.Errorf("pane is required")
	}

	var stackNode *entity.PaneNode
	var revert func()
	sourceIndex := 0

	if parent := sourceNode.Parent; parent != nil && parent.IsStacked {
		stackNode = parent
		sourceIndex = slices.Index(stackNode.Children, sourceNode)
		if sourceIndex < 0 {
			return nil, fmt.Errorf("source pane is not a child of its stack")
		}
		children := slices.Clone(stackNode.Children)
		activeIndex := stackNode.ActiveStackIndex
		revert = func() {
			stackNode.Children = children
			stackNode.ActiveStackIndex = activeIndex
		}
	} else {
		stackNode = sourceNode
		source := sourceNode.Pane
		if sourceTitle != "" {
			source.Title = sourceTitle
		}
		stackNode.Children = []*entity.PaneNode{{ID: stackNode.ID + "_0", Pane: source, Parent: stackNode}}
		stackNode.Pane = nil
		stackNode.IsStacked = true
		stackNode.ActiveStackIndex = 0
		revert = func() {
			stackNode.Pane = source
			stackNode.IsStacked = false
			stackNode.ActiveStackIndex = 0
			stackNode.Children = nil
		}
	}

	insertIndex := sourceIndex + 1
	if insertIndex <= stackNode.ActiveStackIndex {
		stackNode.ActiveStackIndex++
	}
	stackNode.Children = slices.Insert(stackNode.Children, insertIndex, &entity.PaneNode{
		ID:     string(pane.ID),
		Pane:   pane,
		Parent: stackNode,
	})

	logging.FromContext(ctx).Info().
		Str("stack_id", stackNode.ID).
		Str("pane_id", string(pane.ID)).
		Int("stack_size", len(stackNode.Children)).
		Msg("pane added to stack in background")

	return &AddToStackInBackgroundOutput{StackNode: stackNode, StackIndex: insertIndex, revert: revert}, nil
}
