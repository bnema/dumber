// Package gtktest holds helpers for tests that use real GTK widgets.
package gtktest

import (
	"os"
	"testing"
	"time"

	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gobject"
	"bnema.dev/puregotk/v4/gtk"
)

const mainThreadTimeout = 30 * time.Second

// RequireDisplay initializes GTK. Without a display it skips the test, or fails it
// with DUMBER_REQUIRE_DISPLAY=1.
func RequireDisplay(t *testing.T) {
	t.Helper()
	if !gtk.InitCheck() || gdk.DisplayGetDefault() == nil {
		SkipNoDisplay(t, "GTK found no display")
	}
}

// SkipNoDisplay skips a test that needs a display. With DUMBER_REQUIRE_DISPLAY=1,
// set by scripts/run_headless.sh, it fails the test instead.
func SkipNoDisplay(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("DUMBER_REQUIRE_DISPLAY") == "1" {
		t.Fatalf("a display is required (DUMBER_REQUIRE_DISPLAY=1): %s", reason)
	}
	t.Skip(reason)
}

// RunOnMain runs fn on the GTK main context and waits for it. It needs a display,
// see RequireDisplay. As fn may run on another goroutine, use assert
// rather than require inside it. The timeout only covers a main context owned by
// another thread: otherwise fn runs right here and nothing can interrupt it.
func RunOnMain(t *testing.T, fn func()) {
	t.Helper()
	RequireDisplay(t)
	done := make(chan struct{})
	run := glib.SourceFunc(func(uintptr) bool {
		defer close(done)
		fn()
		return false
	})
	glib.MainContextDefault().Invoke(&run, 0)
	select {
	case <-done:
	case <-time.After(mainThreadTimeout):
		t.Fatal("the GTK main context did not run the test")
	}
}

// watched holds the flag of each watched widget, by ID, until it is released.
// All widgets share one callback: purego never frees a callback slot and has a
// fixed number of them. GTK main thread only.
var (
	watched     = make(map[uintptr]*bool)
	lastWatchID uintptr

	markReleased = gobject.WeakNotify(func(id, _ uintptr) {
		*watched[id] = true
		delete(watched, id)
	})
)

// WatchFinalized reports, through the returned flag, when widget is released.
// GTK notifies on dispose, so the flag proves nothing for a widget that is
// destroyed explicitly, such as a window.
func WatchFinalized(widget *gtk.Widget) *bool {
	lastWatchID++
	released := new(bool)
	watched[lastWatchID] = released
	widget.WeakRef(&markReleased, lastWatchID)
	return released
}

// WatchTree watches widget and all its descendants, without keeping any alive.
func WatchTree(widget *gtk.Widget) []*bool {
	flags := []*bool{WatchFinalized(widget)}
	for child := widget.GetFirstChild(); child != nil; {
		flags = append(flags, WatchTree(child)...)
		next := child.GetNextSibling()
		child.Unref()
		child = next
	}
	return flags
}

// CountAlive returns how many watched widgets are not released yet.
func CountAlive(flags []*bool) int {
	alive := 0
	for _, finalized := range flags {
		if !*finalized {
			alive++
		}
	}
	return alive
}
