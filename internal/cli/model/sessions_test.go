package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/cli/styles"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/infrastructure/config"
)

func TestRenderSessionsList_KeepsSelectedVisibleWhenExpandedRowAbove(t *testing.T) {
	theme := styles.NewTheme(config.DefaultConfig())
	m := NewSessionsModel(context.Background(), theme, SessionsModelConfig{})

	m.sessions = make([]entity.SessionInfo, 0, 6)
	for i := range 6 {
		m.sessions = append(m.sessions, testSessionInfo(fmt.Sprintf("session-%02d", i), 1))
	}

	// Expand a row above the selected row with many detail lines.
	m.sessions[2] = testSessionInfo("session-02", 6)
	m.selectedIdx = 4
	m.expandedIdx = 2

	view := m.renderSessionsList(5)
	require.Contains(t, view, "session-04", "selected row should remain visible")
}

func TestRenderSessionDetails_ShowsPagesFromEveryWindow(t *testing.T) {
	theme := styles.NewTheme(config.DefaultConfig())
	m := NewSessionsModel(context.Background(), theme, SessionsModelConfig{})
	window := func(title, uri string) entity.WindowSnapshot {
		return entity.WindowSnapshot{Tabs: []entity.TabSnapshot{{
			Name: "Tab 1",
			Workspace: entity.WorkspaceSnapshot{
				Root: &entity.PaneNodeSnapshot{Pane: &entity.PaneSnapshot{Title: title, URI: uri}},
			},
		}}}
	}
	longTitle := strings.Repeat("é", 60)
	info := entity.SessionInfo{State: &entity.SessionState{
		Version: entity.SessionStateVersion,
		Windows: []entity.WindowSnapshot{
			window("GTK docs", "https://docs.gtk.org/gtk4"),
			window(longTitle, "https://example.com"),
		},
	}}

	details := m.renderSessionDetails(info)
	require.Contains(t, details, "Window 1")
	require.Contains(t, details, "GTK docs")
	require.Contains(t, details, "Window 2")
	require.Contains(t, details, strings.Repeat("é", 47)+"...")
	require.True(t, utf8.ValidString(details))

	info.State.Windows = append(info.State.Windows, entity.WindowSnapshot{})
	details = m.renderSessionDetails(info)
	require.NotContains(t, details, "Window 3", "a window without pages has no heading")
	require.Contains(t, details, "└── "+styles.IconGlobe+" Window 2")

	info.State.Windows = info.State.Windows[:1]
	details = m.renderSessionDetails(info)
	require.Contains(t, details, "GTK docs")
	require.NotContains(t, details, "Window 1", "a single window needs no heading")
}

func TestRenderSessionDetails_WithoutPages(t *testing.T) {
	theme := styles.NewTheme(config.DefaultConfig())
	m := NewSessionsModel(context.Background(), theme, SessionsModelConfig{})

	require.Contains(t, m.renderSessionDetails(entity.SessionInfo{}), "No saved pages")
	emptyWindows := &entity.SessionState{Version: entity.SessionStateVersion, Windows: make([]entity.WindowSnapshot, 2)}
	details := m.renderSessionDetails(entity.SessionInfo{State: emptyWindows})
	require.Contains(t, details, "No saved pages")
	require.NotContains(t, details, "Window 1")
}

func testSessionInfo(id string, tabCount int) entity.SessionInfo {
	tabs := make([]entity.TabSnapshot, 0, tabCount)
	for i := range tabCount {
		tabs = append(tabs, entity.TabSnapshot{
			Name:      fmt.Sprintf("Tab %d", i+1),
			Workspace: entity.WorkspaceSnapshot{Root: &entity.PaneNodeSnapshot{Pane: &entity.PaneSnapshot{Title: "Page"}}},
		})
	}

	return entity.SessionInfo{
		Session: &entity.Session{
			ID:        entity.SessionID(id),
			Type:      entity.SessionTypeBrowser,
			StartedAt: time.Now().Add(-time.Hour),
		},
		State:     &entity.SessionState{Tabs: tabs},
		TabCount:  tabCount,
		PaneCount: tabCount,
		UpdatedAt: time.Now(),
	}
}
