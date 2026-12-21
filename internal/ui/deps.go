// Package ui provides the GTK4 presentation layer for the dumber browser.
package ui

import (
	"context"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/domain/repository"
	"bnema.dev/dumber/internal/ui/adapter"
	"bnema.dev/dumber/internal/ui/theme"
	"bnema.dev/puregotk/v4/gtk"
)

// Dependencies holds all injected dependencies for the UI layer.
// This struct is created once at startup and passed to UI components.
type Dependencies struct {
	// ApplicationID optionally distinguishes the GUI for the Wayland compositor.
	ApplicationID string
	// Core context and configuration
	Ctx              context.Context
	RuntimeConfig    port.RuntimeConfigProvider
	InitialURL       string // URL to open on startup (optional)
	RestoreSessionID string // Session ID to restore on startup (optional)
	// RestoreState is the session auto-restore shows on startup, already loaded (optional).
	RestoreState           *entity.SessionState
	OnFirstWebViewShown    func(context.Context)
	OnSessionPersisted     func(entity.SessionID) // Called by main after session is persisted to DB
	OnCrashReportsDetected func([]string)

	// Theme and color scheme management
	Theme                *theme.Manager
	ResolveThemeUC       *usecase.ResolveThemeUseCase
	ExternalThemeSource  port.ConfigurableExternalThemeSource
	ExternalThemeWatcher port.ExternalThemeWatcher
	ColorResolver        port.ColorSchemeResolver
	AdwaitaDetector      port.ToolkitAvailabilityNotifier

	// System view user files (user.css, home.toml)
	SystemViewUserStyle   port.SystemViewUserStyle
	SystemViewFileWatcher port.SystemViewFileWatcher

	// XDG paths
	XDG port.XDGPaths

	// Engine (replaces individual webkit fields)
	Engine port.Engine

	// Handler dependencies built by bootstrap (keybindings, config save).
	HandlerDeps port.HandlerDeps

	// Repositories
	HistoryRepo    repository.HistoryRepository
	FavoriteRepo   repository.FavoriteRepository
	ZoomRepo       repository.ZoomRepository
	PermissionRepo port.PermissionRepository
	FilterRepo     repository.ContentWhitelistRepository

	// Use Cases
	TabsUC            *usecase.ManageTabsUseCase
	PanesUC           *usecase.ManagePanesUseCase
	NavigateUC        *usecase.NavigateUseCase
	HistoryRecorderUC *usecase.HistoryRecorderUseCase
	ZoomUC            *usecase.ManageZoomUseCase
	PermissionUC      *usecase.HandlePermissionUseCase
	FavoritesUC       *usecase.ManageFavoritesUseCase
	HistoryUC         *usecase.SearchHistoryUseCase
	CopyURLUC         *usecase.CopyURLUseCase

	// Infrastructure Adapters
	Clipboard                 port.Clipboard
	FaviconService            port.FaviconService
	FaviconResolver           port.FaviconResolver
	SystemviewFaviconResolver port.FaviconSystemviewResolver
	FaviconAdapterConfig      adapter.FaviconAdapterConfig
	FilterManager             port.FilterManager
	IdleInhibitor             port.IdleInhibitor

	// Accent picker for dead keys support
	InsertAccentUC      *usecase.InsertAccentUseCase
	AccentFocusProvider port.FocusedInputProvider
	// NewGTKEntryTarget creates a port.TextInputTarget from a GTK SearchEntry.
	// Injected to avoid importing infrastructure/textinput from the UI layer.
	NewGTKEntryTarget func(entry *gtk.SearchEntry) port.TextInputTarget

	// Session management
	SessionStateRepo repository.SessionStateRepository
	SessionRepo      repository.SessionRepository
	CurrentSession   port.CurrentSessionProvider // nil when no browser session exists
	SessionWindows   port.BrowserSessionWindows  // nil when no browser session exists
	AutoRestoreUC    *usecase.AutoRestoreSessionUseCase
	SnapshotUC       *usecase.SnapshotSessionUseCase
	// SnapshotServiceFactory creates a snapshot service bound to the given window state provider.
	// Called after the App is initialized so the App can serve as the provider.
	SnapshotServiceFactory func(provider port.WindowStateProvider, intervalMs int) port.SnapshotService
	// FileSystem provides file operations (e.g., for download deduplication).
	FileSystem port.FileSystem
	// LocalPathResolver resolves user-entered local filesystem paths for navigation.
	LocalPathResolver port.LocalPathResolver

	// Update management
	CheckUpdateUC *usecase.CheckUpdateUseCase
	ApplyUpdateUC *usecase.ApplyUpdateUseCase

	// Config migration checker (optional; nil disables migration notifications)
	MigrationChecker port.ConfigMigrator

	// LaunchExternalURL opens a URI with the system's default handler (e.g. xdg-open).
	// Used for external URL schemes (vscode://, spotify://, etc.).
	// Optional: if nil, external URLs are silently dropped.
	LaunchExternalURL func(uri string)
	// LaunchBrowserURL opens a URL in a new dumber browser window.
	// Returns an error when the launcher is unavailable or the launch fails.
	// Optional: if nil, standalone omnibox navigation returns a configuration error.
	LaunchBrowserURL func(ctx context.Context, uri string) error
	// BrowserLaunchRelay listens for in-process browser launch requests.
	BrowserLaunchRelay port.BrowserLaunchRelay
}

// Validate checks that all required dependencies are set.
func (d *Dependencies) Validate() error {
	if d.Ctx == nil {
		return ErrMissingDependency("Ctx")
	}
	if d.RuntimeConfig == nil {
		return ErrMissingDependency("RuntimeConfig")
	}
	if d.Engine == nil {
		return ErrMissingDependency("Engine")
	}
	if d.HandlerDeps.SaveConfig == nil {
		return ErrMissingDependency("HandlerDeps.SaveConfig")
	}
	if d.HandlerDeps.SaveOmniboxInitialBehavior == nil {
		return ErrMissingDependency("HandlerDeps.SaveOmniboxInitialBehavior")
	}
	if d.HandlerDeps.SaveModeLegendCollapsed == nil {
		return ErrMissingDependency("HandlerDeps.SaveModeLegendCollapsed")
	}
	// Use cases are optional - can be nil if not needed
	return nil
}

// DependencyError indicates a missing required dependency.
type DependencyError struct {
	Name string
}

func (e DependencyError) Error() string {
	return "missing required dependency: " + e.Name
}

// ErrMissingDependency creates a new DependencyError.
func ErrMissingDependency(name string) error {
	return DependencyError{Name: name}
}
