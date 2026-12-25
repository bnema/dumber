package content

import (
	"context"
	"net/url"
	"strings"

	"bnema.dev/dumber/internal/application/dto"
	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/component"
)

// internalSchemePath is the host used in dumb:// crash-page URIs.
const internalSchemePath = "history"

func shouldRenderCrashPage(reason port.WebProcessTerminationReason) bool {
	switch reason {
	case port.WebProcessTerminationCrashed, port.WebProcessTerminationExceededMemory:
		return true
	case port.WebProcessTerminationByAPI, port.WebProcessTerminationRuntimeReplaced:
		// A crash page is a web page too; with a replaced runtime its renderer
		// would be killed like the one it replaces.
		return false
	default:
		return true
	}
}

func extractOriginalURIFromCrashPage(uri string) string {
	if uri == "" {
		return ""
	}

	parsed, err := url.Parse(uri)
	if err != nil {
		return uri
	}

	if parsed.Scheme != "dumb" || parsed.Host != internalSchemePath {
		return uri
	}

	if strings.Trim(parsed.Path, "/") != "crash" {
		return uri
	}

	original := strings.TrimSpace(parsed.Query().Get("url"))
	if original == "" {
		return ""
	}
	return original
}

func buildCrashPageURI(originalURI string) string {
	if strings.TrimSpace(originalURI) == "" {
		return crashPageURI
	}
	query := url.Values{}
	query.Set("url", originalURI)
	return crashPageURI + "?" + query.Encode()
}

// setupWebViewCallbacks configures standard callbacks and popup handling.
func (c *Coordinator) setupWebViewCallbacks(ctx context.Context, paneID entity.PaneID, wv port.WebView) {
	log := logging.FromContext(ctx)
	identity, ok := identityForWebView(wv)
	if !ok {
		return
	}

	// Capture the association at installation, rather than reading mutable
	// WebView identity from a callback that can outlive a pool reuse.
	callbacks := &port.WebViewCallbacks{
		OnTitleChanged: func(title string) {
			c.onTitleChanged(ctx, paneID, title)
		},
		OnLoadChanged: func(event port.LoadEvent) {
			switch event {
			case port.LoadStarted:
				c.onLoadStarted(paneID)
			case port.LoadCommitted:
				c.onLoadCommitted(ctx, paneID, wv, identity)
			case port.LoadFinished:
				c.onLoadFinished(ctx, paneID, wv, identity)
			}
		},
		OnProgressChanged: func(progress float64) {
			c.onProgressChanged(paneID, wv, identity, progress)
		},
		OnURIChanged: func(uri string) {
			c.handleURIChanged(ctx, paneID, wv, identity, uri)
		},
		OnLinkHover: func(uri string) {
			c.onLinkHover(paneID, uri)
		},
		OnTouchpadNavigationGesture: func(gesture entity.TouchpadNavigationGesture) {
			if c.onTouchpadNavigationGesture != nil {
				c.onTouchpadNavigationGesture(paneID, gesture)
			}
		},
		OnWebProcessTerminated: func(reason port.WebProcessTerminationReason, reasonLabel string, uri string) {
			c.handleWebProcessTerminated(ctx, paneID, wv, reason, reasonLabel, uri)
		},
		OnPermissionRequest: func(origin string, permTypes []string, metadata map[string]string, allow, deny func()) bool {
			return c.handlePermissionRequest(ctx, paneID, origin, permTypes, metadata, allow, deny)
		},
	}

	c.setupJSDialogCallbacks(paneID, callbacks)
	c.setupFaviconCallbacks(ctx, paneID, wv, callbacks)

	// Middle-click link handler
	callbacks.OnLinkMiddleClick = func(uri string) bool {
		return c.handleLinkMiddleClick(ctx, paneID, uri)
	}
	callbacks.OnLinkOpenNewPane = func(uri string) bool {
		return c.handleLinkOpenNewPane(ctx, paneID, uri)
	}

	// Fullscreen handlers for idle inhibition
	callbacks.OnEnterFullscreen = func() bool {
		if c.idleInhibitor != nil {
			if err := c.idleInhibitor.Inhibit(ctx, "Fullscreen video playback"); err != nil {
				log.Warn().Err(err).Str("pane_id", string(paneID)).Msg("failed to inhibit idle")
			}
		}
		if c.onFullscreenChanged != nil {
			c.onFullscreenChanged(paneID, true)
		}
		return false // Allow fullscreen
	}

	callbacks.OnLeaveFullscreen = func() bool {
		if c.idleInhibitor != nil {
			if err := c.idleInhibitor.Uninhibit(ctx); err != nil {
				log.Warn().Err(err).Str("pane_id", string(paneID)).Msg("failed to uninhibit idle")
			}
		}
		if c.onFullscreenChanged != nil {
			c.onFullscreenChanged(paneID, false)
		}
		return false // Allow leaving fullscreen
	}

	// Audio playback handling
	callbacks.OnAudioStateChanged = func(playing bool) {
		if c.idleInhibitor == nil {
			return
		}
		if playing {
			if err := c.idleInhibitor.Inhibit(ctx, "Media playback"); err != nil {
				log.Warn().Err(err).Str("pane_id", string(paneID)).Msg("failed to inhibit idle for audio")
			}
		} else {
			if err := c.idleInhibitor.Uninhibit(ctx); err != nil {
				log.Warn().Err(err).Str("pane_id", string(paneID)).Msg("failed to uninhibit idle for audio")
			}
		}
	}

	callbacks.OnEditableFocusChanged = func(editable bool) {
		if c.onEditableFocusChanged != nil {
			c.onEditableFocusChanged(paneID, editable)
		}
	}

	c.setupVimPageCallbacks(paneID, callbacks)

	// Add popup create handler if popup handling is configured
	callbacks.OnCreate = c.buildPopupCreateHandler(ctx, paneID, wv)

	wv.SetCallbacks(callbacks)
}

// setupVimPageCallbacks forwards in-page Vim interaction events for one pane.
func (c *Coordinator) setupVimPageCallbacks(paneID entity.PaneID, callbacks *port.WebViewCallbacks) {
	callbacks.OnVimPageInteractionEnded = func() {
		if c.onVimPageInteractionEnded != nil {
			c.onVimPageInteractionEnded(paneID)
		}
	}
	callbacks.OnVimPageModeChanged = func(mode dto.VimPageMode) {
		if c.onVimPageModeChanged != nil {
			c.onVimPageModeChanged(paneID, mode)
		}
	}
}

// handlePermissionRequest processes media permission requests from WebKit.
// It delegates to the permission use case which handles auto-allow, stored permissions, and dialogs.
func (c *Coordinator) handlePermissionRequest(
	ctx context.Context,
	paneID entity.PaneID,
	origin string,
	permTypes []string,
	metadata map[string]string,
	allow, deny func(),
) bool {
	log := logging.FromContext(ctx)

	entityTypes := permissionTypesFromStrings(ctx, permTypes)

	if len(entityTypes) == 0 {
		log.Warn().Str("origin", origin).Msg("permission request with no valid types, denying")
		deny()
		return true
	}

	trackedTypes := filterWebRTCPermissionTypes(entityTypes)
	notifyActivity := func(state PermissionActivityState) {
		if c.onPermissionActivity == nil || len(trackedTypes) == 0 {
			return
		}
		c.onPermissionActivity(paneID, origin, trackedTypes, state)
	}

	notifyActivity(PermissionActivityRequesting)

	wrappedAllow := func() {
		notifyActivity(PermissionActivityAllowed)
		allow()
	}
	wrappedDeny := func() {
		notifyActivity(PermissionActivityBlocked)
		deny()
	}

	// Check if permission use case is available
	if c.permissionUC == nil {
		log.Warn().Str("origin", origin).Msg("no permission use case available, auto-allowing low-risk permissions")
		// Auto-allow display and device_info, deny others
		allAutoAllow := true
		for _, pt := range entityTypes {
			if !entity.IsAutoAllowFor(pt, entity.PermissionMetadata(metadata)) {
				allAutoAllow = false
				break
			}
		}
		if allAutoAllow {
			wrappedAllow()
		} else {
			wrappedDeny()
		}
		return true
	}

	// Bind the dialog presenter of the window owning this pane before handling.
	if c.onPermissionPrompt != nil {
		c.onPermissionPrompt(paneID)
	}

	// Delegate to use case
	callback := usecase.PermissionCallback{
		Allow: wrappedAllow,
		Deny:  wrappedDeny,
	}

	c.permissionUC.HandlePermissionRequest(ctx, origin, entityTypes, entity.PermissionMetadata(metadata), callback)
	return true
}

// permissionTypesFromStrings converts engine permission type strings to entity
// types, skipping unknown ones.
func permissionTypesFromStrings(ctx context.Context, permTypes []string) []entity.PermissionType {
	log := logging.FromContext(ctx)
	entityTypes := make([]entity.PermissionType, 0, len(permTypes))
	for _, pt := range permTypes {
		switch pt {
		case "microphone":
			entityTypes = append(entityTypes, entity.PermissionTypeMicrophone)
		case "camera":
			entityTypes = append(entityTypes, entity.PermissionTypeCamera)
		case "display":
			entityTypes = append(entityTypes, entity.PermissionTypeDisplay)
		case "notification":
			entityTypes = append(entityTypes, entity.PermissionTypeNotification)
		case "geolocation":
			entityTypes = append(entityTypes, entity.PermissionTypeGeolocation)
		case "device_info":
			entityTypes = append(entityTypes, entity.PermissionTypeDeviceInfo)
		case "website_data_access":
			entityTypes = append(entityTypes, entity.PermissionTypeWebsiteDataAccess)
		case "local_network":
			entityTypes = append(entityTypes, entity.PermissionTypeLocalNetwork)
		default:
			log.Warn().Str("type", pt).Msg("unknown permission type, skipping")
		}
	}
	return entityTypes
}

func filterWebRTCPermissionTypes(types []entity.PermissionType) []entity.PermissionType {
	filtered := make([]entity.PermissionType, 0, len(types))
	for _, permType := range types {
		switch permType {
		case entity.PermissionTypeMicrophone, entity.PermissionTypeCamera, entity.PermissionTypeDisplay:
			filtered = append(filtered, permType)
		}
	}
	return filtered
}

// setupJSDialogCallbacks routes JavaScript dialogs to the owning pane's overlay.
func (c *Coordinator) setupJSDialogCallbacks(paneID entity.PaneID, callbacks *port.WebViewCallbacks) {
	callbacks.OnJSDialog = func(req port.JSDialogRequest, respond func(ok bool, input string)) bool {
		pv := c.paneViewFor(paneID)
		if pv == nil {
			return false
		}
		return pv.ShowJSDialog(req, respond, c.jsDialogAppearance())
	}
	callbacks.OnJSDialogReset = func() {
		if pv := c.paneViewFor(paneID); pv != nil {
			pv.HideJSDialog()
		}
	}
}

// jsDialogAppearance reads live appearance, defaulting to scale 1 and command style.
func (c *Coordinator) jsDialogAppearance() component.ModalAppearance {
	if c.modalAppearanceProvider == nil {
		return component.ModalAppearance{UIScale: 1}
	}
	return c.modalAppearanceProvider()
}

// handleWebProcessTerminated reacts to a dead renderer: a restart notice when
// the engine runtime was replaced, a crash page for real crashes, nothing else
// for intentional kills.
func (c *Coordinator) handleWebProcessTerminated(
	ctx context.Context,
	paneID entity.PaneID,
	wv port.WebView,
	reason port.WebProcessTerminationReason,
	reasonLabel string,
	uri string,
) {
	log := logging.FromContext(ctx)
	if reason == port.WebProcessTerminationRuntimeReplaced {
		log.Warn().
			Str("pane_id", string(paneID)).
			Str("uri", uri).
			Msg("web engine runtime replaced on disk; showing restart notice")
		if pv := c.paneViewFor(paneID); pv != nil {
			pv.ShowRuntimeReplacedNotice()
		}
		return
	}

	originalURI := extractOriginalURIFromCrashPage(uri)
	if !shouldRenderCrashPage(reason) {
		log.Info().
			Str("pane_id", string(paneID)).
			Str("reason", reasonLabel).
			Str("uri", uri).
			Msg("web process termination handled without crash page")
		return
	}

	crashURI := buildCrashPageURI(originalURI)
	log.Warn().
		Str("pane_id", string(paneID)).
		Str("reason", reasonLabel).
		Str("uri", uri).
		Str("crash_uri", crashURI).
		Msg("web process terminated, redirecting to crash page")

	if err := wv.LoadURI(ctx, crashURI); err != nil {
		log.Error().
			Err(err).
			Str("pane_id", string(paneID)).
			Str("reason", reasonLabel).
			Str("uri", uri).
			Str("crash_uri", crashURI).
			Msg("failed to load crash page after web process termination")
	}
}

// paneViewFor resolves the PaneView that owns paneID's WebView through the
// app-provided resolver (any tab/window). Dialogs and notices are shown inside
// that pane's overlay even if the pane is in a background tab and never block
// others.
func (c *Coordinator) paneViewFor(paneID entity.PaneID) *component.PaneView {
	if c.paneViewResolver == nil {
		return nil
	}
	return c.paneViewResolver(paneID)
}
