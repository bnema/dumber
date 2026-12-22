package cef

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	purecef "bnema.dev/purego-cef/cef"
	cef2gtk "bnema.dev/purego-cef2gtk"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"

	"bnema.dev/dumber/internal/application/dto"
	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/infrastructure/webutil"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/shared/syncdispatch"
)

// Compile-time interface checks.
var (
	_ port.WebView               = (*WebView)(nil)
	_ port.NativeWidgetProvider  = (*WebView)(nil)
	_ port.DevToolsOpener        = (*WebView)(nil)
	_ port.PopupLifecycleCapable = (*WebView)(nil)
	_ port.PopupOpenerCapable    = (*WebView)(nil)
	_ port.ViewportSyncCapable   = (*WebView)(nil)
	_ port.OAuthCallbackCapable  = (*WebView)(nil)
	_ port.PageScrollable        = (*WebView)(nil)
	_ port.PageScrollCanceler    = (*WebView)(nil)
	_ port.AccessibilityEnabler  = (*WebView)(nil)
	_ port.SleepCapable          = (*WebView)(nil)
)

// errDestroyed is returned when an operation is attempted on a destroyed WebView.
var errDestroyed = errors.New("cef: webview is destroyed")

// errNoBrowser is returned when the browser has not been created yet.
var errNoBrowser = errors.New("cef: browser not yet created")

const (
	clipboardSelectionDebounceDelay = 300 * time.Millisecond
	pendingNavigationRetryDelay     = 50 * time.Millisecond
	pendingNavigationMaxRetries     = 80
	nativePopupAttachFallbackDelay  = 250 * time.Millisecond
)

type stoppableTimer interface {
	Stop() bool
}

var cefLoadWatchdogDelays = []time.Duration{
	250 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
}

const (
	cefGTKSyncDispatchTimeout       = 2 * time.Second
	cefGTKSyncDispatchSlowThreshold = 250 * time.Millisecond
	maxPendingPageScroll            = 3200
)

type pageScrollQueue struct {
	mu           sync.Mutex
	commitMu     sync.Mutex
	tapDX        int
	tapDY        int
	heldDX       int
	heldDY       int
	flushPending bool
	generation   uint64

	// beforeExecute is a deterministic test seam for the drain-to-commit
	// boundary. Production leaves it nil.
	beforeExecute func()
}

var (
	cefNewTask          = purecef.NewTask
	cefNewStringVisitor = purecef.NewStringVisitor
	cefPostTask         = purecef.PostTask
	cefPostDelayedTask  = purecef.PostDelayedTask
	cefScheduleAfter    = func(delay time.Duration, fn func()) { time.AfterFunc(delay, fn) }
)

// pageZoomCompensationBridge is the narrow bridge surface Dumber reads the OSR
// page-zoom compensation from. The compensation is owned by purego-cef2gtk's OSR
// geometry contract, so Dumber must never derive it from GTK surface or backing
// geometry itself.
type pageZoomCompensationBridge interface {
	PageZoomCompensation() float64
}

// WebView implements port.WebView using a CEF off-screen browser rendered and
// driven through purego-cef2gtk. Dumber owns browser state and callbacks; the
// bridge owns GTK rendering and input forwarding.
type WebView struct {
	id                        port.WebViewID
	ctx                       context.Context
	engine                    *Engine
	factory                   *WebViewFactory
	browser                   purecef.Browser
	host                      purecef.BrowserHost
	client                    purecef.RawClient // prevent GC from collecting the client before CEF AddRef's it
	viewBridge                *Cef2gtkAdapter
	zoomCompensation          pageZoomCompensationBridge
	popupSurface              *popupBridgeSurface
	nativeWidget              *gtk.Widget
	sleepKeyController        *gtk.EventControllerKey
	sleepKeyPressedCb         func(gtk.EventControllerKey, uint, uint, gdk.ModifierType) bool
	sleepKeyHandlerID         uint
	handlers                  *handlerSet
	findCtrl                  *cefFindController
	profileCleanup            func()
	profileMu                 sync.Mutex
	renderStallMu             sync.Mutex
	renderStallStop           chan struct{}
	renderStallDone           chan struct{}
	renderStallRecoveryLastAt time.Time
	// gpuRecoveryPending marks a view that was hidden during a GPU recovery
	// attempt and must be recovered once it becomes visible. It is guarded by
	// mu, together with effectiveVisible, so deferring and showing are atomic.
	gpuRecoveryPending bool
	// gpuRecoveryGen identifies the latest GPU recovery attempt. Callbacks of
	// older attempts see a stale value and bail.
	gpuRecoveryGen          atomic.Uint64
	latestProfileSnapshot   cef2gtk.ProfileSnapshot
	previousProfileSnapshot cef2gtk.ProfileSnapshot
	latestProfileSnapshotAt time.Time

	removeSizeObserver      func()
	viewportSyncMu          sync.Mutex
	viewportSyncPending     bool
	viewportSyncReason      string
	tooltipText             string
	tooltipSetFunc          func(*string)
	viewportMapFunc         func(gtk.Widget)
	viewportShowFunc        func(gtk.Widget)
	viewportHideFunc        func(gtk.Widget)
	viewportUnmapFunc       func(gtk.Widget)
	viewportRealizeFunc     func(gtk.Widget)
	viewportMapSignalID     uint
	viewportShowSignalID    uint
	viewportHideSignalID    uint
	viewportUnmapSignalID   uint
	viewportRealizeSignalID uint
	viewportResizePulseSeq  atomic.Uint64
	// effectiveVisibility records the last CEF WasHidden state dispatched. It
	// is guarded by mu because GTK and CEF UI work cross threads.
	effectiveVisibilityKnown bool
	effectiveVisible         bool

	adaptiveWindowlessFrameRate bool
	windowlessFrameRateMax      int32
	adaptiveFrameRatePoll       *glib.SourceFunc
	adaptiveFrameRatePollID     uint
	lastAdaptiveFrameRate       int32

	pageScrollQueue pageScrollQueue

	// a11yWorker receives serialized accessibility payloads off the CEF UI
	// thread. Production leaves it nil unless DUMBER_A11Y_CAPTURE=1.
	// After publication, a11yWorker/a11yCapture stay immutable; teardown uses
	// a11yCaptureFinalized so abort/shutdown close the worker once without
	// racing CEF callback sinks that still read these pointers.
	a11yWorker           *accessibilityCaptureWorker
	a11yCapture          *accessibilityCapture
	a11yCaptureFinalized atomic.Bool
	a11yStats            accessibilityStats
	// a11yRequested records EnableAccessibility before the browser host exists.
	a11yRequested atomic.Bool
	a11yEnabled   atomic.Bool

	// pendingCreate holds browser creation params until the GL area is realized.
	pendingCreate *pendingBrowserCreate
	browserID     int32
	// initialBrowserCreateResizeHandled gates the one-shot onFirstResize path so
	// later size observer events fall through to normal viewport sync even when
	// browser creation started from another GTK lifecycle path.
	initialBrowserCreateResizeHandled bool

	// pendingURI is set when LoadURI is called before the browser exists.
	// Each explicit navigation request installs a new monotonically increasing
	// pendingIntentID (including repeated same-URL requests); lifecycle replay
	// never creates an intent. pendingIssued tracks whether the current intent
	// has been submitted via LoadURL; duplicate scheduled tasks for an issued
	// intent return without resubmitting.
	pendingURI          string
	pendingURISetAt     time.Time
	pendingURIStartedAt time.Time
	pendingIntentID     uint64
	pendingIssued       bool
	pendingIntentNext   uint64

	// GTK sync dispatch hooks are injectable for tests. Production uses the GTK
	// default main context through runOnGTK and isOnGTKThread.
	gtkSyncDispatch func(func())
	// gtkDispatch replaces the async GTK idle hop in tests.
	gtkDispatch    func(func())
	gtkSyncIsOwner func() bool
	gtkSyncTimeout time.Duration

	// scrollCancelSeam overrides the adapter for scroll cancellation in
	// tests. Production leaves it nil so the live view bridge is used.
	scrollCancelSeam scrollCancelBridge

	// scrollInjectSeam overrides the adapter for scroll injection in
	// tests. Production leaves it nil so the live view bridge is used.
	scrollInjectSeam scrollInjectBridge

	// crashCount tracks consecutive renderer crashes to prevent infinite
	// crash → redirect → crash loops.
	crashCount atomic.Int32

	// Callbacks and browsing-context state set by the UI layer.
	mu                         sync.RWMutex
	callbacks                  *port.WebViewCallbacks
	jsDialogs                  jsDialogState
	browsingContextDecision    dto.HostDecision
	hasBrowsingContextDecision bool
	nativePopupHostAbort       func()

	// Synthetic popup proxies created by the renderer bridge's window.open shim.
	syntheticPopupMu sync.Mutex
	syntheticPopups  map[string]*syntheticPopupState

	// Programmatic popup lifecycle callbacks used for OAuth auto-close and
	// synthetic window.open() proxy support on CEF.
	closeCallbacks            []func()
	popupLifecycleClose       func()
	navigationCallbacks       []func(string)
	openerMessageCallbacks    []func()
	openerNavigationCallbacks []func(string)
	popupReadyToShow          func()
	popupReadyShown           bool

	// Native popup bookkeeping. CreateRelated() returns a popup shell with no
	// browser attached yet; OnBeforePopup may wire CEF's real popup browser into
	// that shell. If native attachment is unavailable or stalls, the shell can
	// still create its own browser directly while preserving the same popup pane
	// lifecycle from the coordinator's perspective.
	nativePopupCandidate        bool
	nativePopupParent           *WebView
	nativePopupID               int32
	nativePopupFallbackStarted  bool
	nativePopupFallbackTimer    stoppableTimer
	nativePopupFallbackSchedule func(time.Duration, func()) stoppableTimer
	pendingNativePopups         map[int32]*WebView
	popupNoJavaScriptAccess     bool
	popupOpenerBridgeParent     *WebView
	popupOpenerBridgeDenied     bool
	popupOpenerBridgeParentURI  string

	// State cache (mutex-protected).
	// uri is the conceptual/public URI used by UI callbacks (for example
	// dumb://history). committedURL is the raw committed CEF main-frame URL
	// (for example https://dumber.invalid/history). The two forms are updated
	// together through setCommittedURLsLocked; never compare one form against
	// the other.
	uri             string
	committedURL    string
	title           string
	progress        float64
	canGoBack       bool
	canGoFwd        bool
	isLoading       bool
	selectedText    string
	focusedEditable bool
	// editableFrames holds the frames with a focused text field. focusedEditable is not
	// enough to detect typing: frames in other processes report in no guaranteed order.
	editableFrames map[string]struct{}
	formEdited     bool
	mediaCapture   bool
	inputAttached  bool
	bridgeNonce    string
	// vimPageToken is the secret for the armed Vim page interaction; results
	// carrying any other token are rejected. Empty when none is armed.
	vimPageToken string
	vimPageKind  dto.VimPageInteractionKind
	// vimPageCopyAllowance counts y/Enter keys Go forwarded in a visual
	// interaction that no accepted copy result has consumed yet.
	vimPageCopyAllowance int
	// vimPageGeneration increments on every arm so deferred end callbacks
	// from an older interaction cannot release a newer one's key capture.
	vimPageGeneration         uint64
	selectionDebounceTimer    stoppableTimer
	selectionDebounceSeq      uint64
	selectionDebounceDelay    *time.Duration
	selectionDebounceSchedule func(time.Duration, func()) stoppableTimer

	// Last known hover URI for middle-click → new tab.
	lastHoverURI string

	// Favicon discovery state is scoped to the current main-frame document.
	// Source visitors are retained until CEF calls them back because GetSource
	// delivers asynchronously through a C callback pointer.
	faviconSourceVisitorsMu    sync.Mutex
	faviconSourceVisitors      []faviconSourceVisitorRetention
	faviconEngineDocumentSeq   uint64
	faviconSourcePendingToken  uint64
	faviconSourceRequestSerial uint64
	// faviconSourceCompletedDocumentSeq records the document whose source scan
	// already ran, so a repeated loading-finished notification does not repeat a
	// full-document transfer. It stays separate from faviconEngineDocumentSeq so
	// engine-provided favicons remain accepted for the current document.
	faviconSourceCompletedDocumentSeq uint64

	// Content installation is deduplicated per committed main-frame document.
	documentSeq          uint64
	installedDocumentSeq uint64

	// Load diagnostics state (mutex-protected).
	loadDiagSeq             uint64
	loadDiagStartedAt       time.Time
	loadDiagLastProgressAt  time.Time
	loadDiagLastAddressAt   time.Time
	loadDiagLastLoadStateAt time.Time

	// Atomic state.
	destroyed  atomic.Bool
	fullscreen atomic.Bool
	// bridgeTeardownNoted gates quiescence accounting exactly once per
	// view: every bridge teardown is scheduled through the Sync/Async
	// wrappers below and completes in destroyViewBridgeOnGTKThread.
	bridgeTeardownNoted             atomic.Bool
	generation                      atomic.Uint64
	audioPlaying                    atomic.Bool
	zoomFactor                      atomic.Value // float64, initialized to 1.0
	lastAppliedZoomCompensationBits atomic.Uint64
	zoomApplicationEpoch            atomic.Uint64

	// Browser creation defaults copied from the factory so native popup shells
	// can apply the same settings in OnBeforePopup.
	windowlessFrameRate int32
	backgroundColor     uint32
	inputConfig         RuntimeInputConfig

	// Background flash guard: a theme-colored CSS provider painted behind the
	// render widget until the first CEF frame is presented. It replaces the
	// former dark BrowserSettings.BackgroundColor anti-white-flash, whose canvas
	// is now always opaque white. State is guarded by bgGuardMu; firstFramePainted
	// gates the one-shot teardown and resets naturally when a fresh WebView is
	// created after a browser recreation.
	firstFramePainted atomic.Bool
	bgGuardMu         sync.Mutex
	bgGuardProvider   *gtk.CssProvider
	bgGuardWidget     *gtk.Widget
	bgGuardClass      string

	// Touchpad input diagnostics are debounced to avoid flooding logs while
	// debugging continuous scroll streams.
	touchpadNavigation *touchpadNavigationRecognizer
	inputDiagMu        sync.Mutex
	inputDiagLastLog   time.Time
	inputDiagEvents    int
	inputDiagDX        float64
	inputDiagDY        float64
	inputDiagDeltaXSum int64
	inputDiagDeltaYSum int64

	// Audio output lifecycle. Packet callbacks load audioStream directly: its
	// immutable handle is atomically published and never requires a mutex.
	audioOutputFactory    port.AudioOutputFactory
	audioStreamMu         sync.Mutex
	audioStreamGeneration atomic.Uint64
	audioStream           atomic.Pointer[audioStreamHandle]

	// Audio instrumentation counters (diagnostic only).
	audioPacketCount atomic.Uint64 // total OnAudioStreamPacket calls
	audioWriteCount  atomic.Uint64 // successful Write calls to stream
}

// audioStreamHandle is immutable after publication so packet callbacks can
// safely snapshot it without coordinating with lifecycle operations.
type audioStreamHandle struct {
	stream     port.AudioOutputStream
	generation uint64
}

// pendingBrowserCreate holds the parameters needed to create a CEF browser,
// deferred until the GL area has a non-zero size.
type pendingBrowserCreate struct {
	windowInfo                 *purecef.WindowInfo
	client                     purecef.RawClient
	settings                   *purecef.BrowserSettings
	extraInfo                  purecef.DictionaryValue
	postTaskRetries            int
	observedSizeRetries        int
	observedSizeRetryScheduled bool
}

type cefTaskFunc func()

func (fn cefTaskFunc) Execute() {
	if fn != nil {
		fn()
	}
}

// ---------------------------------------------------------------------------
// Identity
// ---------------------------------------------------------------------------

func (wv *WebView) ID() port.WebViewID {
	return wv.id
}

// ---------------------------------------------------------------------------
// Navigation
// ---------------------------------------------------------------------------

func (wv *WebView) LoadURI(_ context.Context, uri string) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	actualURI := toActualInternalURL(uri)
	return wv.runNavigationWithScrollCancel("cef.load_uri", func() error {
		wv.mu.Lock()
		browser := wv.browser
		// Always remember the latest requested URI so a browser/main-frame race
		// cannot strand startup on about:blank.
		wv.setPendingNavigationLocked(actualURI, time.Now())
		wv.mu.Unlock()
		if browser == nil {
			return nil
		}
		wv.schedulePendingNavigationReplay()
		return nil
	})
}

// LoadHTML loads HTML content with an optional base URI (ignored in Phase 1).
func (wv *WebView) LoadHTML(ctx context.Context, content, _ string) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	const maxDataURLSize = 1 << 20 // 1MB
	if len(content) > maxDataURLSize {
		logging.FromContext(ctx).Warn().
			Int("content_len", len(content)).
			Msg("cef: LoadHTML content exceeds 1MB, data URL may fail")
	}
	return wv.runNavigationWithScrollCancel("cef.load_html", func() error {
		wv.mu.RLock()
		browser := wv.browser
		wv.mu.RUnlock()
		if browser == nil {
			return errNoBrowser
		}
		dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(content))
		if frame := browser.GetMainFrame(); frame != nil {
			frame.LoadURL(dataURL)
		}
		return nil
	})
}

func (wv *WebView) Reload(_ context.Context) error {
	return wv.reloadGuarded(nil)
}

// reloadGuarded reloads the current page. When proceed is non-nil it runs on
// the GTK thread inside the navigation callback, immediately before the
// reload is issued, and a false result skips the reload. It lets callers that
// waited on the synchronous GTK dispatch revalidate their preconditions. It
// must not block on the GTK thread and must not be called with wv.mu held.
func (wv *WebView) reloadGuarded(proceed func() bool) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	return wv.runNavigationWithScrollCancel("cef.reload", func() error {
		wv.mu.RLock()
		browser := wv.browser
		wv.mu.RUnlock()
		if browser == nil {
			return errNoBrowser
		}
		if proceed != nil && !proceed() {
			return nil
		}
		browser.Reload()
		return nil
	})
}

// ReloadBypassCache reloads the current page, bypassing cache.
func (wv *WebView) ReloadBypassCache(_ context.Context) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	return wv.runNavigationWithScrollCancel("cef.reload_bypass_cache", func() error {
		wv.mu.RLock()
		browser := wv.browser
		wv.mu.RUnlock()
		if browser == nil {
			return errNoBrowser
		}
		browser.ReloadIgnoreCache()
		return nil
	})
}

// Stop stops the current page load.
func (wv *WebView) Stop(_ context.Context) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	wv.mu.RLock()
	browser := wv.browser
	wv.mu.RUnlock()
	if browser == nil {
		return errNoBrowser
	}
	browser.StopLoad()
	return nil
}

// GoBack navigates back in history.
func (wv *WebView) GoBack(_ context.Context) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	return wv.runNavigationWithScrollCancel("cef.go_back", func() error {
		wv.mu.RLock()
		browser := wv.browser
		wv.mu.RUnlock()
		if browser == nil {
			return errNoBrowser
		}
		browser.GoBack()
		return nil
	})
}

// GoForward navigates forward in history.
func (wv *WebView) GoForward(_ context.Context) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	return wv.runNavigationWithScrollCancel("cef.go_forward", func() error {
		wv.mu.RLock()
		browser := wv.browser
		wv.mu.RUnlock()
		if browser == nil {
			return errNoBrowser
		}
		browser.GoForward()
		return nil
	})
}

// ---------------------------------------------------------------------------
// State queries (read from cache under RLock)
// ---------------------------------------------------------------------------

func (wv *WebView) URI() string {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.uri
}

func (wv *WebView) Title() string {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.title
}

func (wv *WebView) IsLoading() bool {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.isLoading
}

// EstimatedProgress returns the load progress (0.0 to 1.0).
func (wv *WebView) EstimatedProgress() float64 {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.progress
}

// CanGoBack returns true if back navigation is available.
func (wv *WebView) CanGoBack() bool {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.canGoBack
}

// CanGoForward returns true if forward navigation is available.
func (wv *WebView) CanGoForward() bool {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.canGoFwd
}

// State returns the current WebView state as a snapshot.
func (wv *WebView) State() port.WebViewState {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return port.WebViewState{
		URI:       wv.uri,
		Title:     wv.title,
		IsLoading: wv.isLoading,
		Progress:  wv.progress,
		CanGoBack: wv.canGoBack,
		CanGoFwd:  wv.canGoFwd,
		ZoomLevel: wv.GetZoomLevel(),
	}
}

// IsFullscreen returns true if the WebView is currently in fullscreen mode.
func (wv *WebView) IsFullscreen() bool {
	return wv.fullscreen.Load()
}

// IsPlayingAudio returns true if any audio stream is active.
func (wv *WebView) IsPlayingAudio() bool {
	return wv.audioPlaying.Load()
}

// SleepBlocker reports why this view must stay alive while hidden. It reads
// only cached state so callers on the GTK thread never wait for CEF.
func (wv *WebView) SleepBlocker() port.SleepBlocker {
	if wv == nil || wv.destroyed.Load() {
		return port.SleepBlockerUnknown
	}
	wv.mu.RLock()
	browserID := wv.browserID
	formEdited := wv.formEdited
	mediaCapture := wv.mediaCapture
	engine := wv.engine
	wv.mu.RUnlock()
	if browserID <= 0 || engine == nil || engine.activity == nil {
		return port.SleepBlockerUnknown
	}
	if wv.audioPlaying.Load() {
		return port.SleepBlockerAudio
	}
	if mediaCapture {
		return port.SleepBlockerCapture
	}
	if formEdited {
		return port.SleepBlockerForm
	}
	if engine.activity.HasDownloads(browserID) {
		return port.SleepBlockerDownload
	}
	if wv.hasPopupLink(engine) {
		return port.SleepBlockerPopup
	}
	return port.SleepBlockerNone
}

func (wv *WebView) setMediaCapture(capture bool) {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.mediaCapture = capture
	wv.mu.Unlock()
}

func (wv *WebView) markFormEdited() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.formEdited = true
	wv.mu.Unlock()
}

func (wv *WebView) hasPopupLink(engine *Engine) bool {
	nativeParent, bridgeParent := popupParents(wv)
	if livePopupParent(nativeParent) || livePopupParent(bridgeParent) {
		return true
	}
	if engine == nil {
		return false
	}
	linked := false
	engine.activeWebViews.Range(func(_, value any) bool {
		candidate, ok := value.(*WebView)
		if !ok || candidate == nil || candidate == wv || candidate.destroyed.Load() {
			return true
		}
		nativeParent, bridgeParent = popupParents(candidate)
		if nativeParent == wv || bridgeParent == wv {
			linked = true
			return false
		}
		return true
	})
	return linked
}

func popupParents(wv *WebView) (native, bridge *WebView) {
	if wv == nil {
		return nil, nil
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	if wv.popupNoJavaScriptAccess {
		return nil, nil
	}
	return wv.nativePopupParent, wv.popupOpenerBridgeParent
}

func livePopupParent(parent *WebView) bool {
	return parent != nil && !parent.destroyed.Load()
}

// Generation returns a monotonic counter incremented on pool reuse.
func (wv *WebView) Generation() uint64 {
	return wv.generation.Load()
}

// Favicon returns nil (Phase 1 stub).
func (wv *WebView) Favicon() port.Texture {
	return nil
}

// ---------------------------------------------------------------------------
// Zoom
// ---------------------------------------------------------------------------

// chromiumZoomBase is the base used by Chromium's logarithmic zoom level.
// CEF zoom level = log(factor) / log(1.2), where factor is the linear multiplier.
const chromiumZoomBase = 1.2

// cefZoomFromFactor converts a linear zoom factor (1.0 = 100%) to CEF's
// logarithmic zoom level.
func cefZoomFromFactor(factor float64) float64 {
	if factor <= 0 {
		return 0
	}
	return math.Log(factor) / math.Log(chromiumZoomBase)
}

// cefZoomFromPageZoom converts user page zoom to CEF's logarithmic zoom level by
// folding in the bridge's OSR page-zoom compensation, so one CSS pixel keeps
// matching one GTK logical pixel on every output scale.
func cefZoomFromPageZoom(pageZoom, compensation float64) float64 {
	return cefZoomFromFactor(normalizeScale(pageZoom) * normalizeScale(compensation))
}

// pageZoomFromCEFLevel is the inverse of cefZoomFromPageZoom: it reports the
// user-facing page zoom for a CEF zoom level observed under compensation.
func pageZoomFromCEFLevel(level, compensation float64) float64 {
	return factorFromCEFZoom(level) / normalizeScale(compensation)
}

// applyZoomForCompensation applies one user page zoom through CEF using the
// compensation of the OSR contract that is active in the bridge. Every zoom
// application goes through this path so the applied compensation is recorded once.
func (wv *WebView) applyZoomForCompensation(host purecef.BrowserHost, pageZoom, compensation float64) {
	compensation = normalizeScale(compensation)
	cefLevel := cefZoomFromPageZoom(pageZoom, compensation)
	host.SetZoomLevel(cefLevel)
	// Force CEF to produce a new frame at the new zoom level. In OSR mode,
	// SetZoomLevel changes the Blink layout zoom but doesn't guarantee a
	// repaint. WasResized is a no-op when view dimensions haven't changed.
	// NotifyScreenInfoChanged forces surface ID invalidation + a full
	// SynchronizeVisualProperties cycle, which makes the renderer produce
	// a new compositor frame at the new zoom level.
	host.NotifyScreenInfoChanged()
	wv.recordAppliedZoomCompensation(compensation)
	epoch := wv.zoomApplicationEpoch.Add(1)
	// Zoom is applied asynchronously in the renderer process. Request a couple
	// of follow-up refreshes on the CEF UI thread so OSR captures the updated
	// compositor frame after the zoom IPC has been processed.
	wv.scheduleZoomRefresh()
	wv.scheduleZoomReadback(pageZoom, cefLevel, compensation, epoch)
}

// factorFromCEFZoom converts a Chromium/CEF logarithmic zoom level back to a
// linear zoom factor.
func factorFromCEFZoom(level float64) float64 {
	return math.Pow(chromiumZoomBase, level)
}

// GetZoomLevel returns the current linear zoom factor.
func (wv *WebView) GetZoomLevel() float64 {
	if v := wv.zoomFactor.Load(); v != nil {
		return v.(float64)
	}
	return 1.0
}

// SetZoomLevel sets the zoom level using a linear factor (1.0 = 100%).
func (wv *WebView) SetZoomLevel(_ context.Context, factor float64) error {
	if wv.destroyed.Load() {
		return errDestroyed
	}
	wv.mu.RLock()
	host := wv.host
	wv.mu.RUnlock()
	if host == nil {
		return errNoBrowser
	}
	surfaceScale := wv.viewBridgeScale()
	compensation := wv.pageZoomCompensation()
	cefLevel := cefZoomFromPageZoom(factor, compensation)
	logging.FromContext(wv.ctx).Debug().
		Float64("factor", factor).
		Float64("cef_level", cefLevel).
		Float64("page_zoom_compensation", compensation).
		Float64("surface_scale", surfaceScale).
		Msg("cef: SetZoomLevel")
	wv.applyZoomForCompensation(host, factor, compensation)
	wv.zoomFactor.Store(factor)
	return nil
}

// ---------------------------------------------------------------------------
// DevTools
// ---------------------------------------------------------------------------

// OpenDevTools opens the Chromium DevTools in a separate window.
func (wv *WebView) OpenDevTools() {
	if wv.destroyed.Load() {
		return
	}
	wv.mu.RLock()
	host := wv.host
	wv.mu.RUnlock()
	if host == nil {
		return
	}
	windowInfo := purecef.NewWindowInfo()
	settings := purecef.NewBrowserSettings()
	host.ShowDevTools(&windowInfo, nil, &settings, nil)
}

// ---------------------------------------------------------------------------
// Find
// ---------------------------------------------------------------------------

// GetFindController returns the find-in-page controller.
func (wv *WebView) GetFindController() port.FindController {
	if wv.findCtrl == nil {
		return nil
	}
	return wv.findCtrl
}

// ---------------------------------------------------------------------------
// Callbacks
// ---------------------------------------------------------------------------

// SetCallbacks registers callback handlers for WebView events.
func (wv *WebView) SetCallbacks(cb *port.WebViewCallbacks) {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.callbacks = cb
}

// SetOnReadyToShow implements port.PopupLifecycleCapable.
func (wv *WebView) SetOnReadyToShow(fn func()) {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.popupReadyToShow = fn
	shouldTryReady := wv.browser != nil && fn != nil
	wv.mu.Unlock()
	if shouldTryReady {
		wv.fireReadyToShow()
	}
}

// SetOnClose replaces the coordinator-owned popup lifecycle callback without
// disturbing OAuth and other additive close callbacks.
func (wv *WebView) SetOnClose(fn func()) {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.popupLifecycleClose = fn
	wv.mu.Unlock()
}

// Show implements port.PopupLifecycleCapable.
func (wv *WebView) Show() {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.SyncViewport(wv.ctx, "popup-show")
}

// PrimePopupNavigation implements port.PopupLifecycleCapable.
func (wv *WebView) PrimePopupNavigation(uri string) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	actualURI := toActualInternalURL(strings.TrimSpace(uri))
	if actualURI == "" {
		return
	}
	wv.mu.Lock()
	browser := wv.browser
	wv.setPendingNavigationLocked(actualURI, time.Now())
	wv.mu.Unlock()
	if browser != nil {
		wv.schedulePendingNavigationReplay()
	}
}

// AddCloseCallback implements port.OAuthCallbackCapable.
func (wv *WebView) AddCloseCallback(fn func()) {
	if wv == nil || fn == nil {
		return
	}
	wv.mu.Lock()
	wv.closeCallbacks = append(wv.closeCallbacks, fn)
	wv.mu.Unlock()
}

// AddNavigationCallback implements port.OAuthCallbackCapable.
func (wv *WebView) AddNavigationCallback(fn func(uri string)) {
	if wv == nil || fn == nil {
		return
	}
	wv.mu.Lock()
	wv.navigationCallbacks = append(wv.navigationCallbacks, fn)
	wv.mu.Unlock()
}

// Close implements port.OAuthCallbackCapable.
func (wv *WebView) Close() {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.RLock()
	host := wv.host
	wv.mu.RUnlock()
	if host != nil {
		host.CloseBrowser(1)
		return
	}
	wv.runCloseCallbacks()
}

func (wv *WebView) fireReadyToShow() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	if wv.popupReadyShown || wv.popupReadyToShow == nil || !wv.inputAttached {
		wv.mu.Unlock()
		return
	}
	fn := wv.popupReadyToShow
	wv.popupReadyShown = true
	wv.mu.Unlock()
	wv.runOnGTK(fn)
}

func (wv *WebView) markInputAttached() {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.Lock()
	wv.inputAttached = true
	wv.mu.Unlock()
	wv.fireReadyToShow()
}

func (wv *WebView) markNativePopupCandidate(parent *WebView) {
	if wv == nil {
		return
	}
	wv.stopNativePopupFallbackTimer()
	wv.mu.Lock()
	wv.nativePopupCandidate = true
	wv.nativePopupParent = parent
	wv.nativePopupID = 0
	wv.nativePopupFallbackStarted = false
	wv.mu.Unlock()
}

func (wv *WebView) isNativePopupCandidate() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.nativePopupCandidate
}

func (wv *WebView) discardNativePopupCandidate() {
	if wv == nil {
		return
	}
	var timer stoppableTimer
	wv.mu.Lock()
	timer = wv.nativePopupFallbackTimer
	wv.nativePopupFallbackTimer = nil
	wv.nativePopupCandidate = false
	wv.nativePopupParent = nil
	wv.nativePopupID = 0
	wv.nativePopupFallbackStarted = false
	wv.popupOpenerBridgeParent = nil
	wv.popupOpenerBridgeParentURI = ""
	wv.syncPopupOpenerBridgeExtraInfoLocked()
	wv.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}

func (wv *WebView) PreparePaneHostedBrowsingContext() {
	if wv == nil {
		return
	}
	wv.discardNativePopupCandidate()
}

func (wv *WebView) SetBrowsingContextHostDecision(decision dto.HostDecision) {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.browsingContextDecision = decision
	wv.hasBrowsingContextDecision = true
	wv.mu.Unlock()
}

func (wv *WebView) BrowsingContextHostDecision() (dto.HostDecision, bool) {
	if wv == nil {
		return dto.HostDecision{}, false
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.browsingContextDecision, wv.hasBrowsingContextDecision
}

func (wv *WebView) SetNativePopupHostAbort(fn func()) {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.nativePopupHostAbort = fn
	wv.mu.Unlock()
}

func (wv *WebView) AbortNativePopupHost() {
	wv.abortNativePopupHost()
}

// abortNativePopupHost reports whether an installed host callback took
// responsibility for either transferring or destroying the popup WebView.
func (wv *WebView) abortNativePopupHost() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	fn := wv.nativePopupHostAbort
	wv.mu.RUnlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

func (wv *WebView) awaitsNativePopupAttachment() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.browser == nil && !wv.nativePopupFallbackStarted && (wv.nativePopupCandidate || wv.nativePopupID != 0)
}

func (wv *WebView) awaitsBrowserCreateFromNativePopupFallback() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.browser == nil && wv.nativePopupFallbackStarted && wv.pendingCreate != nil
}

func (wv *WebView) nativePopupFallbackScheduler() func(time.Duration, func()) stoppableTimer {
	if wv != nil && wv.nativePopupFallbackSchedule != nil {
		return wv.nativePopupFallbackSchedule
	}
	return func(delay time.Duration, fn func()) stoppableTimer {
		return time.AfterFunc(delay, fn)
	}
}

func (wv *WebView) stopNativePopupFallbackTimer() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	timer := wv.nativePopupFallbackTimer
	wv.nativePopupFallbackTimer = nil
	wv.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}

func (wv *WebView) scheduleNativePopupFallback(delay time.Duration, fn func()) {
	if wv == nil || fn == nil || wv.destroyed.Load() {
		return
	}
	wv.stopNativePopupFallbackTimer()
	var timer stoppableTimer
	timer = wv.nativePopupFallbackScheduler()(delay, func() {
		wv.mu.Lock()
		if wv.destroyed.Load() || wv.nativePopupFallbackTimer != timer {
			wv.mu.Unlock()
			return
		}
		wv.nativePopupFallbackTimer = nil
		wv.mu.Unlock()
		fn()
	})
	wv.mu.Lock()
	if wv.destroyed.Load() {
		wv.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
		return
	}
	wv.nativePopupFallbackTimer = timer
	wv.mu.Unlock()
}

func (wv *WebView) preparePopupShellDirectBrowserCreation() bool {
	if wv == nil {
		return false
	}
	wv.stopNativePopupFallbackTimer()
	wv.mu.Lock()
	if wv.destroyed.Load() || wv.browser != nil || wv.nativePopupFallbackStarted || wv.pendingCreate == nil {
		wv.mu.Unlock()
		return false
	}
	parent := wv.nativePopupParent
	popupID := wv.nativePopupID
	wv.nativePopupFallbackStarted = true
	wv.nativePopupCandidate = false
	wv.nativePopupParent = nil
	wv.nativePopupID = 0
	if !wv.popupNoJavaScriptAccess && !wv.popupOpenerBridgeDenied && parent != nil && !parent.destroyed.Load() {
		wv.popupOpenerBridgeParent = parent
		wv.popupOpenerBridgeParentURI = parent.URI()
	} else {
		wv.popupOpenerBridgeParent = nil
		wv.popupOpenerBridgeParentURI = ""
	}
	wv.syncPopupOpenerBridgeExtraInfoLocked()
	wv.mu.Unlock()
	if parent != nil && popupID != 0 {
		parent.clearPendingNativePopup(popupID, wv)
	}
	return true
}

func (wv *WebView) startNativePopupFallback() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	destroyed := wv.destroyed.Load()
	alreadyStarted := wv.nativePopupFallbackStarted
	wv.mu.RUnlock()
	if destroyed || alreadyStarted {
		return false
	}
	return wv.preparePopupShellDirectBrowserCreation()
}

func (wv *WebView) trackPendingNativePopup(popupID int32, popup *WebView) {
	if wv == nil || popupID == 0 || popup == nil {
		return
	}
	wv.mu.Lock()
	if wv.pendingNativePopups == nil {
		wv.pendingNativePopups = make(map[int32]*WebView)
	}
	wv.pendingNativePopups[popupID] = popup
	wv.mu.Unlock()
}

func (wv *WebView) takePendingNativePopup(popupID int32) *WebView {
	if wv == nil || popupID == 0 {
		return nil
	}
	wv.mu.Lock()
	defer wv.mu.Unlock()
	popup := wv.pendingNativePopups[popupID]
	delete(wv.pendingNativePopups, popupID)
	return popup
}

func (wv *WebView) clearPendingNativePopup(popupID int32, popup *WebView) {
	if wv == nil || popupID == 0 || popup == nil {
		return
	}
	wv.mu.Lock()
	defer wv.mu.Unlock()
	if current := wv.pendingNativePopups[popupID]; current == popup {
		delete(wv.pendingNativePopups, popupID)
	}
}

func (wv *WebView) prepareNativePopup(
	popupID int32,
	targetURL string,
	windowInfo *purecef.WindowInfo,
	clientSlot *purecef.RawClientWriteSlot,
	settings *purecef.BrowserSettings,
) bool {
	if wv == nil || wv.destroyed.Load() || popupID == 0 || windowInfo == nil || clientSlot == nil {
		return false
	}

	prep, ok := wv.nativePopupPreparationSnapshot()
	if !ok {
		return false
	}
	client, ok := wv.activateNativePopup(popupID, targetURL)
	if !ok {
		return false
	}
	if prep.parent != nil {
		prep.parent.trackPendingNativePopup(popupID, wv)
	}

	configureNativePopupWindow(windowInfo, settings, prep.frameRate)
	clientSlot.Set(client)
	return true
}

func (wv *WebView) nativePopupPreparationSnapshot() (nativePopupPreparation, bool) {
	if wv == nil {
		return nativePopupPreparation{}, false
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	if !wv.canPrepareNativePopupLocked() {
		return nativePopupPreparation{}, false
	}
	return nativePopupPreparation{
		parent:    wv.nativePopupParent,
		frameRate: wv.windowlessFrameRate,
	}, true
}

func (wv *WebView) activateNativePopup(popupID int32, targetURL string) (purecef.RawClient, bool) {
	if wv == nil {
		return nil, false
	}
	wv.mu.Lock()
	defer wv.mu.Unlock()
	if !wv.canPrepareNativePopupLocked() {
		return nil, false
	}
	wv.nativePopupCandidate = false
	wv.nativePopupID = popupID
	wv.nativePopupFallbackStarted = false
	if strings.TrimSpace(wv.pendingURI) == "" {
		wv.setPendingNavigationLocked(toActualInternalURL(targetURL), time.Now())
	}
	if strings.TrimSpace(wv.pendingURI) != "" {
		raw := strings.TrimSpace(wv.pendingURI)
		wv.setCommittedURLsLocked(raw, toConceptualInternalURL(raw))
	} else {
		raw := strings.TrimSpace(targetURL)
		wv.setCommittedURLsLocked(raw, toConceptualInternalURL(raw))
	}
	wv.isLoading = true
	return wv.client, true
}

func (wv *WebView) canPrepareNativePopupLocked() bool {
	return wv.nativePopupCandidate && wv.client != nil && !wv.nativePopupFallbackStarted && wv.browser == nil
}

func configureNativePopupWindow(
	windowInfo *purecef.WindowInfo,
	settings *purecef.BrowserSettings,
	frameRate int32,
) {
	cef2gtk.ConfigureWindowInfo(windowInfo, cef2gtk.WindowInfoOptions{})
	if settings == nil {
		return
	}
	cef2gtk.ConfigureBrowserSettings(settings, cef2gtk.BrowserSettingsOptions{WindowlessFrameRate: frameRate})
	settings.LocalStorage = 1
	// Always opaque white; the popup shell WebView carries the theme flash guard.
	settings.BackgroundColor = opaqueWhiteBackground
}

type nativePopupPreparation struct {
	parent    *WebView
	frameRate int32
}

func (wv *WebView) handleNativePopupAborted() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.nativePopupCandidate = false
	wv.nativePopupID = 0
	wv.mu.Unlock()
}

// releaseUnrecoverableAbortedPopup destroys a pane-hosted popup shell whose
// CEF popup was aborted and that can no longer obtain a browser. While
// pendingCreate is set the shell still recovers through direct browser
// creation (see preparePopupShellDirectBrowserCreation), so it is left alone.
// Destroy runs the lifecycle close callback registered by the content layer,
// which drops its pending-popup and OAuth state, closes the hidden pane and
// releases the view. Shells owned by a native popup host (nativePopupHostAbort
// installed) or without a content-layer close callback are never touched: the
// host owns their teardown.
func (wv *WebView) releaseUnrecoverableAbortedPopup() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	release := wv.nativePopupHostAbort == nil && wv.popupLifecycleClose != nil &&
		wv.browser == nil && wv.pendingCreate == nil
	wv.mu.RUnlock()
	if !release {
		return false
	}
	wv.Destroy()
	return true
}

// ---------------------------------------------------------------------------
// JavaScript / Appearance
// ---------------------------------------------------------------------------

// RunJavaScript executes a script in the main world. Fire-and-forget.
func (wv *WebView) RunJavaScript(_ context.Context, script string) {
	wv.runJavaScriptForDocument(0, script)
}

// RunJavaScriptForDocument executes a script pinned to one committed
// main-frame document. The script is dropped when a newer document has
// committed before it reaches the CEF UI thread, so a stale load-end callback
// cannot install its content into a replacement document. A documentSeq of 0
// means unpinned.
func (wv *WebView) RunJavaScriptForDocument(documentSeq uint64, script string) {
	wv.runJavaScriptForDocument(documentSeq, script)
}

func (wv *WebView) runJavaScriptForDocument(documentSeq uint64, script string) {
	if wv.destroyed.Load() {
		return
	}
	if wv.engine == nil {
		wv.executeJavaScript(documentSeq, script)
		return
	}
	task := cefNewTask(cefTaskFunc(func() {
		wv.executeJavaScript(documentSeq, script)
	}))
	if task == nil {
		return
	}
	cefPostTask(purecef.ThreadIDTidUi, task)
}

func (wv *WebView) executeJavaScriptNow(script string) {
	wv.executeJavaScript(0, script)
}

func (wv *WebView) executeJavaScript(documentSeq uint64, script string) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.RLock()
	browser := wv.browser
	currentDocumentSeq := wv.documentSeq
	wv.mu.RUnlock()
	if browser == nil {
		return
	}
	if documentSeq != 0 && currentDocumentSeq != documentSeq {
		return
	}
	if frame := browser.GetMainFrame(); frame != nil {
		frame.ExecuteJavaScript(script, "", 0)
	}
}

// colorScale converts a 0.0–1.0 color component to an 8-bit integer.
const colorScale = 255

var bridgeNonceRandom = rand.Read

func newBridgeNonce() string {
	buf := make([]byte, 16)
	if _, err := bridgeNonceRandom(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

func (wv *WebView) rotateBridgeNonce() string {
	nonce := newBridgeNonce()
	if nonce == "" {
		return ""
	}
	wv.mu.Lock()
	wv.bridgeNonce = nonce
	wv.mu.Unlock()
	return nonce
}

func (wv *WebView) ensureBridgeNonce() string {
	if wv == nil {
		return ""
	}
	wv.mu.RLock()
	nonce := wv.bridgeNonce
	wv.mu.RUnlock()
	if nonce != "" {
		return nonce
	}
	return wv.rotateBridgeNonce()
}

// SetBackgroundColor sets the background via JS injection (CEF has no runtime API).
func (wv *WebView) SetBackgroundColor(r, g, b, a float64) {
	script := fmt.Sprintf(
		`(function(){ if (document.documentElement) { document.documentElement.style.backgroundColor='rgba(%d,%d,%d,%.2f)'; } })()`,
		int(r*colorScale), int(g*colorScale), int(b*colorScale), a,
	)
	wv.RunJavaScript(context.Background(), script)
}

// ResetBackgroundToDefault clears the injected background color.
func (wv *WebView) ResetBackgroundToDefault() {
	wv.RunJavaScript(context.Background(),
		`(function(){ if (document.documentElement) { document.documentElement.style.backgroundColor=''; } })()`)
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

func (wv *WebView) IsDestroyed() bool {
	return wv.destroyed.Load()
}

func (wv *WebView) Destroy() {
	if !wv.destroyed.CompareAndSwap(false, true) {
		return
	}
	// Retire scroll motion the moment destruction begins, regardless of
	// calling thread; GTK-only cleanup follows through the owning
	// dispatcher without waiting for the deferred native browser close.
	wv.invalidateScrollMotion()
	wv.runOnGTK(func() { wv.setTooltipOnGTK("") })
	wv.cancelJSDialogsClosing(true)
	wv.shutdownAccessibilityCapture()
	wv.resetPageScrollQueue()
	wv.syntheticPopupMu.Lock()
	wv.syntheticPopups = nil
	wv.syntheticPopupMu.Unlock()
	wv.mu.Lock()
	wv.navigationCallbacks = nil
	wv.openerMessageCallbacks = nil
	wv.openerNavigationCallbacks = nil
	wv.popupReadyToShow = nil
	wv.touchpadNavigation = nil
	wv.inputAttached = false
	wv.pendingNativePopups = nil
	wv.nativePopupParent = nil
	wv.nativePopupCandidate = false
	wv.nativePopupID = 0
	wv.nativePopupFallbackStarted = false
	wv.popupOpenerBridgeParent = nil
	wv.popupOpenerBridgeParentURI = ""
	wv.vimPageToken = ""
	wv.vimPageKind = 0
	wv.vimPageCopyAllowance = 0
	wv.mu.Unlock()
	wv.stopNativePopupFallbackTimer()
	wv.stopRenderStallWatchdog()
	wv.cancelSelectionDebounce()
	wv.closeAudioStream()
	wv.scheduleStopAdaptiveFrameRatePolling()
	wv.mu.RLock()
	host := wv.host
	wv.mu.RUnlock()
	if host != nil {
		host.CloseBrowser(1)
	} else {
		wv.runCloseCallbacks()
		wv.destroyViewBridgeOnGTKSync()
	}
	if wv.profileCleanup != nil {
		wv.profileCleanup()
		wv.profileCleanup = nil
	}
}

// destroyViewBridgeOnGTKSync, destroyViewBridgeOnGTKAsync, and
// destroyViewBridgeOnGTKThread may race with one another during teardown. The
// early viewBridge nil checks avoid scheduling unnecessary GTK work; the final
// nil guard on the GTK thread is authoritative and makes duplicate scheduling
// harmless.
func (wv *WebView) destroyViewBridgeOnGTKSync() {
	if wv == nil || wv.viewBridge == nil {
		return
	}
	wv.noteBridgeTeardownScheduled()
	wv.runOnGTKSyncLabelAllowLateStart("cef.destroy_view_bridge", true, func() {
		wv.destroyViewBridgeOnGTKThread()
	})
}

func (wv *WebView) destroyViewBridgeOnGTKAsync() {
	if wv == nil || wv.viewBridge == nil {
		return
	}
	wv.noteBridgeTeardownScheduled()
	wv.runOnGTK(func() {
		wv.destroyViewBridgeOnGTKThread()
	})
}

// noteBridgeTeardownScheduled records one outstanding GTK teardown for the
// quiescence boundary. Exactly one caller wins per view however often the
// Sync/Async wrappers race; the matching completion lands in
// destroyViewBridgeOnGTKThread, which runs exactly once per view because it
// nils the bridge on completion.
func (wv *WebView) noteBridgeTeardownScheduled() {
	if wv == nil {
		return
	}
	if !wv.bridgeTeardownNoted.CompareAndSwap(false, true) {
		return
	}
	if wv.engine != nil {
		wv.engine.activity.NoteCleanupScheduled()
	}
}

func (wv *WebView) destroyViewBridgeOnGTKThread() {
	if wv == nil {
		return
	}
	wv.disconnectSleepKeyHookOnGTKThread()
	if wv.viewBridge == nil {
		return
	}
	wv.removeBackgroundFlashGuard()
	if wv.removeSizeObserver != nil {
		wv.removeSizeObserver()
		wv.removeSizeObserver = nil
	}
	wv.disconnectViewportSyncHooksOnGTKThread()
	if wv.popupSurface != nil {
		wv.popupSurface.DestroyOnGTKThread()
		wv.popupSurface = nil
	}
	_ = wv.viewBridge.DetachInput()
	_ = wv.viewBridge.Destroy()
	wv.mu.Lock()
	wv.viewBridge = nil
	wv.zoomCompensation = nil
	wv.nativeWidget = nil
	wv.mu.Unlock()
	// The bridge actually tore down here (second arrivals return early on
	// the nil guard above), completing the outstanding teardown exactly once.
	if wv.engine != nil {
		wv.engine.activity.NoteCleanupCompleted()
	}
}

// ---------------------------------------------------------------------------
// NativeWidgetProvider
// ---------------------------------------------------------------------------

// NativeWidget returns the uintptr for embedding the bridge GTK widget.
func (wv *WebView) NativeWidget() uintptr {
	if wv == nil {
		return 0
	}
	var ptr uintptr
	wv.runOnGTKSync(func() {
		switch {
		case wv.nativeWidget != nil:
			ptr = wv.nativeWidget.GoPointer()
		case wv.viewBridge != nil:
			ptr = wv.viewBridge.NativeWidget()
		}
	})
	return ptr
}

// ---------------------------------------------------------------------------
// State update helpers (called from handlers)
// ---------------------------------------------------------------------------

func (wv *WebView) updateURI(uri string) {
	wv.setCommittedURL(uri)
}

// setCommittedURL is the single owner of main-frame commit identity: it
// updates the raw committed CEF URL and the conceptual/public URI together,
// preserving pending-navigation acknowledgement, diagnostics timestamps, and
// all current callbacks. raw is the unmodified committed URL; the conceptual
// URI is derived from it.
func (wv *WebView) setCommittedURL(raw string) {
	raw = strings.TrimSpace(raw)
	uri := toConceptualInternalURL(raw)
	now := time.Now()
	wv.mu.Lock()
	wv.setCommittedURLsLocked(raw, uri)
	wv.loadDiagLastAddressAt = now
	cb := wv.callbacks
	pendingMatched := wv.clearPendingNavigationIfEquivalentLocked(uri)
	wv.mu.Unlock()

	if pendingMatched && wv.ctx != nil {
		logging.FromContext(wv.ctx).Debug().
			Str("uri", logging.TruncateURL(uri, logging.PermissionLogURLMaxLen)).
			Msg("cef: pending navigation acknowledged by address change")
	}

	if cb != nil && cb.OnURIChanged != nil {
		wv.runOnGTK(func() {
			cb.OnURIChanged(uri)
		})
	}
	wv.runNavigationCallbacks(uri)
}

// setCommittedURLsLocked records the raw committed CEF main-frame URL and
// the conceptual/public URI derived from it. The caller must hold wv.mu.
func (wv *WebView) setCommittedURLsLocked(raw, uri string) {
	wv.committedURL = raw
	wv.uri = uri
}

func (wv *WebView) updateTitle(title string) {
	wv.mu.Lock()
	wv.title = title
	cb := wv.callbacks
	wv.mu.Unlock()

	if cb != nil && cb.OnTitleChanged != nil {
		wv.runOnGTK(func() {
			cb.OnTitleChanged(title)
		})
	}
}

func (wv *WebView) updateProgress(progress float64) {
	now := time.Now()
	wv.mu.Lock()
	wv.progress = progress
	wv.loadDiagLastProgressAt = now
	cb := wv.callbacks
	wv.mu.Unlock()

	if cb != nil && cb.OnProgressChanged != nil {
		wv.runOnGTK(func() {
			cb.OnProgressChanged(progress)
		})
	}
}

func (wv *WebView) updateLoadState(loading, back, fwd bool) {
	now := time.Now()
	wv.mu.Lock()
	wasLoading := wv.isLoading
	wv.isLoading = loading
	wv.canGoBack = back
	wv.canGoFwd = fwd
	wv.loadDiagLastLoadStateAt = now
	var loadDiagSeq uint64
	if loading && !wasLoading {
		wv.loadDiagSeq++
		wv.loadDiagStartedAt = now
		wv.loadDiagLastProgressAt = time.Time{}
		wv.loadDiagLastAddressAt = time.Time{}
		loadDiagSeq = wv.loadDiagSeq
	}
	clearedPendingURI := ""
	currentURI := ""
	if !loading && wv.hasObservedAddressForPendingNavigationLocked() {
		clearedPendingURI = wv.clearPendingNavigationLocked()
		currentURI = wv.uri
	}
	wv.mu.Unlock()

	if clearedPendingURI != "" && wv.ctx != nil {
		logging.FromContext(wv.ctx).Debug().
			Str("pending_uri", logging.TruncateURL(clearedPendingURI, logging.PermissionLogURLMaxLen)).
			Str("uri", logging.TruncateURL(currentURI, logging.PermissionLogURLMaxLen)).
			Msg("cef: cleared pending navigation after load finished at final address")
	}
	if loadDiagSeq != 0 {
		wv.scheduleLoadWatchdogs(loadDiagSeq)
	}
}

func (wv *WebView) setAudioPlaying(playing bool) {
	wv.audioPlaying.Store(playing)
	wv.mu.RLock()
	cb := wv.callbacks
	wv.mu.RUnlock()
	if cb != nil && cb.OnAudioStateChanged != nil {
		wv.runOnGTK(func() {
			cb.OnAudioStateChanged(playing)
		})
	}
}

func (wv *WebView) setSelectedText(text string) (string, bool) {
	wv.mu.Lock()
	previous := wv.selectedText
	changed := previous != text
	wv.selectedText = text
	wv.mu.Unlock()
	return previous, changed
}

func (wv *WebView) setEditableFocus(editable bool) {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	previous := wv.focusedEditable
	wv.focusedEditable = editable
	cb := wv.callbacks
	var timer stoppableTimer
	if editable {
		wv.selectionDebounceSeq++
		timer = wv.selectionDebounceTimer
		wv.selectionDebounceTimer = nil
	}
	wv.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if previous == editable {
		return
	}
	if wv.ctx != nil {
		logging.FromContext(wv.ctx).Debug().Bool("editable", editable).Msg("cef: editable focus changed")
	}
	if cb != nil && cb.OnEditableFocusChanged != nil {
		wv.runOnGTK(func() {
			cb.OnEditableFocusChanged(editable)
		})
	}
}

func (wv *WebView) setFrameEditableFocus(frame purecef.Frame, editable bool) {
	id := ""
	if frame != nil {
		id = frame.GetIdentifier()
	}
	wv.mu.Lock()
	defer wv.mu.Unlock()
	if !editable {
		delete(wv.editableFrames, id)
		return
	}
	if wv.editableFrames == nil {
		wv.editableFrames = make(map[string]struct{})
	}
	wv.editableFrames[id] = struct{}{}
}

func (wv *WebView) cancelSelectionDebounce() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	wv.selectionDebounceSeq++
	timer := wv.selectionDebounceTimer
	wv.selectionDebounceTimer = nil
	wv.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}

func (wv *WebView) selectionDebounceInterval() time.Duration {
	if wv == nil || wv.selectionDebounceDelay == nil {
		return clipboardSelectionDebounceDelay
	}
	return *wv.selectionDebounceDelay
}

func (wv *WebView) selectionDebounceScheduler() func(time.Duration, func()) stoppableTimer {
	if wv != nil && wv.selectionDebounceSchedule != nil {
		return wv.selectionDebounceSchedule
	}
	return func(delay time.Duration, fn func()) stoppableTimer {
		return time.AfterFunc(delay, fn)
	}
}

func (wv *WebView) scheduleSelectionUpdate(text string) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.Lock()
	if wv.destroyed.Load() || wv.engine == nil {
		wv.mu.Unlock()
		return
	}
	if wv.focusedEditable {
		wv.mu.Unlock()
		if wv.ctx != nil {
			logging.FromContext(wv.ctx).Debug().
				Int("text_len", len(text)).
				Msg("cef: selection auto-copy skipped while editable focused")
		}
		return
	}
	wv.selectionDebounceSeq++
	seq := wv.selectionDebounceSeq
	if timer := wv.selectionDebounceTimer; timer != nil {
		timer.Stop()
	}
	delay := wv.selectionDebounceInterval()
	if delay <= 0 {
		wv.selectionDebounceTimer = nil
		wv.mu.Unlock()
		wv.flushSelectionUpdate(seq, text)
		return
	}
	scheduler := wv.selectionDebounceScheduler()
	wv.selectionDebounceTimer = scheduler(delay, func() {
		wv.flushSelectionUpdate(seq, text)
	})
	wv.mu.Unlock()
}

func (wv *WebView) flushSelectionUpdate(seq uint64, text string) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.Lock()
	if wv.destroyed.Load() || wv.focusedEditable || seq != wv.selectionDebounceSeq {
		wv.mu.Unlock()
		return
	}
	engine := wv.engine
	viewID := wv.id
	wv.mu.Unlock()
	if engine != nil {
		if wv.ctx != nil {
			logging.FromContext(wv.ctx).Debug().
				Int("text_len", len(text)).
				Msg("cef: debounced selection update flushed")
		}
		engine.handleClipboardSelectionUpdate(viewID, text)
	}
}

func (wv *WebView) selectedTextSnapshot() string {
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.selectedText
}

func (wv *WebView) bridgeInputOptions() cef2gtk.InputOptions {
	if wv == nil {
		return cef2gtk.InputOptions{}
	}
	return cef2gtk.InputOptions{
		Scale: 0,
		Scroll: cef2gtk.ScrollOptions{
			WheelMultiplier:      wv.inputConfig.ScrollWheelMultiplier,
			PreciseMultiplier:    wv.inputConfig.ScrollPreciseMultiplier,
			HorizontalMultiplier: wv.inputConfig.ScrollHorizontalMultiplier,
			VerticalMultiplier:   wv.inputConfig.ScrollVerticalMultiplier,
			MaxDelta:             wv.inputConfig.ScrollMaxDelta,
			TouchpadInertia:      wv.inputConfig.ScrollTouchpadInertia,
			WheelSmoothing:       wv.inputConfig.ScrollWheelSmoothing,
		},
		OnMiddleClick: func(_, _ float64) bool {
			return wv.handleMiddleClickFromBridge()
		},
		OnClickDiagnostic: wv.logClickDiagnostic,
		OnScroll:          wv.handleScrollInput,
		NavigationSwipe: cef2gtk.NavigationSwipeOptions{
			// Dumber handles thresholding and progress UI locally from OnScroll so
			// horizontal scrolling continues to reach CEF while history navigation
			// waits for a deliberate release past the visual threshold.
			Enabled: false,
		},
		SelectionText: wv.selectedTextSnapshot,
		OnClipboardShortcut: func(action, text string) {
			if wv.engine != nil {
				wv.engine.handleExplicitClipboardBridgeText(wv.id, action, text)
			}
		},
	}
}

// handleScrollInput is invoked by cef2gtk from GTK scroll event callbacks on
// the GTK main thread, which keeps lazy touchpad recognizer ownership
// single-threaded while every scroll event is still forwarded to CEF.
func (wv *WebView) handleScrollInput(event cef2gtk.ScrollEvent) cef2gtk.ScrollDecision {
	wv.handleTouchpadNavigationScroll(event)
	return wv.handleScrollInputDiagnostic(event)
}

func (wv *WebView) handleTouchpadNavigationScroll(event cef2gtk.ScrollEvent) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	if !wv.inputConfig.TouchpadNavigationEnabled {
		return
	}
	wv.mu.Lock()
	if wv.destroyed.Load() {
		wv.mu.Unlock()
		return
	}
	if wv.touchpadNavigation == nil {
		wv.touchpadNavigation = newTouchpadNavigationRecognizer()
	}
	result := wv.touchpadNavigation.Handle(touchpadNavigationInput{
		Event:        event,
		Config:       wv.inputConfig,
		CanGoBack:    wv.canGoBack,
		CanGoForward: wv.canGoFwd,
		ViewWidth:    wv.touchpadNavigationViewWidth(),
	})
	wv.mu.Unlock()
	if result.HasIndicator {
		wv.emitTouchpadNavigationGesture(result.Indicator)
	}
	if result.HasAction {
		wv.handleNavigationSwipeAction(result.Action)
	}
}

func (wv *WebView) touchpadNavigationViewWidth() float64 {
	if wv == nil || wv.nativeWidget == nil {
		return 0
	}
	if width := wv.nativeWidget.GetAllocatedWidth(); width > 0 {
		return float64(width)
	}
	return float64(wv.nativeWidget.GetWidth())
}

func (wv *WebView) emitTouchpadNavigationGesture(gesture entity.TouchpadNavigationGesture) {
	if wv == nil {
		return
	}
	wv.mu.RLock()
	cb := wv.callbacks
	wv.mu.RUnlock()
	if cb != nil && cb.OnTouchpadNavigationGesture != nil {
		// Scroll input is delivered from GTK callbacks, so invoking directly keeps
		// progress and final indicators ordered before any navigation action.
		cb.OnTouchpadNavigationGesture(gesture)
	}
}

func (wv *WebView) handleScrollInputDiagnostic(event cef2gtk.ScrollEvent) cef2gtk.ScrollDecision {
	if event.Phase != cef2gtk.ScrollPhaseUpdate || (math.Abs(event.DX) == 0 && math.Abs(event.DY) == 0) {
		return cef2gtk.ScrollForwardToCEF
	}

	wv.inputDiagMu.Lock()
	wv.inputDiagEvents++
	wv.inputDiagDX += event.DX
	wv.inputDiagDY += event.DY
	wv.inputDiagDeltaXSum += int64(event.DeltaX)
	wv.inputDiagDeltaYSum += int64(event.DeltaY)
	now := time.Now()
	if !wv.inputDiagLastLog.IsZero() && now.Sub(wv.inputDiagLastLog) < time.Second {
		wv.inputDiagMu.Unlock()
		return cef2gtk.ScrollForwardToCEF
	}
	count := wv.inputDiagEvents
	dx, dy := wv.inputDiagDX, wv.inputDiagDY
	deltaX, deltaY := wv.inputDiagDeltaXSum, wv.inputDiagDeltaYSum
	wv.inputDiagEvents = 0
	wv.inputDiagDX = 0
	wv.inputDiagDY = 0
	wv.inputDiagDeltaXSum = 0
	wv.inputDiagDeltaYSum = 0
	wv.inputDiagLastLog = now
	wv.inputDiagMu.Unlock()

	logging.FromContext(wv.ctx).Trace().
		Uint64("webview_id", uint64(wv.id)).
		Int("events", count).
		Str("phase", fmt.Sprint(event.Phase)).
		Str("unit", fmt.Sprint(event.Unit)).
		Bool("unit_known", event.UnitKnown).
		Float64("dx_sum", dx).
		Float64("dy_sum", dy).
		Int64("cef_delta_x_sum", deltaX).
		Int64("cef_delta_y_sum", deltaY).
		Float64("scroll_wheel_multiplier", wv.inputConfig.ScrollWheelMultiplier).
		Float64("scroll_precise_multiplier", wv.inputConfig.ScrollPreciseMultiplier).
		Float64("scroll_horizontal_multiplier", wv.inputConfig.ScrollHorizontalMultiplier).
		Float64("scroll_vertical_multiplier", wv.inputConfig.ScrollVerticalMultiplier).
		Int32("scroll_max_delta", wv.inputConfig.ScrollMaxDelta).
		Bool("nav_enabled", wv.inputConfig.TouchpadNavigationEnabled).
		Float64("nav_min_delta", wv.inputConfig.TouchpadNavigationMinDelta).
		Float64("nav_max_vertical_ratio", wv.inputConfig.TouchpadNavigationMaxVerticalRatio).
		Bool("can_go_back", wv.CanGoBack()).
		Bool("can_go_forward", wv.CanGoForward()).
		Msg("cef: touchpad scroll diagnostic")

	return cef2gtk.ScrollForwardToCEF
}

func (wv *WebView) handleNavigationSwipeAction(action cef2gtk.NavigationSwipeAction) {
	if wv.ctx != nil {
		logging.FromContext(wv.ctx).Debug().
			Uint64("webview_id", uint64(wv.id)).
			Str("action", fmt.Sprint(action)).
			Bool("can_go_back", wv.CanGoBack()).
			Bool("can_go_forward", wv.CanGoForward()).
			Msg("cef: touchpad navigation swipe recognized")
	}

	switch action {
	case cef2gtk.NavigationSwipeBack:
		if err := wv.GoBack(wv.ctx); err != nil && wv.ctx != nil {
			logging.FromContext(wv.ctx).Warn().Err(err).Msg("touchpad back navigation failed")
		}
	case cef2gtk.NavigationSwipeForward:
		if err := wv.GoForward(wv.ctx); err != nil && wv.ctx != nil {
			logging.FromContext(wv.ctx).Warn().Err(err).Msg("touchpad forward navigation failed")
		}
	}
}

func (wv *WebView) viewBridgeScale() float64 {
	if wv == nil || wv.viewBridge == nil {
		return 1
	}
	return normalizeScale(float64(wv.viewBridge.DeviceScaleFactor()))
}

// osrBackingScaleFactor reports the bridge's OSR backing scale used for view,
// popup, and input geometry. It is 1 when the bridge uses CEF's normal logical
// OSR contract.
func (wv *WebView) osrBackingScaleFactor() float64 {
	if wv == nil || wv.viewBridge == nil {
		return 1
	}
	return normalizeScale(wv.viewBridge.OSRBackingScaleFactor())
}

// pageZoomCompensation reports the compensation of the OSR geometry contract
// currently active in the render bridge. It is 1 when the bridge is missing or
// uses CEF's normal logical OSR contract, and it must never be persisted: user
// page zoom stays a user-facing value that survives output and density changes.
func (wv *WebView) pageZoomCompensation() float64 {
	if wv == nil {
		return 1
	}
	wv.mu.RLock()
	bridge := wv.zoomCompensation
	wv.mu.RUnlock()
	if bridge == nil {
		return 1
	}
	return normalizeScale(bridge.PageZoomCompensation())
}

func (wv *WebView) recordAppliedZoomCompensation(compensation float64) {
	if wv == nil {
		return
	}
	wv.lastAppliedZoomCompensationBits.Store(math.Float64bits(normalizeScale(compensation)))
}

func (wv *WebView) clearAppliedZoomCompensation() {
	if wv == nil {
		return
	}
	wv.lastAppliedZoomCompensationBits.Store(0)
}

// appliedZoomCompensation returns the compensation of the most recent zoom
// application, or 0 when no zoom has been applied to the current host.
func (wv *WebView) appliedZoomCompensation() float64 {
	if wv == nil {
		return 0
	}
	bits := wv.lastAppliedZoomCompensationBits.Load()
	if bits == 0 {
		return 0
	}
	return math.Float64frombits(bits)
}

// shouldReapplyZoomForCompensation reports whether page zoom must be applied
// again for compensation. An unknown applied compensation always reapplies; an
// unchanged one never does, so an output transition that keeps the same OSR
// contract causes no redundant reapplication.
func (wv *WebView) shouldReapplyZoomForCompensation(compensation float64) bool {
	if wv == nil {
		return false
	}
	applied := wv.appliedZoomCompensation()
	if applied == 0 {
		return true
	}
	return applied != normalizeScale(compensation)
}

func (wv *WebView) handleMiddleClickFromBridge() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	hoverURI := wv.lastHoverURI
	cb := wv.callbacks
	wv.mu.RUnlock()
	if hoverURI == "" || cb == nil || cb.OnLinkMiddleClick == nil {
		wv.markFormEdited() // The page may paste the primary selection.
		return false
	}
	uri := hoverURI
	wv.runOnGTK(func() {
		cb.OnLinkMiddleClick(uri)
	})
	return true
}

func (wv *WebView) scheduleLoadWatchdogs(loadSeq uint64) {
	for _, delay := range cefLoadWatchdogDelays {
		d := delay
		time.AfterFunc(d, func() {
			wv.logLoadWatchdog(loadSeq, d)
		})
	}
}

func (wv *WebView) logLoadWatchdog(loadSeq uint64, delay time.Duration) {
	if wv == nil || wv.destroyed.Load() || wv.ctx == nil {
		return
	}

	wv.mu.RLock()
	currentSeq := wv.loadDiagSeq
	loading := wv.isLoading
	uri := wv.uri
	title := wv.title
	progress := wv.progress
	pendingURI := wv.pendingURI
	startedAt := wv.loadDiagStartedAt
	lastProgressAt := wv.loadDiagLastProgressAt
	lastAddressAt := wv.loadDiagLastAddressAt
	lastLoadStateAt := wv.loadDiagLastLoadStateAt
	wv.mu.RUnlock()

	if loadSeq != currentSeq || !loading {
		return
	}

	var acceleratedPaints, softwarePaints, unsupportedPaints, acceleratedPaintErrors, importFailures, renderFailures int
	var surfaceWidth, surfaceHeight int32 = 1, 1
	var surfaceScale float32 = 1
	if wv.viewBridge != nil {
		diag := wv.viewBridge.Diagnostics()
		acceleratedPaints = diag.AcceleratedPaints
		softwarePaints = diag.SoftwarePaints
		unsupportedPaints = diag.UnsupportedPaints
		acceleratedPaintErrors = diag.AcceleratedPaintErrors
		importFailures = diag.ImportFailures
		renderFailures = diag.RenderFailures
		surfaceWidth, surfaceHeight = wv.viewBridge.Size()
		surfaceScale = wv.viewBridge.DeviceScaleFactor()
	}

	now := time.Now()
	logging.FromContext(wv.ctx).Debug().
		Uint64("load_seq", loadSeq).
		Int64("watch_delay_ms", delay.Milliseconds()).
		Int64("since_start_ms", sinceTimestampMs(startedAt, now)).
		Int64("since_progress_ms", sinceTimestampMs(lastProgressAt, now)).
		Int64("since_address_ms", sinceTimestampMs(lastAddressAt, now)).
		Int64("since_load_state_ms", sinceTimestampMs(lastLoadStateAt, now)).
		Str("uri", logging.TruncateURL(uri, logging.PermissionLogURLMaxLen)).
		Str("title", title).
		Float64("progress", progress).
		Str("pending_uri", logging.TruncateURL(pendingURI, logging.PermissionLogURLMaxLen)).
		Int32("surface_width", surfaceWidth).
		Int32("surface_height", surfaceHeight).
		Float32("surface_scale", surfaceScale).
		Int("accelerated_paints", acceleratedPaints).
		Int("software_paints", softwarePaints).
		Int("unsupported_paints", unsupportedPaints).
		Int("accelerated_paint_errors", acceleratedPaintErrors).
		Int("import_failures", importFailures).
		Int("render_failures", renderFailures).
		Msg("cef: loading watchdog")
}

func (wv *WebView) pendingNavigationURI() string {
	if wv == nil {
		return ""
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.pendingURI
}

func (wv *WebView) pendingNavigationSnapshot() (string, uint64) {
	if wv == nil {
		return "", 0
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.pendingURI, wv.pendingIntentID
}

func (wv *WebView) setPendingNavigationLocked(uri string, at time.Time) {
	wv.pendingURI = uri
	wv.pendingURIStartedAt = time.Time{}
	wv.pendingIssued = false
	if uri == "" {
		wv.pendingURISetAt = time.Time{}
		wv.pendingIntentID = 0
		return
	}
	wv.pendingURISetAt = at
	// Every explicit request installs a new intent, including repeated
	// same-URL requests; lifecycle replay never calls this.
	wv.pendingIntentNext++
	wv.pendingIntentID = wv.pendingIntentNext
}

func (wv *WebView) markPendingNavigationStartedLocked(uri string, at time.Time) {
	if !pendingURIEquivalent(wv.pendingURI, uri) {
		return
	}
	wv.pendingURIStartedAt = at
}

func (wv *WebView) clearPendingNavigationLocked() string {
	cleared := wv.pendingURI
	wv.pendingURI = ""
	wv.pendingURISetAt = time.Time{}
	wv.pendingURIStartedAt = time.Time{}
	wv.pendingIntentID = 0
	wv.pendingIssued = false
	return cleared
}

func (wv *WebView) clearPendingNavigationIfEquivalentLocked(uri string) bool {
	if !pendingURIEquivalent(wv.pendingURI, uri) {
		return false
	}
	wv.clearPendingNavigationLocked()
	return true
}

// rearmPendingNavigationAfterBlankLoadEnd reopens an issued intent after the
// initial about:blank commit: Chromium can drop LoadURL while that commit is in progress.
// The intent ID prevents a stale load-end callback from rearming a newer request.
func (wv *WebView) rearmPendingNavigationAfterBlankLoadEnd(intentID uint64) bool {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	if intentID == 0 || wv.pendingIntentID != intentID || wv.pendingURI == "" || !wv.pendingIssued {
		return false
	}
	wv.pendingIssued = false
	wv.pendingURIStartedAt = time.Time{}
	return true
}

func (wv *WebView) hasObservedAddressForPendingNavigationLocked() bool {
	if strings.TrimSpace(wv.pendingURI) == "" || strings.TrimSpace(wv.uri) == "" {
		return false
	}
	if wv.loadDiagLastAddressAt.IsZero() || wv.pendingURIStartedAt.IsZero() {
		return false
	}
	return !wv.loadDiagLastAddressAt.Before(wv.pendingURIStartedAt)
}

func (wv *WebView) schedulePendingNavigationReplay() {
	if wv == nil {
		return
	}
	// Capture the intent at schedule time; a rapid replacement installs a new
	// intent and stale tasks for the old ID must return without submitting.
	_, intentID := wv.pendingNavigationSnapshot()
	wv.schedulePendingNavigationReplayForIntent(0, intentID)
}

func (wv *WebView) schedulePendingNavigationReplayForIntent(attempt int, intentID uint64) {
	if wv == nil || wv.destroyed.Load() || intentID == 0 {
		return
	}
	task := cefNewTask(cefTaskFunc(func() {
		wv.replayPendingNavigationForIntent(attempt, intentID)
	}))
	if task == nil {
		return
	}
	var result int32
	if attempt <= 0 {
		result = cefPostTask(purecef.ThreadIDTidUi, task)
	} else {
		result = cefPostDelayedTask(purecef.ThreadIDTidUi, task, int64(pendingNavigationRetryDelay/time.Millisecond))
	}
	if result == 1 {
		return
	}
	if wv.ctx != nil {
		log := logging.FromContext(wv.ctx).Warn().
			Int("attempt", attempt).
			Int32("result", result)
		if attempt >= pendingNavigationMaxRetries {
			log.Msg("cef: failed to schedule pending navigation replay; retries exhausted")
		} else {
			log.Msg("cef: failed to schedule pending navigation replay; retrying")
		}
	}
	if attempt >= pendingNavigationMaxRetries {
		return
	}
	cefScheduleAfter(pendingNavigationRetryDelay, func() {
		wv.schedulePendingNavigationReplayForIntent(attempt+1, intentID)
	})
}

// replayPendingNavigationForIntent submits at most one LoadURL per navigation
// intent. Duplicate scheduled tasks for an already-issued intent return
// without resubmitting; stale tasks for a replaced intent return as well.
// Missing-frame and task-post failures retry only that same intent ID.
func (wv *WebView) replayPendingNavigationForIntent(attempt int, intentID uint64) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.RLock()
	uri := wv.pendingURI
	browser := wv.browser
	currentID := wv.pendingIntentID
	issued := wv.pendingIssued
	wv.mu.RUnlock()
	if uri == "" || browser == nil || currentID == 0 || intentID != currentID {
		return
	}
	if issued {
		// Already submitted for this intent; a blank OnLoadEnd scheduling a
		// second replay must not resubmit an in-flight navigation.
		return
	}
	frame := browser.GetMainFrame()
	if frame == nil {
		if attempt >= pendingNavigationMaxRetries {
			if wv.ctx != nil {
				logging.FromContext(wv.ctx).Warn().
					Int("attempt", attempt).
					Str("uri", logging.TruncateURL(uri, logging.PermissionLogURLMaxLen)).
					Msg("cef: pending navigation replay exhausted without main frame")
			}
			return
		}
		if wv.ctx != nil {
			logging.FromContext(wv.ctx).Debug().
				Int("attempt", attempt).
				Str("uri", logging.TruncateURL(uri, logging.PermissionLogURLMaxLen)).
				Msg("cef: pending navigation replay waiting for main frame")
		}
		wv.schedulePendingNavigationReplayForIntent(attempt+1, intentID)
		return
	}
	currentURL := frame.GetURL()
	if pendingURIEquivalent(currentURL, uri) {
		wv.mu.Lock()
		submitted := wv.pendingIntentID == intentID && wv.pendingIssued
		if submitted {
			wv.clearPendingNavigationIfEquivalentLocked(uri)
		}
		wv.mu.Unlock()
		if submitted {
			if wv.ctx != nil {
				logging.FromContext(wv.ctx).Debug().
					Int("attempt", attempt).
					Str("uri", logging.TruncateURL(uri, logging.PermissionLogURLMaxLen)).
					Msg("cef: pending navigation already active")
			}
			return
		}
		// Unissued explicit intent for the current URL (e.g. a same-URL
		// reload): browsers always bootstrap on about:blank, so this is a
		// fresh request that must proceed to the claim below, not be
		// cleared as already active.
	}
	// Claim submission only for the current unissued intent with a valid
	// frame; see claimPendingNavigationSubmission. Mark issued before the
	// foreign LoadURL, outside the lock.
	submitURI, claim := wv.claimPendingNavigationSubmission(intentID, browser.GetIdentifier())
	switch claim {
	case pendingClaimReplaced:
		// Browser was replaced between frame acquisition and claim; retry
		// the same intent so the new browser is used at execution time.
		wv.schedulePendingNavigationReplayForIntent(attempt+1, intentID)
	case pendingClaimReady:
		frame.LoadURL(submitURI)
		wv.resubmitIfBrowserReplaced(attempt, intentID, browser)
	}
	if wv.ctx != nil {
		logging.FromContext(wv.ctx).Debug().
			Int("attempt", attempt).
			Str("uri", logging.TruncateURL(uri, logging.PermissionLogURLMaxLen)).
			Msg("cef: replayed pending navigation")
	}
}

// resubmitIfBrowserReplaced re-checks the attached browser after the
// claim's foreign LoadURL: a replacement in between leaves the navigation on
// a stale frame while the intent reads issued. Clearing the issuance while
// the intent is still current keeps it replayable, and the retry goes to
// the current browser instead of dropping the navigation. Instance
// comparison follows the same pointer-wrapper convention as the claim.
func (wv *WebView) resubmitIfBrowserReplaced(attempt int, intentID uint64, submitted purecef.Browser) {
	wv.mu.Lock()
	replaced := wv.pendingIntentID == intentID && wv.pendingIssued && wv.browser != submitted
	if replaced {
		wv.pendingIssued = false
	}
	wv.mu.Unlock()
	if replaced {
		wv.schedulePendingNavigationReplayForIntent(attempt+1, intentID)
	}
}

type pendingClaimResult int

const (
	// pendingClaimStale means the intent changed, was issued, or was cleared:
	// the caller must return without submitting.
	pendingClaimStale pendingClaimResult = iota
	// pendingClaimReplaced means the browser was replaced between frame
	// acquisition and claim: the caller must retry the same intent.
	pendingClaimReplaced
	// pendingClaimReady means the intent was claimed: the caller submits uri.
	pendingClaimReady
)

// claimPendingNavigationSubmission re-reads state and claims submission for
// intentID only when it is still the current unissued intent. Browsers are
// correlated by identifier, matching codebase convention; all foreign calls
// happen outside the state lock. The final claim additionally requires the
// attached browser to still be the instance observed before the lock: a
// replacement between the identifier check and the claim is reported as
// replaced so the caller retries against the current browser instead of
// marking the intent issued and submitting to a stale frame. The issued
// mark is set before the caller performs the foreign LoadURL.
func (wv *WebView) claimPendingNavigationSubmission(intentID uint64, browserID int32) (string, pendingClaimResult) {
	wv.mu.RLock()
	if wv.pendingIntentID != intentID || wv.pendingIssued || wv.browser == nil {
		wv.mu.RUnlock()
		return "", pendingClaimStale
	}
	currentBrowser := wv.browser
	wv.mu.RUnlock()
	if currentBrowser.GetIdentifier() != browserID {
		return "", pendingClaimReplaced
	}
	wv.mu.Lock()
	defer wv.mu.Unlock()
	if wv.pendingIntentID != intentID || wv.pendingIssued || wv.browser == nil {
		return "", pendingClaimStale
	}
	// Interface identity comparison is safe here: attached browsers are
	// always the pointer wrappers delivered by CEF callbacks (mocks are
	// pointers as well), and no foreign call happens under the lock.
	if wv.browser != currentBrowser {
		return "", pendingClaimReplaced
	}
	wv.pendingIssued = true
	uri := wv.pendingURI
	wv.markPendingNavigationStartedLocked(uri, time.Now())
	return uri, pendingClaimReady
}

// documentIdentity is the private identity of a committed main-frame
// document: the callback browser identifier, the navigation intent ID, the
// document sequence, and the raw committed CEF URL. Conceptual and raw URL
// forms are never compared against each other.
type documentIdentity struct {
	browserID    int32
	intentID     uint64
	documentSeq  uint64
	committedURL string
}

// injectionEvent captures the navigation identity observed at main-frame
// load-end so the GTK-dispatched installation can drop stale events: an
// old main frame firing during process swap, or a queued callback outlived
// by a newer navigation. The browser is identified by its CEF identifier
// (matching codebase convention) rather than interface identity, which is
// neither panic-safe for arbitrary dynamic types nor proof of CEF object
// identity. noBrowserID marks captures taken while no browser was
// attached. The current URL alone never proves document identity.
type injectionEvent struct {
	documentIdentity
}

// noBrowserID marks an injection event captured while no browser was
// attached; such events cannot prove identity and are skipped.
const noBrowserID = int32(-1)

// captureInjectionEvent snapshots the navigation identity for a load-end
// event from the callback's browser, not from mutable WebView state. Called
// on the CEF thread; the identifier read is a foreign call made outside any
// state lock. Sourcing identity from the callback is what makes staleness
// detection work: a queued event from a replaced browser keeps the OLD
// identifier and fails revalidation, while stamping the current wv.browser
// would bless it. Same-browser navigations are distinguished by the pending
// intent generation and committed document. Repeated load-end notifications
// for the same document share the sequence and are installed once.
func (wv *WebView) captureInjectionEvent(browser purecef.Browser, frameURL string) injectionEvent {
	if wv == nil || browser == nil {
		return injectionEvent{documentIdentity: documentIdentity{browserID: noBrowserID}}
	}
	browserID := browser.GetIdentifier()
	wv.mu.RLock()
	intentID := wv.pendingIntentID
	documentSeq := wv.documentSeq
	wv.mu.RUnlock()
	return injectionEvent{
		documentIdentity: documentIdentity{
			browserID:    browserID,
			intentID:     intentID,
			documentSeq:  documentSeq,
			committedURL: strings.TrimSpace(frameURL),
		},
	}
}

func pendingURIEquivalent(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return toConceptualInternalURL(strings.TrimSpace(a)) == toConceptualInternalURL(strings.TrimSpace(b))
}

func sinceTimestampMs(ts, now time.Time) int64 {
	if ts.IsZero() {
		return -1
	}
	return now.Sub(ts).Milliseconds()
}

func (wv *WebView) updateHoverURI(uri string) {
	wv.mu.Lock()
	wv.lastHoverURI = uri
	wv.mu.Unlock()
}

// scheduleZoomRefresh posts two invalidation requests to the CEF UI thread:
//   - 16ms delay: one frame at 60fps, gives the renderer time to process
//     the zoom IPC before we request the first repaint.
//   - 48ms delay: three frames at 60fps, a second invalidation to catch
//     any compositor frame that was still in-flight during the first.
//
// These values are empirically tuned for CEF's async zoom application.
func (wv *WebView) scheduleZoomRefresh() {
	for _, delayMs := range [...]int64{16, 48} {
		task := cefNewTask(cefTaskFunc(func() {
			if wv.destroyed.Load() {
				return
			}
			wv.mu.RLock()
			host := wv.host
			wv.mu.RUnlock()
			if host == nil {
				return
			}
			host.Invalidate(purecef.PaintElementTypePetView)
		}))
		if task == nil {
			continue
		}
		cefPostDelayedTask(purecef.ThreadIDTidUi, task, delayMs)
	}
}

// scheduleZoomReadback posts two diagnostic readbacks to verify zoom applied:
//   - 0ms delay: immediate check on the CEF UI thread to log the zoom level
//     right after SetZoomLevel returns (usually still the old value).
//   - 64ms delay: four frames at 60fps, enough time for the renderer to
//     process the zoom IPC and reflect the new level back to the browser.
//
// These values are empirically tuned for CEF's async zoom application.
//
// Both readbacks are decoded with the compensation of the application they
// diagnose and are skipped when a newer application superseded it, so a stale
// CEF zoom level is never relabelled with a newer compensation.
func (wv *WebView) scheduleZoomReadback(expectedPageZoom, expectedLevel, compensation float64, epoch uint64) {
	compensation = normalizeScale(compensation)
	for _, delayMs := range [...]int64{0, 64} {
		task := cefNewTask(cefTaskFunc(func() {
			if wv.destroyed.Load() || wv.zoomApplicationEpoch.Load() != epoch {
				return
			}
			if wv.appliedZoomCompensation() != compensation {
				return
			}
			wv.mu.RLock()
			host := wv.host
			wv.mu.RUnlock()
			if host == nil {
				return
			}
			surfaceScale := wv.viewBridgeScale()
			actualLevel := host.GetZoomLevel()
			logging.FromContext(wv.ctx).Debug().
				Int64("delay_ms", delayMs).
				Float64("expected_factor", expectedPageZoom).
				Float64("expected_cef_level", expectedLevel).
				Float64("actual_factor", pageZoomFromCEFLevel(actualLevel, compensation)).
				Float64("actual_cef_factor", factorFromCEFZoom(actualLevel)).
				Float64("actual_cef_level", actualLevel).
				Float64("page_zoom_compensation", compensation).
				Float64("surface_scale", surfaceScale).
				Msg("cef: zoom level readback")
		}))
		if task == nil {
			continue
		}
		cefPostDelayedTask(purecef.ThreadIDTidUi, task, delayMs)
	}
}

// reapplyCurrentZoomForBackingScale reapplies the current user page zoom after
// the bridge reported a different OSR page-zoom compensation, so the CSS
// viewport keeps matching the GTK logical view size. User page zoom itself is
// never mutated by an output transition.
func (wv *WebView) reapplyCurrentZoomForBackingScale(reason string) {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.mu.RLock()
	host := wv.host
	wv.mu.RUnlock()
	if host == nil {
		return
	}
	pageZoom := wv.GetZoomLevel()
	compensation := wv.pageZoomCompensation()
	wv.applyZoomForCompensation(host, pageZoom, compensation)
	logging.FromContext(wv.ctx).Debug().
		Str("reason", reason).
		Float64("factor", pageZoom).
		Float64("cef_level", cefZoomFromPageZoom(pageZoom, compensation)).
		Float64("page_zoom_compensation", compensation).
		Msg("cef: reapplied zoom after OSR page-zoom compensation change")
}

// postToGTK queues fn on the GTK main loop. It is a seam for tests.
var postToGTK = func(fn func()) {
	// Heap-allocate the callback so it survives until glib invokes it.
	cb := new(glib.SourceOnceFunc)
	*cb = func(_ uintptr) {
		fn()
	}
	glib.IdleAddOnce(cb, 0)
}

func (wv *WebView) runOnGTK(fn func()) {
	if fn == nil {
		return
	}
	if wv.gtkDispatch != nil {
		wv.gtkDispatch(fn)
		return
	}
	// When engine is nil (test/bootstrap), call directly.
	if wv.engine == nil {
		fn()
		return
	}
	postToGTK(fn)
}

func (wv *WebView) isOnGTKThread() bool {
	mainContext := glib.MainContextDefault()
	return mainContext != nil && mainContext.IsOwner()
}

// runOnGTKSync executes fn on the GTK main context and waits for completion.
// Callers already running on the GTK thread execute inline to avoid
// self-deadlocking while waiting for an IdleAddOnce callback. Calls are bounded
// so a wedged GTK loop cannot block CEF callbacks forever.
func (wv *WebView) runOnGTKSync(fn func()) syncdispatch.SyncDispatchResult {
	return wv.runOnGTKSyncLabel("cef.gtk_sync", fn)
}

func (wv *WebView) runOnGTKSyncLabel(label string, fn func()) syncdispatch.SyncDispatchResult {
	return wv.runOnGTKSyncLabelAllowLateStart(label, false, fn)
}

func (wv *WebView) runOnGTKSyncLabelAllowLateStart(
	label string,
	allowLateStartAfterTimeout bool,
	fn func(),
) syncdispatch.SyncDispatchResult {
	if wv == nil {
		if fn != nil {
			fn()
		}
		return syncdispatch.SyncDispatchResult{Label: label, Status: syncdispatch.SyncDispatchInline}
	}
	if wv.engine == nil && wv.gtkSyncDispatch == nil && wv.gtkSyncIsOwner == nil {
		if fn != nil {
			fn()
		}
		return syncdispatch.SyncDispatchResult{Label: label, Status: syncdispatch.SyncDispatchInline}
	}

	isOwner := wv.gtkSyncIsOwner
	if isOwner == nil {
		isOwner = wv.isOnGTKThread
	}
	dispatch := wv.gtkSyncDispatch
	if dispatch == nil {
		dispatch = wv.runOnGTK
	}
	timeout := wv.gtkSyncTimeout
	if timeout <= 0 {
		timeout = cefGTKSyncDispatchTimeout
	}

	result := syncdispatch.RunSynchronousDispatch(syncdispatch.SyncDispatchOptions{
		Label:                      label,
		Timeout:                    timeout,
		IsOwner:                    isOwner,
		Dispatch:                   dispatch,
		AllowLateStartAfterTimeout: allowLateStartAfterTimeout,
	}, fn)
	wv.logGTKSyncDispatchResult(result)
	return result
}

func (wv *WebView) logGTKSyncDispatchResult(result syncdispatch.SyncDispatchResult) {
	if wv == nil {
		return
	}
	logger := logging.FromContext(wv.ctx)
	switch result.Status {
	case syncdispatch.SyncDispatchTimedOut:
		logger.Warn().
			Str("dispatch_label", result.Label).
			Dur("elapsed", result.Elapsed).
			Dur("timeout", wv.effectiveGTKSyncTimeout()).
			Uint64("webview_id", uint64(wv.id)).
			Msg("cef: GTK synchronous dispatch timed out before callback started")
	case syncdispatch.SyncDispatchCompletedAfterTimeout:
		logger.Warn().
			Str("dispatch_label", result.Label).
			Dur("elapsed", result.Elapsed).
			Dur("timeout", wv.effectiveGTKSyncTimeout()).
			Uint64("webview_id", uint64(wv.id)).
			Msg("cef: GTK synchronous dispatch completed after timeout")
	case syncdispatch.SyncDispatchQueuedAfterTimeout:
		logger.Warn().
			Str("dispatch_label", result.Label).
			Dur("elapsed", result.Elapsed).
			Dur("timeout", wv.effectiveGTKSyncTimeout()).
			Uint64("webview_id", uint64(wv.id)).
			Msg("cef: GTK synchronous dispatch left queued after timeout")
	case syncdispatch.SyncDispatchCompleted:
		if result.Elapsed >= cefGTKSyncDispatchSlowThreshold {
			logger.Debug().
				Str("dispatch_label", result.Label).
				Dur("elapsed", result.Elapsed).
				Uint64("webview_id", uint64(wv.id)).
				Msg("cef: GTK synchronous dispatch completed slowly")
		}
	}
}

func (wv *WebView) effectiveGTKSyncTimeout() time.Duration {
	if wv != nil && wv.gtkSyncTimeout > 0 {
		return wv.gtkSyncTimeout
	}
	return cefGTKSyncDispatchTimeout
}

func errGTKSyncDispatchIncomplete(operation string, result syncdispatch.SyncDispatchResult) error {
	return fmt.Errorf("%s: GTK dispatch did not complete: %s", operation, result.Status)
}

func (wv *WebView) runCloseCallbacks() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	callbacks := append([]func(){}, wv.closeCallbacks...)
	wv.closeCallbacks = nil
	if wv.popupLifecycleClose != nil {
		callbacks = append(callbacks, wv.popupLifecycleClose)
		wv.popupLifecycleClose = nil
	}
	wv.mu.Unlock()
	if len(callbacks) == 0 {
		return
	}
	wv.runOnGTK(func() {
		for _, fn := range callbacks {
			if fn != nil {
				fn()
			}
		}
	})
}

func (wv *WebView) runNavigationCallbacks(uri string) {
	if wv == nil {
		return
	}
	wv.mu.RLock()
	callbacks := append([]func(string){}, wv.navigationCallbacks...)
	wv.mu.RUnlock()
	if len(callbacks) == 0 {
		return
	}
	wv.runOnGTK(func() {
		for _, fn := range callbacks {
			if fn != nil {
				fn(uri)
			}
		}
	})
}

func (wv *WebView) shouldStartBrowserCreateFromSizeObserver() bool {
	if wv == nil {
		return false
	}
	wv.mu.RLock()
	defer wv.mu.RUnlock()
	return wv.pendingCreate != nil && !wv.initialBrowserCreateResizeHandled
}

func (wv *WebView) markInitialBrowserCreateResizeHandled() {
	if wv == nil {
		return
	}
	wv.mu.Lock()
	defer wv.mu.Unlock()
	wv.initialBrowserCreateResizeHandled = true
}

func (wv *WebView) takePendingCreate() *pendingBrowserCreate {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	pc := wv.pendingCreate
	wv.pendingCreate = nil
	return pc
}

// pageScrollWheelEvent builds the CEF mouse wheel event used for keyboard-driven
// Vim Mode scrolling. It targets the center of the current OSR view so the
// scroll goes through Chromium's compositor/input pipeline instead of a series
// of synthetic key taps.
func (wv *WebView) pageScrollWheelEvent() purecef.MouseEvent {
	width, height := int32(1), int32(1)
	if wv != nil && wv.viewBridge != nil {
		width, height = wv.viewBridge.Size()
	}
	scale := normalizeScale(wv.osrBackingScaleFactor())
	return purecef.MouseEvent{
		X:         int32(math.Floor(float64(width) * scale / 2)),
		Y:         int32(math.Floor(float64(height) * scale / 2)),
		Modifiers: uint32(purecef.EventFlagsEventflagPrecisionScrollingDelta),
	}
}

func pageScrollWheelDeltas(request port.PageScrollRequest) (deltaX, deltaY int32) {
	return int32(-request.FallbackDX), int32(-request.FallbackDY)
}

// ScrollPage resolves a DOM scroll target when the browser is ready so an
// exhausted nested scroller can hand off automatically to its ancestor or the
// document. With wheel smoothing enabled the request becomes one inertial
// engine impulse (key repeat joins the live burst, release coasts); the
// legacy queue stays reserved for fallback. Native precision-wheel input
// remains the pre-frame fallback.
func (wv *WebView) ScrollPage(ctx context.Context, request port.PageScrollRequest) error {
	if wv == nil {
		return errors.New("cef: webview is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := request.Validate(); err != nil {
		return err
	}
	if wv.destroyed.Load() {
		return errDestroyed
	}

	deltaX, deltaY := pageScrollWheelDeltas(request)
	if wv.injectPageScroll(deltaX, deltaY) {
		return nil
	}

	wv.mu.RLock()
	host := wv.host
	browser := wv.browser
	wv.mu.RUnlock()
	if browser != nil {
		wv.enqueuePageScroll(request)
		return nil
	}
	if host != nil {
		deltaX, deltaY := pageScrollWheelDeltas(request)
		if deltaX != 0 || deltaY != 0 {
			event := wv.pageScrollWheelEvent()
			host.SendMouseWheelEvent(&event, deltaX, deltaY)
		}
		return nil
	}

	wv.RunJavaScript(ctx, webutil.BuildPageScrollByJS(request.FallbackDX, request.FallbackDY))
	return nil
}

func (wv *WebView) enqueuePageScroll(request port.PageScrollRequest) {
	q := &wv.pageScrollQueue
	q.mu.Lock()
	if request.Continuous {
		q.heldDX = saturatingPageScrollAdd(q.heldDX, request.FallbackDX)
		q.heldDY = saturatingPageScrollAdd(q.heldDY, request.FallbackDY)
	} else {
		q.tapDX = saturatingPageScrollAdd(q.tapDX, request.FallbackDX)
		q.tapDY = saturatingPageScrollAdd(q.tapDY, request.FallbackDY)
	}
	q.mu.Unlock()
	wv.ensurePageScrollFlush()
}

func (wv *WebView) ensurePageScrollFlush() {
	q := &wv.pageScrollQueue
	q.mu.Lock()
	if q.flushPending || (q.tapDX == 0 && q.tapDY == 0 && q.heldDX == 0 && q.heldDY == 0) {
		q.mu.Unlock()
		return
	}
	q.flushPending = true
	q.mu.Unlock()

	if wv.engine == nil {
		wv.drainPageScrollSynchronously()
		return
	}
	task := cefNewTask(cefTaskFunc(wv.flushPageScroll))
	if task == nil || cefPostTask(purecef.ThreadIDTidUi, task) != 1 {
		// Schedule failed: drop held (cancel semantics) and synchronously drain
		// any queued tap so it cannot remain stranded with flushPending cleared.
		q.mu.Lock()
		q.heldDX = 0
		q.heldDY = 0
		q.mu.Unlock()
		wv.drainPageScrollSynchronously()
	}
}

func (wv *WebView) drainPageScrollSynchronously() {
	q := &wv.pageScrollQueue
	for {
		wv.drainPageScrollOnce()
		q.mu.Lock()
		hasWork := q.tapDX != 0 || q.tapDY != 0 || q.heldDX != 0 || q.heldDY != 0
		if !hasWork {
			q.flushPending = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}

func (wv *WebView) flushPageScroll() {
	wv.drainPageScrollOnce()

	q := &wv.pageScrollQueue
	q.mu.Lock()
	q.flushPending = false
	hasWork := q.tapDX != 0 || q.tapDY != 0 || q.heldDX != 0 || q.heldDY != 0
	q.mu.Unlock()
	if hasWork {
		wv.ensurePageScrollFlush()
	}
}

func (wv *WebView) drainPageScrollOnce() {
	q := &wv.pageScrollQueue
	q.mu.Lock()
	tapDX, tapDY := q.tapDX, q.tapDY
	heldDX, heldDY := q.heldDX, q.heldDY
	heldGeneration := q.generation
	beforeExecute := q.beforeExecute
	if tapDX == 0 && tapDY == 0 && heldDX == 0 && heldDY == 0 {
		q.mu.Unlock()
		return
	}
	q.tapDX, q.tapDY, q.heldDX, q.heldDY = 0, 0, 0, 0
	q.mu.Unlock()

	if beforeExecute != nil {
		beforeExecute()
	}

	// commitMu makes the generation check and the start of ExecuteJavaScript
	// linearizable with CancelPageScroll. The queue mutex is released before
	// taking it and before CEF execution, so JavaScript callbacks may enqueue a
	// successor without deadlocking; flushPending still bounds that to one task.
	q.commitMu.Lock()
	q.mu.Lock()
	if heldGeneration != q.generation {
		heldDX, heldDY = 0, 0
	}
	q.mu.Unlock()
	if dx, dy := tapDX+heldDX, tapDY+heldDY; (dx != 0 || dy != 0) && !wv.destroyed.Load() {
		wv.executeJavaScriptNow(webutil.BuildPageScrollByJS(dx, dy))
	}
	q.commitMu.Unlock()
}

// CancelPageScroll invalidates all accepted but unconsumed held-key deltas.
// Tap deltas remain queued so a quick press always retains its 80/320 px step.
// Returning is also a barrier: an old held batch cannot start afterward.
func (wv *WebView) CancelPageScroll(_ context.Context) {
	q := &wv.pageScrollQueue
	q.commitMu.Lock()
	q.mu.Lock()
	q.generation++
	q.heldDX = 0
	q.heldDY = 0
	q.mu.Unlock()
	q.commitMu.Unlock()
}

// EnableAccessibility records a request to enable CEF accessibility and applies
// it once the browser host exists. Destroyed views never enable. Calls before
// host attachment remain pending until OnAfterCreated applies them.
func (wv *WebView) EnableAccessibility() {
	if wv == nil || wv.destroyed.Load() {
		return
	}
	wv.a11yRequested.Store(true)
	wv.applyAccessibilityIfReady()
}

// applyAccessibilityIfReady performs exactly one SetAccessibilityState after a
// pending request and a live host are both present.
func (wv *WebView) applyAccessibilityIfReady() {
	if wv == nil || wv.destroyed.Load() || !wv.a11yRequested.Load() || wv.a11yEnabled.Load() {
		return
	}
	wv.mu.RLock()
	host := wv.host
	wv.mu.RUnlock()
	if host == nil || !wv.a11yEnabled.CompareAndSwap(false, true) {
		return
	}
	host.SetAccessibilityState(purecef.StateStateEnabled)
	if wv.ctx != nil {
		logging.FromContext(wv.ctx).Debug().
			Uint64("webview_id", uint64(wv.id)).
			Msg("cef: accessibility enabled")
	}
}

func (wv *WebView) resetPageScrollQueue() {
	q := &wv.pageScrollQueue
	q.mu.Lock()
	q.generation++
	q.tapDX, q.tapDY, q.heldDX, q.heldDY = 0, 0, 0, 0
	q.mu.Unlock()
}

func saturatingPageScrollAdd(current, delta int) int {
	result := current + delta
	if result > maxPendingPageScroll {
		return maxPendingPageScroll
	}
	if result < -maxPendingPageScroll {
		return -maxPendingPageScroll
	}
	return result
}

// beginAudioStreamStart invalidates any prior stream before creating a new
// one. A stream created for the returned generation may only be published if
// that generation is still current.
func (wv *WebView) beginAudioStreamStart() (uint64, *audioStreamHandle, bool) {
	wv.audioStreamMu.Lock()
	defer wv.audioStreamMu.Unlock()
	if wv.destroyed.Load() {
		return 0, nil, false
	}
	generation := wv.audioStreamGeneration.Add(1)
	previous := wv.audioStream.Swap(nil)
	wv.audioPlaying.Store(false)
	return generation, previous, true
}

// publishAudioStream publishes stream only if no Stop, Destroy, or newer Start
// invalidated its creation generation. A rejected stream is owned by the
// caller and must be closed by it.
func (wv *WebView) publishAudioStream(generation uint64, stream port.AudioOutputStream) (*audioStreamHandle, bool) {
	wv.audioStreamMu.Lock()
	defer wv.audioStreamMu.Unlock()
	if wv.destroyed.Load() || wv.audioStreamGeneration.Load() != generation {
		return nil, false
	}
	previous := wv.audioStream.Swap(&audioStreamHandle{stream: stream, generation: generation})
	wv.audioPlaying.Store(true)
	return previous, true
}

// closeAudioStream invalidates creation in progress, atomically detaches the
// published handle, then closes it outside the lifecycle mutex. The port
// contract permits Close concurrently with a packet Write.
func (wv *WebView) closeAudioStream() {
	wv.audioStreamMu.Lock()
	wv.audioStreamGeneration.Add(1)
	stream := wv.audioStream.Swap(nil)
	wv.audioPlaying.Store(false)
	wv.audioStreamMu.Unlock()
	wv.closeDetachedAudioStream(stream)
}

func (wv *WebView) closeDetachedAudioStream(handle *audioStreamHandle) {
	if handle != nil && handle.stream != nil {
		if err := handle.stream.Close(); err != nil && wv.ctx != nil {
			logging.FromContext(wv.ctx).Debug().Err(err).Msg("cef: error closing audio stream")
		}
	}
}
