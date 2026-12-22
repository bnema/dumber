package component

import (
	"testing"

	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/assert"
)

func TestGTKOwnedRowIsReleasedWithItsList(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		listBox := gtk.NewListBox()
		defer listBox.Unref()
		text := "row"
		row := gtk.NewListBoxRow()
		box := gtk.NewBox(gtk.OrientationHorizontalValue, 0)
		appendOwned(box, &gtk.NewLabel(&text).Widget)
		setOwnedRowChild(row, &box.Widget)
		appendOwnedRow(listBox, row)
		listBox.SelectRow(borrowedRowAt(listBox, 0))
		assert.NotNil(t, borrowedSelectedRow(listBox))
		assert.Nil(t, borrowedRowAt(listBox, 1))

		widgets := gtktest.WatchTree(&row.Widget)
		assert.Len(t, widgets, 3, "row, box and label")
		assert.Equal(t, 3, gtktest.CountAlive(widgets))
		listBox.RemoveAll()
		assert.Zero(t, gtktest.CountAlive(widgets), "removed rows are released")
	})
}

func TestGTKLateFaviconSkipsReleasedImage(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		pixel := []byte{255, 0, 0, 255}
		texture := gdk.NewMemoryTexture(1, 1, gdk.MemoryR8g8b8a8Value, glib.NewBytes(pixel, uint(len(pixel))), 4)

		runIdle := func() {
			for glib.MainContextDefault().Iteration(false) {
			}
		}

		image := gtk.NewImage()
		setFavicon := faviconSetter(image)
		setFavicon(&texture.Texture)
		runIdle()
		assert.Equal(t, gtk.ImagePaintableValue, image.GetStorageType(), "a live image gets its favicon")

		setFavicon(&texture.Texture) // queued before the release
		released := gtktest.WatchFinalized(&image.Widget)
		tracked := len(liveFaviconImages)
		image.Unref()
		assert.True(t, *released, "a pending favicon does not keep the image alive")
		assert.Len(t, liveFaviconImages, tracked-1)
		setFavicon(&texture.Texture) // arrives after the release
		assert.NotPanics(t, runIdle)
	})
}
