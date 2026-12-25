package entity

// Config value types shared between infrastructure/config and the UI layer.
// Keeping these in domain/entity allows UI packages to use them without
// importing infrastructure/config.

// AppearanceConfig holds visual appearance settings.
type AppearanceConfig struct {
	SansFont        string              `mapstructure:"sans_font" yaml:"sans_font" toml:"sans_font" json:"sans_font"`
	SerifFont       string              `mapstructure:"serif_font" yaml:"serif_font" toml:"serif_font" json:"serif_font"`
	MonospaceFont   string              `mapstructure:"monospace_font" yaml:"monospace_font" toml:"monospace_font" json:"monospace_font"`
	GtkFont         string              `mapstructure:"gtk_font" yaml:"gtk_font" toml:"gtk_font" json:"gtk_font"`
	DefaultFontSize int                 `mapstructure:"default_font_size" yaml:"default_font_size" toml:"default_font_size" json:"default_font_size"` //nolint:lll // struct tags must stay on one line
	LightPalette    ColorPalette        `mapstructure:"light_palette" yaml:"light_palette" toml:"light_palette" json:"light_palette"`
	DarkPalette     ColorPalette        `mapstructure:"dark_palette" yaml:"dark_palette" toml:"dark_palette" json:"dark_palette"`
	ColorScheme     string              `mapstructure:"color_scheme" yaml:"color_scheme" toml:"color_scheme" json:"color_scheme"`
	ExternalTheme   ExternalThemeConfig `mapstructure:"external_theme" yaml:"external_theme" toml:"external_theme" json:"external_theme"`
}

// ExternalThemeConfig controls optional external theme loading.
type ExternalThemeConfig struct {
	Enabled  bool   `mapstructure:"enabled" yaml:"enabled" toml:"enabled" json:"enabled"`
	Provider string `mapstructure:"provider" yaml:"provider" toml:"provider" json:"provider"`
	Format   string `mapstructure:"format" yaml:"format" toml:"format" json:"format"`
	Path     string `mapstructure:"path" yaml:"path" toml:"path" json:"path"`
}

// ColorPalette defines the color scheme for a theme variant (light/dark).
type ColorPalette struct {
	Background     string `mapstructure:"background" yaml:"background" toml:"background" json:"background"`
	Surface        string `mapstructure:"surface" yaml:"surface" toml:"surface" json:"surface"`
	SurfaceVariant string `mapstructure:"surface_variant" yaml:"surface_variant" toml:"surface_variant" json:"surface_variant"`
	Text           string `mapstructure:"text" yaml:"text" toml:"text" json:"text"`
	Muted          string `mapstructure:"muted" yaml:"muted" toml:"muted" json:"muted"`
	Accent         string `mapstructure:"accent" yaml:"accent" toml:"accent" json:"accent"`
	Border         string `mapstructure:"border" yaml:"border" toml:"border" json:"border"`
}

// ActionBinding maps a config action name to key bindings.
type ActionBinding struct {
	Keys []string `mapstructure:"keys" yaml:"keys" toml:"keys" json:"keys"`
	Desc string   `mapstructure:"desc" yaml:"desc" toml:"desc" json:"desc,omitempty"`
}

// PaneModeConfig holds pane mode shortcut configuration.
type PaneModeConfig struct {
	ActivationShortcut  string                   `mapstructure:"activation_shortcut" yaml:"activation_shortcut" toml:"activation_shortcut" json:"activation_shortcut"` //nolint:lll // struct tags must stay on one line
	TimeoutMilliseconds int                      `mapstructure:"timeout_ms" yaml:"timeout_ms" toml:"timeout_ms" json:"timeout_ms"`
	Actions             map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// keyBindingsFromActions converts an action binding map to a key→action map.
// This is the canonical implementation shared by all GetKeyBindings methods.
func keyBindingsFromActions(actions map[string]ActionBinding) map[string]string {
	keyToAction := make(map[string]string)
	for action, binding := range actions {
		for _, key := range binding.Keys {
			keyToAction[key] = action
		}
	}
	return keyToAction
}

// GetKeyBindings returns a map from key string to action name.
func (p *PaneModeConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(p.Actions)
}

// TabModeConfig holds tab mode shortcut configuration.
type TabModeConfig struct {
	ActivationShortcut  string                   `mapstructure:"activation_shortcut" yaml:"activation_shortcut" toml:"activation_shortcut" json:"activation_shortcut"` //nolint:lll // struct tags must stay on one line
	TimeoutMilliseconds int                      `mapstructure:"timeout_ms" yaml:"timeout_ms" toml:"timeout_ms" json:"timeout_ms"`
	Actions             map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// GetKeyBindings returns a map from key string to action name.
func (t *TabModeConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(t.Actions)
}

// KeymapPreset selects how workspace modes are activated.
type KeymapPreset string

const (
	// KeymapZellij activates each mode with its own shortcut (Ctrl+P, Ctrl+T, ...).
	KeymapZellij KeymapPreset = "zellij"
	// KeymapTmux activates a single one-shot prefix key; mode shortcuts are unbound.
	KeymapTmux KeymapPreset = "tmux"
)

// PrefixModeConfig holds the tmux-style one-shot prefix configuration.
type PrefixModeConfig struct {
	ActivationShortcut  string                   `mapstructure:"activation_shortcut" yaml:"activation_shortcut" toml:"activation_shortcut" json:"activation_shortcut"` //nolint:lll // struct tags must stay on one line
	TimeoutMilliseconds int                      `mapstructure:"timeout_ms" yaml:"timeout_ms" toml:"timeout_ms" json:"timeout_ms"`
	Actions             map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// GetKeyBindings returns a map from key string to action name.
func (p *PrefixModeConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(p.Actions)
}

// VimModeConfig holds vim scroll mode shortcut configuration.
type VimModeConfig struct {
	ActivationShortcut          string                   `mapstructure:"activation_shortcut" yaml:"activation_shortcut" toml:"activation_shortcut" json:"activation_shortcut"` //nolint:lll // struct tags must stay on one line
	TimeoutMilliseconds         int                      `mapstructure:"timeout_ms" yaml:"timeout_ms" toml:"timeout_ms" json:"timeout_ms"`
	SequenceTimeoutMilliseconds int                      `mapstructure:"sequence_timeout_ms" yaml:"sequence_timeout_ms" toml:"sequence_timeout_ms" json:"sequence_timeout_ms"`         //nolint:lll // struct tags must stay on one line
	PreloadAccessibility        bool                     `mapstructure:"preload_accessibility" yaml:"preload_accessibility" toml:"preload_accessibility" json:"preload_accessibility"` //nolint:lll // struct tags must stay on one line
	Actions                     map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// GetKeyBindings returns a map from key string to action name.
func (p *VimModeConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(p.Actions)
}

// ResizeModeConfig holds resize mode shortcut configuration.
type ResizeModeConfig struct {
	ActivationShortcut  string                   `mapstructure:"activation_shortcut" yaml:"activation_shortcut" toml:"activation_shortcut" json:"activation_shortcut"` //nolint:lll // struct tags must stay on one line
	TimeoutMilliseconds int                      `mapstructure:"timeout_ms" yaml:"timeout_ms" toml:"timeout_ms" json:"timeout_ms"`
	StepPercent         float64                  `mapstructure:"step_percent" yaml:"step_percent" toml:"step_percent" json:"step_percent"`
	MinPanePercent      float64                  `mapstructure:"min_pane_percent" yaml:"min_pane_percent" toml:"min_pane_percent" json:"min_pane_percent"` //nolint:lll // struct tags must stay on one line
	Actions             map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// GetKeyBindings returns a map from key string to action name.
func (r *ResizeModeConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(r.Actions)
}

// SessionModeConfig holds session mode shortcut configuration.
type SessionModeConfig struct {
	ActivationShortcut  string                   `mapstructure:"activation_shortcut" yaml:"activation_shortcut" toml:"activation_shortcut" json:"activation_shortcut"` //nolint:lll // struct tags must stay on one line
	TimeoutMilliseconds int                      `mapstructure:"timeout_ms" yaml:"timeout_ms" toml:"timeout_ms" json:"timeout_ms"`
	Actions             map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// GetKeyBindings returns a map from key string to action name.
func (s *SessionModeConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(s.Actions)
}

// SessionConfig holds session persistence and restoration settings.
type SessionConfig struct {
	AutoRestore bool `mapstructure:"auto_restore" yaml:"auto_restore" toml:"auto_restore" json:"auto_restore"`

	SnapshotIntervalMs int `mapstructure:"snapshot_interval_ms" yaml:"snapshot_interval_ms" toml:"snapshot_interval_ms" json:"snapshot_interval_ms"` //nolint:lll // struct tags must stay on one line

	MaxExitedSessions int `mapstructure:"max_exited_sessions" yaml:"max_exited_sessions" toml:"max_exited_sessions" json:"max_exited_sessions"` //nolint:lll // struct tags must stay on one line

	MaxExitedSessionAgeDays int `mapstructure:"max_exited_session_age_days" yaml:"max_exited_session_age_days" toml:"max_exited_session_age_days" json:"max_exited_session_age_days"` //nolint:lll // struct tags must stay on one line

	SessionMode SessionModeConfig `mapstructure:"session_mode" yaml:"session_mode" toml:"session_mode" json:"session_mode"`
}

// TabSleepConfig holds tab sleeping settings for the CEF engine.
type TabSleepConfig struct {
	Enabled      bool     `mapstructure:"enabled" yaml:"enabled" toml:"enabled" json:"enabled"`
	DelayMinutes int      `mapstructure:"delay_minutes" yaml:"delay_minutes" toml:"delay_minutes" json:"delay_minutes"`
	KeepRecent   int      `mapstructure:"keep_recent" yaml:"keep_recent" toml:"keep_recent" json:"keep_recent"`
	NeverSleep   []string `mapstructure:"never_sleep" yaml:"never_sleep" toml:"never_sleep" json:"never_sleep"`
}

// GlobalShortcutsConfig holds workspace-level global shortcut bindings.
type GlobalShortcutsConfig struct {
	Actions map[string]ActionBinding `mapstructure:"actions" yaml:"actions" toml:"actions" json:"actions"`
}

// GetKeyBindings returns a map from key string to action name.
func (g *GlobalShortcutsConfig) GetKeyBindings() map[string]string {
	return keyBindingsFromActions(g.Actions)
}

// FloatingPaneProfile defines a named floating pane preset.
type FloatingPaneProfile struct {
	Keys []string `mapstructure:"keys" yaml:"keys" toml:"keys" json:"keys"`
	URL  string   `mapstructure:"url" yaml:"url" toml:"url" json:"url"`
	Desc string   `mapstructure:"desc" yaml:"desc" toml:"desc" json:"desc,omitempty"`
}

// FloatingPaneConfig holds floating pane layout and profile settings.
type FloatingPaneConfig struct {
	WidthPct  float64                        `mapstructure:"width_pct" yaml:"width_pct" toml:"width_pct" json:"width_pct"`
	HeightPct float64                        `mapstructure:"height_pct" yaml:"height_pct" toml:"height_pct" json:"height_pct"`
	Profiles  map[string]FloatingPaneProfile `mapstructure:"profiles" yaml:"profiles" toml:"profiles" json:"profiles"`
}

// WorkspaceStylingConfig defines visual styling for workspace elements.
type WorkspaceStylingConfig struct {
	BorderWidth     int    `mapstructure:"border_width" yaml:"border_width" toml:"border_width" json:"border_width"`
	BorderColor     string `mapstructure:"border_color" yaml:"border_color" toml:"border_color" json:"border_color"`
	ModeBorderWidth int    `mapstructure:"mode_border_width" yaml:"mode_border_width" toml:"mode_border_width" json:"mode_border_width"` //nolint:lll // struct tags must stay on one line

	PaneModeColor    string `mapstructure:"pane_mode_color" yaml:"pane_mode_color" toml:"pane_mode_color" json:"pane_mode_color"`             //nolint:lll // struct tags must stay on one line
	TabModeColor     string `mapstructure:"tab_mode_color" yaml:"tab_mode_color" toml:"tab_mode_color" json:"tab_mode_color"`                 //nolint:lll // struct tags must stay on one line
	SessionModeColor string `mapstructure:"session_mode_color" yaml:"session_mode_color" toml:"session_mode_color" json:"session_mode_color"` //nolint:lll // struct tags must stay on one line
	VimModeColor     string `mapstructure:"vim_mode_color" yaml:"vim_mode_color" toml:"vim_mode_color" json:"vim_mode_color"`                 //nolint:lll // struct tags must stay on one line
	ResizeModeColor  string `mapstructure:"resize_mode_color" yaml:"resize_mode_color" toml:"resize_mode_color" json:"resize_mode_color"`     //nolint:lll // struct tags must stay on one line

	ModeIndicatorToasterEnabled bool   `mapstructure:"mode_indicator_toaster_enabled" yaml:"mode_indicator_toaster_enabled" toml:"mode_indicator_toaster_enabled" json:"mode_indicator_toaster_enabled"` //nolint:lll // struct tags must stay on one line
	ModeLegend                  string `mapstructure:"mode_legend" yaml:"mode_legend" toml:"mode_legend" json:"mode_legend"`
	ModeLegendDelayMs           int    `mapstructure:"mode_legend_delay_ms" yaml:"mode_legend_delay_ms" toml:"mode_legend_delay_ms" json:"mode_legend_delay_ms"`         //nolint:lll // struct tags must stay on one line
	ModeLegendLinger            bool   `mapstructure:"mode_legend_linger" yaml:"mode_legend_linger" toml:"mode_legend_linger" json:"mode_legend_linger"`                 //nolint:lll // struct tags must stay on one line
	ModeLegendAnimations        bool   `mapstructure:"mode_legend_animations" yaml:"mode_legend_animations" toml:"mode_legend_animations" json:"mode_legend_animations"` //nolint:lll // struct tags must stay on one line
	ModeLegendCollapsed         bool   `mapstructure:"mode_legend_collapsed" yaml:"mode_legend_collapsed" toml:"mode_legend_collapsed" json:"mode_legend_collapsed"`     //nolint:lll // struct tags must stay on one line

	TransitionDuration int `mapstructure:"transition_duration" yaml:"transition_duration" toml:"transition_duration" json:"transition_duration"` //nolint:lll // struct tags must stay on one line
}

// PopupBehavior defines how a popup is placed in the workspace.
type PopupBehavior string

const (
	PopupBehaviorSplit    PopupBehavior = "split"
	PopupBehaviorStacked  PopupBehavior = "stacked"
	PopupBehaviorTabbed   PopupBehavior = "tabbed"
	PopupBehaviorWindowed PopupBehavior = "windowed"
)

// OmniboxInitialBehavior controls what the omnibox shows for empty input.
type OmniboxInitialBehavior string

const (
	OmniboxInitialBehaviorRecent      OmniboxInitialBehavior = "recent"
	OmniboxInitialBehaviorMostVisited OmniboxInitialBehavior = "most_visited"
	OmniboxInitialBehaviorNone        OmniboxInitialBehavior = "none"
)

// BrowsingContextConfig controls how browsing contexts (popups, tabs, new windows) are handled.
// This is the canonical config type; PopupBehaviorConfig is a compatibility alias.
type BrowsingContextConfig struct {
	Behavior PopupBehavior `mapstructure:"behavior" yaml:"behavior" toml:"behavior" json:"behavior"`

	Placement string `mapstructure:"placement" yaml:"placement" toml:"placement" json:"placement"`

	OpenInNewPane bool `mapstructure:"open_in_new_pane" yaml:"open_in_new_pane" toml:"open_in_new_pane" json:"open_in_new_pane"`

	FollowPaneContext bool `mapstructure:"follow_pane_context" yaml:"follow_pane_context" toml:"follow_pane_context" json:"follow_pane_context"` //nolint:lll // struct tags must stay on one line

	BlankTargetBehavior string `mapstructure:"blank_target_behavior" yaml:"blank_target_behavior" toml:"blank_target_behavior" json:"blank_target_behavior"` //nolint:lll // struct tags must stay on one line

	EnableSmartDetection bool `mapstructure:"enable_smart_detection" yaml:"enable_smart_detection" toml:"enable_smart_detection" json:"enable_smart_detection"` //nolint:lll // struct tags must stay on one line

	OAuthAutoClose bool `mapstructure:"oauth_auto_close" yaml:"oauth_auto_close" toml:"oauth_auto_close" json:"oauth_auto_close"`

	// MinSplitWidth is the minimum width in pixels of the area being split (a pane,
	// or the whole stack when the pane is in a stack) required to open a new browsing
	// context as a left/right split. Below it, the context opens as a stacked pane.
	// 0 disables the check. Top/bottom splits are unaffected.
	MinSplitWidth int `mapstructure:"min_split_width" yaml:"min_split_width" toml:"min_split_width" json:"min_split_width"`
}

// Deprecated: PopupBehaviorConfig is a compatibility alias for BrowsingContextConfig.
type PopupBehaviorConfig = BrowsingContextConfig

// ExternalLinkBehavior defines how externally opened URLs are placed in the workspace.
type ExternalLinkBehavior string

const (
	ExternalLinkBehaviorWindowed ExternalLinkBehavior = "windowed"
	ExternalLinkBehaviorTabbed   ExternalLinkBehavior = "tabbed"
	ExternalLinkBehaviorSplit    ExternalLinkBehavior = "split"
	ExternalLinkBehaviorStacked  ExternalLinkBehavior = "stacked"
)

// ExternalLinkPlacement defines the direction used when splitting for an external URL.
type ExternalLinkPlacement string

const (
	ExternalLinkPlacementRight  ExternalLinkPlacement = "right"
	ExternalLinkPlacementLeft   ExternalLinkPlacement = "left"
	ExternalLinkPlacementTop    ExternalLinkPlacement = "top"
	ExternalLinkPlacementBottom ExternalLinkPlacement = "bottom"
)

// ExternalLinksConfig controls how externally opened URLs are placed in the workspace.
type ExternalLinksConfig struct {
	Behavior  ExternalLinkBehavior  `mapstructure:"behavior" yaml:"behavior" toml:"behavior" json:"behavior"`
	Placement ExternalLinkPlacement `mapstructure:"placement" yaml:"placement" toml:"placement" json:"placement"`
}

// WorkspaceConfig holds all workspace layout and behavior settings.
type WorkspaceConfig struct {
	NewPaneURL    string                `mapstructure:"new_pane_url" yaml:"new_pane_url" toml:"new_pane_url" json:"new_pane_url"`
	StartupURL    string                `mapstructure:"startup_url" yaml:"startup_url" toml:"startup_url" json:"startup_url"`
	Keymap        KeymapPreset          `mapstructure:"keymap" yaml:"keymap" toml:"keymap" json:"keymap"`
	PrefixMode    PrefixModeConfig      `mapstructure:"prefix_mode" yaml:"prefix_mode" toml:"prefix_mode" json:"prefix_mode"`
	PaneMode      PaneModeConfig        `mapstructure:"pane_mode" yaml:"pane_mode" toml:"pane_mode" json:"pane_mode"`
	TabMode       TabModeConfig         `mapstructure:"tab_mode" yaml:"tab_mode" toml:"tab_mode" json:"tab_mode"`
	VimMode       VimModeConfig         `mapstructure:"vim_mode" yaml:"vim_mode" toml:"vim_mode" json:"vim_mode"`
	ResizeMode    ResizeModeConfig      `mapstructure:"resize_mode" yaml:"resize_mode" toml:"resize_mode" json:"resize_mode"`
	Shortcuts     GlobalShortcutsConfig `mapstructure:"shortcuts" yaml:"shortcuts" toml:"shortcuts" json:"shortcuts"`
	FloatingPane  FloatingPaneConfig    `mapstructure:"floating_pane" yaml:"floating_pane" toml:"floating_pane" json:"floating_pane"`
	ExternalLinks ExternalLinksConfig   `mapstructure:"external_links" yaml:"external_links" toml:"external_links" json:"external_links"`

	TabBarPosition          string `mapstructure:"tab_bar_position" yaml:"tab_bar_position" toml:"tab_bar_position" json:"tab_bar_position"`
	HideTabBarWhenSingleTab bool   `mapstructure:"hide_tab_bar_when_single_tab" yaml:"hide_tab_bar_when_single_tab" toml:"hide_tab_bar_when_single_tab" json:"hide_tab_bar_when_single_tab"` //nolint:lll // struct tags must stay on one line
	SwitchToTabOnMove       bool   `mapstructure:"switch_to_tab_on_move" yaml:"switch_to_tab_on_move" toml:"switch_to_tab_on_move" json:"switch_to_tab_on_move"`                             //nolint:lll // struct tags must stay on one line

	// BrowsingContexts is the canonical field for browsing context behavior.
	// It replaces the legacy popups configuration.
	BrowsingContexts BrowsingContextConfig `mapstructure:"browsing_contexts" yaml:"browsing_contexts" toml:"browsing_contexts" json:"browsing_contexts"` //nolint:lll // struct tags must stay on one line

	// Popups is a runtime compatibility alias synced from BrowsingContexts during normalization.
	// It is not serialized or deserialized from config files.
	Popups BrowsingContextConfig `mapstructure:"-" yaml:"-" toml:"-" json:"-"`

	Styling WorkspaceStylingConfig `mapstructure:"styling" yaml:"styling" toml:"styling" json:"styling"`
}

// UpdateConfig holds auto-update behavior settings.
type UpdateConfig struct {
	EnableOnStartup     bool `mapstructure:"enable_on_startup" yaml:"enable_on_startup" toml:"enable_on_startup"`
	AutoDownload        bool `mapstructure:"auto_download" yaml:"auto_download" toml:"auto_download"`
	NotifyOnNewSettings bool `mapstructure:"notify_on_new_settings" yaml:"notify_on_new_settings" toml:"notify_on_new_settings"`
}
