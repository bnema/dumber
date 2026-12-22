package component

import (
	"context"

	"bnema.dev/dumber/internal/ui/adapter"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"
)

// loadFaviconInto replaces the image's fallback icon once a favicon is available.
// The image keeps its fallback when the adapter is nil or nothing is found.
func loadFaviconInto(ctx context.Context, favicons *adapter.FaviconAdapter, image *gtk.Image, pageURL string) {
	if favicons == nil || image == nil || pageURL == "" {
		return
	}
	favicons.GetOrFetch(ctx, pageURL, func(texture *gdk.Texture) {
		if texture == nil {
			return
		}
		cb := glib.SourceFunc(func(uintptr) bool {
			image.SetFromPaintable(texture)
			return false
		})
		glib.IdleAdd(&cb, 0)
	})
}
