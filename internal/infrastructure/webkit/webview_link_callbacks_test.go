package webkit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
)

func TestWebViewLinkCallbacksAreMappedAndCleared(t *testing.T) {
	resets := map[string]func(*WebView){
		"cleared":        func(wv *WebView) { wv.SetCallbacks(nil) },
		"reset for pool": (*WebView).ResetForPoolReuse,
	}
	for name, reset := range resets {
		t.Run(name, func(t *testing.T) {
			var calls []string
			wv := &WebView{}
			wv.SetCallbacks(&port.WebViewCallbacks{
				OnLinkMiddleClick: func(string) bool { calls = append(calls, "middle"); return true },
				OnLinkOpenNewPane: func(string) bool { calls = append(calls, "new pane"); return true },
			})
			require.NotNil(t, wv.OnLinkMiddleClick)
			require.NotNil(t, wv.OnLinkOpenNewPane)
			wv.OnLinkMiddleClick("https://example.com")
			wv.OnLinkOpenNewPane("https://example.com")
			assert.Equal(t, []string{"middle", "new pane"}, calls)

			reset(wv)

			assert.Nil(t, wv.OnLinkMiddleClick)
			assert.Nil(t, wv.OnLinkOpenNewPane)
		})
	}
}
