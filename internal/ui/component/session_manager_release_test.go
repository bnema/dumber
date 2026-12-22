package component

import (
	"context"
	"testing"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/gtktest"
	"github.com/stretchr/testify/assert"
)

func sessionInfoForReleaseTest(id entity.SessionID, updatedAt time.Time, current bool) entity.SessionInfo {
	pane := func(uri string) *entity.PaneNodeSnapshot {
		return &entity.PaneNodeSnapshot{Pane: &entity.PaneSnapshot{URI: uri, Title: uri}}
	}
	tab := func(uri string) entity.TabSnapshot {
		return entity.TabSnapshot{Workspace: entity.WorkspaceSnapshot{Root: pane(uri)}}
	}
	return entity.SessionInfo{
		Session:   &entity.Session{ID: id},
		State:     &entity.SessionState{Tabs: []entity.TabSnapshot{tab("https://a.example/"), tab("https://b.example/")}},
		TabCount:  2,
		PaneCount: 2,
		IsCurrent: current,
		UpdatedAt: updatedAt,
	}
}

// openSessionManagerForReleaseTest shows a manager with a current session and
// two older ones on different days, without loading from a repository.
func openSessionManagerForReleaseTest(ctx context.Context) *SessionManager {
	sm := NewSessionManager(ctx, SessionManagerConfig{})
	sm.Show(ctx)
	now := time.Now()
	sm.sessions = []entity.SessionInfo{
		sessionInfoForReleaseTest("current", now, true),
		sessionInfoForReleaseTest("yesterday", now.AddDate(0, 0, -1), false),
		sessionInfoForReleaseTest("older", now.AddDate(0, 0, -30), false),
	}
	sm.selectedIndex = 0
	sm.populateList()
	return sm
}

func TestGTKSessionManagerReleasesRowsOnRepopulate(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		sm := openSessionManagerForReleaseTest(ctx)
		defer sm.Destroy()

		sm.selectNext()
		sm.toggleExpanded()
		assert.Equal(t, entity.SessionID("yesterday"), sm.expandedSession)
		assert.NotNil(t, sm.scrollTickCallback, "expanding schedules a scroll correction")
		refs := sm.sessionRows["yesterday"]
		assert.True(t, refs.detailsBuilt)

		rows := watchRows(t, sm.listBox)
		assert.Len(t, sm.listRowToSession, 6, "three day dividers and three sessions")
		assert.Equal(t, len(rows), gtktest.CountAlive(rows))

		sm.populateList()
		assert.Zero(t, gtktest.CountAlive(rows), "repopulating releases the previous rows")
		assert.Nil(t, sm.scrollTickCallback)
		assert.NotSame(t, refs, sm.sessionRows["yesterday"])
		assert.False(t, sm.correctRowAfterLayout("yesterday", refs.row), "a stale correction stops early")
		assert.Equal(t, 1, sm.selectedIndex)
		assert.Equal(t, sm.sessionToListRow[1], selectedRowIndex(sm.listBox))

		sm.restoreExpandedSession(sm.expandedSession)
		assert.True(t, sm.sessionRows["yesterday"].details.GetVisible())
		sm.toggleExpanded()
		assert.False(t, sm.sessionRows["yesterday"].details.GetVisible())
		sm.toggleExpanded()
		assert.True(t, sm.sessionRows["yesterday"].details.GetVisible())
		sm.selectNext()
		assert.Equal(t, sm.sessionToListRow[2], selectedRowIndex(sm.listBox))

		rows = watchRows(t, sm.listBox)
		sm.populateList()
		assert.Zero(t, gtktest.CountAlive(rows), "rows with built details are released")
	})
}

func TestGTKSessionManagerReleasesRowsOnHide(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		sm := openSessionManagerForReleaseTest(ctx)
		defer sm.Destroy()
		sm.toggleExpanded()
		rows := watchRows(t, sm.listBox)

		sm.Hide(ctx)
		assert.Zero(t, gtktest.CountAlive(rows))
		assert.Empty(t, sm.sessionRows)
		assert.Nil(t, sm.scrollTickCallback)
	})
}

func TestGTKSessionManagerReleasesRowsOnDestroy(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		sm := openSessionManagerForReleaseTest(context.Background())
		sm.toggleExpanded()
		rows := watchRows(t, sm.listBox)

		sm.Destroy()
		sm.Destroy()
		assert.Zero(t, gtktest.CountAlive(rows))
		assert.Empty(t, sm.sessionRows)
		assert.Nil(t, sm.scrollTickCallback)
	})
}
