package cef

import (
	"context"
	"sync/atomic"
	"unsafe"

	"bnema.dev/puregotk/v4/gdk"

	purecef "bnema.dev/purego-cef/cef"
	cef2gtk "bnema.dev/purego-cef2gtk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"

	"bnema.dev/dumber/internal/logging"
)

type popupBridgeSurface struct {
	ctx         context.Context
	root        *gtk.Widget
	mainWidget  *gtk.Widget
	bridge      *Cef2gtkAdapter
	popupWidget *gtk.Widget
	prepared    atomic.Uint32
	rect        purecef.Rect
}

// newPopupBridgeSurface must be called on the GTK thread because it creates
// and packs GTK widgets around the primary CEF widget.
func newPopupBridgeSurface(
	ctx context.Context,
	mainWidget *gtk.Widget,
	plan cef2gtk.RenderStackPlan,
) *popupBridgeSurface {
	mainContext := glib.MainContextDefault()
	if mainContext == nil || !mainContext.IsOwner() {
		logging.FromContext(popupSurfaceLogContext(ctx)).Error().Msg("cef: newPopupBridgeSurface called off GTK thread")
		return nil
	}
	if mainWidget == nil {
		return nil
	}
	bridge := NewCef2gtkAdapter(plan)
	if bridge == nil {
		return nil
	}
	popupWidget := bridge.Widget()
	if popupWidget == nil {
		_ = bridge.Destroy()
		return nil
	}
	overlay := gtk.NewOverlay()
	if overlay == nil {
		_ = bridge.Destroy()
		return nil
	}
	overlay.SetChild(mainWidget)
	popupWidget.SetVisible(false)
	// Fill the rectangle given by get-child-position. Any other alignment shrinks the
	// widget to its natural size, which is zero for the GLArea of the egl stack.
	popupWidget.SetHalign(gtk.AlignFillValue)
	popupWidget.SetValign(gtk.AlignFillValue)
	popupWidget.SetHexpand(false)
	popupWidget.SetVexpand(false)
	popupWidget.SetCanTarget(false)
	popupWidget.SetCanFocus(false)
	popupWidget.SetFocusable(false)
	overlay.AddOverlay(popupWidget)
	overlay.SetClipOverlay(popupWidget, true)
	overlay.SetMeasureOverlay(popupWidget, false)
	root := &overlay.Widget
	root.SetHexpand(true)
	root.SetVexpand(true)
	root.SetCanFocus(true)
	root.SetFocusable(true)
	root.SetFocusOnClick(true)
	surface := &popupBridgeSurface{
		ctx:         ctx,
		root:        root,
		mainWidget:  mainWidget,
		bridge:      bridge,
		popupWidget: popupWidget,
	}
	// Override GTK's natural-size/alignment placement. Margins are not a
	// position: they participate in size negotiation and can change the popup
	// allocation, which the bridge's fill-mode picture then scales to fit.
	position := func(_ gtk.Overlay, child uintptr, allocation *uintptr) bool {
		if child != popupWidget.GoPointer() || allocation == nil {
			return false
		}
		rect, valid := popupAllocation(surface.rect)
		if !valid {
			return false
		}
		// The generated binding calls GtkAllocation* *uintptr; the native
		// argument is the rectangle storage itself, not a pointer to a pointer.
		*(*gdk.Rectangle)(unsafe.Pointer(allocation)) = rect
		return true
	}
	overlay.ConnectGetChildPosition(&position)
	return surface
}

// popupAllocation deliberately does not intersect with the view bounds. The
// overlay clips overflow; shrinking the allocation would distort hit testing.
func popupAllocation(rect purecef.Rect) (gdk.Rectangle, bool) {
	return gdk.Rectangle{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height},
		rect.Width > 0 && rect.Height > 0
}

func (s *popupBridgeSurface) RootWidget() *gtk.Widget {
	if s == nil {
		return nil
	}
	return s.root
}

func (s *popupBridgeSurface) RenderHandler(hooks cef2gtk.Hooks) purecef.RenderHandler {
	if s == nil || s.bridge == nil {
		return nil
	}
	return s.bridge.RenderHandler(hooks)
}

func (s *popupBridgeSurface) PrepareOnGTKThread() error {
	if s == nil || s.bridge == nil {
		return nil
	}
	if !s.prepared.CompareAndSwap(0, 1) {
		return nil
	}
	if err := s.bridge.PrepareOnGTKThread(); err != nil {
		s.prepared.Store(0)
		return err
	}
	return nil
}

func (s *popupBridgeSurface) SetPopupVisible(visible bool) {
	if s == nil || s.popupWidget == nil {
		return
	}
	// Show first: the GLArea of the egl stack has no GL context until it is realized.
	s.popupWidget.SetVisible(visible)
	if visible {
		if err := s.PrepareOnGTKThread(); err != nil {
			s.popupWidget.SetVisible(false)
			logging.FromContext(popupSurfaceLogContext(s.ctx)).Error().
				Err(err).
				Msg("cef: popupBridgeSurface.SetPopupVisible failed to PrepareOnGTKThread")
			return
		}
	}
	if s.root != nil {
		s.root.QueueAllocate()
	}
}

func (s *popupBridgeSurface) SetPopupRect(rect purecef.Rect) {
	if s == nil || s.popupWidget == nil {
		return
	}
	s.rect = rect
	if _, valid := popupAllocation(rect); !valid {
		s.popupWidget.SetVisible(false)
		return
	}
	if s.root != nil {
		s.root.QueueAllocate()
	}
}

func popupSurfaceLogContext(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *popupBridgeSurface) DestroyOnGTKThread() {
	if s == nil || s.bridge == nil {
		return
	}
	_ = s.bridge.Destroy()
	s.bridge = nil
	s.popupWidget = nil
	s.mainWidget = nil
	s.root = nil
	s.prepared.Store(0)
}
