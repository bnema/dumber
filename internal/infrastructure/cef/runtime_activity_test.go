package cef

import (
	"context"
	"sync"
	"testing"

	"bnema.dev/dumber/internal/application/port"
	purecef "bnema.dev/purego-cef/cef"
	cefmocks "bnema.dev/purego-cef/cef/mocks"
	"github.com/stretchr/testify/require"
)

func TestRuntimeActivityTrackerStartsQuiescent(t *testing.T) {
	tracker := NewRuntimeActivityTracker()
	require.True(t, tracker.Snapshot().Quiescent())
}

func TestRuntimeActivityTrackerCreationLifecycle(t *testing.T) {
	tracker := NewRuntimeActivityTracker()
	tracker.NoteCreationAccepted()
	require.Equal(t, 1, tracker.Snapshot().PendingCreations)
	require.False(t, tracker.Snapshot().Quiescent())

	tracker.NoteCreationResolved()
	require.True(t, tracker.Snapshot().Quiescent())

	// Over-resolution clamps instead of going negative.
	tracker.NoteCreationResolved()
	require.Equal(t, 0, tracker.Snapshot().PendingCreations)
}

func TestRuntimeActivityTrackerViewLifecycle(t *testing.T) {
	tracker := NewRuntimeActivityTracker()
	tracker.NoteViewRegistered()
	tracker.NoteViewRegistered()
	require.Equal(t, 2, tracker.Snapshot().ActiveViews)

	tracker.NoteCleanupScheduled()
	tracker.NoteViewUnregistered()
	snapshot := tracker.Snapshot()
	require.Equal(t, 1, snapshot.ActiveViews)
	require.Equal(t, 1, snapshot.PendingCleanup)
	require.False(t, snapshot.Quiescent())

	tracker.NoteCleanupCompleted()
	tracker.NoteCleanupScheduled()
	tracker.NoteViewUnregistered()
	tracker.NoteCleanupCompleted()
	require.True(t, tracker.Snapshot().Quiescent())
}

func TestRuntimeActivityTrackerDownloads(t *testing.T) {
	tracker := NewRuntimeActivityTracker()

	// Same filename on two browsers are distinct owners.
	tracker.NoteDownloadStarted(7, 100)
	tracker.NoteDownloadStarted(9, 100)
	require.Equal(t, 2, tracker.Snapshot().ActiveDownloads)

	// Progress without a start never creates work.
	tracker.NoteDownloadProgress(7, 999)
	require.Equal(t, 2, tracker.Snapshot().ActiveDownloads)

	// Terminal resolves only the exact owner sharing the CEF download ID.
	tracker.NoteDownloadTerminal(7, 100)
	require.Equal(t, 1, tracker.Snapshot().ActiveDownloads)

	tracker.NoteDownloadTerminal(9, 100)
	require.Equal(t, 0, tracker.Snapshot().ActiveDownloads)

	// Duplicate terminals are idempotent; unknown owners change nothing.
	tracker.NoteDownloadTerminal(9, 100)
	tracker.NoteDownloadTerminal(7, 424242)
	require.True(t, tracker.Snapshot().Quiescent())
}

func TestRuntimeActivityTrackerDropBrowser(t *testing.T) {
	tracker := NewRuntimeActivityTracker()
	tracker.NoteDownloadStarted(7, 100)
	tracker.NoteDownloadStarted(9, 200)
	tracker.DropBrowser(7)
	snapshot := tracker.Snapshot()
	require.Equal(t, 1, snapshot.ActiveDownloads)

	tracker.NoteDownloadTerminal(9, 200)
	require.True(t, tracker.Snapshot().Quiescent())

	// Dropping an unknown browser notifies nobody and changes nothing.
	tracker.DropBrowser(12345)
	require.True(t, tracker.Snapshot().Quiescent())
}

func TestRuntimeActivityTrackerSubscribeSequenced(t *testing.T) {
	tracker := NewRuntimeActivityTracker()
	var mu sync.Mutex
	var seen []port.RuntimeActivitySnapshot
	unsubscribe := tracker.Subscribe(func(snapshot port.RuntimeActivitySnapshot) {
		mu.Lock()
		seen = append(seen, snapshot)
		mu.Unlock()
	})
	// Initial delivery is synchronous and quiescent.
	mu.Lock()
	require.Len(t, seen, 1)
	require.True(t, seen[0].Quiescent())
	mu.Unlock()

	tracker.NoteCreationAccepted()
	tracker.NoteCreationResolved()
	unsubscribe()
	tracker.NoteViewRegistered()

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 3, "unsubscribe stops delivery")
	require.Equal(t, 1, seen[1].PendingCreations)
	require.True(t, seen[2].Quiescent())
}

func TestRuntimeActivitySettlesAfterViewClose(t *testing.T) {
	engine := &Engine{ctx: context.Background(), activity: NewRuntimeActivityTracker()}
	host := &stubBrowserHost{}
	wv := &WebView{ctx: context.Background(), engine: engine, viewBridge: &Cef2gtkAdapter{}, host: host, gtkDispatch: func(fn func()) { fn() }}
	engine.registerWebView(wv)

	wv.Destroy()
	require.True(t, host.closeBrowserCalled)
	require.False(t, engine.activity.Snapshot().Quiescent(), "the native close is still outstanding")

	var early []bool
	engine.activity.Subscribe(func(snapshot port.RuntimeActivitySnapshot) {
		early = append(early, snapshot.Quiescent())
	})
	(&handlerSet{wv: wv}).OnBeforeClose(nil)

	require.True(t, engine.activity.Snapshot().Quiescent(), "a closed view must not keep the runtime busy")
	require.NotContains(t, early[:len(early)-1], true, "quiescence must wait for the bridge teardown")
}

// queueCEFTasks captures posted CEF UI tasks; run executes the queued ones.
func queueCEFTasks(t *testing.T, postResult int32) (run func()) {
	t.Helper()
	prevNew, prevPost := cefNewTask, cefPostTask
	t.Cleanup(func() { cefNewTask, cefPostTask = prevNew, prevPost })
	var queue []purecef.Task
	cefNewTask = func(task purecef.Task) purecef.Task { return task }
	cefPostTask = func(id purecef.ThreadID, task purecef.Task) int32 {
		require.Equal(t, purecef.ThreadIDTidUi, id)
		if postResult == 1 {
			queue = append(queue, task)
		}
		return postResult
	}
	return func() {
		pending := queue
		queue = nil
		for _, task := range pending {
			task.Execute()
		}
	}
}

func newActivityTestView(engine *Engine) *WebView {
	return &WebView{
		id: 1, ctx: context.Background(), engine: engine, viewBridge: &Cef2gtkAdapter{},
		gtkDispatch: func(fn func()) { fn() },
	}
}

func newActivityTestBrowser(t *testing.T, id int32) *cefmocks.MockBrowser {
	t.Helper()
	browser := cefmocks.NewMockBrowser(t)
	browser.EXPECT().GetIdentifier().Return(id).Maybe()
	return browser
}

func TestRuntimeActivityViewDestroyedBeforeCreationClosesBrowser(t *testing.T) {
	run := queueCEFTasks(t, 1)
	engine := &Engine{ctx: context.Background(), activity: NewRuntimeActivityTracker()}
	wv := newActivityTestView(engine)
	engine.activity.NoteCreationAccepted()
	wv.Destroy()

	host := &stubBrowserHost{}
	browser := newActivityTestBrowser(t, 7)
	handlers := &handlerSet{wv: wv}
	handlers.finishAfterCreated(browser, host, afterCreatedState{})
	require.Zero(t, host.closeBrowserCalls, "CEF still uses the browser during OnAfterCreated")
	require.False(t, engine.activity.Snapshot().Quiescent())

	run()
	run()
	require.Equal(t, 1, host.closeBrowserCalls)

	handlers.OnBeforeClose(browser)
	require.True(t, engine.activity.Snapshot().Quiescent())
}

func TestPostCloseCreatedBrowserNeverClosesInlineWhenPostFails(t *testing.T) {
	run := queueCEFTasks(t, 0)
	host := &stubBrowserHost{}
	(&WebView{ctx: context.Background()}).postCloseCreatedBrowser(host, 7)
	run()
	require.Zero(t, host.closeBrowserCalls)
}

func TestDuplicatePopupBrowserCloseLeavesLiveViewUntouched(t *testing.T) {
	run := queueCEFTasks(t, 1)
	engine := &Engine{ctx: context.Background(), activity: NewRuntimeActivityTracker()}
	liveHost, duplicateHost := &stubBrowserHost{}, &stubBrowserHost{}
	live, duplicate := newActivityTestBrowser(t, 7), newActivityTestBrowser(t, 8)
	duplicate.EXPECT().GetHost().Return(duplicateHost).Once()

	wv := newActivityTestView(engine)
	wv.browser, wv.host = live, liveHost
	closed := 0
	wv.closeCallbacks = []func(){func() { closed++ }}
	engine.registerWebView(wv)
	engine.bindBrowserWebView(live, wv)
	engine.activity.NoteDownloadStarted(8, 1)
	handlers := &handlerSet{wv: wv}

	engine.activity.NoteCreationAccepted()
	handlers.OnAfterCreated(duplicate)
	require.Zero(t, duplicateHost.closeBrowserCalls)
	run()
	require.Equal(t, 1, duplicateHost.closeBrowserCalls)
	require.Zero(t, liveHost.closeBrowserCalls)
	handlers.OnBeforeClose(duplicate)

	require.Equal(t, port.RuntimeActivitySnapshot{ActiveViews: 1}, engine.activity.Snapshot())
	require.Equal(t, 1, engine.activeWebViewCount())
	require.Equal(t, purecef.BrowserHost(liveHost), wv.host)
	require.Zero(t, closed)

	handlers.OnBeforeClose(live)
	require.True(t, engine.activity.Snapshot().Quiescent())
	require.Equal(t, 1, closed)
}

func TestUnregisterWebViewIgnoresUnregisteredView(t *testing.T) {
	engine := &Engine{ctx: context.Background(), activity: NewRuntimeActivityTracker()}
	engine.registerWebView(&WebView{id: 1})

	engine.unregisterWebView(&WebView{id: 2}, 9)

	require.Equal(t, 1, engine.activeWebViewCount())
	require.Equal(t, 1, engine.activity.Snapshot().ActiveViews)
}
