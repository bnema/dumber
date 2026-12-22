package component

import (
	"context"

	"bnema.dev/dumber/internal/ui/adapter"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gobject"
	"bnema.dev/puregotk/v4/gtk"
)

// liveFaviconImages holds the images that may still receive a favicon, by ID.
// An image leaves the map when GTK disposes it. IDs are never reused, unlike
// widget addresses. GTK main thread only.
var (
	liveFaviconImages  = make(map[uintptr]*gtk.Image)
	lastFaviconImageID uintptr

	// One callback for every image: each distinct callback takes a purego slot.
	forgetFaviconImage = gobject.WeakNotify(func(id, _ uintptr) {
		delete(liveFaviconImages, id)
	})
)

// trackFaviconImage registers image until it is disposed, without keeping it alive.
func trackFaviconImage(image *gtk.Image) uintptr {
	lastFaviconImageID++
	id := lastFaviconImageID
	liveFaviconImages[id] = image
	image.WeakRef(&forgetFaviconImage, id)
	return id
}

// faviconSetter returns a callback that shows a favicon in image. It may run
// after the image was released, and then does nothing.
func faviconSetter(image *gtk.Image) func(*gdk.Texture) {
	id := trackFaviconImage(image)
	return func(texture *gdk.Texture) {
		if texture == nil {
			return
		}
		cb := glib.SourceFunc(func(uintptr) bool {
			if live := liveFaviconImages[id]; live != nil {
				live.SetFromPaintable(texture)
			}
			return false
		})
		glib.IdleAdd(&cb, 0)
	}
}

// loadFaviconInto replaces the image's fallback icon once a favicon is available.
// The image keeps its fallback when the adapter is nil or nothing is found.
// Call it from the GTK main thread, while the caller still holds a reference to
// the image. The image may be released before the favicon arrives.
func loadFaviconInto(ctx context.Context, favicons *adapter.FaviconAdapter, image *gtk.Image, pageURL string) {
	if favicons == nil || image == nil || pageURL == "" {
		return
	}
	favicons.Load(ctx, pageURL, faviconSetter(image))
}
