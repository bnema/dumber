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
