package cef

import (
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/gtk"

	purecef "bnema.dev/purego-cef/cef"
)

const (
	gdkMod5Mask          = gdk.ModifierType(1 << 7)
	commandModifierMask  = gdk.ControlMaskValue | gdk.SuperMaskValue | gdk.MetaMaskValue
	excludedModifierMask = commandModifierMask | gdk.AltMaskValue | gdkMod5Mask | gdk.HyperMaskValue
)

func keyPressEditsForm(keyval uint, state gdk.ModifierType, focusedEditable bool) bool {
	if !focusedEditable || isBareModifier(keyval) || isNavigationKey(keyval) {
		return false
	}
	if isShiftInsert(keyval) && state&gdk.ShiftMaskValue != 0 && state&excludedModifierMask == 0 {
		return true
	}
	command := state & commandModifierMask
	if command != 0 {
		switch keyval {
		case uint(gdk.KEY_v), uint(gdk.KEY_V), uint(gdk.KEY_x), uint(gdk.KEY_X),
			uint(gdk.KEY_z), uint(gdk.KEY_Z), uint(gdk.KEY_y), uint(gdk.KEY_Y),
			uint(gdk.KEY_BackSpace), uint(gdk.KEY_Delete), uint(gdk.KEY_KP_Delete):
			return true
		default:
			return false
		}
	}
	if state&gdkMod5Mask != 0 {
		return true
	}
	return state&(gdk.AltMaskValue|gdk.HyperMaskValue) == 0
}

func isShiftInsert(keyval uint) bool {
	return keyval == uint(gdk.KEY_Insert) || keyval == uint(gdk.KEY_KP_Insert)
}

func isBareModifier(keyval uint) bool {
	switch keyval {
	case uint(gdk.KEY_Shift_L), uint(gdk.KEY_Shift_R),
		uint(gdk.KEY_Control_L), uint(gdk.KEY_Control_R),
		uint(gdk.KEY_Alt_L), uint(gdk.KEY_Alt_R),
		uint(gdk.KEY_Super_L), uint(gdk.KEY_Super_R),
		uint(gdk.KEY_Meta_L), uint(gdk.KEY_Meta_R),
		uint(gdk.KEY_Hyper_L), uint(gdk.KEY_Hyper_R),
		uint(gdk.KEY_Caps_Lock), uint(gdk.KEY_Shift_Lock),
		uint(gdk.KEY_Num_Lock), uint(gdk.KEY_Scroll_Lock),
		uint(gdk.KEY_ISO_Level3_Shift), uint(gdk.KEY_ISO_Level3_Latch), uint(gdk.KEY_ISO_Level3_Lock),
		uint(gdk.KEY_ISO_Level5_Shift), uint(gdk.KEY_ISO_Level5_Latch), uint(gdk.KEY_ISO_Level5_Lock),
		uint(gdk.KEY_ISO_Group_Latch), uint(gdk.KEY_ISO_Group_Lock),
		uint(gdk.KEY_Mode_switch):
		return true
	default:
		return false
	}
}

func isNavigationKey(keyval uint) bool {
	if keyval >= uint(gdk.KEY_F1) && keyval <= uint(gdk.KEY_F35) ||
		keyval >= uint(gdk.KEY_KP_F1) && keyval <= uint(gdk.KEY_KP_F4) {
		return true
	}
	switch keyval {
	case uint(gdk.KEY_Tab), uint(gdk.KEY_ISO_Left_Tab), uint(gdk.KEY_KP_Tab), uint(gdk.KEY_Escape),
		uint(gdk.KEY_Left), uint(gdk.KEY_Right), uint(gdk.KEY_Up), uint(gdk.KEY_Down),
		uint(gdk.KEY_Home), uint(gdk.KEY_End), uint(gdk.KEY_Page_Up), uint(gdk.KEY_Page_Down), uint(gdk.KEY_Begin),
		uint(gdk.KEY_KP_Left), uint(gdk.KEY_KP_Right), uint(gdk.KEY_KP_Up), uint(gdk.KEY_KP_Down),
		uint(gdk.KEY_KP_Home), uint(gdk.KEY_KP_End), uint(gdk.KEY_KP_Page_Up), uint(gdk.KEY_KP_Page_Down),
		uint(gdk.KEY_KP_Begin):
		return true
	default:
		return false
	}
}

func (wv *WebView) installSleepKeyHookOnGTKThread() {
	if wv == nil || wv.nativeWidget == nil || wv.sleepKeyController != nil {
		return
	}
	controller := gtk.NewEventControllerKey()
	if controller == nil {
		return
	}
	wv.sleepKeyController = controller
	wv.sleepKeyWidget = wv.nativeWidget
	controller.SetPropagationPhase(gtk.PhaseCaptureValue)
	wv.sleepKeyPressedCb = func(_ gtk.EventControllerKey, keyval, _ uint, state gdk.ModifierType) bool {
		wv.mu.RLock()
		focused := wv.focusedEditable
		wv.mu.RUnlock()
		if keyPressEditsForm(keyval, state, focused) {
			wv.markFormEdited()
		}
		return false
	}
	wv.sleepKeyHandlerID = controller.ConnectKeyPressed(&wv.sleepKeyPressedCb)
	wv.nativeWidget.AddController(&controller.EventController)
}

func (wv *WebView) disconnectSleepKeyHookOnGTKThread() {
	if wv == nil {
		return
	}
	controller := wv.sleepKeyController
	widget := wv.sleepKeyWidget
	handlerID := wv.sleepKeyHandlerID
	if controller != nil && handlerID != 0 {
		controller.DisconnectSignal(handlerID)
	}
	if controller != nil && widget != nil {
		widget.RemoveController(&controller.EventController)
	}
	wv.sleepKeyController = nil
	wv.sleepKeyWidget = nil
	wv.sleepKeyHandlerID = 0
	wv.sleepKeyPressedCb = nil
}

// OnDragEnter counts as an edit: the drop itself is not reported, and staying awake
// for a drag that only passed over the page is harmless.
func (h *handlerSet) OnDragEnter(_ purecef.Browser, _ purecef.DragData, _ purecef.DragOperationsMask) int32 {
	h.wv.markFormEdited()
	return 0
}

func (*handlerSet) OnDraggableRegionsChanged(_ purecef.Browser, _ purecef.Frame, _ []purecef.DraggableRegion) {
}

func isFormEditingCommand(commandID int32) bool {
	switch commandID {
	case purecef.MenuIDMenuIdUndo,
		purecef.MenuIDMenuIdRedo,
		purecef.MenuIDMenuIdCut,
		purecef.MenuIDMenuIdPaste,
		purecef.MenuIDMenuIdPasteMatchStyle,
		purecef.MenuIDMenuIdDelete:
		return true
	}
	return commandID >= purecef.MenuIDMenuIdSpellcheckSuggestion0 &&
		commandID <= purecef.MenuIDMenuIdSpellcheckSuggestionLast
}
