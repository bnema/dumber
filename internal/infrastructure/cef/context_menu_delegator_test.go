package cef

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/port"
)

func TestCEFMenuDelegator_OpenLinkNewTabIsNotAMiddleClick(t *testing.T) {
	const link = "https://example.com/new"
	var opened []string
	wv := &WebView{callbacks: &port.WebViewCallbacks{
		OnLinkOpenNewPane: func(uri string) bool { opened = append(opened, uri); return true },
		OnLinkMiddleClick: func(string) bool { t.Error("handled as a middle-click"); return true },
	}}

	err := (&cefMenuDelegator{wv: wv}).DelegateMenuAction(
		context.Background(), port.MenuActionOpenLinkNewTab, port.MenuContext{LinkURI: link})

	require.NoError(t, err)
	assert.Equal(t, []string{link}, opened)
}
