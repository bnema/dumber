package cef

import (
	"context"
	"runtime"
	"testing"

	purecef "bnema.dev/purego-cef/cef"
	cef2gtk "bnema.dev/purego-cef2gtk"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/require"
)

// A GLArea has no natural size and must be realized before its GL preparation, unlike
// the picture of the vulkan stack, so real widgets are needed here. There are no
// subtests: each one would run on another thread than GTK.
func TestPopupSurfaceShowsPopupAtCEFGeometry(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !gtk.InitCheck() || gdk.DisplayGetDefault() == nil {
		t.Skip("needs a display")
	}
	mainContext := glib.MainContextDefault()
	require.True(t, mainContext.Acquire())
	defer mainContext.Release()

	requirePopupAtCEFGeometry(t, cef2gtk.BackendGDKDMABUF)
	requirePopupAtCEFGeometry(t, cef2gtk.BackendGLArea)
}

func requirePopupAtCEFGeometry(t *testing.T, backend cef2gtk.Backend) {
	t.Helper()
	window := gtk.NewWindow()
	defer window.Destroy()
	surface := newPopupBridgeSurface(context.Background(),
		&gtk.NewBox(gtk.OrientationVerticalValue, 0).Widget, cef2gtk.RenderStackPlan{Backend: backend})
	require.NotNil(t, surface, backend)
	defer surface.DestroyOnGTKThread()
	window.SetChild(surface.root)
	// As in an open window, without opening one on the desktop.
	surface.root.Map()
	defer surface.root.Unmap()
	if area := surface.bridge.GLArea(); area != nil {
		area.Realize()
		glErr := area.GetError()
		area.Unrealize()
		if glErr != nil {
			t.Skip("needs OpenGL")
		}
	}

	for range 2 {
		surface.SetPopupVisible(true)
		require.True(t, surface.popupWidget.GetVisible(), backend)
		surface.SetPopupRect(purecef.Rect{X: 12, Y: 34, Width: 180, Height: 240})
		var minimum, natural int
		surface.root.Measure(gtk.OrientationHorizontalValue, -1, &minimum, &natural, nil, nil)
		surface.root.Allocate(900, 600, -1, nil)
		require.Equal(t, 180, surface.popupWidget.GetWidth(), backend)
		require.Equal(t, 240, surface.popupWidget.GetHeight(), backend)
		surface.SetPopupVisible(false)
		require.False(t, surface.popupWidget.GetVisible(), backend)
	}
}

func TestPopupAllocationPreservesCEFGeometry(t *testing.T) {
	for _, rect := range []purecef.Rect{
		{X: 12, Y: 650, Width: 300, Height: 900},
		{X: -20, Y: -400, Width: 300, Height: 900},
		{X: 0, Y: 0, Width: 1600, Height: 1200},
	} {
		got, valid := popupAllocation(rect)
		if !valid || got.X != rect.X || got.Y != rect.Y || got.Width != rect.Width || got.Height != rect.Height {
			t.Fatalf("allocation(%+v) = %+v, %v", rect, got, valid)
		}
	}
	for _, rect := range []purecef.Rect{{}, {Width: -1, Height: 20}, {Width: 20, Height: 0}} {
		if _, valid := popupAllocation(rect); valid {
			t.Fatalf("accepted invalid rect %+v", rect)
		}
	}
}
