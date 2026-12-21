// Package asynccallback builds callbacks for GIO async operations.
package asynccallback

import (
	"bnema.dev/puregotk/v4/gio"
	"bnema.dev/puregotk/v4/glib"
)

// NewOneShot returns a callback for exactly one GIO async operation. fn receives
// the GAsyncResult pointer.
//
// Each registered callback takes one of a limited number of process-wide slots.
// GIO calls an async callback exactly once, also after a cancellation, so this
// one releases its slot when it runs. Do not use it for signals, sources or any
// callback that C may call again.
func NewOneShot(fn func(resPtr uintptr)) *gio.AsyncReadyCallback {
	cb := new(gio.AsyncReadyCallback)
	// Capturing cb keeps the variable alive for as long as it is registered.
	// Registrations are keyed by its address, which must not be reused before.
	*cb = func(_ uintptr, resPtr uintptr, _ uintptr) {
		_ = glib.UnrefCallback(cb)
		fn(resPtr)
	}
	return cb
}
