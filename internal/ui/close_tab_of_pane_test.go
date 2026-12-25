package ui

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/coordinator"
)

func TestApp_CloseTabOfPaneClosesItsOwnTab(t *testing.T) {
	ctx := context.Background()
	newWindow := func(id string, tabIDs ...string) *browserWindow {
		tabs := entity.NewTabList()
		for _, tabID := range tabIDs {
			tabs.Add(entity.NewTab(entity.TabID(tabID), entity.WorkspaceID("ws-"+tabID), entity.NewPane(entity.PaneID("pane-"+tabID))))
		}
		return &browserWindow{id: id, tabs: tabs}
	}
	focused, other := newWindow("focused", "a"), newWindow("other", "shown", "hidden")
	other.tabs.SetActive("shown")
	app := &App{
		browserWindows:      map[string]*browserWindow{"focused": focused, "other": other},
		lastFocusedWindowID: "focused",
		tabCoord: coordinator.NewTabCoordinator(ctx, coordinator.TabCoordinatorConfig{
			TabsUC: usecase.NewManageTabsUseCase(func() string { return "id" }, nil),
		}),
	}

	ws, _ := app.workspaceForPane("pane-hidden")
	require.NotNil(t, ws)
	assert.Equal(t, entity.WorkspaceID("ws-hidden"), ws.ID)

	require.NoError(t, app.closeTabOfPane(ctx, "pane-hidden"))

	assert.Nil(t, other.tabs.Find("hidden"))
	assert.Equal(t, entity.TabID("shown"), other.tabs.ActiveTabID)
	assert.Equal(t, 1, focused.tabs.Count())
	require.Error(t, app.closeTabOfPane(ctx, "missing"))
}
