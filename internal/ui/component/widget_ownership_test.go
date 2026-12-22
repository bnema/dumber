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

		widgets := gtktest.WatchTree(t, &row.Widget)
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

		image := gtk.NewImage()
		id := trackFaviconImage(image)
		setTrackedFavicon(id, &texture.Texture)
		assert.Equal(t, gtk.ImagePaintableValue, image.GetStorageType(), "a live image gets its favicon")

		finalized := gtktest.WatchFinalized(t, &image.Widget)
		image.Unref()
		assert.True(t, *finalized, "tracking does not keep the image alive")
		assert.NotContains(t, liveFaviconImages, id)
		assert.NotPanics(t, func() { setTrackedFavicon(id, &texture.Texture) })
	})
}
