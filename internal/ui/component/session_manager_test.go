package component

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSessionIndexByID(t *testing.T) {
	sessions := []entity.SessionInfo{
		{Session: &entity.Session{ID: "first"}},
		{},
		{Session: &entity.Session{ID: "second"}},
	}
	assert.Equal(t, 0, sessionIndexByID(sessions, "first"))
	assert.Equal(t, 2, sessionIndexByID(sessions, "second"))
	assert.Equal(t, -1, sessionIndexByID(sessions, "deleted"))
	assert.Equal(t, -1, sessionIndexByID(sessions, ""))
}

func sessionInfosForLifecycleTest(ids ...entity.SessionID) []entity.SessionInfo {
	infos := make([]entity.SessionInfo, 0, len(ids))
	for _, id := range ids {
		infos = append(infos, entity.SessionInfo{Session: &entity.Session{ID: id}})
	}
	return infos
}

func TestDecideSessionReload(t *testing.T) {
	tests := []struct {
		name              string
		next              []entity.SessionInfo
		request           sessionLoadRequest
		selectedIndex     int
		selectedID        entity.SessionID
		selectionRevision uint64
		expandedID        entity.SessionID
		want              sessionReloadDecision
	}{
		{
			name:       "fresh show selects first and clears expansion",
			next:       sessionInfosForLifecycleTest("a", "b"),
			request:    sessionLoadRequest{fresh: true},
			selectedID: "b", expandedID: "b", want: sessionReloadDecision{selectedIndex: 0},
		},
		{
			name:    "fresh show with no sessions",
			request: sessionLoadRequest{fresh: true}, selectedID: "a", expandedID: "a",
			want: sessionReloadDecision{selectedIndex: -1},
		},
		{
			name:       "selected and expanded IDs differ and both survive",
			next:       sessionInfosForLifecycleTest("a", "c", "b"),
			request:    sessionLoadRequest{deletedIndex: 2, selectionRevision: 4},
			selectedID: "a", selectionRevision: 4, expandedID: "c",
			want: sessionReloadDecision{selectedIndex: 0, expandedSession: "c"},
		},
		{
			name:       "deleted middle selects successor",
			next:       sessionInfosForLifecycleTest("a", "c"),
			request:    sessionLoadRequest{deletedIndex: 1, selectionRevision: 4},
			selectedID: "b", selectionRevision: 4, expandedID: "b",
			want: sessionReloadDecision{selectedIndex: 1},
		},
		{
			name:       "deleted last selects previous",
			next:       sessionInfosForLifecycleTest("a", "b"),
			request:    sessionLoadRequest{deletedIndex: 2, selectionRevision: 4},
			selectedID: "c", selectionRevision: 4,
			want: sessionReloadDecision{selectedIndex: 1},
		},
		{
			name:       "deleted only session clears selection and expansion",
			request:    sessionLoadRequest{deletedIndex: 0, selectionRevision: 4},
			selectedID: "a", selectionRevision: 4, expandedID: "a",
			want: sessionReloadDecision{selectedIndex: -1},
		},
		{
			name:       "selection moved during deletion is preserved",
			next:       sessionInfosForLifecycleTest("a", "c"),
			request:    sessionLoadRequest{deletedIndex: 1, selectionRevision: 4},
			selectedID: "c", selectionRevision: 5, expandedID: "a",
			want: sessionReloadDecision{selectedIndex: 1, expandedSession: "a"},
		},
		{
			name:          "deletion from an earlier opening keeps the new selection",
			next:          sessionInfosForLifecycleTest("a", "c", "d"),
			request:       sessionLoadRequest{deletedIndex: 0, selectionRevision: 4},
			selectedIndex: 3, selectedID: "d", selectionRevision: 6,
			want: sessionReloadDecision{selectedIndex: 2},
		},
		{
			name:          "deletion from an earlier opening before the first list arrives",
			next:          sessionInfosForLifecycleTest("a", "c"),
			request:       sessionLoadRequest{deletedIndex: 1, selectionRevision: 4},
			selectedIndex: -1, selectionRevision: 6,
			want: sessionReloadDecision{selectedIndex: 0},
		},
		{
			name:       "deleted expansion is cleared without changing selected session",
			next:       sessionInfosForLifecycleTest("a", "c"),
			request:    sessionLoadRequest{deletedIndex: 1, selectionRevision: 4},
			selectedID: "a", selectionRevision: 4, expandedID: "b",
			want: sessionReloadDecision{selectedIndex: 0},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := decideSessionReload(tt.next, tt.request, tt.selectedIndex, tt.selectedID, tt.selectionRevision, tt.expandedID)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSessionLoadIsCurrent(t *testing.T) {
	for _, tt := range []struct {
		name       string
		generation uint64
		current    uint64
		visible    bool
		destroyed  bool
		want       bool
	}{
		{name: "current visible load", generation: 2, current: 2, visible: true, want: true},
		{name: "stale generation", generation: 1, current: 2, visible: true},
		{name: "future generation", generation: 3, current: 2, visible: true},
		{name: "hidden modal", generation: 2, current: 2, visible: false},
		{name: "destroyed modal", generation: 2, current: 2, visible: true, destroyed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionLoadIsCurrent(tt.generation, tt.current, tt.visible, tt.destroyed))
		})
	}
}

func TestRestoreExpandedSessionDoesNotChangeSelection(t *testing.T) {
	sm := &SessionManager{
		sessions:      sessionInfosForLifecycleTest("selected", "expanded"),
		selectedIndex: 0,
		visible:       true,
	}
	sm.restoreExpandedSession("missing")
	assert.Equal(t, 0, sm.selectedIndex, "an unavailable expansion must not alter selection")

	// A present expanded ID with no populated GTK refs returns before widget access.
	sm.restoreExpandedSession("expanded")
	assert.Equal(t, 0, sm.selectedIndex)
}

func TestSessionManagerCancelsObsoleteLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var started, canceled atomic.Int32
		repo := repomocks.NewMockSessionRepository(t)
		repo.EXPECT().GetRecent(mock.Anything, mock.Anything).RunAndReturn(
			func(ctx context.Context, _ int) ([]*entity.Session, error) {
				started.Add(1)
				<-ctx.Done()
				canceled.Add(1)
				return nil, ctx.Err()
			})
		sm := &SessionManager{
			ctx:            t.Context(),
			visible:        true,
			listSessionsUC: usecase.NewListSessionsUseCase(repo, repomocks.NewMockSessionStateRepository(t)),
		}

		sm.startSessionLoad(sessionLoadRequest{fresh: true})
		synctest.Wait()
		require.EqualValues(t, 1, started.Load())
		require.Zero(t, canceled.Load(), "the current load keeps running")

		sm.startSessionLoad(sessionLoadRequest{fresh: true})
		synctest.Wait()
		require.EqualValues(t, 2, started.Load())
		require.EqualValues(t, 1, canceled.Load(), "a newer load stops the previous one")

		sm.Destroy()
		synctest.Wait()
		require.EqualValues(t, 2, canceled.Load(), "destroying the modal stops its load")
	})
}

func TestSessionManagerDestroyIdempotentWithoutWidgets(t *testing.T) {
	sm := &SessionManager{visible: true, selectedIndex: 2, loadGeneration: 4}
	sm.Destroy()
	assert.True(t, sm.destroyed)
	assert.False(t, sm.visible)
	assert.Equal(t, 5, int(sm.loadGeneration))
	generation := sm.loadGeneration
	sm.Destroy()
	assert.Equal(t, generation, sm.loadGeneration)
	assert.False(t, sessionLoadIsCurrent(4, sm.loadGeneration, sm.visible, sm.destroyed))
}

func TestSessionManagerClearSessionListLocked(t *testing.T) {
	sm := &SessionManager{
		sessions:         sessionInfosForLifecycleTest("a", "b"),
		selectedIndex:    1,
		expandedSession:  "b",
		sessionToListRow: []int{0, 2},
		listRowToSession: []int{-1, 0, 1},
		sessionRows:      map[entity.SessionID]*sessionRowRefs{"a": {}},
	}
	sm.clearSessionListLocked()
	assert.Nil(t, sm.sessions)
	assert.Equal(t, -1, sm.selectedIndex)
	assert.Nil(t, sm.sessionToListRow)
	assert.Nil(t, sm.listRowToSession)
	assert.Empty(t, sm.expandedSession)
	assert.NotNil(t, sm.sessionRows)
	assert.Empty(t, sm.sessionRows)
}

func TestSessionManagerHideClearsListWithoutWidgets(t *testing.T) {
	sm := &SessionManager{
		ctx:              t.Context(),
		visible:          true,
		sessions:         sessionInfosForLifecycleTest("a"),
		selectedIndex:    0,
		sessionToListRow: []int{0},
		listRowToSession: []int{0},
	}
	sm.Hide(t.Context())
	assert.False(t, sm.visible)
	assert.Nil(t, sm.sessions)
	assert.Equal(t, -1, sm.selectedIndex)
	assert.Nil(t, sm.sessionToListRow)
	assert.Nil(t, sm.listRowToSession)
	generation := sm.loadGeneration
	sm.startSessionLoad(sessionLoadRequest{})
	assert.Equal(t, generation, sm.loadGeneration, "hidden modal does not start a reload")
}

func TestSessionManagerOpenSelectedCapturesIDBeforeHide(t *testing.T) {
	var opened entity.SessionID
	sm := &SessionManager{
		ctx:           t.Context(),
		visible:       true,
		sessions:      sessionInfosForLifecycleTest("restore-me"),
		selectedIndex: 0,
		onOpen:        func(id entity.SessionID) { opened = id },
	}
	sm.openSelected()
	assert.Equal(t, entity.SessionID("restore-me"), opened)
	assert.Nil(t, sm.sessions)
	assert.Equal(t, -1, sm.selectedIndex)
}

func TestSessionManagerOpenCurrentSessionShowsAlreadyOpen(t *testing.T) {
	ctx := context.Background()
	notified := false
	sm := &SessionManager{
		ctx:           ctx,
		sessions:      []entity.SessionInfo{{Session: &entity.Session{ID: "current"}, IsCurrent: true}},
		selectedIndex: 0,
		onOpen:        func(entity.SessionID) { t.Fatal("current session must not be restored") },
		onToast: func(got context.Context, message string, level ToastLevel) {
			notified = true
			require.Equal(t, ctx, got)
			require.Equal(t, "Session already open", message)
			require.Equal(t, ToastWarning, level)
		},
	}
	sm.openSelected()
	require.True(t, notified)
}
