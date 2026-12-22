package ui

import (
	"testing"

	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/require"
)

func TestGTKModeToasterViewReleasesWidgets(t *testing.T) {
	gtkApp := requireGTKDisplayApp(t)
	defer gtkApp.Unref()
	// Windows may only be created once the GApplication has started up;
	// registering emits the startup signal.
	registered, err := gtkApp.Register(nil)
	require.NoError(t, err)
	require.True(t, registered, "the test application registers")

	var view *gtkModeToasterView
	done := make(chan struct{})
	run := glib.SourceFunc(func(uintptr) bool {
		defer close(done)
		window := gtk.NewApplicationWindow(gtkApp)
		require.NotNil(t, window)
		overlay := gtk.NewOverlay()
		window.SetChild(&overlay.Widget)
		overlayFinalized := gtktest.WatchFinalized(t, &overlay.Widget)
		view = newGTKModeToasterView(overlay, window, modeToasterEvents{})
		require.NotNil(t, view)

		groups := []legendGroup{{Name: "SCROLL", Rows: []legendRow{{Action: "down", Keys: []string{"j"}, Desc: "Down"}}}}
		view.setLegend(groups)
		row := gtktest.WatchFinalized(t, view.rows["down"][0])
		keycap := gtktest.WatchFinalized(t, view.keycaps["down"][0])
		group := gtktest.WatchFinalized(t, &view.groupBoxes[0].Widget)

		view.setLegend(nil)
		require.True(t, *row, "a replaced legend row is released")
		require.True(t, *keycap, "a replaced legend keycap is released")
		require.True(t, *group, "a replaced legend group is released")

		view.setLegend(groups)
		view.layoutColumns(1)
		column := gtktest.WatchFinalized(t, &view.columnBoxes[0].Widget)
		view.layoutColumns(2)
		require.True(t, *column, "a column dropped by a relayout is released")

		pill := gtktest.WatchFinalized(t, &view.pill.Widget)
		body := gtktest.WatchFinalized(t, &view.root.Widget)
		label := gtktest.WatchFinalized(t, &view.pillLabel.Widget)
		lastRow := gtktest.WatchFinalized(t, view.rows["down"][0])
		view.destroy()
		require.True(t, *pill, "destroy releases the pill")
		require.True(t, *body, "destroy releases the legend body")
		require.True(t, *label, "destroy releases the pill label")
		require.True(t, *lastRow, "destroy releases the legend rows")

		frame := newModeFrame(overlay)
		require.NotNil(t, frame)
		border := gtktest.WatchFinalized(t, &frame.border.Widget)
		frame.destroy()
		require.True(t, *border, "destroy releases the mode frame border")

		// The window is never presented: destroying an unrealized window
		// crashes on Wayland, so drop the references instead (the same as
		// the global shortcut handler test). The overlay's last reference
		// goes with the window's child; the window itself stays on GTK's
		// toplevel list until destroyed, so its finalization is not asserted.
		window.SetChild(nil)
		overlay.Unref()
		require.True(t, *overlayFinalized, "the test releases its overlay")
		gtkApp.RemoveWindow(&window.Window)
		window.Unref()
		return false
	})
	glib.MainContextDefault().Invoke(&run, 0)
	<-done
}
