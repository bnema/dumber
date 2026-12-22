package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
	portmocks "bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/component"
	"bnema.dev/dumber/internal/ui/coordinator"
)

type sessionTransitionFixture struct {
	app      *App
	window   *browserWindow
	sessions *portmocks.MockBrowserSessionWindows
	saves    *portmocks.MockSnapshotService
	sched    *residencyFakeScheduler
	quits    *int
	posted   []func()
	// settled holds the callback of each reported last-window close.
	settled []func()
	// tabsAtClose holds the tab count a final snapshot would capture.
	tabsAtClose []int
}

// newSessionTransitionFixture opens one window with one tab.
func newSessionTransitionFixture(t *testing.T, timeout time.Duration) *sessionTransitionFixture {
	t.Helper()
	ctl, _, sched, quits := newResidencyTestController(timeout)
	f := &sessionTransitionFixture{
		window:   &browserWindow{id: "w1", tabs: entity.NewTabList()},
		sessions: portmocks.NewMockBrowserSessionWindows(t),
		saves:    portmocks.NewMockSnapshotService(t),
		sched:    sched,
		quits:    quits,
	}
	ctl.SetDispatchToGTK(func(fn func()) { f.posted = append(f.posted, fn) })
	f.saves.EXPECT().MarkDirty().Maybe()
	f.app = &App{
		deps:            &Dependencies{SessionWindows: f.sessions},
		residency:       ctl,
		snapshotService: f.saves,
		tabs:            entity.NewTabList(),
		tabsUC:          usecase.NewManageTabsUseCase(func() string { return "id" }, nil),
		browserWindows:  map[string]*browserWindow{},
		windowForTab:    map[entity.TabID]*browserWindow{},
		workspaceViews:  map[entity.TabID]*component.WorkspaceView{},
	}
	f.app.initTabCoordinator(context.Background())
	f.app.registerBrowserWindow(f.window)
	f.window.tabs.Add(entity.NewTab("tab", "ws", entity.NewPane("pane")))
	f.window.tabs.SetActive("tab")
	return f
}

func (f *sessionTransitionFixture) snapshotTabs() int {
	windows, _ := f.app.GetWindowSnapshotState()
	count := 0
	for _, w := range windows {
		count += w.Tabs.Count()
	}
	return count
}

// expectClose accepts one session end; later reports find nothing left to end.
func (f *sessionTransitionFixture) expectClose() {
	f.sessions.EXPECT().LastWindowClosing(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, settled func()) bool {
			if len(f.settled) > 0 {
				return false
			}
			f.settled = append(f.settled, settled)
			f.tabsAtClose = append(f.tabsAtClose, f.snapshotTabs())
			return true
		})
}

func (f *sessionTransitionFixture) runPosted() {
	posted := f.posted
	f.posted = nil
	for _, fn := range posted {
		fn()
	}
}

func (f *sessionTransitionFixture) closeLastTab(t *testing.T) {
	t.Helper()
	require.NoError(t, f.app.tabCoord.Close(context.Background(), coordinator.TabTarget{Tabs: f.window.tabs}))
}

// lastWindowCloses lists the ways to close the only window of the fixture.
var lastWindowCloses = map[string]func(*testing.T, *sessionTransitionFixture){
	"window close": func(_ *testing.T, f *sessionTransitionFixture) { f.app.removeBrowserWindow("w1") },
	"last tab":     func(t *testing.T, f *sessionTransitionFixture) { f.closeLastTab(t) },
	"window.close": func(_ *testing.T, f *sessionTransitionFixture) {
		f.app.closeAdoptedPopupTab(context.Background(), f.window, "tab")
	},
}

func TestSessionTransitions_LastWindowCloseSeesItsTabs(t *testing.T) {
	for name, closeWindow := range lastWindowCloses {
		t.Run(name, func(t *testing.T) {
			f := newSessionTransitionFixture(t, time.Minute)
			f.expectClose()

			closeWindow(t, f)
			require.Empty(t, f.app.browserWindows)
			require.Equal(t, []int{1}, f.tabsAtClose, "the session ends once, while the tab exists")

			require.Empty(t, f.sched.scheduled, "expiry waits for the session to settle")
			f.settled[0]()
			require.Empty(t, f.sched.scheduled, "settling is handled on the GTK thread")
			f.runPosted()
			require.Len(t, f.sched.scheduled, 1)
			f.app.residency.OnTimerFired(f.sched.generations[0])
			require.Equal(t, 1, *f.quits)
		})
	}
}

// Quitting stops every later save, so it must not be reported while the process may go on.
func TestSessionTransitions_NoCaptureWithoutResidencyWhileRunning(t *testing.T) {
	t.Run("another window is open", func(t *testing.T) {
		f := newSessionTransitionFixture(t, 0)
		f.app.registerBrowserWindow(&browserWindow{id: "w2", tabs: entity.NewTabList()})
		f.closeLastTab(t)
		f.sessions.AssertNotCalled(t, "Quitting", mock.Anything)
	})
	t.Run("the window was never registered", func(t *testing.T) {
		f := newSessionTransitionFixture(t, 0)
		delete(f.app.browserWindows, "w1")
		f.app.cleanupCreatedBrowserWindows([]*browserWindow{{id: "restored", tabs: entity.NewTabList()}})
		f.sessions.AssertNotCalled(t, "Quitting", mock.Anything)
	})
	t.Run("the window could not be created", func(t *testing.T) {
		f := newSessionTransitionFixture(t, 0)
		delete(f.app.browserWindows, "w1")
		f.app.browserWindowFactory = func(context.Context, string) (*browserWindow, error) {
			return nil, errors.New("no display")
		}
		_, err := f.app.createBrowserWindow(context.Background(), "")
		require.Error(t, err)
		f.sessions.AssertNotCalled(t, "Quitting", mock.Anything)
	})
}

func TestSessionTransitions_OtherWindowKeepsSession(t *testing.T) {
	f := newSessionTransitionFixture(t, time.Minute)
	f.app.registerBrowserWindow(&browserWindow{id: "w2", tabs: entity.NewTabList()})
	f.closeLastTab(t)
	f.sessions.AssertNotCalled(t, "LastWindowClosing", mock.Anything, mock.Anything)
}

func TestSessionTransitions_ReopenBeforeSettled(t *testing.T) {
	f := newSessionTransitionFixture(t, time.Minute)
	f.expectClose()
	f.app.removeBrowserWindow("w1")

	f.app.browserWindowFactory = func(context.Context, string) (*browserWindow, error) {
		f.sessions.AssertNumberOfCalls(t, "WindowOpening", 1)
		return &browserWindow{id: "w2"}, nil
	}
	f.sessions.EXPECT().WindowOpening(mock.Anything).Once()
	reopened, err := f.app.createEmptyBrowserWindow(context.Background())
	require.NoError(t, err)
	require.Same(t, reopened, f.app.browserWindows["w2"])
	_, err = f.app.createBrowserWindow(context.Background(), "")
	require.NoError(t, err, "a further window joins the session")

	f.settled[0]()
	f.runPosted()
	require.Empty(t, f.sched.scheduled, "settling the old session arms nothing under an open window")
}

func TestSessionTransitions_FailedWindowCreationEndsSession(t *testing.T) {
	f := newSessionTransitionFixture(t, time.Minute)
	delete(f.app.browserWindows, "w1") // As before the first window of the process.
	f.app.residency.SetWindowCount(0)
	f.expectClose()
	f.sessions.EXPECT().WindowOpening(mock.Anything).Once()
	f.app.browserWindowFactory = func(context.Context, string) (*browserWindow, error) {
		return nil, errors.New("no display")
	}
	require.Error(t, f.app.openInitialBrowserWindowShell(context.Background(), ""))
	require.False(t, f.app.residencyShouldQuitAfterLastWindow())
	require.Len(t, f.settled, 1)

	before := len(f.sched.scheduled)
	f.settled[0]()
	f.runPosted()
	require.Len(t, f.sched.scheduled, before+1, "the process still expires")
}

func TestSessionTransitions_UnregisteredWindowEndsSession(t *testing.T) {
	f := newSessionTransitionFixture(t, time.Minute)
	delete(f.app.browserWindows, "w1")
	f.expectClose()
	// A restore that fails after creating its first window.
	f.app.cleanupCreatedBrowserWindows([]*browserWindow{{id: "restored", tabs: entity.NewTabList()}})
	require.Len(t, f.settled, 1)
}

func TestSessionTransitions_QuitIsReportedWithoutResidency(t *testing.T) {
	for _, timeout := range []time.Duration{0, time.Minute} {
		f := newSessionTransitionFixture(t, timeout)
		f.sessions.EXPECT().Quitting(mock.Anything).Run(func(context.Context) {
			f.tabsAtClose = append(f.tabsAtClose, f.snapshotTabs())
		}).Once()
		f.app.noteQuitting()
		require.Equal(t, []int{1}, f.tabsAtClose)

		f.app.snapshotService = rotatingSnapshots{f.saves, portmocks.NewMockSessionSnapshots(t)}
		f.sessions.EXPECT().BindSnapshots(f.app.snapshotService).Once()
		f.app.bindSessionSnapshots()
	}
}

// rotatingSnapshots combines both snapshot ports, as the real service does.
type rotatingSnapshots struct {
	port.SnapshotService
	rotation port.SessionSnapshots
}

func (s rotatingSnapshots) Seal(id entity.SessionID) port.SealedSnapshot { return s.rotation.Seal(id) }
func (s rotatingSnapshots) Unseal()                                      { s.rotation.Unseal() }

// Stop returns at once only when the session is already sealed: before that, it waits
// for a running save, which may need the calling thread.
func TestOnShutdown_SealsSessionBeforeStoppingSnapshots(t *testing.T) {
	f := newSessionTransitionFixture(t, 0)
	quitting := f.sessions.EXPECT().Quitting(mock.Anything).Once()
	f.saves.EXPECT().Stop(mock.Anything).Return(nil).Once().NotBefore(quitting)
	app := &App{deps: f.app.deps, snapshotService: f.saves, cancel: func(error) {}}
	app.onShutdown(context.Background())
}

// With timeout 0 the process quits with its last window: no session transition is
// reported, and the session is captured for the quit while its tabs still exist.
func TestSessionTransitions_DisabledResidencyKeepsExitPath(t *testing.T) {
	for name, closeWindow := range lastWindowCloses {
		t.Run(name, func(t *testing.T) {
			f := newSessionTransitionFixture(t, 0)
			f.app.bindSessionSnapshots()
			f.sessions.EXPECT().Quitting(mock.Anything).Run(func(context.Context) {
				f.tabsAtClose = append(f.tabsAtClose, f.snapshotTabs())
			})
			closeWindow(t, f)
			require.NotEmpty(t, f.tabsAtClose)
			require.Equal(t, 1, f.tabsAtClose[0], "only the first capture is kept")
			require.Equal(t, 1, *f.quits)
			require.Empty(t, f.posted)
			require.Empty(t, f.sched.scheduled)
			require.Zero(t, f.snapshotTabs())
			if name != "window close" {
				f.saves.AssertCalled(t, "MarkDirty")
			}
		})
	}
}
