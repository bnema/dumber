package ui

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/ui/component"
)

const reopenStartupURL = "https://startup.example"

type reopenFixture struct {
	*sessionTransitionFixture
	release chan error  // Ends AwaitSettled.
	main    chan func() // GTK thread queue.
	views   int
	failAt  int
}

// newReopenFixture is an idle process with auto-restore on. The closed session had
// two windows with one tab each.
func newReopenFixture(t *testing.T) *reopenFixture {
	t.Helper()
	f := &reopenFixture{
		sessionTransitionFixture: newSessionTransitionFixture(t, time.Minute),
		release:                  make(chan error, 2),
		main:                     make(chan func(), 2),
	}
	f.expectClose()
	f.app.removeBrowserWindow("w1")
	f.sessions.EXPECT().WindowOpening(mock.Anything).Maybe()
	f.sessions.EXPECT().AwaitSettled(mock.Anything).RunAndReturn(func(context.Context) error { return <-f.release }).Maybe()

	ended := time.Now()
	var windows []entity.WindowTabListState
	for i := range 2 {
		tabs := entity.NewTabList()
		pane := entity.NewPane("pane")
		pane.URI = fmt.Sprintf("https://saved-%d.example", i)
		tabs.Add(entity.NewTab("tab", "ws", pane))
		windows = append(windows, entity.WindowTabListState{Tabs: tabs})
	}
	sessions := repomocks.NewMockSessionRepository(t)
	sessions.EXPECT().GetRecentBrowser(mock.Anything, entity.BrowserProfileDefault, mock.Anything).
		Return([]*entity.Session{{ID: "closed", Type: entity.SessionTypeBrowser, EndedAt: &ended}}, nil).Maybe()
	states := repomocks.NewMockSessionStateRepository(t)
	states.EXPECT().GetSnapshot(mock.Anything, entity.SessionID("closed")).
		Return(entity.SnapshotFromWindowTabLists("closed", windows, 1, ended), nil).Maybe()
	current := portmocks.NewMockCurrentSessionProvider(t)
	current.EXPECT().CurrentSessionID().Return("new").Maybe()
	sessions.EXPECT().ListActiveBrowser(mock.Anything).Return(nil, nil).Maybe()
	f.app.deps.AutoRestoreUC = usecase.NewAutoRestoreSessionUseCase(f.sessions, current,
		usecase.NewCleanupSessionsUseCase(sessions, nil, portmocks.NewMockSessionLeaseStore(t)),
		usecase.NewGetLastRestorableSessionUseCase(sessions, states), entity.BrowserProfileDefault)

	cfg := &config.Config{}
	cfg.Session.AutoRestore = true
	cfg.Workspace.StartupURL = reopenStartupURL
	f.app.runtimeConfig = runtimeConfigStateForTest(cfg)
	f.app.postOnMainThread = func(_ string, fn func()) { f.main <- fn }
	count, ids := 0, 0
	f.app.tabsUC = usecase.NewManageTabsUseCase(func() string { ids++; return fmt.Sprintf("id-%d", ids) }, nil)
	f.app.initTabCoordinator(context.Background())
	f.app.browserWindowFactory = func(context.Context, string) (*browserWindow, error) {
		count++
		return &browserWindow{id: fmt.Sprintf("reopened-%d", count)}, nil
	}
	f.app.workspaceViewCreateOverride = func(_ context.Context, tab *entity.Tab) bool {
		f.views++
		if f.views == f.failAt {
			return false
		}
		f.app.workspaceViews[tab.ID] = &component.WorkspaceView{}
		return true
	}
	return f
}

func (f *reopenFixture) open(t *testing.T, url string) {
	t.Helper()
	require.NoError(t, f.app.OpenFreshWindow(context.Background(), url))
}

func (f *reopenFixture) urls() []string {
	var urls []string
	for _, id := range f.app.browserWindowOrder {
		for _, tab := range f.app.browserWindows[id].tabs.Tabs {
			for _, pane := range tab.Workspace.AllPanes() {
				urls = append(urls, pane.URI)
			}
		}
	}
	return urls
}

func TestReopen_RestoresLastSessionWithoutBlockingTheWindow(t *testing.T) {
	f := newReopenFixture(t)
	f.open(t, reopenStartupURL)
	require.Equal(t, []string{"reopened-1"}, f.app.browserWindowOrder, "the window is open before the session is settled")
	require.Empty(t, f.urls())

	f.release <- nil
	(<-f.main)()
	require.Equal(t, []string{"reopened-1", "reopened-2"}, f.app.browserWindowOrder)
	require.Equal(t, []string{"https://saved-0.example", "https://saved-1.example"}, f.urls())
	require.Equal(t, "reopened-2", f.app.lastFocusedWindowID)
}

func TestReopen_ExplicitURLOpensWithoutRestoring(t *testing.T) {
	f := newReopenFixture(t)
	f.open(t, "https://clicked.example")
	require.Equal(t, []string{"https://clicked.example"}, f.urls())
	require.Empty(t, f.main)
}

func TestReopen_AutoRestoreOffOpensStartupPage(t *testing.T) {
	f := newReopenFixture(t)
	f.app.runtimeConfig = runtimeConfigStateForTest(&config.Config{Workspace: config.WorkspaceConfig{StartupURL: reopenStartupURL}})
	f.open(t, reopenStartupURL)
	require.Equal(t, []string{reopenStartupURL}, f.urls())
}

func TestReopen_FailureOpensNormalWindow(t *testing.T) {
	for name, setup := range map[string]func(*reopenFixture) error{
		"settle":  func(*reopenFixture) error { return errors.New("database is locked") },
		"restore": func(f *reopenFixture) error { f.failAt = 2; return nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newReopenFixture(t)
			result := setup(f)
			f.open(t, reopenStartupURL)
			f.release <- result
			(<-f.main)()
			require.Equal(t, []string{"reopened-1"}, f.app.browserWindowOrder)
			require.Equal(t, []string{reopenStartupURL}, f.urls())
		})
	}
}

func TestReopen_WindowClosedWhileWaiting(t *testing.T) {
	f := newReopenFixture(t)
	f.open(t, reopenStartupURL)
	f.app.removeBrowserWindow("reopened-1")
	f.open(t, reopenStartupURL)

	f.release <- nil
	f.release <- nil
	(<-f.main)()
	(<-f.main)()
	require.Equal(t, []string{"reopened-2", "reopened-3"}, f.app.browserWindowOrder, "only the open window is filled, once")
	require.Equal(t, []string{"https://saved-0.example", "https://saved-1.example"}, f.urls())
}

func TestReopen_SecondLaunchWhileWaitingOpensItsOwnWindow(t *testing.T) {
	f := newReopenFixture(t)
	f.open(t, reopenStartupURL)
	f.open(t, "https://clicked.example")
	f.release <- nil
	(<-f.main)()
	require.ElementsMatch(t, []string{"https://clicked.example", "https://saved-0.example", "https://saved-1.example"}, f.urls())
	require.Len(t, f.app.browserWindows, 3)
}

func TestReopen_TabOpenedWhileWaitingIsKept(t *testing.T) {
	f := newReopenFixture(t)
	f.open(t, reopenStartupURL)
	shell := f.app.browserWindows["reopened-1"]
	_, err := f.app.tabCoord.Create(context.Background(), f.app.ensureTabTargetForBrowserWindow(shell), "https://typed.example")
	require.NoError(t, err)
	f.release <- nil
	(<-f.main)()
	require.Equal(t, []string{"https://typed.example", "https://saved-0.example", "https://saved-1.example"}, f.urls())
}

func TestSessionManagerOpenWaitsForClosingSession(t *testing.T) {
	f := newReopenFixture(t)
	opened := 0
	open := func() { opened++ }
	require.Equal(t, 1, f.app.settlingSessions)
	f.app.afterSessionsSettled(open)
	require.Zero(t, opened)
	f.release <- nil
	(<-f.main)()
	require.Equal(t, 1, opened)

	f.settled[0]()
	f.runPosted()
	f.app.afterSessionsSettled(open)
	require.Equal(t, 2, opened, "nothing to wait for")
}
