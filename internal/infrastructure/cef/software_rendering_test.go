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
	// The main and popup surfaces of every view report their own fallback.
	for range 3 {
		engine.noteSoftwareRendering()
	}
	log := output.String()
	if got := strings.Count(log, "restart Dumber"); got != 1 {
		t.Fatalf("warned %d times, want 1:\n%s", got, log)
	}
	if !strings.Contains(log, `"level":"warn"`) {
		t.Fatalf("not logged as a warning: %s", log)
	}

	var none *Engine
	none.noteSoftwareRendering() // Views without an engine must not panic.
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
	if got := strings.Count(output.String(), "restart Dumber"); got != 1 {
		t.Fatalf("warned %d times, want 1", got)
	}
	// If the GPU comes back, its first frame has nothing left to remove.
	hooks.OnFirstAcceleratedPaint()
	if dispatched != 1 {
		t.Fatalf("guard removed %d times, want 1", dispatched)
	}
}
