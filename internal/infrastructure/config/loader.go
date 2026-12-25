package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/infrastructure/filewatch"
	"bnema.dev/dumber/internal/infrastructure/fonts"
	"bnema.dev/dumber/internal/logging"
	"github.com/spf13/viper"
)

// Manager handles configuration loading, watching, and reloading.
type Manager struct {
	config       *Config
	viper        *viper.Viper
	automaticEnv automaticEnvConfig
	// envTables hides table env names from AutomaticEnv; nil when the viper
	// instance was not created by newConfigViper.
	envTables    *tableSafeEnvReplacer
	mu           sync.RWMutex
	genCallbacks []func(*Config, uint64)
	generation   uint64
	watching     bool
	fileWatcher  *filewatch.Watcher
	// watchDelay overrides the file watcher debounce delay (tests only).
	watchDelay time.Duration
	// lastContentHash is the sha256 of the config file bytes last loaded or
	// written by this manager. Watcher events with the same content are skipped.
	lastContentHash [32]byte

	// afterSnapshot is a test seam called right after Get or Update copies the
	// current config (Get calls it without the lock held, Update with it held).
	// It is nil outside tests.
	afterSnapshot func()
}

type automaticEnvConfig struct {
	enabled     bool
	prefix      string
	keyReplacer *strings.Replacer
}

// NewManager creates a new configuration manager.
func NewManager() (*Manager, error) {
	v, envTables := newConfigViper()
	m := &Manager{
		viper:     v,
		envTables: envTables,
	}

	// Configure Viper for TOML as default format
	v.SetConfigName("config") // Name without extension
	v.SetConfigType("toml")   // TOML as default format

	// Add config paths
	configDir, err := GetConfigDir()
	if err != nil {
		return nil, fmt.Errorf("failed to determine config directory: %w\nCheck XDG_CONFIG_HOME environment variable or HOME directory", err)
	}
	v.AddConfigPath(configDir)
	v.AddConfigPath(".") // Current directory for development

	// Set up environment variable support
	m.configureAutomaticEnv()

	// Note: Most environment variables are handled automatically via AutomaticEnv()
	// with the DUMBER_ prefix (e.g., DUMBER_DATABASE_PATH, DUMBER_LOGGING_LEVEL).
	// The explicit bindings below are only for special cases with different naming patterns.

	// Explicit bindings for legacy or system env vars
	if err := v.BindEnv("default_webpage_zoom", "DUMBER_DEFAULT_WEBPAGE_ZOOM"); err != nil {
		return nil, fmt.Errorf("failed to bind DUMBER_DEFAULT_WEBPAGE_ZOOM: %w", err)
	}
	if err := v.BindEnv("default_ui_scale", "DUMBER_DEFAULT_UI_SCALE"); err != nil {
		return nil, fmt.Errorf("failed to bind DUMBER_DEFAULT_UI_SCALE: %w", err)
	}

	// Logging environment variable bindings
	if err := v.BindEnv("logging.level", "DUMBER_LOG_LEVEL"); err != nil {
		return nil, fmt.Errorf("failed to bind DUMBER_LOG_LEVEL: %w", err)
	}
	if err := v.BindEnv("logging.format", "DUMBER_LOG_FORMAT"); err != nil {
		return nil, fmt.Errorf("failed to bind DUMBER_LOG_FORMAT: %w", err)
	}
	if err := bindBrowsingContextEnvAliases(v); err != nil {
		return nil, err
	}

	return m, nil
}

// Load loads the configuration from file and environment variables.
func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := EnsureDirectories(); err != nil {
		return fmt.Errorf("failed to ensure directories: %w", err)
	}

	m.setDefaults()
	m.refreshEnvTables()

	if err := m.readConfigFile(); err != nil {
		return err
	}
	// Re-read the bytes and feed them to viper so the stored hash matches
	// exactly what was parsed.
	content, readErr := os.ReadFile(m.viper.ConfigFileUsed())
	if readErr != nil {
		return fmt.Errorf("failed to read config file: %w", readErr)
	}
	if parseErr := m.viper.ReadConfig(bytes.NewReader(content)); parseErr != nil {
		return fmt.Errorf("failed to parse config file: %w", parseErr)
	}
	m.refreshEnvTables()

	if err := m.checkLegacyFormat(); err != nil {
		return err
	}

	config, err := m.unmarshalConfig()
	if err != nil {
		return err
	}
	if err := ensureDatabasePath(config); err != nil {
		return err
	}
	normalizeConfig(config)

	if err := validateConfig(config); err != nil {
		return fmt.Errorf("configuration validation failed: %w", err)
	}

	m.config = config
	m.lastContentHash = sha256.Sum256(content)
	return nil
}

func (m *Manager) readConfigFile() error {
	if err := m.viper.ReadInConfig(); err != nil {
		var configFileNotFoundError viper.ConfigFileNotFoundError
		if errors.As(err, &configFileNotFoundError) {
			if createErr := m.createDefaultConfig(); createErr != nil {
				configDir, _ := GetConfigDir()
				return fmt.Errorf(
					"failed to create default config at %s: %w\nTry creating the directory manually or check permissions",
					configDir,
					createErr,
				)
			}
			if rereadErr := m.viper.ReadInConfig(); rereadErr != nil {
				return fmt.Errorf(
					"failed to read newly created config file: %w\nThe config file was created but couldn't be read. Please check the file format",
					rereadErr,
				)
			}
		} else {
			configFile := m.viper.ConfigFileUsed()
			if configFile == "" {
				configDir, _ := GetConfigDir()
				configFile = filepath.Join(configDir, "config.toml")
			}
			return fmt.Errorf("failed to read config file at %s: %w\nCheck the file format (must be valid TOML) and permissions", configFile, err)
		}
	}

	return nil
}

// transformedSettings returns a throwaway Viper holding the effective settings
// (config file, defaults and environment as resolved by the long-lived Viper)
// after the legacy transforms: old-format action bindings, legacy engine config
// and legacy popups.
//
// The transformed values are deliberately NOT written back to m.viper with
// Set(). Set() registers top-priority overrides that ReadInConfig never
// clears, so a later reload would keep returning the values of the first read
// instead of the file contents.
func (m *Manager) transformedSettings() (*viper.Viper, error) {
	m.refreshEnvTables()
	legacyPopupsInConfig := m.viper.InConfig("workspace.popups")

	rawConfig := m.viper.AllSettings()
	transformer := NewLegacyConfigTransformer()
	transformer.TransformLegacyActions(rawConfig)
	transformer.TransformLegacyEngineConfigWithExplicitAdaptive(
		rawConfig,
		m.hasExplicitAdaptiveWindowlessFrameRateSetting(),
		m.viper.GetBool("engine.cef.adaptive_windowless_frame_rate"),
	)

	// AllSettings includes defaults, so workspace.browsing_contexts may already be
	// present even when the user only configured legacy workspace.popups. Always
	// merge legacy popup values field-by-field into the canonical section while
	// preserving explicit canonical file/env overrides.
	if legacyPopupsInConfig {
		m.mergeLegacyPopupsIntoCanonicalBrowsingContexts(rawConfig)
	} else {
		transformer.TransformLegacyPopupsToBrowsingContexts(rawConfig)
	}

	settings := viper.New()
	if err := settings.MergeConfigMap(rawConfig); err != nil {
		return nil, fmt.Errorf("failed to merge transformed config: %w", err)
	}
	return settings, nil
}

func (m *Manager) configureAutomaticEnv() {
	if m == nil || m.viper == nil {
		return
	}
	replacer := strings.NewReplacer(".", "_")
	m.viper.SetEnvPrefix("DUMBER")
	if m.envTables == nil {
		m.viper.SetEnvKeyReplacer(replacer)
	}
	m.viper.AutomaticEnv()
	m.automaticEnv = automaticEnvConfig{
		enabled:     true,
		prefix:      "DUMBER",
		keyReplacer: replacer,
	}
}

func (m *Manager) hasExplicitAdaptiveWindowlessFrameRateSetting() bool {
	if m == nil || m.viper == nil {
		return false
	}
	if m.viper.InConfig("engine.cef.adaptive_windowless_frame_rate") {
		return true
	}
	if !m.automaticEnv.enabled {
		return false
	}
	envKey := "engine.cef.adaptive_windowless_frame_rate"
	if m.automaticEnv.keyReplacer != nil {
		envKey = m.automaticEnv.keyReplacer.Replace(envKey)
	}
	envKey = strings.ToUpper(envKey)
	if prefix := strings.TrimSpace(m.automaticEnv.prefix); prefix != "" {
		envKey = prefix + "_" + envKey
	}
	value, ok := os.LookupEnv(envKey)
	return ok && value != ""
}

func (m *Manager) mergeLegacyPopupsIntoCanonicalBrowsingContexts(rawConfig map[string]any) {
	workspace, ok := rawConfig["workspace"].(map[string]any)
	if !ok {
		return
	}

	legacyPopups, ok := workspace["popups"].(map[string]any)
	if !ok {
		return
	}

	canonical, ok := workspace["browsing_contexts"].(map[string]any)
	if !ok || canonical == nil {
		canonical = make(map[string]any, len(legacyPopups))
		workspace["browsing_contexts"] = canonical
	}

	for key, value := range legacyPopups {
		if m.hasCanonicalBrowsingContextsOverride(key) {
			continue
		}
		canonical[key] = value
	}

	delete(workspace, "popups")
}

func (m *Manager) hasCanonicalBrowsingContextsOverride(field string) bool {
	if m.viper.InConfig("workspace.browsing_contexts." + field) {
		return true
	}
	return m.hasCanonicalBrowsingContextsEnvOverride(field)
}

func (*Manager) hasCanonicalBrowsingContextsEnvOverride(field string) bool {
	suffix := strings.ToUpper(strings.ReplaceAll(field, ".", "_"))
	for _, envKey := range []string{
		"DUMBER_WORKSPACE_BROWSING_CONTEXTS_" + suffix,
		"DUMBER_WORKSPACE_POPUPS_" + suffix,
	} {
		if _, ok := os.LookupEnv(envKey); ok {
			return true
		}
	}
	return false
}

func bindBrowsingContextEnvAliases(v *viper.Viper) error {
	bindings := map[string][]string{
		"workspace.browsing_contexts.behavior": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_BEHAVIOR",
			"DUMBER_WORKSPACE_POPUPS_BEHAVIOR",
		},
		"workspace.browsing_contexts.placement": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_PLACEMENT",
			"DUMBER_WORKSPACE_POPUPS_PLACEMENT",
		},
		"workspace.browsing_contexts.open_in_new_pane": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_OPEN_IN_NEW_PANE",
			"DUMBER_WORKSPACE_POPUPS_OPEN_IN_NEW_PANE",
		},
		"workspace.browsing_contexts.follow_pane_context": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_FOLLOW_PANE_CONTEXT",
			"DUMBER_WORKSPACE_POPUPS_FOLLOW_PANE_CONTEXT",
		},
		"workspace.browsing_contexts.blank_target_behavior": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_BLANK_TARGET_BEHAVIOR",
			"DUMBER_WORKSPACE_POPUPS_BLANK_TARGET_BEHAVIOR",
		},
		"workspace.browsing_contexts.enable_smart_detection": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_ENABLE_SMART_DETECTION",
			"DUMBER_WORKSPACE_POPUPS_ENABLE_SMART_DETECTION",
		},
		"workspace.browsing_contexts.oauth_auto_close": {
			"DUMBER_WORKSPACE_BROWSING_CONTEXTS_OAUTH_AUTO_CLOSE",
			"DUMBER_WORKSPACE_POPUPS_OAUTH_AUTO_CLOSE",
		},
	}
	for key, envs := range bindings {
		args := append([]string{key}, envs...)
		if err := v.BindEnv(args...); err != nil {
			return fmt.Errorf("failed to bind browsing-context env aliases for %s: %w", key, err)
		}
	}
	return nil
}

// checkLegacyFormat detects old config format and returns an error directing user to migrate.
func (m *Manager) checkLegacyFormat() error {
	// IsSet works for legacy keys because they do not have defaults, while
	// engine.type has a default and must be checked with InConfig.
	hasOldSections := false
	for _, alias := range legacyEngineAliases {
		if m.viper.IsSet(alias.legacyKey()) {
			hasOldSections = true
			break
		}
	}

	hasEngineSection := m.hasEngineSectionInConfig()

	if hasOldSections && hasEngineSection {
		return fmt.Errorf(
			"mixed old/new config: [engine] coexists with legacy engine keys in %s; "+
				"remove legacy keys or migrate from a purely legacy config",
			legacyEngineInputSectionsMessage(),
		)
	}
	if hasOldSections {
		return fmt.Errorf(
			"config format outdated: legacy engine keys in %s have moved to "+
				"[engine]/[engine.webkit] — run \"dumber config migrate\" "+
				"to update your config file",
			legacyEngineInputSectionsMessage(),
		)
	}
	return nil
}

func (m *Manager) hasEngineSectionInConfig() bool {
	if configFile := m.viper.ConfigFileUsed(); configFile != "" {
		raw, err := readRawTOML(configFile)
		if err == nil {
			_, exists := raw["engine"]
			return exists
		}
	}
	return m.viper.InConfig("engine.type")
}

// unmarshalConfig decodes the current file, defaults and environment, with the
// legacy transforms applied, into a fresh Config. It is used by both the initial
// load and every reload, so neither depends on state left by a previous read.
func (m *Manager) unmarshalConfig() (*Config, error) {
	settings, err := m.transformedSettings()
	if err != nil {
		return nil, err
	}
	config := &Config{}
	if err := settings.Unmarshal(config); err != nil {
		configFile := m.viper.ConfigFileUsed()
		return nil, fmt.Errorf(
			"failed to parse config file at %s: %w\nCheck for syntax errors, invalid values, or type mismatches",
			configFile,
			err,
		)
	}
	return config, nil
}

func ensureDatabasePath(config *Config) error {
	if config.Database.Path != "" {
		return nil
	}
	dbPath, err := GetDatabaseFile()
	if err != nil {
		return fmt.Errorf("failed to get database path: %w", err)
	}
	config.Database.Path = dbPath
	return nil
}

func normalizeConfig(config *Config) {
	completeDefaultActions(config)
	normalizeExternalLinks(config)
	normalizeAppearance(config)
	normalizeMedia(config)
	normalizeEngineConfig(config)
	normalizeBrowsingContexts(config)
}

// normalizeBrowsingContexts ensures the deprecated Popups field mirrors BrowsingContexts
// for runtime compatibility. Existing code can keep reading config.Workspace.Popups.
func normalizeBrowsingContexts(config *Config) {
	config.Workspace.Popups = config.Workspace.BrowsingContexts
}

func normalizeExternalLinks(config *Config) {
	switch config.Workspace.ExternalLinks.Behavior {
	case ExternalLinkBehaviorWindowed, ExternalLinkBehaviorTabbed, ExternalLinkBehaviorSplit, ExternalLinkBehaviorStacked:
	default:
		config.Workspace.ExternalLinks.Behavior = defaultExternalLinkBehavior
	}

	switch config.Workspace.ExternalLinks.Placement {
	case ExternalLinkPlacementRight, ExternalLinkPlacementLeft, ExternalLinkPlacementTop, ExternalLinkPlacementBottom:
	default:
		config.Workspace.ExternalLinks.Placement = defaultExternalLinkPlacement
	}
}

func normalizeEngineConfig(config *Config) {
	// Normalize GSK renderer (engine.webkit)
	switch strings.ToLower(string(config.Engine.WebKit.GSKRenderer)) {
	case "", string(GSKRendererAuto):
		config.Engine.WebKit.GSKRenderer = GSKRendererAuto
	case string(GSKRendererOpenGL):
		config.Engine.WebKit.GSKRenderer = GSKRendererOpenGL
	case string(GSKRendererVulkan):
		config.Engine.WebKit.GSKRenderer = GSKRendererVulkan
	case string(GSKRendererCairo):
		config.Engine.WebKit.GSKRenderer = GSKRendererCairo
	default:
		config.Engine.WebKit.GSKRenderer = GSKRendererAuto
	}

	// Normalize cookie policy (engine).
	// When no value (or an invalid value) is set, respect the ITP setting: if ITP is
	// disabled the effective default is to block third-party cookies; if ITP is enabled
	// all cookies are accepted by default.  An explicit "always" value always wins.
	itpDefault := func() CookiePolicy {
		if config.Engine.WebKit.ITPEnabled {
			return CookiePolicyAlways
		}
		return CookiePolicyNoThirdParty
	}
	switch strings.ToLower(string(config.Engine.CookiePolicy)) {
	case "":
		config.Engine.CookiePolicy = itpDefault()
	case string(CookiePolicyAlways):
		config.Engine.CookiePolicy = CookiePolicyAlways
	case string(CookiePolicyNoThirdParty):
		config.Engine.CookiePolicy = CookiePolicyNoThirdParty
	case string(CookiePolicyNever):
		config.Engine.CookiePolicy = CookiePolicyNever
	default:
		config.Engine.CookiePolicy = itpDefault()
	}

	// Normalize performance profile (engine)
	switch strings.ToLower(string(config.Engine.Profile)) {
	case "", string(ProfileDefault):
		config.Engine.Profile = ProfileDefault
	case string(ProfileLite):
		config.Engine.Profile = ProfileLite
	case string(ProfileBalanced):
		config.Engine.Profile = ProfileBalanced
	case string(ProfileMax):
		config.Engine.Profile = ProfileMax
	case string(ProfileCustom):
		config.Engine.Profile = ProfileCustom
	default:
		config.Engine.Profile = ProfileDefault
	}

	// Trim runtime prefix (engine.webkit)
	config.Engine.WebKit.Prefix = strings.TrimSpace(config.Engine.WebKit.Prefix)
}

func normalizeAppearance(config *Config) {
	config.Appearance.ExternalTheme.Provider = strings.ToLower(strings.TrimSpace(config.Appearance.ExternalTheme.Provider))
	config.Appearance.ExternalTheme.Format = strings.ToLower(strings.TrimSpace(config.Appearance.ExternalTheme.Format))
	config.Appearance.ExternalTheme.Path = strings.TrimSpace(config.Appearance.ExternalTheme.Path)
	if config.Appearance.ExternalTheme.Provider == "" {
		config.Appearance.ExternalTheme.Provider = defaultExternalThemeProvider
	}
	if config.Appearance.ExternalTheme.Format == "" {
		config.Appearance.ExternalTheme.Format = defaultExternalThemeFormat
	}
	if config.Appearance.ExternalTheme.Enabled &&
		config.Appearance.ExternalTheme.Provider == defaultExternalThemeProvider &&
		isSupportedExternalThemeFormat(config.Appearance.ExternalTheme.Format) &&
		config.Appearance.ExternalTheme.Path == "" {
		config.Appearance.ExternalTheme.Path = getDefaultExternalThemePathForFormat(config.Appearance.ExternalTheme.Format)
	}

	switch strings.ToLower(strings.TrimSpace(config.Appearance.ColorScheme)) {
	case strings.ToLower(ThemePreferDark):
		config.Appearance.ColorScheme = ThemePreferDark
	case strings.ToLower(ThemePreferLight):
		config.Appearance.ColorScheme = ThemePreferLight
	case strings.ToLower(ThemeDefault):
		config.Appearance.ColorScheme = ThemeDefault
	default:
		config.Appearance.ColorScheme = ThemeDefault
	}
}

func normalizeMedia(config *Config) {
	switch strings.ToLower(string(config.Media.HardwareDecodingMode)) {
	case "", string(HardwareDecodingAuto):
		config.Media.HardwareDecodingMode = HardwareDecodingAuto
	case string(HardwareDecodingForce):
		config.Media.HardwareDecodingMode = HardwareDecodingForce
	case string(HardwareDecodingDisable):
		config.Media.HardwareDecodingMode = HardwareDecodingDisable
	default:
		config.Media.HardwareDecodingMode = HardwareDecodingAuto
	}
}

// Get returns the current configuration (thread-safe).
func (m *Manager) Get() *Config {
	m.mu.RLock()
	// Return a copy to prevent external modification
	configCopy := *m.config
	m.mu.RUnlock()

	if m.afterSnapshot != nil {
		m.afterSnapshot()
	}
	return &configCopy
}

// Save saves the provided configuration to disk with ordered sections.
//
// When watching, registered callbacks are notified once after a successful save.
func (m *Manager) Save(cfg *Config) error {
	m.mu.Lock()
	return m.finishSaveLocked(m.saveLocked(cfg))
}

// Update applies mutate to a copy of the latest configuration and persists the
// result while holding the manager's write lock. Unlike Get() followed by
// Save(), no concurrent reload or save can be overwritten by a stale snapshot.
//
// mutate runs under the lock: it must not call back into the Manager, and it
// should only replace fields of the config it receives (the copy is shallow,
// so nested maps and slices must be replaced rather than modified in place).
func (m *Manager) Update(mutate func(*Config)) error {
	if mutate == nil {
		return fmt.Errorf("config mutation is nil")
	}

	m.mu.Lock()

	updated := *m.config
	if m.afterSnapshot != nil {
		m.afterSnapshot()
	}
	mutate(&updated)

	return m.finishSaveLocked(m.saveLocked(&updated))
}

// finishSaveLocked releases m.mu (held for write) and, after a successful
// save while watching, notifies callbacks. The watcher skips the file event
// of our own write by content hash, so this is the single notification.
func (m *Manager) finishSaveLocked(err error) error {
	if err != nil || !m.watching {
		m.mu.Unlock()
		return err
	}
	m.notifyCallbacksLocked()
	return nil
}

// saveLocked validates, writes and publishes cfg. Must be called with m.mu held for write.
func (m *Manager) saveLocked(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}

	// Normalize a copy before writing/publishing so deprecated runtime aliases
	// stay in sync even when the watcher skips reload after Save().
	cfgToSave := *cfg
	normalizeConfig(&cfgToSave)

	// Validate before writing so UI gets immediate errors.
	if err := validateConfig(&cfgToSave); err != nil {
		return fmt.Errorf("configuration validation failed: %w", err)
	}

	// Write config with ordered sections (bypasses Viper's random map ordering)
	configFile := m.viper.ConfigFileUsed()
	if configFile == "" {
		var err error
		configFile, err = GetConfigFile()
		if err != nil {
			return fmt.Errorf("failed to determine config file path: %w", err)
		}
	}

	content, err := writeConfigOrdered(&cfgToSave, configFile)
	if err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}
	m.lastContentHash = sha256.Sum256(content)

	// Update in-memory config immediately; the watcher skips our own write.
	m.config = &cfgToSave

	// Sync viper's internal state with the bytes we just wrote.
	if !m.watching {
		return m.reloadFrom(content)
	}
	if err := m.viper.ReadConfig(bytes.NewReader(content)); err != nil {
		log := logging.NewFromEnv()
		log.Warn().Err(err).Msg("failed to sync viper config after Save")
	}
	return nil
}

// GetConfigFile returns the path to the configuration file being used.
func (m *Manager) GetConfigFile() string {
	return m.viper.ConfigFileUsed()
}

// createDefaultConfig creates a default configuration file with ordered sections.
func (m *Manager) createDefaultConfig() error {
	configFile, err := GetConfigFile()
	if err != nil {
		return err
	}

	// Create config directory if it doesn't exist
	if err := os.MkdirAll(filepath.Dir(configFile), dirPerm); err != nil {
		return err
	}

	// Start with default config
	cfg := DefaultConfig()

	// Detect available fonts and override defaults
	m.detectAndSetFontsOnConfig(cfg)

	// Write config with ordered sections
	if err := WriteConfigOrdered(cfg, configFile); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	fmt.Printf("Created default configuration file: %s (TOML format)\n", configFile)

	return nil
}

// detectAndSetFontsOnConfig detects available system fonts and sets the best available
// fonts from the fallback chains directly on the Config struct.
func (*Manager) detectAndSetFontsOnConfig(cfg *Config) {
	// Create context with logger for debugging first-run font detection.
	logger := logging.NewFromEnv()
	ctx := logging.WithContext(context.Background(), logger)

	detector := fonts.NewDetector()

	if !detector.IsAvailable(ctx) {
		// fc-list not available, keep hardcoded defaults
		return
	}

	cfg.Appearance.SansFont = detector.SelectBestFont(ctx, port.FontCategorySansSerif, fonts.SansSerifFallbackChain())
	cfg.Appearance.SerifFont = detector.SelectBestFont(ctx, port.FontCategorySerif, fonts.SerifFallbackChain())
	cfg.Appearance.MonospaceFont = detector.SelectBestFont(ctx, port.FontCategoryMonospace, fonts.MonospaceFallbackChain())
}

// setDefaults sets default configuration values in Viper.
func (m *Manager) setDefaults() {
	defaults := DefaultConfig()

	// Note: Database.Path is set dynamically in Load(), no defaults needed

	m.setHistoryDefaults(defaults)
	m.setSearchDefaults(defaults)
	m.setDmenuDefaults(defaults)
	m.setLoggingDefaults(defaults)
	m.setDebugDefaults(defaults)
	m.setAppearanceDefaults(defaults)
	m.setEngineDefaults(defaults)
	m.setZoomAndScaleDefaults(defaults)
	m.setWorkspaceDefaults(defaults)
	m.setContentFilteringDefaults(defaults)
	m.setClipboardDefaults(defaults)
	m.setOmniboxDefaults(defaults)
	m.setMediaDefaults(defaults)
	m.setSessionDefaults(defaults)
	m.setTabSleepDefaults(defaults)
	m.setUpdateDefaults(defaults)
	m.setDownloadsDefaults(defaults)
}

func (m *Manager) setHistoryDefaults(defaults *Config) {
	m.viper.SetDefault("history.max_entries", defaults.History.MaxEntries)
	m.viper.SetDefault("history.retention_period_days", defaults.History.RetentionPeriodDays)
	m.viper.SetDefault("history.cleanup_interval_days", defaults.History.CleanupIntervalDays)
}

func (m *Manager) setSearchDefaults(defaults *Config) {
	m.viper.SetDefault("search_shortcuts", defaults.SearchShortcuts)
	m.viper.SetDefault("default_search_engine", defaults.DefaultSearchEngine)
}

func (m *Manager) setDmenuDefaults(defaults *Config) {
	m.viper.SetDefault("dmenu.max_history_days", defaults.Dmenu.MaxHistoryDays)
	m.viper.SetDefault("dmenu.show_visit_count", defaults.Dmenu.ShowVisitCount)
	m.viper.SetDefault("dmenu.show_last_visited", defaults.Dmenu.ShowLastVisited)
	m.viper.SetDefault("dmenu.history_prefix", defaults.Dmenu.HistoryPrefix)
	m.viper.SetDefault("dmenu.shortcut_prefix", defaults.Dmenu.ShortcutPrefix)
	m.viper.SetDefault("dmenu.url_prefix", defaults.Dmenu.URLPrefix)
	m.viper.SetDefault("dmenu.date_format", defaults.Dmenu.DateFormat)
	m.viper.SetDefault("dmenu.sort_by_visit_count", defaults.Dmenu.SortByVisitCount)
}

func (m *Manager) setLoggingDefaults(defaults *Config) {
	m.viper.SetDefault("logging.level", defaults.Logging.Level)
	m.viper.SetDefault("logging.format", defaults.Logging.Format)
	m.viper.SetDefault("logging.max_age", defaults.Logging.MaxAge)
	m.viper.SetDefault("logging.max_files", defaults.Logging.MaxFiles)
	m.viper.SetDefault("logging.log_dir", defaults.Logging.LogDir)
	m.viper.SetDefault("logging.enable_file_log", defaults.Logging.EnableFileLog)
	m.viper.SetDefault("logging.capture_console", defaults.Logging.CaptureConsole)
	m.viper.SetDefault("logging.capture_gtk_logs", defaults.Logging.CaptureGTKLogs)
}

func (m *Manager) setDebugDefaults(defaults *Config) {
	m.viper.SetDefault("debug.enable_devtools", defaults.Debug.EnableDevTools)
}

func (m *Manager) setAppearanceDefaults(defaults *Config) {
	m.viper.SetDefault("appearance.sans_font", defaults.Appearance.SansFont)
	m.viper.SetDefault("appearance.serif_font", defaults.Appearance.SerifFont)
	m.viper.SetDefault("appearance.monospace_font", defaults.Appearance.MonospaceFont)
	m.viper.SetDefault("appearance.gtk_font", defaults.Appearance.GtkFont)
	m.viper.SetDefault("appearance.default_font_size", defaults.Appearance.DefaultFontSize)
	m.viper.SetDefault("appearance.light_palette", defaults.Appearance.LightPalette)
	m.viper.SetDefault("appearance.dark_palette", defaults.Appearance.DarkPalette)
	m.viper.SetDefault("appearance.color_scheme", defaults.Appearance.ColorScheme)
	m.viper.SetDefault("appearance.external_theme.enabled", defaults.Appearance.ExternalTheme.Enabled)
	m.viper.SetDefault("appearance.external_theme.provider", defaults.Appearance.ExternalTheme.Provider)
	m.viper.SetDefault("appearance.external_theme.format", defaults.Appearance.ExternalTheme.Format)
}

func (m *Manager) setZoomAndScaleDefaults(defaults *Config) {
	m.viper.SetDefault("default_webpage_zoom", defaults.DefaultWebpageZoom)
	m.viper.SetDefault("default_ui_scale", defaults.DefaultUIScale)
	m.viper.SetDefault("sidebar_width", defaults.SidebarWidth)
}

func (m *Manager) setKeymapDefaults(defaults *Config) {
	m.viper.SetDefault("workspace.keymap", string(defaults.Workspace.Keymap))
	m.viper.SetDefault("workspace.prefix_mode.activation_shortcut", defaults.Workspace.PrefixMode.ActivationShortcut)
	m.viper.SetDefault("workspace.prefix_mode.timeout_ms", defaults.Workspace.PrefixMode.TimeoutMilliseconds)
	m.viper.SetDefault("workspace.prefix_mode.actions", defaults.Workspace.PrefixMode.Actions)
}

func (m *Manager) setWorkspaceDefaults(defaults *Config) {
	m.viper.SetDefault("workspace.new_pane_url", defaults.Workspace.NewPaneURL)
	m.viper.SetDefault("workspace.startup_url", defaults.Workspace.StartupURL)
	m.setKeymapDefaults(defaults)
	m.viper.SetDefault("workspace.pane_mode.activation_shortcut", defaults.Workspace.PaneMode.ActivationShortcut)
	m.viper.SetDefault("workspace.pane_mode.timeout_ms", defaults.Workspace.PaneMode.TimeoutMilliseconds)
	m.viper.SetDefault("workspace.pane_mode.actions", defaults.Workspace.PaneMode.Actions)
	m.viper.SetDefault("workspace.tab_mode.activation_shortcut", defaults.Workspace.TabMode.ActivationShortcut)
	m.viper.SetDefault("workspace.tab_mode.timeout_ms", defaults.Workspace.TabMode.TimeoutMilliseconds)
	m.viper.SetDefault("workspace.tab_mode.actions", defaults.Workspace.TabMode.Actions)
	m.viper.SetDefault("workspace.vim_mode.activation_shortcut", defaults.Workspace.VimMode.ActivationShortcut)
	m.viper.SetDefault("workspace.vim_mode.timeout_ms", defaults.Workspace.VimMode.TimeoutMilliseconds)
	m.viper.SetDefault("workspace.vim_mode.sequence_timeout_ms", defaults.Workspace.VimMode.SequenceTimeoutMilliseconds)
	m.viper.SetDefault("workspace.vim_mode.preload_accessibility", defaults.Workspace.VimMode.PreloadAccessibility)
	m.viper.SetDefault("workspace.vim_mode.actions", defaults.Workspace.VimMode.Actions)
	m.viper.SetDefault("workspace.resize_mode.activation_shortcut", defaults.Workspace.ResizeMode.ActivationShortcut)
	m.viper.SetDefault("workspace.resize_mode.timeout_ms", defaults.Workspace.ResizeMode.TimeoutMilliseconds)
	m.viper.SetDefault("workspace.resize_mode.step_percent", defaults.Workspace.ResizeMode.StepPercent)
	m.viper.SetDefault("workspace.resize_mode.min_pane_percent", defaults.Workspace.ResizeMode.MinPanePercent)
	m.viper.SetDefault("workspace.resize_mode.actions", defaults.Workspace.ResizeMode.Actions)
	m.viper.SetDefault("workspace.shortcuts.actions", defaults.Workspace.Shortcuts.Actions)
	m.viper.SetDefault("workspace.floating_pane.width_pct", defaults.Workspace.FloatingPane.WidthPct)
	m.viper.SetDefault("workspace.floating_pane.height_pct", defaults.Workspace.FloatingPane.HeightPct)
	m.viper.SetDefault("workspace.floating_pane.profiles", defaults.Workspace.FloatingPane.Profiles)
	m.viper.SetDefault("workspace.external_links.behavior", string(defaults.Workspace.ExternalLinks.Behavior))
	m.viper.SetDefault("workspace.external_links.placement", string(defaults.Workspace.ExternalLinks.Placement))
	m.viper.SetDefault("workspace.tab_bar_position", defaults.Workspace.TabBarPosition)
	m.viper.SetDefault("workspace.hide_tab_bar_when_single_tab", defaults.Workspace.HideTabBarWhenSingleTab)
	m.viper.SetDefault("workspace.switch_to_tab_on_move", defaults.Workspace.SwitchToTabOnMove)
	m.setBrowsingContextDefaults(defaults)
	m.viper.SetDefault("workspace.styling.border_width", defaults.Workspace.Styling.BorderWidth)
	m.viper.SetDefault("workspace.styling.border_color", defaults.Workspace.Styling.BorderColor)
	m.viper.SetDefault("workspace.styling.mode_border_width", defaults.Workspace.Styling.ModeBorderWidth)
	m.viper.SetDefault("workspace.styling.pane_mode_color", defaults.Workspace.Styling.PaneModeColor)
	m.viper.SetDefault("workspace.styling.tab_mode_color", defaults.Workspace.Styling.TabModeColor)
	m.viper.SetDefault("workspace.styling.session_mode_color", defaults.Workspace.Styling.SessionModeColor)
	m.viper.SetDefault("workspace.styling.resize_mode_color", defaults.Workspace.Styling.ResizeModeColor)
	m.viper.SetDefault("workspace.styling.vim_mode_color", defaults.Workspace.Styling.VimModeColor)
	m.viper.SetDefault("workspace.styling.mode_legend_linger", defaults.Workspace.Styling.ModeLegendLinger)
	m.viper.SetDefault("workspace.styling.mode_indicator_toaster_enabled", defaults.Workspace.Styling.ModeIndicatorToasterEnabled)
	m.viper.SetDefault("workspace.styling.mode_legend", defaults.Workspace.Styling.ModeLegend)
	m.viper.SetDefault("workspace.styling.mode_legend_delay_ms", defaults.Workspace.Styling.ModeLegendDelayMs)
	m.viper.SetDefault("workspace.styling.mode_legend_animations", defaults.Workspace.Styling.ModeLegendAnimations)
	m.viper.SetDefault("workspace.styling.mode_legend_collapsed", defaults.Workspace.Styling.ModeLegendCollapsed)
	m.viper.SetDefault("workspace.styling.transition_duration", defaults.Workspace.Styling.TransitionDuration)
}

func (m *Manager) setBrowsingContextDefaults(defaults *Config) {
	m.viper.SetDefault("workspace.browsing_contexts.behavior", string(defaults.Workspace.BrowsingContexts.Behavior))
	m.viper.SetDefault("workspace.browsing_contexts.placement", defaults.Workspace.BrowsingContexts.Placement)
	m.viper.SetDefault("workspace.browsing_contexts.open_in_new_pane", defaults.Workspace.BrowsingContexts.OpenInNewPane)
	m.viper.SetDefault("workspace.browsing_contexts.follow_pane_context", defaults.Workspace.BrowsingContexts.FollowPaneContext)
	m.viper.SetDefault("workspace.browsing_contexts.blank_target_behavior", defaults.Workspace.BrowsingContexts.BlankTargetBehavior)
	m.viper.SetDefault("workspace.browsing_contexts.enable_smart_detection", defaults.Workspace.BrowsingContexts.EnableSmartDetection)
	m.viper.SetDefault("workspace.browsing_contexts.oauth_auto_close", defaults.Workspace.BrowsingContexts.OAuthAutoClose)
	m.viper.SetDefault("workspace.browsing_contexts.min_split_width", defaults.Workspace.BrowsingContexts.MinSplitWidth)
}

func (m *Manager) setContentFilteringDefaults(defaults *Config) {
	m.viper.SetDefault("content_filtering.enabled", defaults.ContentFiltering.Enabled)
	m.viper.SetDefault("content_filtering.auto_update", defaults.ContentFiltering.AutoUpdate)
}

func (m *Manager) setClipboardDefaults(defaults *Config) {
	m.viper.SetDefault("clipboard.auto_copy_on_selection", defaults.Clipboard.AutoCopyOnSelection)
}

func (m *Manager) setOmniboxDefaults(defaults *Config) {
	m.viper.SetDefault("omnibox.style", defaults.Omnibox.Style)
	m.viper.SetDefault("omnibox.initial_behavior", defaults.Omnibox.InitialBehavior)
	m.viper.SetDefault("omnibox.max_history_days", defaults.Omnibox.MaxHistoryDays)
	m.viper.SetDefault("omnibox.auto_open_on_new_pane", defaults.Omnibox.AutoOpenOnNewPane)
}

func (m *Manager) setMediaDefaults(defaults *Config) {
	// GStreamer fields (force_vsync, gl_rendering_mode, gstreamer_debug_level)
	// have moved to [engine.webkit] — only non-migrated media fields remain here.
	m.viper.SetDefault("media.hardware_decoding", string(defaults.Media.HardwareDecodingMode))
	m.viper.SetDefault("media.prefer_av1", defaults.Media.PreferAV1)
	m.viper.SetDefault("media.show_diagnostics", defaults.Media.ShowDiagnosticsOnStartup)
}

// setRuntimeDefaults removed — runtime.prefix moved to [engine.webkit].

func (m *Manager) setSessionDefaults(defaults *Config) {
	m.viper.SetDefault("session.auto_restore", defaults.Session.AutoRestore)
	m.viper.SetDefault("session.snapshot_interval_ms", defaults.Session.SnapshotIntervalMs)
	m.viper.SetDefault("session.max_exited_sessions", defaults.Session.MaxExitedSessions)
	m.viper.SetDefault("session.max_exited_session_age_days", defaults.Session.MaxExitedSessionAgeDays)
	m.viper.SetDefault("session.session_mode.activation_shortcut", defaults.Session.SessionMode.ActivationShortcut)
	m.viper.SetDefault("session.session_mode.timeout_ms", defaults.Session.SessionMode.TimeoutMilliseconds)
	m.viper.SetDefault("session.session_mode.actions", defaults.Session.SessionMode.Actions)
}

func (m *Manager) setTabSleepDefaults(defaults *Config) {
	m.viper.SetDefault("tab_sleep.enabled", defaults.TabSleep.Enabled)
	m.viper.SetDefault("tab_sleep.delay_minutes", defaults.TabSleep.DelayMinutes)
	m.viper.SetDefault("tab_sleep.keep_recent", defaults.TabSleep.KeepRecent)
	m.viper.SetDefault("tab_sleep.never_sleep", defaults.TabSleep.NeverSleep)
}

func (m *Manager) setUpdateDefaults(defaults *Config) {
	m.viper.SetDefault("update.enable_on_startup", defaults.Update.EnableOnStartup)
	m.viper.SetDefault("update.auto_download", defaults.Update.AutoDownload)
	m.viper.SetDefault("update.notify_on_new_settings", defaults.Update.NotifyOnNewSettings)
}

// setPerformanceDefaults removed — all fields moved to [engine]/[engine.webkit].

func (m *Manager) setDownloadsDefaults(defaults *Config) {
	m.viper.SetDefault("downloads.path", defaults.Downloads.Path)
}

func (m *Manager) setEngineDefaults(defaults *Config) {
	e := defaults.Engine
	m.viper.SetDefault("engine.type", e.Type)
	m.viper.SetDefault("engine.profile", string(e.Profile))
	m.viper.SetDefault("engine.pool_prewarm_count", e.PoolPrewarmCount)
	m.viper.SetDefault("engine.zoom_cache_size", e.ZoomCacheSize)
	m.viper.SetDefault("engine.cookie_policy", string(e.CookiePolicy))

	ce := e.CEF
	m.viper.SetDefault("engine.cef.cef_dir", ce.CEFDir)
	m.viper.SetDefault("engine.cef.render_stack", string(ce.CEFRenderStack()))
	m.viper.SetDefault("engine.cef.log_file", ce.LogFile)
	m.viper.SetDefault("engine.cef.log_severity", ce.LogSeverity)
	m.viper.SetDefault("engine.cef.adaptive_windowless_frame_rate", ce.AdaptiveWindowlessFrameRate)
	m.viper.SetDefault("engine.cef.windowless_frame_rate", ce.WindowlessFrameRate)
	m.viper.SetDefault("engine.cef.windowless_frame_rate_max", ce.CEFWindowlessFrameRateMax())
	m.viper.SetDefault("engine.cef.enable_audio_handler", ce.EnableAudioHandler)
	m.viper.SetDefault("engine.cef.trace_handlers", ce.TraceHandlers)
	m.viper.SetDefault("engine.cef.idle_runtime_timeout_ms", ce.IdleRuntimeTimeoutMs)
	m.setCEFInputDefaults(ce.Input)

	wk := e.WebKit
	m.viper.SetDefault("engine.webkit.itp_enabled", wk.ITPEnabled)
	m.viper.SetDefault("engine.webkit.skia_cpu_painting_threads", wk.SkiaCPUPaintingThreads)
	m.viper.SetDefault("engine.webkit.skia_gpu_painting_threads", wk.SkiaGPUPaintingThreads)
	m.viper.SetDefault("engine.webkit.skia_enable_cpu_rendering", wk.SkiaEnableCPURendering)
	m.viper.SetDefault("engine.webkit.disable_dmabuf_renderer", wk.DisableDMABufRenderer)
	m.viper.SetDefault("engine.webkit.force_compositing_mode", wk.ForceCompositingMode)
	m.viper.SetDefault("engine.webkit.disable_compositing_mode", wk.DisableCompositingMode)
	m.viper.SetDefault("engine.webkit.gsk_renderer", string(wk.GSKRenderer))
	m.viper.SetDefault("engine.webkit.disable_mipmaps", wk.DisableMipmaps)
	m.viper.SetDefault("engine.webkit.prefer_gl", wk.PreferGL)
	m.viper.SetDefault("engine.webkit.draw_compositing_indicators", wk.DrawCompositingIndicators)
	m.viper.SetDefault("engine.webkit.show_fps", wk.ShowFPS)
	m.viper.SetDefault("engine.webkit.sample_memory", wk.SampleMemory)
	m.viper.SetDefault("engine.webkit.debug_frames", wk.DebugFrames)
	m.viper.SetDefault("engine.webkit.force_vsync", wk.ForceVSync)
	m.viper.SetDefault("engine.webkit.gl_rendering_mode", string(wk.GLRenderingMode))
	m.viper.SetDefault("engine.webkit.gstreamer_debug_level", wk.GStreamerDebugLevel)
	m.viper.SetDefault("engine.webkit.prefix", wk.Prefix)
	m.viper.SetDefault("engine.webkit.web_process_memory_limit_mb", wk.WebProcessMemoryLimitMB)
	m.viper.SetDefault("engine.webkit.web_process_memory_poll_interval_sec", wk.WebProcessMemoryPollIntervalSec)
	m.viper.SetDefault("engine.webkit.web_process_memory_conservative_threshold", wk.WebProcessMemoryConservativeThreshold)
	m.viper.SetDefault("engine.webkit.web_process_memory_strict_threshold", wk.WebProcessMemoryStrictThreshold)
	m.viper.SetDefault("engine.webkit.network_process_memory_limit_mb", wk.NetworkProcessMemoryLimitMB)
	m.viper.SetDefault("engine.webkit.network_process_memory_poll_interval_sec", wk.NetworkProcessMemoryPollIntervalSec)
	m.viper.SetDefault("engine.webkit.network_process_memory_conservative_threshold", wk.NetworkProcessMemoryConservativeThreshold)
	m.viper.SetDefault("engine.webkit.network_process_memory_strict_threshold", wk.NetworkProcessMemoryStrictThreshold)
}

func (m *Manager) setCEFInputDefaults(input CEFInputConfig) {
	m.viper.SetDefault("engine.cef.input.scroll_wheel_multiplier", input.ScrollWheelMultiplier)
	m.viper.SetDefault("engine.cef.input.scroll_precise_multiplier", input.ScrollPreciseMultiplier)
	m.viper.SetDefault("engine.cef.input.scroll_horizontal_multiplier", input.ScrollHorizontalMultiplier)
	m.viper.SetDefault("engine.cef.input.scroll_vertical_multiplier", input.ScrollVerticalMultiplier)
	m.viper.SetDefault("engine.cef.input.scroll_max_delta", input.ScrollMaxDelta)
	m.viper.SetDefault("engine.cef.input.scroll_touchpad_inertia", input.ScrollTouchpadInertia)
	m.viper.SetDefault("engine.cef.input.scroll_wheel_smoothing", input.ScrollWheelSmoothing)
	m.viper.SetDefault("engine.cef.input.touchpad_navigation_enabled", input.TouchpadNavigationEnabled)
	m.viper.SetDefault("engine.cef.input.touchpad_navigation_min_delta", input.TouchpadNavigationMinDelta)
	m.viper.SetDefault("engine.cef.input.touchpad_navigation_max_vertical_ratio", input.TouchpadNavigationMaxVerticalRatio)
}

// New returns a new default configuration instance.
// This is a convenience function for getting default config without the full manager.
func New() *Config {
	return DefaultConfig()
}

// Global configuration manager instance
var globalManager *Manager
var globalManagerOnce sync.Once

// Init initializes the global configuration manager.
func Init() error {
	var err error
	globalManagerOnce.Do(func() {
		globalManager, err = NewManager()
		if err != nil {
			return
		}
		err = globalManager.Load()
	})
	return err
}

// Get returns the global configuration.
func Get() *Config {
	if globalManager == nil {
		// Return defaults if not initialized
		return DefaultConfig()
	}
	return globalManager.Get()
}

// GetManager returns the global configuration manager.
// This is useful for accessing watcher functionality.
func GetManager() *Manager {
	return globalManager
}
