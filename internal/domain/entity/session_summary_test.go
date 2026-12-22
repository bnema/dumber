package entity_test

import (
	"testing"

	"bnema.dev/dumber/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func summaryPane(id entity.PaneID, uri string) *entity.PaneSnapshot {
	return &entity.PaneSnapshot{ID: id, URI: uri}
}

func summaryTab(id string, activePaneID entity.PaneID, panes ...*entity.PaneSnapshot) entity.TabSnapshot {
	children := make([]*entity.PaneNodeSnapshot, 0, len(panes))
	for _, pane := range panes {
		children = append(children, &entity.PaneNodeSnapshot{Pane: pane})
	}

	var root *entity.PaneNodeSnapshot
	if len(children) == 1 {
		root = children[0]
	} else if len(children) > 1 {
		root = &entity.PaneNodeSnapshot{Children: children}
	}

	return entity.TabSnapshot{
		ID: entity.TabID(id),
		Workspace: entity.WorkspaceSnapshot{
			Root:         root,
			ActivePaneID: activePaneID,
		},
	}
}

func paneIDs(panes []*entity.PaneSnapshot) []entity.PaneID {
	if panes == nil {
		return nil
	}
	ids := make([]entity.PaneID, 0, len(panes))
	for _, pane := range panes {
		ids = append(ids, pane.ID)
	}
	return ids
}

func TestSessionStateWindowSnapshots(t *testing.T) {
	v1Tabs := []entity.TabSnapshot{{ID: "v1-tab"}}
	v2Windows := []entity.WindowSnapshot{
		{ID: "window-1", Tabs: []entity.TabSnapshot{{ID: "v2-tab-1"}}},
		{ID: "window-2", Tabs: []entity.TabSnapshot{{ID: "v2-tab-2"}}},
	}

	tests := []struct {
		name  string
		state *entity.SessionState
		want  []entity.WindowSnapshot
	}{
		{name: "nil state", state: nil, want: nil},
		{name: "empty v1", state: &entity.SessionState{Version: entity.LegacySessionStateVersion}, want: nil},
		{name: "empty v2", state: &entity.SessionState{Version: entity.SessionStateVersion}, want: nil},
		{
			name: "v1 wraps flat tabs",
			state: &entity.SessionState{
				Version:        entity.LegacySessionStateVersion,
				Tabs:           v1Tabs,
				ActiveTabIndex: 1,
			},
			want: []entity.WindowSnapshot{{Tabs: v1Tabs, ActiveTabIndex: 1}},
		},
		{
			name:  "v2 returns windows",
			state: &entity.SessionState{Version: entity.SessionStateVersion, Windows: v2Windows},
			want:  v2Windows,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.state.WindowSnapshots())
		})
	}
}

func TestSessionStateCountTabs(t *testing.T) {
	tests := []struct {
		name  string
		state *entity.SessionState
		want  int
	}{
		{name: "nil state", state: nil, want: 0},
		{
			name: "v1",
			state: &entity.SessionState{
				Version: entity.LegacySessionStateVersion,
				Tabs:    []entity.TabSnapshot{{ID: "one"}, {ID: "two"}},
			},
			want: 2,
		},
		{
			name: "v2 with several windows",
			state: &entity.SessionState{
				Version: entity.SessionStateVersion,
				Windows: []entity.WindowSnapshot{
					{Tabs: []entity.TabSnapshot{{ID: "one"}, {ID: "two"}}},
					{Tabs: []entity.TabSnapshot{}},
					{Tabs: []entity.TabSnapshot{{ID: "three"}}},
				},
			},
			want: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.state.CountTabs())
		})
	}
}

func TestPaneNodeSnapshotPanes(t *testing.T) {
	p1 := summaryPane("p1", "https://one.example")
	p2 := summaryPane("p2", "https://two.example")
	p3 := summaryPane("p3", "https://three.example")
	p4 := summaryPane("p4", "https://four.example")
	root := &entity.PaneNodeSnapshot{Children: []*entity.PaneNodeSnapshot{
		{Pane: p1},
		{Children: []*entity.PaneNodeSnapshot{
			{Pane: p2},
			{Children: []*entity.PaneNodeSnapshot{nil, {Pane: p3}}},
		}},
		{Pane: p4},
	}}

	tests := []struct {
		name string
		node *entity.PaneNodeSnapshot
		want []entity.PaneID
	}{
		{name: "nil node", node: nil, want: nil},
		{name: "nested splits depth first", node: root, want: []entity.PaneID{"p1", "p2", "p3", "p4"}},
		{name: "leaf", node: &entity.PaneNodeSnapshot{Pane: p1}, want: []entity.PaneID{"p1"}},
		{name: "empty container", node: &entity.PaneNodeSnapshot{}, want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, paneIDs(tt.node.Panes()))
		})
	}
}

func TestSessionStateActivePane(t *testing.T) {
	first := summaryPane("first", "https://first.example")
	second := summaryPane("second", "https://second.example")
	third := summaryPane("third", "https://third.example")
	fallback := summaryPane("fallback", "https://fallback.example")

	tests := []struct {
		name  string
		state *entity.SessionState
		want  entity.PaneID
	}{
		{name: "nil state", state: nil, want: ""},
		{name: "no panes", state: &entity.SessionState{Version: entity.SessionStateVersion}, want: ""},
		{
			name: "v1 selected pane",
			state: &entity.SessionState{
				Version: entity.LegacySessionStateVersion,
				Tabs:    []entity.TabSnapshot{summaryTab("tab", "second", first, second)},
			},
			want: "second",
		},
		{
			name: "v2 active window and tab",
			state: &entity.SessionState{
				Version:           entity.SessionStateVersion,
				ActiveWindowIndex: 1,
				Windows: []entity.WindowSnapshot{
					{Tabs: []entity.TabSnapshot{summaryTab("tab-1", "first", first)}},
					{
						ActiveTabIndex: 1,
						Tabs: []entity.TabSnapshot{
							summaryTab("tab-2", "first", first),
							summaryTab("tab-3", "third", second, third),
						},
					},
				},
			},
			want: "third",
		},
		{
			name: "out of range indexes clamp to zero",
			state: &entity.SessionState{
				Version:           entity.SessionStateVersion,
				ActiveWindowIndex: 99,
				Windows: []entity.WindowSnapshot{
					{ActiveTabIndex: -4, Tabs: []entity.TabSnapshot{summaryTab("tab-1", "second", first, second)}},
					{Tabs: []entity.TabSnapshot{summaryTab("tab-2", "third", third)}},
				},
			},
			want: "second",
		},
		{
			name: "missing active pane uses first pane in tab",
			state: &entity.SessionState{
				Version: entity.LegacySessionStateVersion,
				Tabs:    []entity.TabSnapshot{summaryTab("tab", "missing", first, second)},
			},
			want: "first",
		},
		{
			name: "empty active tab uses first session pane",
			state: &entity.SessionState{
				Version: entity.SessionStateVersion,
				Windows: []entity.WindowSnapshot{
					{Tabs: []entity.TabSnapshot{summaryTab("empty", "")}},
					{Tabs: []entity.TabSnapshot{summaryTab("non-empty", "fallback", fallback)}},
				},
			},
			want: "fallback",
		},
		{
			name: "empty active window uses first session pane",
			state: &entity.SessionState{
				Version: entity.SessionStateVersion,
				Windows: []entity.WindowSnapshot{
					{},
					{Tabs: []entity.TabSnapshot{summaryTab("non-empty", "fallback", fallback)}},
				},
			},
			want: "fallback",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			active := tt.state.ActivePane()
			if tt.want == "" {
				assert.Nil(t, active)
				return
			}
			require.NotNil(t, active)
			assert.Equal(t, tt.want, active.ID)
		})
	}
}

func TestSessionStateDomains(t *testing.T) {
	tests := []struct {
		name  string
		state *entity.SessionState
		want  []string
	}{
		{name: "nil state", state: nil, want: nil},
		{name: "no domains", state: &entity.SessionState{Version: entity.SessionStateVersion}, want: nil},
		{
			name: "active host first then distinct hosts in snapshot order",
			state: &entity.SessionState{
				Version:           entity.SessionStateVersion,
				ActiveWindowIndex: 1,
				Windows: []entity.WindowSnapshot{
					{Tabs: []entity.TabSnapshot{
						summaryTab("tab-1", "a",
							summaryPane("a", "https://WWW.Example.com:8443/path"),
							summaryPane("b", "http://other.example:8080"),
						),
					}},
					{
						Tabs: []entity.TabSnapshot{
							summaryTab("tab-2", "c",
								summaryPane("c", "https://active.example"),
								summaryPane("d", "https://example.com/duplicate"),
								summaryPane("e", "https://last.example"),
							),
							summaryTab("tab-3", "f",
								summaryPane("f", "file:///tmp/local.html"),
								summaryPane("g", "about:blank"),
								summaryPane("h", "://bad-uri"),
								summaryPane("i", "https://final.example"),
							),
						},
					},
				},
			},
			want: []string{"active.example", "example.com", "other.example", "last.example", "final.example"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.state.Domains())
		})
	}
}

func TestPaneSnapshotDisplayHost(t *testing.T) {
	tests := []struct {
		name string
		pane *entity.PaneSnapshot
		want string
	}{
		{name: "nil pane", pane: nil, want: ""},
		{name: "www port and case stripped", pane: &entity.PaneSnapshot{URI: " HTTPS://WWW.Example.COM:8443/path "}, want: "example.com"},
		{name: "http", pane: &entity.PaneSnapshot{URI: "http://localhost:3000/path"}, want: "localhost"},
		{name: "ipv6 port stripped", pane: &entity.PaneSnapshot{URI: "https://[2001:db8::1]:8443/path"}, want: "2001:db8::1"},
		{name: "non-http", pane: &entity.PaneSnapshot{URI: "ftp://www.example.com/file"}, want: ""},
		{name: "internal URI", pane: &entity.PaneSnapshot{URI: "dumb://newtab"}, want: ""},
		{name: "unparsable", pane: &entity.PaneSnapshot{URI: "https://%zz"}, want: ""},
		{name: "missing host", pane: &entity.PaneSnapshot{URI: "https:///path"}, want: ""},
		{name: "empty", pane: &entity.PaneSnapshot{}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.pane.DisplayHost())
		})
	}
}

func TestPaneSnapshotDisplayTitle(t *testing.T) {
	tests := []struct {
		name string
		pane *entity.PaneSnapshot
		want string
	}{
		{name: "nil pane", pane: nil, want: ""},
		{name: "trimmed title", pane: &entity.PaneSnapshot{Title: "  Example title  ", URI: "https://example.com"}, want: "Example title"},
		{name: "blank title uses host", pane: &entity.PaneSnapshot{Title: " \t ", URI: "https://www.example.com:443/path"}, want: "example.com"},
		{name: "no title or host uses URI", pane: &entity.PaneSnapshot{URI: "about:blank"}, want: "about:blank"},
		{name: "empty", pane: &entity.PaneSnapshot{}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.pane.DisplayTitle())
		})
	}
}
