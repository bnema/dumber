package component

import (
	"testing"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func viewModelPane(id, title, uri string) *entity.PaneSnapshot {
	return &entity.PaneSnapshot{ID: entity.PaneID(id), Title: title, URI: uri}
}

func viewModelTab(activePane string, panes ...*entity.PaneSnapshot) entity.TabSnapshot {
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
	return entity.TabSnapshot{Workspace: entity.WorkspaceSnapshot{
		Root: root, ActivePaneID: entity.PaneID(activePane),
	}}
}

func TestSessionGroupLabelWhenMidnightIsSkipped(t *testing.T) {
	// Santiago jumps from 23:59 on 5 September to 01:00 on 6 September 2026.
	loc, err := time.LoadLocation("America/Santiago")
	require.NoError(t, err)
	updated := time.Date(2026, time.September, 6, 12, 0, 0, 0, loc)
	now := time.Date(2026, time.September, 7, 12, 0, 0, 0, loc)

	assert.Equal(t, "Yesterday", sessionGroupLabel(updated, now))
}

func TestSessionModalWidth(t *testing.T) {
	assert.Equal(t, 532, sessionModalWidth(532, 0, 8), "unallocated window keeps the width")
	assert.Equal(t, 532, sessionModalWidth(532, 1000, 8), "wide window keeps the width")
	assert.Equal(t, 484, sessionModalWidth(532, 500, 8), "narrow window keeps both gaps")
}

func TestSessionTopMargin(t *testing.T) {
	for _, tt := range []struct {
		name                 string
		hostHeight           int
		chromeHeight, minRow int
		want                 int
	}{
		{name: "unallocated uses fallback", hostHeight: 0, chromeHeight: 100, minRow: 50, want: 90},
		{name: "normal host uses percentage", hostHeight: 1000, chromeHeight: 100, minRow: 50, want: 150},
		{name: "short host reduces margin", hostHeight: 200, chromeHeight: 100, minRow: 50, want: 30},
		{name: "very short host removes margin", hostHeight: 120, chromeHeight: 100, minRow: 50, want: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionTopMargin(tt.hostHeight, 600, 0.15, tt.chromeHeight, tt.minRow))
		})
	}
}

func TestSessionListHeightNeedsApply(t *testing.T) {
	base := func() bool {
		return sessionListHeightNeedsApply(200, 700, 1000, 800, 1.5, 200, 700, 1000, 800, 1.5)
	}
	assert.False(t, base(), "identical geometry does not reapply")
	assert.True(t, sessionListHeightNeedsApply(201, 700, 1000, 800, 1.5, 200, 700, 1000, 800, 1.5), "content height changed")
	assert.True(t, sessionListHeightNeedsApply(200, 701, 1000, 800, 1.5, 200, 700, 1000, 800, 1.5), "modal width changed")
	assert.True(t, sessionListHeightNeedsApply(200, 700, 1001, 800, 1.5, 200, 700, 1000, 800, 1.5), "host width changed")
	assert.True(t, sessionListHeightNeedsApply(200, 700, 1000, 801, 1.5, 200, 700, 1000, 800, 1.5), "host height changed")
	assert.True(t, sessionListHeightNeedsApply(200, 700, 1000, 800, 2, 200, 700, 1000, 800, 1.5), "scale changed")
}

func TestSessionMaxListHeight(t *testing.T) {
	assert.Equal(t, 330, sessionMaxListHeight(330, 0, 200, 50), "unknown window height keeps the budget")
	assert.Equal(t, 330, sessionMaxListHeight(330, 1000, 200, 50), "tall window keeps the budget")
	assert.Equal(t, 220, sessionMaxListHeight(330, 420, 200, 50), "short window leaves room for the footer")
	assert.Equal(t, 50, sessionMaxListHeight(330, 210, 200, 50), "one row always stays visible")
}

func TestSessionGroupLabel(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)
	newYork, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	tests := []struct {
		name      string
		updatedAt time.Time
		now       time.Time
		want      string
	}{
		{name: "zero time", now: time.Date(2026, 12, 22, 12, 0, 0, 0, paris), want: "Older"},
		{name: "today", updatedAt: time.Date(2026, 12, 22, 0, 1, 0, 0, paris), now: time.Date(2026, 12, 22, 23, 59, 0, 0, paris), want: "Today"},
		{name: "viewer timezone changes day", updatedAt: time.Date(2026, 12, 21, 23, 30, 0, 0, time.UTC), now: time.Date(2026, 12, 22, 0, 30, 0, 0, paris), want: "Today"},
		{name: "yesterday", updatedAt: time.Date(2026, 12, 21, 23, 59, 0, 0, paris), now: time.Date(2026, 12, 22, 0, 1, 0, 0, paris), want: "Yesterday"},
		{name: "spring DST yesterday is 23 hours", updatedAt: time.Date(2026, 3, 29, 0, 30, 0, 0, paris), now: time.Date(2026, 3, 30, 0, 15, 0, 0, paris), want: "Yesterday"},
		{name: "spring DST two calendar days", updatedAt: time.Date(2026, 3, 28, 12, 0, 0, 0, paris), now: time.Date(2026, 3, 30, 12, 0, 0, 0, paris), want: "This week"},
		{name: "fall DST yesterday is 25 hours", updatedAt: time.Date(2026, 10, 24, 12, 0, 0, 0, paris), now: time.Date(2026, 10, 25, 12, 0, 0, 0, paris), want: "Yesterday"},
		{name: "fall DST six calendar days", updatedAt: time.Date(2026, 10, 19, 12, 0, 0, 0, paris), now: time.Date(2026, 10, 25, 12, 0, 0, 0, paris), want: "This week"},
		{name: "two days", updatedAt: time.Date(2026, 12, 20, 12, 0, 0, 0, paris), now: time.Date(2026, 12, 22, 12, 0, 0, 0, paris), want: "This week"},
		{name: "six days", updatedAt: time.Date(2026, 12, 16, 12, 0, 0, 0, paris), now: time.Date(2026, 12, 22, 12, 0, 0, 0, paris), want: "This week"},
		{name: "seven days", updatedAt: time.Date(2026, 12, 15, 12, 0, 0, 0, paris), now: time.Date(2026, 12, 22, 12, 0, 0, 0, paris), want: "Older"},
		{name: "new york DST", updatedAt: time.Date(2026, 11, 1, 0, 30, 0, 0, newYork), now: time.Date(2026, 11, 2, 0, 15, 0, 0, newYork), want: "Yesterday"},
		{name: "future date", updatedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, paris), now: time.Date(2026, 12, 22, 12, 0, 0, 0, paris), want: "Older"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionGroupLabel(tt.updatedAt, tt.now))
		})
	}
}

func TestSessionDomainsSubtitle(t *testing.T) {
	tests := []struct {
		name    string
		domains []string
		want    string
	}{
		{name: "none", want: ""},
		{name: "one", domains: []string{"example.com"}, want: "example.com"},
		{name: "three", domains: []string{"a.example", "b.example", "c.example"}, want: "a.example · b.example · c.example"},
		{name: "overflow", domains: []string{"a.example", "b.example", "c.example", "d.example", "e.example"}, want: "a.example · b.example · c.example +2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionDomainsSubtitle(tt.domains))
		})
	}
}

func TestNewSessionRowModel(t *testing.T) {
	state := &entity.SessionState{
		Version: entity.SessionStateVersion,
		Windows: []entity.WindowSnapshot{{Tabs: []entity.TabSnapshot{
			viewModelTab("one",
				viewModelPane("one", "  Active page  ", "https://www.active.example:8443"),
				viewModelPane("two", "", "https://two.example"),
				viewModelPane("three", "", "https://three.example"),
				viewModelPane("four", "", "https://four.example"),
			),
		}}},
	}
	tests := []struct {
		name         string
		info         entity.SessionInfo
		wantTitle    string
		wantSubtitle string
		wantStatus   string
		wantURI      string
		wantCurrent  bool
	}{
		{name: "no state", info: entity.SessionInfo{}, wantTitle: "No saved pages"},
		{name: "state without pane", info: entity.SessionInfo{State: &entity.SessionState{Version: 2}}, wantTitle: "No saved pages"},
		{name: "page and domains", info: entity.SessionInfo{State: state}, wantTitle: "Active page", wantSubtitle: "active.example · two.example · three.example +1", wantURI: "https://www.active.example:8443"},
		{name: "current", info: entity.SessionInfo{State: state, IsCurrent: true}, wantTitle: "Active page", wantSubtitle: "active.example · two.example · three.example +1", wantStatus: "Current", wantURI: "https://www.active.example:8443", wantCurrent: true},
		{name: "active non-current uses time", info: entity.SessionInfo{State: state, IsActive: true, UpdatedAt: time.Now()}, wantTitle: "Active page", wantSubtitle: "active.example · two.example · three.example +1", wantStatus: "43m ago", wantURI: "https://www.active.example:8443"},
		{name: "no http domains", info: entity.SessionInfo{State: &entity.SessionState{Version: 1, Tabs: []entity.TabSnapshot{viewModelTab("local", viewModelPane("local", "", "file:///tmp/page"))}}}, wantTitle: "file:///tmp/page", wantURI: "file:///tmp/page"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := newSessionRowModel(tt.info, "43m ago")
			assert.Equal(t, tt.wantTitle, model.Title)
			assert.Equal(t, tt.wantSubtitle, model.Subtitle)
			assert.Equal(t, tt.wantStatus, model.Status)
			assert.Equal(t, tt.wantURI, model.ActiveURI)
			assert.Equal(t, tt.wantCurrent, model.Current)
		})
	}
}

func TestBuildSessionListEntries(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	sessions := []entity.SessionInfo{
		{IsCurrent: true},
		{IsActive: true},
		{UpdatedAt: now.Add(-time.Hour)},
		{UpdatedAt: now.AddDate(0, 0, -1)},
		{UpdatedAt: now.AddDate(0, 0, -2)},
		{UpdatedAt: now.AddDate(0, 0, -8)},
		{},
	}
	entries := buildSessionListEntries(sessions, now)
	require.Len(t, entries, 12)
	assert.Equal(t, "Open", entries[0].Header)
	assert.Equal(t, 0, entries[1].SessionIndex)
	assert.Equal(t, 1, entries[2].SessionIndex)
	assert.Equal(t, "Today", entries[3].Header)
	assert.Equal(t, "Yesterday", entries[5].Header)
	assert.Equal(t, "This week", entries[7].Header)
	assert.Equal(t, "Older", entries[9].Header)
	assert.Equal(t, 5, entries[10].SessionIndex)
	assert.Equal(t, 6, entries[11].SessionIndex, "zero-time session stays in use-case order under the existing Older header")

	assert.Empty(t, buildSessionListEntries(nil, now))
	openOnly := buildSessionListEntries(sessions[:2], now)
	require.Len(t, openOnly, 3)
	assert.Equal(t, "Open", openOnly[0].Header)
}

func TestSessionLayoutSettled(t *testing.T) {
	collapsed := sessionLayoutGeometry{rowHeight: 48, naturalHeight: 48, upper: 300, pageSize: 200}
	expanded := sessionLayoutGeometry{rowHeight: 160, naturalHeight: 160, upper: 412, pageSize: 200}
	for _, tt := range []struct {
		name              string
		previous, current sessionLayoutGeometry
		frame             int
		want              bool
	}{
		{name: "first frame has no baseline", current: collapsed, frame: 1, want: false},
		{name: "first unchanged pair still needs confirmation", previous: collapsed, current: collapsed, frame: 2, want: false},
		{name: "unchanged allocated natural height is settled", previous: collapsed, current: collapsed, frame: 3, want: true},
		{name: "grown height needs another frame", previous: collapsed, current: expanded, frame: 2, want: false},
		{name: "grown upper needs another frame", previous: expanded, current: sessionLayoutGeometry{rowHeight: 160, naturalHeight: 160, upper: 500, pageSize: 200}, frame: 2, want: false},
		{name: "stale upper with unchanged row needs another frame", previous: sessionLayoutGeometry{rowHeight: 160, naturalHeight: 160, upper: 300, pageSize: 200}, current: expanded, frame: 2, want: false},
		{name: "collapsed allocation does not match expanded natural height", previous: collapsed, current: sessionLayoutGeometry{rowHeight: 48, naturalHeight: 160, upper: 300, pageSize: 200}, frame: 3, want: false},
		{name: "zero allocation is not settled", previous: collapsed, current: sessionLayoutGeometry{}, frame: 2, want: false},
		{name: "frame limit reached", previous: collapsed, current: expanded, frame: sessionLayoutMaxFrameCount, want: true},
		{name: "beyond frame limit cannot loop", previous: collapsed, current: expanded, frame: sessionLayoutMaxFrameCount + 1, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionLayoutSettled(tt.previous, tt.current, tt.frame, sessionLayoutMaxFrameCount))
		})
	}
}

func TestSessionContentHeight(t *testing.T) {
	for _, tt := range []struct {
		name                   string
		natural, max, expected int
	}{
		{name: "unmeasured", natural: 0, max: 100, expected: 0},
		{name: "content fits", natural: 80, max: 100, expected: 80},
		{name: "content clamped", natural: 140, max: 100, expected: 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, sessionContentHeight(tt.natural, tt.max))
		})
	}
}

func TestSessionExpandedScrollTargetRespectsCurrentUpper(t *testing.T) {
	for _, tt := range []struct {
		name                              string
		current, page, top, height, upper float64
		wantValue                         float64
		wantRepresentable                 bool
	}{
		{name: "fits below expanded row", current: 100, page: 200, top: 250, height: 100, upper: 500, wantValue: 150, wantRepresentable: true},
		{name: "stale upper cannot represent target", current: 100, page: 200, top: 250, height: 200, upper: 350, wantValue: 250, wantRepresentable: false},
		{name: "grown upper represents target", current: 100, page: 200, top: 250, height: 200, upper: 500, wantValue: 250, wantRepresentable: true},
		{name: "tall row aligns top", current: 100, page: 200, top: 250, height: 300, upper: 600, wantValue: 250, wantRepresentable: true},
		{name: "already visible needs no movement", current: 100, page: 200, top: 120, height: 50, upper: 300, wantValue: 100, wantRepresentable: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			value, representable := sessionExpandedScrollTarget(tt.current, tt.page, tt.top, tt.height, tt.upper)
			assert.InDelta(t, tt.wantValue, value, 0.000001)
			assert.Equal(t, tt.wantRepresentable, representable)
		})
	}
}

func TestNewSessionDetailModel(t *testing.T) {
	onePage := viewModelTab("one", viewModelPane("one", " One ", "https://www.one.example:443/a"))
	twoPages := viewModelTab("two",
		viewModelPane("two", "", "https://two.example"),
		viewModelPane("three", "Third", "about:blank"),
	)

	tests := []struct {
		name  string
		state *entity.SessionState
		want  []sessionDetailPage
	}{
		{name: "nil state", state: nil},
		{name: "no panes", state: &entity.SessionState{Version: 2}},
		{
			name:  "single window and tab has no headings or split nodes",
			state: &entity.SessionState{Version: 1, Tabs: []entity.TabSnapshot{twoPages}},
			want: []sessionDetailPage{
				{Title: "two.example", Host: "two.example", URI: "https://two.example"},
				{Title: "Third", URI: "about:blank"},
			},
		},
		{
			name: "several windows and tabs",
			state: &entity.SessionState{Version: 2, Windows: []entity.WindowSnapshot{
				{Tabs: []entity.TabSnapshot{onePage, twoPages}},
				{Tabs: []entity.TabSnapshot{onePage}},
			}},
			want: []sessionDetailPage{
				{WindowHeading: "Window 1", TabHeading: "Tab 1", Title: "One", Host: "one.example", URI: "https://www.one.example:443/a"},
				{TabHeading: "Tab 2", Title: "two.example", Host: "two.example", URI: "https://two.example"},
				{Title: "Third", URI: "about:blank"},
				{WindowHeading: "Window 2", Title: "One", Host: "one.example", URI: "https://www.one.example:443/a"},
			},
		},
		{
			name: "multiple windows with one tab omits tab headings",
			state: &entity.SessionState{Version: 2, Windows: []entity.WindowSnapshot{
				{Tabs: []entity.TabSnapshot{onePage}}, {Tabs: []entity.TabSnapshot{onePage}},
			}},
			want: []sessionDetailPage{
				{WindowHeading: "Window 1", Title: "One", Host: "one.example", URI: "https://www.one.example:443/a"},
				{WindowHeading: "Window 2", Title: "One", Host: "one.example", URI: "https://www.one.example:443/a"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, newSessionDetailModel(tt.state).Pages)
		})
	}
}
