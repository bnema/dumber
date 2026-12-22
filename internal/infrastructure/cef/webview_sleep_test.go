package cef

import (
	"context"
	"runtime"
	"testing"

	"bnema.dev/dumber/internal/application/port"
	purecef "bnema.dev/purego-cef/cef"
	cefmocks "bnema.dev/purego-cef/cef/mocks"
	cef2gtk "bnema.dev/purego-cef2gtk"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func newSleepTestView(browserID int32) *WebView {
	return newSleepTestViewWithEngine(browserID, &Engine{ctx: context.Background(), activity: NewRuntimeActivityTracker()})
}

func newSleepTestViewWithEngine(browserID int32, engine *Engine) *WebView {
	wv := &WebView{id: port.WebViewID(browserID), ctx: context.Background(), engine: engine, browserID: browserID}
	engine.registerWebView(wv)
	return wv
}

func TestWebViewSleepBlockerUnknownStates(t *testing.T) {
	var nilView *WebView
	require.Equal(t, port.SleepBlockerUnknown, nilView.SleepBlocker())

	wv := &WebView{}
	require.Equal(t, port.SleepBlockerUnknown, wv.SleepBlocker(), "browser creation pending")

	wv.browserID = 7
	wv.destroyed.Store(true)
	require.Equal(t, port.SleepBlockerUnknown, wv.SleepBlocker(), "destroyed view")

	missingActivity := &WebView{browserID: 7}
	require.Equal(t, port.SleepBlockerUnknown, missingActivity.SleepBlocker(), "engine state unavailable")

	pending := newSleepTestView(0)
	pending.pendingCreate = &pendingBrowserCreate{}
	require.Equal(t, port.SleepBlockerUnknown, pending.SleepBlocker(), "creation pending")
	pending.browserID = 7
	pending.pendingCreate = nil
	require.Equal(t, port.SleepBlockerNone, pending.SleepBlocker())
}

func TestWebViewSleepBlockerDoesNotDispatchToGTK(t *testing.T) {
	wv := newSleepTestView(7)
	wv.gtkDispatch = func(func()) { t.Error("sleep query dispatched to GTK") }
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker())
}

func TestWebViewSleepBlockerTracksBrowserLifecycle(t *testing.T) {
	browser := newActivityTestBrowser(t, 7)
	host := &stubBrowserHost{}
	wv := newSleepTestView(0)
	wv.ctx = nil
	wv.formEdited = true
	wv.mediaCapture = true
	wv.editableFrames = map[string]struct{}{"main": {}}
	h := &handlerSet{wv: wv}

	state := h.attachAfterCreatedBrowser(browser, host, 7)
	require.Equal(t, int32(7), wv.browserID)
	require.Equal(t, port.SleepBlockerCapture, wv.SleepBlocker())
	require.Same(t, browser, wv.browser)
	require.Same(t, host, wv.host)
	require.False(t, state.closeDuplicate)

	h.OnBeforeClose(browser)
	require.Zero(t, wv.browserID)
	require.False(t, wv.formEdited)
	require.False(t, wv.mediaCapture)
	require.Empty(t, wv.editableFrames)
	require.Equal(t, port.SleepBlockerUnknown, wv.SleepBlocker())
}

func TestNativePopupParentRemainsLinkedAfterAttachment(t *testing.T) {
	browser := newActivityTestBrowser(t, 8)
	host := &stubBrowserHost{}
	parent := newSleepTestView(7)
	popup := newSleepTestViewWithEngine(8, parent.engine)
	popup.ctx = nil
	popup.markNativePopupCandidate(parent)
	popup.pendingCreate = &pendingBrowserCreate{}

	state := (&handlerSet{wv: popup}).attachAfterCreatedBrowser(browser, host, 8)

	require.Same(t, parent, state.nativePopupParent)
	require.Same(t, parent, popup.nativePopupParent)
	require.Equal(t, port.SleepBlockerPopup, popup.SleepBlocker())
	require.Equal(t, port.SleepBlockerPopup, parent.SleepBlocker())
}

func TestWebViewSleepBlockerMediaSignals(t *testing.T) {
	tests := []struct {
		name       string
		audio      bool
		hasVideo   int32
		hasAudio   int32
		want       port.SleepBlocker
		wantSecond port.SleepBlocker
	}{
		{name: "idle", want: port.SleepBlockerNone, wantSecond: port.SleepBlockerNone},
		{name: "audio", audio: true, want: port.SleepBlockerAudio, wantSecond: port.SleepBlockerNone},
		{name: "video capture", hasVideo: 1, want: port.SleepBlockerCapture, wantSecond: port.SleepBlockerNone},
		{name: "audio capture", hasAudio: 1, want: port.SleepBlockerCapture, wantSecond: port.SleepBlockerNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wv := newSleepTestView(7)
			wv.audioPlaying.Store(tt.audio)
			h := &handlerSet{wv: wv}
			h.OnMediaAccessChange(nil, tt.hasVideo, tt.hasAudio)
			require.Equal(t, tt.want, wv.SleepBlocker())
			h.OnMediaAccessChange(nil, 0, 0)
			wv.audioPlaying.Store(false)
			require.Equal(t, tt.wantSecond, wv.SleepBlocker())
		})
	}
}

func TestWebViewSleepBlockerDownloadOwnership(t *testing.T) {
	wv := newSleepTestView(7)
	wv.engine.activity.NoteDownloadStarted(9, 100)
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker(), "another browser's download does not block")

	wv.engine.activity.NoteDownloadStarted(7, 100)
	require.Equal(t, port.SleepBlockerDownload, wv.SleepBlocker())
	wv.engine.activity.NoteDownloadTerminal(7, 100)
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker())
}

func TestRuntimeActivityTrackerHasDownloads(t *testing.T) {
	tracker := NewRuntimeActivityTracker()
	require.False(t, tracker.HasDownloads(7))
	tracker.NoteDownloadStarted(7, 100)
	tracker.NoteDownloadStarted(9, 100)
	require.True(t, tracker.HasDownloads(7))
	require.True(t, tracker.HasDownloads(9))
	require.False(t, tracker.HasDownloads(11))
	tracker.NoteDownloadTerminal(7, 100)
	require.False(t, tracker.HasDownloads(7))
	require.True(t, tracker.HasDownloads(9))
	tracker.DropBrowser(9)
	require.False(t, tracker.HasDownloads(9))
	var nilTracker *RuntimeActivityTracker
	require.False(t, nilTracker.HasDownloads(7))
}

func TestWebViewSleepBlockerPopupLinks(t *testing.T) {
	tests := []struct {
		name           string
		nativeParent   bool
		bridgeParent   bool
		nativeChild    bool
		bridgeChild    bool
		destroyParent  bool
		popupCandidate bool
		noOpener       bool
		want           port.SleepBlocker
	}{
		{name: "unlinked popup may sleep", want: port.SleepBlockerNone},
		{name: "popup without opener link may sleep", popupCandidate: true, want: port.SleepBlockerNone},
		{name: "native parent", nativeParent: true, want: port.SleepBlockerPopup},
		{name: "bridge parent", bridgeParent: true, want: port.SleepBlockerPopup},
		{name: "native child", nativeChild: true, want: port.SleepBlockerPopup},
		{name: "bridge child", bridgeChild: true, want: port.SleepBlockerPopup},
		{name: "linked in both directions", nativeParent: true, bridgeParent: true, nativeChild: true, bridgeChild: true, want: port.SleepBlockerPopup},
		{name: "destroyed parent does not block", nativeParent: true, destroyParent: true, want: port.SleepBlockerNone},
		{name: "noopener popup does not block", nativeParent: true, nativeChild: true, noOpener: true, want: port.SleepBlockerNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wv := newSleepTestView(7)
			other := newSleepTestViewWithEngine(8, wv.engine)
			wv.nativePopupCandidate = tt.popupCandidate
			wv.popupNoJavaScriptAccess = tt.noOpener
			other.popupNoJavaScriptAccess = tt.noOpener
			if tt.destroyParent {
				other.destroyed.Store(true)
			}
			if tt.nativeParent {
				wv.nativePopupParent = other
			}
			if tt.bridgeParent {
				wv.popupOpenerBridgeParent = other
			}
			if tt.nativeChild {
				other.nativePopupParent = wv
			}
			if tt.bridgeChild {
				other.popupOpenerBridgeParent = wv
			}
			require.Equal(t, tt.want, wv.SleepBlocker())
		})
	}
}

func TestKeyPressEditsForm(t *testing.T) {
	const mod5 = gdkMod5Mask
	tests := []struct {
		name     string
		keyval   uint
		state    gdk.ModifierType
		focused  bool
		wantEdit bool
	}{
		{name: "typing", keyval: uint(gdk.KEY_a), focused: true, wantEdit: true},
		{name: "shifted typing", keyval: uint(gdk.KEY_A), state: gdk.ShiftMaskValue, focused: true, wantEdit: true},
		{name: "backspace", keyval: uint(gdk.KEY_BackSpace), focused: true, wantEdit: true},
		{name: "delete", keyval: uint(gdk.KEY_Delete), focused: true, wantEdit: true},
		{name: "enter", keyval: uint(gdk.KEY_Return), focused: true, wantEdit: true},
		{name: "ctrl alt character is excluded without mod5", keyval: uint(gdk.KEY_at), state: gdk.ControlMaskValue | gdk.AltMaskValue, focused: true},
		{name: "ctrl alt v remains an editing shortcut", keyval: uint(gdk.KEY_v), state: gdk.ControlMaskValue | gdk.AltMaskValue, focused: true, wantEdit: true},
		{name: "ctrl alt c does not count as typing", keyval: uint(gdk.KEY_c), state: gdk.ControlMaskValue | gdk.AltMaskValue, focused: true},
		{name: "altgr character", keyval: uint(gdk.KEY_at), state: mod5, focused: true, wantEdit: true},
		{name: "altgr ctrl v counts as typing", keyval: uint(gdk.KEY_v), state: gdk.ControlMaskValue | mod5, focused: true, wantEdit: true},
		{name: "super altgr v remains an editing shortcut", keyval: uint(gdk.KEY_v), state: gdk.SuperMaskValue | mod5, focused: true, wantEdit: true},
		{name: "super altgr other key is a shortcut", keyval: uint(gdk.KEY_at), state: gdk.SuperMaskValue | mod5, focused: true},
		{name: "ctrl v", keyval: uint(gdk.KEY_v), state: gdk.ControlMaskValue, focused: true, wantEdit: true},
		{name: "super v", keyval: uint(gdk.KEY_v), state: gdk.SuperMaskValue, focused: true, wantEdit: true},
		{name: "meta x", keyval: uint(gdk.KEY_x), state: gdk.MetaMaskValue, focused: true, wantEdit: true},
		{name: "ctrl z", keyval: uint(gdk.KEY_z), state: gdk.ControlMaskValue, focused: true, wantEdit: true},
		{name: "ctrl y", keyval: uint(gdk.KEY_y), state: gdk.ControlMaskValue, focused: true, wantEdit: true},
		{name: "ctrl backspace", keyval: uint(gdk.KEY_BackSpace), state: gdk.ControlMaskValue, focused: true, wantEdit: true},
		{name: "super delete", keyval: uint(gdk.KEY_Delete), state: gdk.SuperMaskValue, focused: true, wantEdit: true},
		{name: "shift insert", keyval: uint(gdk.KEY_Insert), state: gdk.ShiftMaskValue, focused: true, wantEdit: true},
		{name: "ctrl c", keyval: uint(gdk.KEY_c), state: gdk.ControlMaskValue, focused: true},
		{name: "alt a", keyval: uint(gdk.KEY_a), state: gdk.AltMaskValue, focused: true},
		{name: "alt character is excluded unless altgr", keyval: uint(gdk.KEY_at), state: gdk.AltMaskValue, focused: true},
		{name: "super a", keyval: uint(gdk.KEY_a), state: gdk.SuperMaskValue, focused: true},
		{name: "ctrl shift insert is not plain shift insert", keyval: uint(gdk.KEY_Insert), state: gdk.ControlMaskValue | gdk.ShiftMaskValue, focused: true},
		{name: "left arrow", keyval: uint(gdk.KEY_Left), focused: true},
		{name: "right arrow", keyval: uint(gdk.KEY_Right), focused: true},
		{name: "up arrow", keyval: uint(gdk.KEY_Up), focused: true},
		{name: "down arrow", keyval: uint(gdk.KEY_Down), focused: true},
		{name: "home", keyval: uint(gdk.KEY_Home), focused: true},
		{name: "end", keyval: uint(gdk.KEY_End), focused: true},
		{name: "page up", keyval: uint(gdk.KEY_Page_Up), focused: true},
		{name: "page down", keyval: uint(gdk.KEY_Page_Down), focused: true},
		{name: "keypad arrow", keyval: uint(gdk.KEY_KP_Left), focused: true},
		{name: "keypad tab", keyval: uint(gdk.KEY_KP_Tab), focused: true},
		{name: "keypad function key", keyval: uint(gdk.KEY_KP_F1), focused: true},
		{name: "keypad shift insert", keyval: uint(gdk.KEY_KP_Insert), state: gdk.ShiftMaskValue, focused: true, wantEdit: true},
		{name: "ctrl keypad delete", keyval: uint(gdk.KEY_KP_Delete), state: gdk.ControlMaskValue, focused: true, wantEdit: true},
		{name: "tab", keyval: uint(gdk.KEY_Tab), focused: true},
		{name: "escape", keyval: uint(gdk.KEY_Escape), focused: true},
		{name: "function key", keyval: uint(gdk.KEY_F12), focused: true},
		{name: "shift modifier", keyval: uint(gdk.KEY_Shift_L), state: gdk.ShiftMaskValue, focused: true},
		{name: "control modifier", keyval: uint(gdk.KEY_Control_L), state: gdk.ControlMaskValue, focused: true},
		{name: "alt modifier", keyval: uint(gdk.KEY_Alt_L), state: gdk.AltMaskValue, focused: true},
		{name: "super modifier", keyval: uint(gdk.KEY_Super_L), state: gdk.SuperMaskValue, focused: true},
		{name: "altgr modifier", keyval: uint(gdk.KEY_ISO_Level3_Shift), state: mod5, focused: true},
		{name: "caps lock", keyval: uint(gdk.KEY_Caps_Lock), state: gdk.LockMaskValue, focused: true},
		{name: "focus elsewhere", keyval: uint(gdk.KEY_a), focused: false},
		{name: "paste focus elsewhere", keyval: uint(gdk.KEY_v), state: gdk.ControlMaskValue, focused: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.wantEdit, keyPressEditsForm(tt.keyval, tt.state, tt.focused))
		})
	}
}

func TestSleepKeyHookDisablesCEFKeyboardHandler(t *testing.T) {
	require.Nil(t, (&handlerSet{}).GetKeyboardHandler())
}

func TestEditableFocusIsTrackedPerFrame(t *testing.T) {
	wv := newSleepTestView(7)
	h := &handlerSet{wv: wv}
	mainFrame, child := cefmocks.NewMockFrame(t), cefmocks.NewMockFrame(t)
	mainFrame.EXPECT().GetIdentifier().Return("main")
	child.EXPECT().GetIdentifier().Return("child")
	report := func(frame purecef.Frame, editable bool) {
		h.OnProcessMessageReceived(nil, frame, 0, newTestBridgeProcessMessage(rendererBridgeMessageName, editable))
	}
	report(mainFrame, true)
	report(child, true)
	report(mainFrame, false) // The frame that lost the focus reports last.
	require.Contains(t, wv.editableFrames, "child")
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker(), "focus alone is not an edit")
	report(child, false)
	require.Empty(t, wv.editableFrames, "keys pressed outside a field are not typing")
}

func TestWebViewSleepBlockerFocusAloneDoesNotBlock(t *testing.T) {
	wv := newSleepTestView(7)
	wv.setEditableFocus(true)
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker())
}

func TestDragOverPageMarksItEdited(t *testing.T) {
	wv := newSleepTestView(7)
	require.Zero(t, (&handlerSet{wv: wv}).OnDragEnter(nil, nil, 0), "the drag goes on")
	require.Equal(t, port.SleepBlockerForm, wv.SleepBlocker())
}

func TestWebViewMiddleClickMarksOnlyUnconsumedClick(t *testing.T) {
	tests := []struct {
		name       string
		hoverURI   string
		callback   bool
		wantCall   bool
		wantEdit   bool
		wantReturn bool
	}{
		{name: "unconsumed middle click may paste", wantEdit: true},
		{name: "unconsumed click over link without callback", hoverURI: "https://example.com", wantEdit: true},
		{name: "consumed link click does not paste", hoverURI: "https://example.com", callback: true, wantCall: true, wantReturn: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wv := newSleepTestView(7)
			wv.lastHoverURI = tt.hoverURI
			wv.gtkDispatch = func(fn func()) { fn() }
			called := false
			if tt.callback {
				wv.callbacks = &port.WebViewCallbacks{OnLinkMiddleClick: func(string) bool {
					called = true
					return true
				}}
			}
			require.Equal(t, tt.wantReturn, wv.handleMiddleClickFromBridge())
			require.Equal(t, tt.wantCall, called)
			require.Equal(t, tt.wantEdit, wv.formEdited)
		})
	}
}

func TestWebViewSleepBlockerEditableFocusDoesNotMarkEdited(t *testing.T) {
	wv := newSleepTestView(7)
	message := newTestBridgeProcessMessage(rendererBridgeMessageName, true)
	require.Equal(t, int32(1), (&handlerSet{wv: wv}).OnProcessMessageReceived(nil, nil, 0, message))
	require.True(t, wv.focusedEditable)
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker())
}

func TestWebViewSleepBlockerFormControlFocus(t *testing.T) {
	wv := newSleepTestView(7)
	message := newTestBridgeProcessMessage(rendererBridgeMessageName, false)
	message.args.SetString(0, rendererBridgeActionFormControlFocusChanged)
	message.args.SetString(1, "1")
	require.Equal(t, int32(1), (&handlerSet{wv: wv}).OnProcessMessageReceived(nil, nil, 0, message))
	require.Equal(t, port.SleepBlockerForm, wv.SleepBlocker())
	require.False(t, wv.focusedEditable)
}

func TestRendererBridgeMouseEditedFormControls(t *testing.T) {
	tests := []struct {
		name       string
		control    purecef.DomFormControlType
		editable   bool
		wantEdited bool
	}{
		{name: "checkbox", control: purecef.DomFormControlTypeDomFormControlTypeInputCheckbox, wantEdited: true},
		{name: "radio", control: purecef.DomFormControlTypeDomFormControlTypeInputRadio, wantEdited: true},
		{name: "select one", control: purecef.DomFormControlTypeDomFormControlTypeSelectOne, wantEdited: true},
		{name: "select multiple", control: purecef.DomFormControlTypeDomFormControlTypeSelectMultiple, wantEdited: true},
		{name: "date", control: purecef.DomFormControlTypeDomFormControlTypeInputDate, wantEdited: true},
		{name: "datetime", control: purecef.DomFormControlTypeDomFormControlTypeInputDatetimeLocal, wantEdited: true},
		{name: "month", control: purecef.DomFormControlTypeDomFormControlTypeInputMonth, wantEdited: true},
		{name: "week", control: purecef.DomFormControlTypeDomFormControlTypeInputWeek, wantEdited: true},
		{name: "time", control: purecef.DomFormControlTypeDomFormControlTypeInputTime, wantEdited: true},
		{name: "color", control: purecef.DomFormControlTypeDomFormControlTypeInputColor, wantEdited: true},
		{name: "range", control: purecef.DomFormControlTypeDomFormControlTypeInputRange, wantEdited: true},
		{name: "file", control: purecef.DomFormControlTypeDomFormControlTypeInputFile, wantEdited: true},
		{name: "button", control: purecef.DomFormControlTypeDomFormControlTypeInputButton},
		{name: "submit", control: purecef.DomFormControlTypeDomFormControlTypeInputSubmit},
		{name: "reset", control: purecef.DomFormControlTypeDomFormControlTypeInputReset},
		{name: "hidden", control: purecef.DomFormControlTypeDomFormControlTypeInputHidden},
		{name: "editable text keeps editable signal", control: purecef.DomFormControlTypeDomFormControlTypeInputText, editable: true},
		{name: "editable checkbox still reports control", control: purecef.DomFormControlTypeDomFormControlTypeInputCheckbox, editable: true, wantEdited: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node := stubSleepDomnode{stubEditableDomnode: stubEditableDomnode{editable: tt.editable}, control: tt.control}
			require.Equal(t, tt.wantEdited, isMouseEditedFormControl(node))
			oldFactory := newRendererBridgeProcessMessage
			t.Cleanup(func() { newRendererBridgeProcessMessage = oldFactory })
			newRendererBridgeProcessMessage = func(name string) purecef.ProcessMessage {
				return newTestBridgeProcessMessage(name, false)
			}
			frame := cefmocks.NewMockFrame(t)
			frame.EXPECT().SendProcessMessage(purecef.ProcessIDPidBrowser, mock.MatchedBy(func(message purecef.ProcessMessage) bool {
				args := message.GetArgumentList()
				return args.GetString(0) == rendererBridgeActionEditableFocusChanged && args.GetString(1) == map[bool]string{true: "1", false: "0"}[tt.editable]
			})).Once()
			if tt.wantEdited {
				frame.EXPECT().SendProcessMessage(purecef.ProcessIDPidBrowser, mock.MatchedBy(func(message purecef.ProcessMessage) bool {
					return message.GetArgumentList().GetString(0) == rendererBridgeActionFormControlFocusChanged
				})).Once()
			}
			(&rendererBridgeProcessHandler{}).OnFocusedNodeChanged(nil, frame, node)
		})
	}
}

type stubSleepDomnode struct {
	stubEditableDomnode
	control purecef.DomFormControlType
}

func (n stubSleepDomnode) GetFormControlElementType() purecef.DomFormControlType { return n.control }

func TestWebViewSleepBlockerFormResetOnDocumentCommit(t *testing.T) {
	wv := newSleepTestView(7)
	wv.editableFrames = map[string]struct{}{"main": {}}
	wv.formEdited = true
	h := &handlerSet{wv: wv}
	frame := cefmocks.NewMockFrame(t)
	frame.EXPECT().IsMain().Return(false).Once()
	h.OnLoadStart(nil, frame, 0)
	require.Equal(t, port.SleepBlockerForm, wv.SleepBlocker(), "subframe load does not reset")
	require.NotEmpty(t, wv.editableFrames)

	frame = cefmocks.NewMockFrame(t)
	frame.EXPECT().IsMain().Return(true).Once()
	frame.EXPECT().GetURL().Return("https://example.com/next").Maybe()
	sequence := wv.documentSeq
	h.OnLoadStart(nil, frame, 0)
	require.Equal(t, sequence+1, wv.documentSeq)
	require.Empty(t, wv.editableFrames)
	require.Equal(t, port.SleepBlockerNone, wv.SleepBlocker())
}

func TestSameDocumentLoadNotificationDoesNotResetForm(t *testing.T) {
	// CEF reports fragment/history-state navigation through loading-state
	// changes, not OnLoadStart, so the form mark must survive them.
	wv := newSleepTestView(7)
	wv.formEdited = true
	h := &handlerSet{wv: wv}
	sequence := wv.documentSeq
	h.OnLoadingStateChange(nil, 1, 0, 0)
	h.OnLoadingStateChange(nil, 0, 0, 0)
	require.Equal(t, sequence, wv.documentSeq)
	require.Equal(t, port.SleepBlockerForm, wv.SleepBlocker())
}

func TestSleepKeyHookDisconnectsWithoutBridge(t *testing.T) {
	wv := &WebView{
		sleepKeyPressedCb: func(gtk.EventControllerKey, uint, uint, gdk.ModifierType) bool { return false },
		sleepKeyHandlerID: 1,
	}
	wv.destroyViewBridgeOnGTKThread()
	require.Nil(t, wv.sleepKeyController)
	require.Nil(t, wv.sleepKeyPressedCb)
	require.Zero(t, wv.sleepKeyHandlerID)
}

func TestSleepKeyHookDisconnectsDuringDestroy(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !gtk.InitCheck() || gdk.DisplayGetDefault() == nil {
		t.Skip("needs a display")
	}
	mainContext := glib.MainContextDefault()
	require.True(t, mainContext.Acquire())
	defer mainContext.Release()

	bridge := NewCef2gtkAdapter(cef2gtk.RenderStackPlan{})
	require.NotNil(t, bridge)
	widget := bridge.Widget()
	require.NotNil(t, widget)
	engine := &Engine{ctx: context.Background(), activity: NewRuntimeActivityTracker()}
	wv := &WebView{
		ctx: context.Background(), engine: engine, viewBridge: bridge,
		nativeWidget: widget,
		gtkDispatch:  func(fn func()) { fn() },
	}
	wv.installSleepKeyHookOnGTKThread()
	require.NotNil(t, wv.sleepKeyController)

	wv.Destroy()

	require.True(t, wv.IsDestroyed())
	require.Nil(t, wv.sleepKeyController)
	require.Nil(t, wv.sleepKeyPressedCb)
	require.Zero(t, wv.sleepKeyHandlerID)
}

func TestSleepKeyHookUsesCapturePhaseAndDisconnects(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !gtk.InitCheck() || gdk.DisplayGetDefault() == nil {
		t.Skip("needs a display")
	}
	mainContext := glib.MainContextDefault()
	require.True(t, mainContext.Acquire())
	defer mainContext.Release()

	// No subtests: each one would run on another thread than GTK.
	for _, popup := range []bool{false, true} {
		widget := &gtk.NewBox(gtk.OrientationVerticalValue, 0).Widget
		if popup {
			overlay := gtk.NewOverlay()
			require.NotNil(t, overlay)
			overlay.SetChild(widget)
			widget = &overlay.Widget
		}
		wv := &WebView{nativeWidget: widget, editableFrames: map[string]struct{}{"main": {}}}
		wv.installSleepKeyHookOnGTKThread()
		controller := wv.sleepKeyController
		wv.installSleepKeyHookOnGTKThread()
		require.Same(t, controller, wv.sleepKeyController, "installation is idempotent")
		require.NotNil(t, wv.sleepKeyController)
		require.NotNil(t, wv.sleepKeyPressedCb)
		require.NotZero(t, wv.sleepKeyHandlerID)
		require.Equal(t, gtk.PhaseCaptureValue, wv.sleepKeyController.GetPropagationPhase())
		require.Equal(t, widget.GoPointer(), wv.sleepKeyController.GetWidget().GoPointer())

		handler := wv.sleepKeyPressedCb
		require.False(t, handler(*wv.sleepKeyController, uint(gdk.KEY_v), 0, gdk.ControlMaskValue))
		require.True(t, wv.formEdited)
		wv.formEdited = false
		require.False(t, handler(*wv.sleepKeyController, uint(gdk.KEY_c), 0, gdk.ControlMaskValue))
		require.False(t, wv.formEdited)

		wv.disconnectSleepKeyHookOnGTKThread()
		require.Nil(t, wv.sleepKeyController)
		require.Nil(t, wv.sleepKeyPressedCb)
		require.Zero(t, wv.sleepKeyHandlerID)
		wv.disconnectSleepKeyHookOnGTKThread()
	}
}

func TestWebViewSleepBlockerNativeEditingCommands(t *testing.T) {
	tests := []struct {
		name      string
		commandID int32
		editable  bool
		want      bool
	}{
		{name: "paste", commandID: purecef.MenuIDMenuIdPaste, editable: true, want: true},
		{name: "paste matching style", commandID: purecef.MenuIDMenuIdPasteMatchStyle, editable: true, want: true},
		{name: "cut", commandID: purecef.MenuIDMenuIdCut, editable: true, want: true},
		{name: "delete", commandID: purecef.MenuIDMenuIdDelete, editable: true, want: true},
		{name: "undo", commandID: purecef.MenuIDMenuIdUndo, editable: true, want: true},
		{name: "redo", commandID: purecef.MenuIDMenuIdRedo, editable: true, want: true},
		{name: "spelling replacement", commandID: purecef.MenuIDMenuIdSpellcheckSuggestion0, editable: true, want: true},
		{name: "copy", commandID: purecef.MenuIDMenuIdCopy, editable: true},
		{name: "paste outside editor", commandID: purecef.MenuIDMenuIdPaste},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wv := newSleepTestView(7)
			h := &handlerSet{wv: wv}
			result := h.OnContextMenuCommand(nil, nil, stubContextMenuParams{editable: tt.editable}, tt.commandID, 0)
			require.Zero(t, result)
			require.Equal(t, tt.want, wv.formEdited)
		})
	}
}
