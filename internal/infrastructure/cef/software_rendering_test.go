package cef

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"bnema.dev/dumber/internal/logging"
)

func TestSoftwareRenderingWarnsOncePerApp(t *testing.T) {
	var output bytes.Buffer
	engine := &Engine{ctx: logging.WithContext(context.Background(), zerolog.New(&output))}
	warnings := func() int { return strings.Count(output.String(), "drawn in software") }
	inline := func(fn func()) { fn() }

	// Every surface of every view reports its own fallback.
	newPopupRenderHooks(&WebView{engine: engine}).OnSoftwareFallback()
	if got := warnings(); got != 1 {
		t.Fatalf("popup surface: %d warnings, want 1", got)
	}
	newMainRenderHooks(&WebView{engine: engine, gtkDispatch: inline}).OnSoftwareFallback()
	newMainRenderHooks(&WebView{engine: engine, gtkDispatch: inline}).OnSoftwareFallback()
	if got := warnings(); got != 1 {
		t.Fatalf("all surfaces: %d warnings, want 1:\n%s", got, output.String())
	}
	if !strings.Contains(output.String(), `"level":"warn"`) {
		t.Fatalf("not logged as a warning: %s", output.String())
	}

	// Views without an engine must not panic.
	newPopupRenderHooks(&WebView{}).OnSoftwareFallback()
}

// A view opened after the fallback only ever receives software frames, so the
// first of them must remove the startup background guard.
func TestSoftwareFallbackRemovesBackgroundGuardOfNewView(t *testing.T) {
	var output bytes.Buffer
	dispatched := 0
	wv := &WebView{
		engine:      &Engine{ctx: logging.WithContext(context.Background(), zerolog.New(&output))},
		gtkDispatch: func(fn func()) { dispatched++; fn() },
	}
	hooks := newMainRenderHooks(wv)
	if wv.firstFramePainted.Load() {
		t.Fatal("a new view is already marked as painted")
	}

	hooks.OnSoftwareFallback()

	if !wv.firstFramePainted.Load() || dispatched != 1 {
		t.Fatalf("painted=%t, guard removals=%d; want true and 1", wv.firstFramePainted.Load(), dispatched)
	}
	if got := strings.Count(output.String(), "drawn in software"); got != 1 {
		t.Fatalf("warned %d times, want 1", got)
	}
	// If the GPU comes back, its first frame has nothing left to remove.
	hooks.OnFirstAcceleratedPaint()
	if dispatched != 1 {
		t.Fatalf("guard removed %d times, want 1", dispatched)
	}
}
