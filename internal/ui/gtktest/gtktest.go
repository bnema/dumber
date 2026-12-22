// Package gtktest holds helpers for tests that use real GTK widgets.
package gtktest

import (
	"testing"
	"time"

	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gobject"
	"bnema.dev/puregotk/v4/gtk"
)

const mainThreadTimeout = 30 * time.Second

// RunOnMain runs fn on the GTK main context and waits for it. It skips the test
// when no display is available. As fn may run on another goroutine, use assert
// rather than require inside it.
func RunOnMain(t *testing.T, fn func()) {
	t.Helper()
	if !gtk.InitCheck() || gdk.DisplayGetDefault() == nil {
		t.Skip("GTK display not available")
	}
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

// WatchFinalized reports, through the returned flag, when widget is finalized.
func WatchFinalized(t *testing.T, widget *gtk.Widget) *bool {
	t.Helper()
	finalized := new(bool)
	notify := gobject.WeakNotify(func(_, _ uintptr) { *finalized = true })
	t.Cleanup(func() { _ = notify })
	widget.WeakRef(&notify, 0)
	return finalized
}

// WatchTree watches widget and all its descendants, without keeping any alive.
func WatchTree(t *testing.T, widget *gtk.Widget) []*bool {
	t.Helper()
	flags := []*bool{WatchFinalized(t, widget)}
	for child := widget.GetFirstChild(); child != nil; {
		flags = append(flags, WatchTree(t, child)...)
		next := child.GetNextSibling()
		child.Unref()
		child = next
	}
	return flags
}

// CountAlive returns how many watched widgets are not finalized yet.
func CountAlive(flags []*bool) int {
	alive := 0
	for _, finalized := range flags {
		if !*finalized {
			alive++
		}
	}
	return alive
}
