package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	port "bnema.dev/dumber/internal/application/port"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrator_NewMigrator(t *testing.T) {
	m := NewMigrator()
	require.NotNil(t, m)
	require.NotNil(t, m.defaultViper)
	require.NotNil(t, m.defaultConfig)
}

func TestMigrator_GetAllDefaultKeys(t *testing.T) {
	m := NewMigrator()
	keys := m.getAllDefaultKeys()

	// Should have many default keys
	assert.Greater(t, len(keys), 50, "should have many default keys")

	// Should not include database.path (it's dynamically set)
	for _, key := range keys {
		assert.NotEqual(t, "database.path", key, "should not include database.path")
	}

	// Should include some known keys
	keySet := make(map[string]bool)
	for _, k := range keys {
		keySet[k] = true
	}

	assert.True(t, keySet["history.max_entries"], "should include history.max_entries")
	assert.True(t, keySet["logging.level"], "should include logging.level")
	assert.True(t, keySet["appearance.sans_font"], "should include appearance.sans_font")
	assert.True(t, keySet["omnibox.style"], "should include omnibox.style for config migrate")
}

func TestMigrator_GetUserConfigKeys(t *testing.T) {
	m := NewMigrator()

	// Create a temp config file
	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.toml")

	content := `
[history]
max_entries = 5000
retention_period_days = 180

[logging]
level = "debug"

[appearance]
sans_font = "Arial"
`
	err := os.WriteFile(configFile, []byte(content), 0o644)
	require.NoError(t, err)

	keys, err := m.getUserConfigKeys(configFile)
	require.NoError(t, err)

	// Should have the keys we defined
	assert.True(t, keys["history.max_entries"])
	assert.True(t, keys["history.retention_period_days"])
	assert.True(t, keys["logging.level"])
	assert.True(t, keys["appearance.sans_font"])

	// Should not have keys we didn't define
	assert.False(t, keys["history.cleanup_interval_days"])
	assert.False(t, keys["logging.format"])
}

func TestMigrator_FlattenMap(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name     string
		input    map[string]any
		prefix   string
		expected []string
	}{
		{
			name: "simple flat map",
			input: map[string]any{
				"key1": "value1",
				"key2": 123,
			},
			prefix:   "",
			expected: []string{"key1", "key2"},
		},
		{
			name: "nested map",
			input: map[string]any{
				"parent": map[string]any{
					"child1": "value1",
					"child2": "value2",
				},
			},
			prefix:   "",
			expected: []string{"parent.child1", "parent.child2"},
		},
		{
			name: "with prefix",
			input: map[string]any{
				"key": "value",
			},
			prefix:   "section",
			expected: []string{"section.key"},
		},
		{
			name: "search_shortcuts treated as single key",
			input: map[string]any{
				"search_shortcuts": map[string]any{
					"g":   "https://google.com/?q=%s",
					"ddg": "https://duckduckgo.com/?q=%s",
				},
			},
			prefix:   "",
			expected: []string{"search_shortcuts"}, // Should be treated as user data
		},
		{
			name: "actions map treated as single key",
			input: map[string]any{
				"pane_mode": map[string]any{
					"actions": map[string]any{
						"split-right": []string{"r"},
					},
				},
			},
			prefix:   "",
			expected: []string{"pane_mode.actions"}, // Actions treated as user data
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := make(map[string]bool)
			m.flattenMap(tt.input, tt.prefix, keys)

			for _, expectedKey := range tt.expected {
				assert.True(t, keys[expectedKey], "should contain key: %s", expectedKey)
			}
		})
	}
}

func TestMigrator_IsUserDataSection(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name     string
		keyPath  string
		expected bool
	}{
		{
			name:     "search_shortcuts is user data",
			keyPath:  "search_shortcuts",
			expected: true,
		},
		{
			name:     "pane_mode.actions is user data",
			keyPath:  "pane_mode.actions",
			expected: true,
		},
		{
			name:     "tab_mode.actions is user data",
			keyPath:  "tab_mode.actions",
			expected: true,
		},
		{
			name:     "history is not user data",
			keyPath:  "history",
			expected: false,
		},
		{
			name:     "history.max_entries is not user data",
			keyPath:  "history.max_entries",
			expected: false,
		},
		{
			name:     "appearance.sans_font is not user data",
			keyPath:  "appearance.sans_font",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.isUserDataSection(tt.keyPath)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestMigrator_FindMissingKeys(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name        string
		defaultKeys []string
		userKeys    map[string]bool
		expected    []string
	}{
		{
			name:        "all keys present",
			defaultKeys: []string{"key1", "key2"},
			userKeys:    map[string]bool{"key1": true, "key2": true},
			expected:    []string{},
		},
		{
			name:        "some keys missing",
			defaultKeys: []string{"key1", "key2", "key3"},
			userKeys:    map[string]bool{"key1": true},
			expected:    []string{"key2", "key3"},
		},
		{
			name:        "all keys missing",
			defaultKeys: []string{"key1", "key2"},
			userKeys:    map[string]bool{},
			expected:    []string{"key1", "key2"},
		},
		{
			name:        "parent key covers children",
			defaultKeys: []string{"parent.child1", "parent.child2"},
			userKeys:    map[string]bool{"parent": true},
			expected:    []string{}, // Parent covers children
		},
		{
			name:        "child keys cover parent (struct defaults like palettes)",
			defaultKeys: []string{"appearance.dark_palette"},
			userKeys:    map[string]bool{"appearance.dark_palette.background": true, "appearance.dark_palette.accent": true},
			expected:    []string{}, // Child keys mean parent is defined
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.findMissingKeys(tt.defaultKeys, tt.userKeys)
			assert.ElementsMatch(t, tt.expected, result)
		})
	}
}

func TestMigrator_GetKeyInfo(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name         string
		key          string
		expectedType string
	}{
		{
			name:         "bool key",
			key:          "debug.enable_devtools",
			expectedType: "bool",
		},
		{
			name:         "int key",
			key:          "history.max_entries",
			expectedType: "int",
		},
		{
			name:         "string key",
			key:          "logging.level",
			expectedType: "string",
		},
		{
			name:         "float key",
			key:          "default_webpage_zoom",
			expectedType: "float",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := m.GetKeyInfo(tt.key)
			assert.Equal(t, tt.key, info.Key)
			assert.Equal(t, tt.expectedType, info.Type)
			assert.NotEmpty(t, info.DefaultValue)
		})
	}
}

func TestMigrator_GetTypeName(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name     string
		value    any
		expected string
	}{
		{name: "bool", value: true, expected: "bool"},
		{name: "int", value: 42, expected: "int"},
		{name: "int64", value: int64(42), expected: "int"},
		{name: "float64", value: 3.14, expected: "float"},
		{name: "string", value: "hello", expected: "string"},
		{name: "slice", value: []any{"a", "b"}, expected: "list"},
		{name: "map", value: map[string]any{"a": 1}, expected: "map"},
		{name: "nil", value: nil, expected: "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.getTypeName(tt.value)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestMigrator_FormatValue(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name     string
		value    any
		expected string
	}{
		{name: "true", value: true, expected: "true"},
		{name: "false", value: false, expected: "false"},
		{name: "int", value: 42, expected: "42"},
		{name: "float", value: 3.14, expected: "3.14"},
		{name: "string", value: "hello", expected: `"hello"`},
		{name: "empty string", value: "", expected: `""`},
		{name: "empty slice", value: []any{}, expected: "[]"},
		{name: "slice with items", value: []any{"a", "b", "c"}, expected: "[3 items]"},
		{name: "empty map", value: map[string]any{}, expected: "{}"},
		{name: "map with entries", value: map[string]any{"a": 1, "b": 2}, expected: "{2 entries}"},
		{name: "nil", value: nil, expected: "null"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.formatValue(tt.value)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestKeysAreSimilar(t *testing.T) {
	tests := []struct {
		name     string
		oldKey   string
		newKey   string
		expected bool
	}{
		{
			name:     "identical keys",
			oldKey:   "section.pane_mode_color",
			newKey:   "section.pane_mode_color",
			expected: true,
		},
		{
			name:     "substring match - old contains new",
			oldKey:   "section.pane_mode_border_color",
			newKey:   "section.pane_mode_color",
			expected: true,
		},
		{
			name:     "substring match - new contains old",
			oldKey:   "section.mode_color",
			newKey:   "section.pane_mode_color",
			expected: true,
		},
		{
			name:     "token matching - border removed",
			oldKey:   "section.tab_mode_border_color",
			newKey:   "section.tab_mode_color",
			expected: true,
		},
		{
			name:     "different parent paths",
			oldKey:   "section_a.pane_mode_color",
			newKey:   "section_b.pane_mode_color",
			expected: false,
		},
		{
			name:     "different depth",
			oldKey:   "pane_mode_color",
			newKey:   "section.pane_mode_color",
			expected: false,
		},
		{
			name:     "completely different keys",
			oldKey:   "section.foo_bar",
			newKey:   "section.baz_qux",
			expected: false,
		},
		{
			name:     "top level keys rejected",
			oldKey:   "foo",
			newKey:   "bar",
			expected: false,
		},
		{
			name:     "no common tokens",
			oldKey:   "section.aaa_bbb",
			newKey:   "section.ccc_ddd",
			expected: false,
		},
		{
			name:     "single token difference allowed",
			oldKey:   "section.pane_mode_border_width",
			newKey:   "section.mode_border_width",
			expected: true,
		},
		{
			name:     "duplicate tokens in old key - no double counting",
			oldKey:   "section.mode_mode_mode",
			newKey:   "section.mode_other_another",
			expected: false, // oldTokens=[mode,mode,mode], newTokens=[mode,other,another], matches=1 (only one mode can match), minTokens=3, needs 1>=2 which is false
		},
		{
			name:     "enough common tokens with duplicates",
			oldKey:   "section.pane_mode_border",
			newKey:   "section.pane_mode_color",
			expected: true, // oldTokens=[pane,mode,border], newTokens=[pane,mode,color], matches=2, minTokens=3, 2>=2 && 2>0 = true
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := keysAreSimilar(tt.oldKey, tt.newKey)
			assert.Equal(t, tt.expected, result, "keysAreSimilar(%q, %q)", tt.oldKey, tt.newKey)
		})
	}
}

func TestMigrator_TypesAreCompatible(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name     string
		oldKey   string
		newKey   string
		expected bool
	}{
		{
			name:     "color to color - compatible (using real key)",
			oldKey:   "workspace.styling.pane_mode_border_color",
			newKey:   "workspace.styling.pane_mode_color",
			expected: true,
		},
		{
			name:     "width to width - compatible (using real key)",
			oldKey:   "workspace.styling.pane_mode_border_width",
			newKey:   "workspace.styling.mode_border_width",
			expected: true,
		},
		{
			name:     "width suffix to color type - incompatible",
			oldKey:   "workspace.styling.some_width",
			newKey:   "workspace.styling.pane_mode_color", // real key with string type
			expected: false,
		},
		{
			name:     "color suffix to int type - incompatible",
			oldKey:   "workspace.styling.some_color",
			newKey:   "workspace.styling.mode_border_width", // real key with int type
			expected: false,
		},
		{
			name:     "generic key to string type - compatible",
			oldKey:   "workspace.styling.some_setting",
			newKey:   "workspace.styling.pane_mode_color", // real key with string type
			expected: true,
		},
		{
			name:     "non-existent new key - incompatible",
			oldKey:   "section.old_key",
			newKey:   "section.nonexistent_key_xyz",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.typesAreCompatible(tt.oldKey, tt.newKey)
			assert.Equal(t, tt.expected, result, "typesAreCompatible(%q, %q)", tt.oldKey, tt.newKey)
		})
	}
}

func TestMigrator_FindDeprecatedKeys(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name        string
		userKeys    map[string]any
		defaultKeys map[string]bool
		expected    []string
	}{
		{
			name: "no deprecated keys",
			userKeys: map[string]any{
				"history.max_entries": 1000,
				"logging.level":       "info",
			},
			defaultKeys: map[string]bool{
				"history.max_entries": true,
				"logging.level":       true,
			},
			expected: []string{},
		},
		{
			name: "one deprecated key",
			userKeys: map[string]any{
				"history.max_entries": 1000,
				"old.deprecated_key":  "value",
			},
			defaultKeys: map[string]bool{
				"history.max_entries": true,
			},
			expected: []string{"old.deprecated_key"},
		},
		{
			name: "multiple deprecated keys",
			userKeys: map[string]any{
				"old.key1": "a",
				"old.key2": "b",
				"old.key3": "c",
			},
			defaultKeys: map[string]bool{
				"new.key1": true,
			},
			expected: []string{"old.key1", "old.key2", "old.key3"},
		},
		{
			name: "parent key exists in defaults",
			userKeys: map[string]any{
				"parent.child": "value",
			},
			defaultKeys: map[string]bool{
				"parent.child":       true,
				"parent.other_child": true,
			},
			expected: []string{},
		},
		{
			name: "database.path ignored as deprecated",
			userKeys: map[string]any{
				"database.path": "",
			},
			defaultKeys: map[string]bool{
				"history.max_entries": true,
			},
			expected: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.findDeprecatedKeys(tt.userKeys, tt.defaultKeys)
			assert.ElementsMatch(t, tt.expected, result)
		})
	}
}

func TestMigrator_MatchRenamedKeys(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name                 string
		deprecated           []string
		missing              []string
		expectedRenames      map[string]string
		expectedUnmatchedOld []string
		expectedUnmatchedNew []string
	}{
		{
			name:                 "no keys to match",
			deprecated:           []string{},
			missing:              []string{},
			expectedRenames:      map[string]string{},
			expectedUnmatchedOld: nil,
			expectedUnmatchedNew: nil,
		},
		{
			name:       "simple rename match (using real keys)",
			deprecated: []string{"workspace.styling.pane_mode_border_color"},
			missing:    []string{"workspace.styling.pane_mode_color"},
			expectedRenames: map[string]string{
				"workspace.styling.pane_mode_border_color": "workspace.styling.pane_mode_color",
			},
			expectedUnmatchedOld: nil,
			expectedUnmatchedNew: nil,
		},
		{
			name:                 "no match possible - different types (width vs color)",
			deprecated:           []string{"workspace.styling.pane_mode_border_width"},
			missing:              []string{"workspace.styling.pane_mode_color"},
			expectedRenames:      map[string]string{},
			expectedUnmatchedOld: []string{"workspace.styling.pane_mode_border_width"},
			expectedUnmatchedNew: []string{"workspace.styling.pane_mode_color"},
		},
		{
			name:                 "no match possible - different parents",
			deprecated:           []string{"old_section.some_key"},
			missing:              []string{"new_section.some_key"},
			expectedRenames:      map[string]string{},
			expectedUnmatchedOld: []string{"old_section.some_key"},
			expectedUnmatchedNew: []string{"new_section.some_key"},
		},
		{
			name:       "multiple renames (using real keys)",
			deprecated: []string{"workspace.styling.pane_mode_border_color", "workspace.styling.tab_mode_border_color"},
			missing:    []string{"workspace.styling.pane_mode_color", "workspace.styling.tab_mode_color"},
			expectedRenames: map[string]string{
				"workspace.styling.pane_mode_border_color": "workspace.styling.pane_mode_color",
				"workspace.styling.tab_mode_border_color":  "workspace.styling.tab_mode_color",
			},
			expectedUnmatchedOld: nil,
			expectedUnmatchedNew: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			renames, unmatchedOld, unmatchedNew := m.matchRenamedKeys(tt.deprecated, tt.missing)
			assert.Equal(t, tt.expectedRenames, renames, "renames mismatch")
			assert.ElementsMatch(t, tt.expectedUnmatchedOld, unmatchedOld, "unmatched old mismatch")
			assert.ElementsMatch(t, tt.expectedUnmatchedNew, unmatchedNew, "unmatched new mismatch")
		})
	}
}

func TestMigrator_CheckMigration_NoConfigFile(t *testing.T) {
	// This test would need to temporarily modify the config path
	// which is difficult without refactoring. Skip for now.
	t.Skip("requires config path mocking")
}

func TestMigrator_Migrate_NoConfigFile(t *testing.T) {
	// This test would need to temporarily modify the config path
	// which is difficult without refactoring. Skip for now.
	t.Skip("requires config path mocking")
}

func TestMigrator_GetConfigType(t *testing.T) {
	m := NewMigrator()

	tests := []struct {
		name       string
		configFile string
		expected   string
	}{
		{
			name:       "toml file",
			configFile: "/path/to/config.toml",
			expected:   "toml",
		},
		{
			name:       "yaml file",
			configFile: "/path/to/config.yaml",
			expected:   "yaml",
		},
		{
			name:       "yml file",
			configFile: "/path/to/config.yml",
			expected:   "yaml",
		},
		{
			name:       "json file",
			configFile: "/path/to/config.json",
			expected:   "json",
		},
		{
			name:       "unknown extension defaults to toml",
			configFile: "/path/to/config.unknown",
			expected:   "toml",
		},
		{
			name:       "no extension defaults to toml",
			configFile: "/path/to/config",
			expected:   "toml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.getConfigType(tt.configFile)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestMigrator_DetectMissingDefaultActions(t *testing.T) {
	m := NewMigrator()

	shortcutActions := make(map[string]any, len(m.defaultConfig.Workspace.Shortcuts.Actions))
	for actionName, value := range m.defaultConfig.Workspace.Shortcuts.Actions {
		shortcutActions[actionName] = value
	}
	delete(shortcutActions, "toggle-floating-pane")

	paneActions := make(map[string]any, len(m.defaultConfig.Workspace.PaneMode.Actions))
	for actionName, value := range m.defaultConfig.Workspace.PaneMode.Actions {
		paneActions[actionName] = value
	}
	delete(paneActions, "eject-pane-to-window")

	missing := m.detectMissingDefaultActions(map[string]any{
		"workspace.shortcuts.actions": shortcutActions,
		"workspace.pane_mode.actions": paneActions,
	})

	assert.Equal(t, []string{
		"workspace.pane_mode.actions.eject-pane-to-window",
		"workspace.shortcuts.actions.toggle-floating-pane",
	}, missing)
}

func TestMigrator_MergeMissingDefaultActions(t *testing.T) {
	m := NewMigrator()

	rawConfig := map[string]any{
		"workspace": map[string]any{
			"shortcuts": map[string]any{
				"actions": map[string]any{
					"close_pane": map[string]any{
						"keys": []string{"ctrl+w", "ctrl+i"},
						"desc": "Custom close pane",
					},
					"next_tab": map[string]any{
						"keys": []string{"ctrl+tab"},
						"desc": "Switch to next tab",
					},
					"previous_tab": map[string]any{
						"keys": []string{"ctrl+shift+tab"},
						"desc": "Switch to previous tab",
					},
					"consume_or_expel_left": map[string]any{
						"keys": []string{"alt+["},
						"desc": "Consume/expel pane left",
					},
					"consume_or_expel_right": map[string]any{
						"keys": []string{"alt+]"},
						"desc": "Consume/expel pane right",
					},
					"consume_or_expel_up": map[string]any{
						"keys": []string{"alt+{"},
						"desc": "Consume/expel pane up",
					},
					"consume_or_expel_down": map[string]any{
						"keys": []string{"alt+}"},
						"desc": "Consume/expel pane down",
					},
				},
			},
		},
	}

	m.mergeMissingDefaultActions(rawConfig)

	actionsAny := m.getNestedValue(rawConfig, "workspace.shortcuts.actions")
	actions, ok := actionsAny.(map[string]any)
	require.True(t, ok)

	toggleAny, hasToggle := actions["toggle-floating-pane"]
	assert.True(t, hasToggle)
	assert.NotNil(t, toggleAny)

	closePaneAny, hasClosePane := actions["close_pane"]
	require.True(t, hasClosePane)
	closePane, ok := closePaneAny.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Custom close pane", closePane["desc"])
	assert.NotContains(t, actions, "close-pane")
	assert.NotContains(t, actions, "next-tab")
	assert.NotContains(t, actions, "previous-tab")
	assert.NotContains(t, actions, "consume-or-expel-left")
	assert.NotContains(t, actions, "consume-or-expel-right")
	assert.NotContains(t, actions, "consume-or-expel-up")
	assert.NotContains(t, actions, "consume-or-expel-down")
}

func TestMigrator_MergeMissingDefaultActions_PaneMode(t *testing.T) {
	m := NewMigrator()

	rawConfig := map[string]any{
		"workspace": map[string]any{
			"pane_mode": map[string]any{
				"actions": map[string]any{
					"stack-pane": map[string]any{
						"keys": []string{"s"},
						"desc": "Stack pane with sibling",
					},
					"move-pane-to-tab": map[string]any{
						"keys": []string{"m"},
						"desc": "Custom move pane",
					},
				},
			},
		},
	}

	m.mergeMissingDefaultActions(rawConfig)

	actionsAny := m.getNestedValue(rawConfig, "workspace.pane_mode.actions")
	actions, ok := actionsAny.(map[string]any)
	require.True(t, ok)

	ejectAny, hasEject := actions["eject-pane-to-window"]
	assert.True(t, hasEject)
	assert.NotNil(t, ejectAny)

	moveAny, hasMove := actions["move-pane-to-tab"]
	require.True(t, hasMove)
	move, ok := moveAny.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Custom move pane", move["desc"])
}

func TestMigrator_MergeMissingDefaultActions_VimMode(t *testing.T) {
	m := NewMigrator()

	rawConfig := map[string]any{
		"workspace": map[string]any{
			"vim_mode": map[string]any{
				"actions": map[string]any{
					"heading-next": map[string]any{
						"keys": []string{"]]"},
						"desc": "Custom next heading",
					},
				},
			},
		},
	}

	m.mergeMissingDefaultActions(rawConfig)

	actionsAny := m.getNestedValue(rawConfig, "workspace.vim_mode.actions")
	actions, ok := actionsAny.(map[string]any)
	require.True(t, ok)

	focusAny, hasFocus := actions["focus-input"]
	require.True(t, hasFocus)
	focus, ok := focusAny.(ActionBinding)
	require.True(t, ok)
	assert.Equal(t, []string{"gi"}, focus.Keys)

	headingAny, hasHeading := actions["heading-next"]
	require.True(t, hasHeading)
	heading, ok := headingAny.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Custom next heading", heading["desc"])
}

func TestMigrator_DefaultValueForKey_WorkspaceShortcutAction(t *testing.T) {
	m := NewMigrator()

	value := m.defaultValueForKey("workspace.shortcuts.actions.toggle-floating-pane")

	action, ok := value.(ActionBinding)
	require.True(t, ok)
	assert.Equal(t, []string{"alt+f"}, action.Keys)
}

func TestMigrator_DefaultValueForKey_PaneModeAction(t *testing.T) {
	m := NewMigrator()

	value := m.defaultValueForKey("workspace.pane_mode.actions.eject-pane-to-window")

	action, ok := value.(ActionBinding)
	require.True(t, ok)
	assert.Equal(t, []string{"w"}, action.Keys)
}

func TestMigrator_DefaultValueForKey_RegularKey(t *testing.T) {
	m := NewMigrator()

	value := m.defaultValueForKey("history.max_entries")
	assert.Equal(t, 10000, value)
}

func TestMigrator_GetNestedValue(t *testing.T) {
	m := NewMigrator()

	config := map[string]any{
		"level1": map[string]any{
			"level2": map[string]any{
				"level3": "deep_value",
			},
			"simple": "simple_value",
		},
		"top": "top_value",
	}

	tests := []struct {
		name     string
		key      string
		expected any
	}{
		{
			name:     "top level key",
			key:      "top",
			expected: "top_value",
		},
		{
			name:     "nested key",
			key:      "level1.simple",
			expected: "simple_value",
		},
		{
			name:     "deeply nested key",
			key:      "level1.level2.level3",
			expected: "deep_value",
		},
		{
			name:     "non-existent key",
			key:      "nonexistent",
			expected: nil,
		},
		{
			name:     "non-existent nested key",
			key:      "level1.nonexistent",
			expected: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.getNestedValue(config, tt.key)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestMigrator_SetNestedValue(t *testing.T) {
	m := NewMigrator()

	t.Run("set top level value", func(t *testing.T) {
		config := make(map[string]any)
		m.setNestedValue(config, "top", "value")
		assert.Equal(t, "value", config["top"])
	})

	t.Run("set nested value with existing parent", func(t *testing.T) {
		config := map[string]any{
			"parent": map[string]any{},
		}
		m.setNestedValue(config, "parent.child", "value")
		parent := config["parent"].(map[string]any)
		assert.Equal(t, "value", parent["child"])
	})

	t.Run("set nested value creates intermediate maps", func(t *testing.T) {
		config := make(map[string]any)
		m.setNestedValue(config, "a.b.c", "deep_value")

		a := config["a"].(map[string]any)
		b := a["b"].(map[string]any)
		assert.Equal(t, "deep_value", b["c"])
	})
}

func TestMigrator_DeleteNestedKey(t *testing.T) {
	m := NewMigrator()

	t.Run("delete top level key", func(t *testing.T) {
		config := map[string]any{
			"keep":   "value",
			"delete": "value",
		}
		m.deleteNestedKey(config, "delete")
		assert.Contains(t, config, "keep")
		assert.NotContains(t, config, "delete")
	})

	t.Run("delete nested key", func(t *testing.T) {
		config := map[string]any{
			"parent": map[string]any{
				"keep":   "value",
				"delete": "value",
			},
		}
		m.deleteNestedKey(config, "parent.delete")
		parent := config["parent"].(map[string]any)
		assert.Contains(t, parent, "keep")
		assert.NotContains(t, parent, "delete")
	})

	t.Run("delete nested key cleans up empty parents", func(t *testing.T) {
		config := map[string]any{
			"keep": "value",
			"parent": map[string]any{
				"child": map[string]any{
					"leaf": "value",
				},
			},
		}
		m.deleteNestedKey(config, "parent.child.leaf")
		// Both parent and child should be removed since they're empty
		assert.NotContains(t, config, "parent")
		assert.Contains(t, config, "keep")
	})

	t.Run("delete non-existent key is no-op", func(t *testing.T) {
		config := map[string]any{
			"keep": "value",
		}
		m.deleteNestedKey(config, "nonexistent")
		assert.Contains(t, config, "keep")
	})
}

func TestMigrator_Migrate_IsIdempotentForExternalThemePathAndEmptyProfiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))

	content, err := encodeConfigToTOML(DefaultConfig())
	require.NoError(t, err)
	require.Contains(t, content, "path = '")
	require.Contains(t, content, "[workspace.floating_pane.profiles]")
	content = strings.Replace(content, "\n    [workspace.floating_pane.profiles]\n", "", 1)
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o644))

	m := NewMigrator()
	firstChanges, err := m.DetectChanges()
	require.NoError(t, err)
	assertContainsChange(t, firstChanges, port.KeyChangeAdded, "", "workspace.floating_pane.profiles")

	appliedKeys, err := m.Migrate()
	require.NoError(t, err)
	require.NotEmpty(t, appliedKeys, "first migration should apply the missing profiles default")

	secondChanges, err := m.DetectChanges()
	require.NoError(t, err)
	assert.Empty(t, secondChanges, "second migration detection should report no changes after a successful migration")

	secondAppliedKeys, err := m.Migrate()
	require.NoError(t, err)
	assert.Empty(t, secondAppliedKeys, "second migration should be a no-op")
}

func assertContainsChange(t *testing.T, changes []port.KeyChange, changeType port.KeyChangeType, oldKey, newKey string) {
	t.Helper()

	for _, change := range changes {
		if change.Type == changeType && change.OldKey == oldKey && change.NewKey == newKey {
			return
		}
	}
	assert.Failf(t, "missing expected change", "type=%v old=%q new=%q changes=%v", changeType, oldKey, newKey, changes)
}

// --- Migrate-path popup → browsing_contexts transform tests ---

func TestMigrator_GetUserConfigKeysWithValues_TransformsLegacyPopups(t *testing.T) {
	m := NewMigrator()

	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.toml")

	content := `
[workspace]
new_pane_url = "about:blank"

[workspace.popups]
behavior = "tabbed"
placement = "left"
oauth_auto_close = false
`
	err := os.WriteFile(configFile, []byte(content), 0o644)
	require.NoError(t, err)

	keysWithValues, err := m.getUserConfigKeysWithValues(configFile)
	require.NoError(t, err)

	// Legacy popups keys should NOT appear after transform.
	_, hasPopupsBehavior := keysWithValues["workspace.popups.behavior"]
	assert.False(t, hasPopupsBehavior, "workspace.popups.behavior should not exist after transform")

	// Browsing_contexts flattened keys should carry the legacy values.
	assert.Equal(t, "tabbed", keysWithValues["workspace.browsing_contexts.behavior"])
	assert.Equal(t, "left", keysWithValues["workspace.browsing_contexts.placement"])
	assert.Equal(t, false, keysWithValues["workspace.browsing_contexts.oauth_auto_close"])
}

func TestMigrator_GetUserConfigKeysWithValues_BrowsingContextsAlreadyPresent(t *testing.T) {
	m := NewMigrator()

	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.toml")

	// Both popups and browsing_contexts present — transform should be a no-op for popups.
	content := `
[workspace]
new_pane_url = "about:blank"

[workspace.popups]
behavior = "tabbed"

[workspace.browsing_contexts]
behavior = "split"
placement = "right"
`
	err := os.WriteFile(configFile, []byte(content), 0o644)
	require.NoError(t, err)

	keysWithValues, err := m.getUserConfigKeysWithValues(configFile)
	require.NoError(t, err)

	// Browsing_contexts flattened keys should retain their original values.
	assert.Equal(t, "split", keysWithValues["workspace.browsing_contexts.behavior"])
	assert.Equal(t, "right", keysWithValues["workspace.browsing_contexts.placement"])

	// Popups should still exist (transform skipped when browsing_contexts already present).
	_, hasPopups := keysWithValues["workspace.popups.behavior"]
	assert.True(t, hasPopups, "popups should still exist when browsing_contexts already present")
}

func TestMigrator_GetUserConfigKeysWithValues_NoPopupsKey(t *testing.T) {
	m := NewMigrator()

	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.toml")

	content := `
[workspace]
new_pane_url = "about:blank"

[workspace.browsing_contexts]
behavior = "stacked"
`
	err := os.WriteFile(configFile, []byte(content), 0o644)
	require.NoError(t, err)

	keysWithValues, err := m.getUserConfigKeysWithValues(configFile)
	require.NoError(t, err)

	// Should only have browsing_contexts, no popups.
	assert.Equal(t, "stacked", keysWithValues["workspace.browsing_contexts.behavior"])

	_, hasPopups := keysWithValues["workspace.popups.behavior"]
	assert.False(t, hasPopups, "popups should not exist when absent from config")
}

func TestMigrator_DetectChanges_ReportsLegacyBrowsingContextsRename(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))

	content, err := encodeConfigToTOML(DefaultConfig())
	require.NoError(t, err)
	content = strings.Replace(content, "[workspace.browsing_contexts]", "[workspace.popups]", 1)
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o644))

	m := NewMigrator()
	changes, err := m.DetectChanges()
	require.NoError(t, err)

	found := false
	for _, change := range changes {
		if change.Type == port.KeyChangeRenamed &&
			change.OldKey == "workspace.popups.behavior" &&
			change.NewKey == "workspace.browsing_contexts.behavior" {
			found = true
			break
		}
	}
	assert.True(t, found, "expected legacy workspace.popups.behavior rename to be reported")
}

func TestMigrator_Migrate_AppliesLegacyBrowsingContextsRename(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))

	content, err := encodeConfigToTOML(DefaultConfig())
	require.NoError(t, err)
	content = strings.Replace(content, "[workspace.browsing_contexts]", "[workspace.popups]", 1)
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o644))

	m := NewMigrator()
	appliedKeys, err := m.Migrate()
	require.NoError(t, err)
	assert.Contains(t, appliedKeys, "workspace.popups.behavior -> workspace.browsing_contexts.behavior")

	migrated, err := os.ReadFile(configFile)
	require.NoError(t, err)
	assert.Contains(t, string(migrated), "[workspace.browsing_contexts]")
	assert.NotContains(t, string(migrated), "[workspace.popups]")
}

func TestMigrator_Migrate_RenamesLegacyPageModeToVimMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.page_mode]
activation_shortcut = "ctrl+alt+y"
timeout_ms = 250

[workspace.page_mode.actions.page-scroll-down]
keys = ["n"]
desc = "Scroll down"

[workspace.page_mode.actions.page_scroll_up]
keys = ["u"]
desc = "Scroll up"

[workspace.page_mode.actions.page_scroll_down_fast]
keys = ["d"]
desc = "Scroll down fast"
`), 0o644))

	migrator := NewMigrator()
	applied, err := migrator.Migrate()
	require.NoError(t, err)
	assert.Contains(t, applied, "workspace.page_mode.activation_shortcut -> workspace.vim_mode.activation_shortcut")
	assert.Contains(t, applied, "workspace.page_mode.timeout_ms -> workspace.vim_mode.timeout_ms")
	assert.Contains(t, applied, "workspace.page_mode.actions -> workspace.vim_mode.actions")

	migrated, err := os.ReadFile(configFile)
	require.NoError(t, err)
	assert.Contains(t, string(migrated), "[workspace.vim_mode]")
	assert.Contains(t, string(migrated), "activation_shortcut = 'ctrl+alt+y'")
	assert.Contains(t, string(migrated), "[workspace.vim_mode.actions.vim-scroll-down]")
	assert.Contains(t, string(migrated), "[workspace.vim_mode.actions.vim-scroll-up]")
	assert.Contains(t, string(migrated), "[workspace.vim_mode.actions.vim-scroll-down-fast]")
	assert.Contains(t, string(migrated), "keys = ['u']")
	assert.NotContains(t, string(migrated), "page_mode")
	assert.NotContains(t, string(migrated), "page-scroll-down")
}

func TestMigrator_DetectChanges_CanonicalizesLegacyVimActionNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.page_mode.actions.page_scroll_down_fast]
keys = ["d"]
desc = "Scroll down fast"
`), 0o644))

	changes, err := NewMigrator().DetectChanges()
	require.NoError(t, err)

	foundRename := false
	for _, change := range changes {
		if change.Type == port.KeyChangeRenamed &&
			change.OldKey == "workspace.page_mode.actions" &&
			change.NewKey == "workspace.vim_mode.actions" {
			foundRename = true
		}
	}
	assert.True(t, foundRename, "DetectChanges must report the canonical Vim Mode actions key")
	assert.Equal(t, "vim-scroll-down-fast", legacyVimActionName("page_scroll_down_fast"))
}

func TestMigrator_Migrate_MergesLegacyPageModeActionsIntoExistingVimMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.page_mode.actions.page-scroll-down]
keys = ["n"]

[workspace.page_mode.actions.page-scroll-up]
keys = ["u"]

[workspace.vim_mode.actions.vim-scroll-down]
keys = ["j"]
`), 0o644))

	_, err = NewMigrator().Migrate()
	require.NoError(t, err)

	migrated, err := os.ReadFile(configFile)
	require.NoError(t, err)
	assert.Contains(t, string(migrated), "[workspace.vim_mode.actions.vim-scroll-down]\n        keys = ['j']")
	assert.Contains(t, string(migrated), "[workspace.vim_mode.actions.vim-scroll-up]\n        keys = ['u']")
	assert.NotContains(t, string(migrated), "page_mode")
}

func TestMigrator_DetectChanges_MixedBrowsingContextsDoesNotDoubleReportLegacyRename(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.popups]
placement = "left"

[workspace.browsing_contexts]
behavior = "tabbed"
`), 0o644))

	m := NewMigrator()
	changes, err := m.DetectChanges()
	require.NoError(t, err)

	renameCount := 0
	for _, change := range changes {
		if change.Type == port.KeyChangeRenamed &&
			change.OldKey == "workspace.popups.placement" &&
			change.NewKey == "workspace.browsing_contexts.placement" {
			renameCount++
		}
		assert.False(t,
			change.Type == port.KeyChangeRemoved && change.OldKey == "workspace.popups.placement",
			"legacy popup placement should be reported as a rename, not also a removal",
		)
		assert.False(t,
			change.Type == port.KeyChangeAdded && change.NewKey == "workspace.browsing_contexts.placement",
			"canonical browsing_contexts placement should be reported as a rename, not also an addition",
		)
	}
	assert.Equal(t, 1, renameCount)
}

func TestMigrator_ReadRawConfig(t *testing.T) {
	m := NewMigrator()

	t.Run("read TOML config", func(t *testing.T) {
		tmpDir := t.TempDir()
		configFile := filepath.Join(tmpDir, "config.toml")

		content := `
[section]
key = "value"
number = 42
`
		err := os.WriteFile(configFile, []byte(content), 0o644)
		require.NoError(t, err)

		config, err := m.readRawConfig(configFile)
		require.NoError(t, err)

		section := config["section"].(map[string]any)
		assert.Equal(t, "value", section["key"])
		assert.Equal(t, int64(42), section["number"])
	})

	t.Run("read YAML config", func(t *testing.T) {
		tmpDir := t.TempDir()
		configFile := filepath.Join(tmpDir, "config.yaml")

		content := `
section:
  key: value
  number: 42
`
		err := os.WriteFile(configFile, []byte(content), 0o644)
		require.NoError(t, err)

		config, err := m.readRawConfig(configFile)
		require.NoError(t, err)

		section := config["section"].(map[string]any)
		assert.Equal(t, "value", section["key"])
		assert.Equal(t, 42, section["number"])
	})

	t.Run("read JSON config", func(t *testing.T) {
		tmpDir := t.TempDir()
		configFile := filepath.Join(tmpDir, "config.json")

		content := `{
  "section": {
    "key": "value",
    "number": 42
  }
}`
		err := os.WriteFile(configFile, []byte(content), 0o644)
		require.NoError(t, err)

		config, err := m.readRawConfig(configFile)
		require.NoError(t, err)

		section := config["section"].(map[string]any)
		assert.Equal(t, "value", section["key"])
		// JSON numbers are float64
		assert.InDelta(t, 42.0, section["number"].(float64), 0.001)
	})
}

func TestMigrator_Migrate_RenamesCustomFavoritesSidebarShortcut(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.shortcuts.actions.toggle-favorites-systemview]
keys = []
desc = "Custom favorites shortcut"
`), 0o644))

	migrator := NewMigrator()
	result, err := migrator.CheckMigration()
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.MissingKeys, "workspace.shortcuts.actions.toggle-favorites-sidebar")

	changes, err := migrator.DetectChanges()
	require.NoError(t, err)
	assertContainsChange(t, changes, port.KeyChangeRenamed,
		"workspace.shortcuts.actions.toggle-favorites-systemview",
		"workspace.shortcuts.actions.toggle-favorites-sidebar")

	applied, err := migrator.Migrate()
	require.NoError(t, err)
	assert.Contains(t, applied, "workspace.shortcuts.actions.toggle-favorites-systemview -> workspace.shortcuts.actions.toggle-favorites-sidebar")

	mgr, err := NewManager()
	require.NoError(t, err)
	require.NoError(t, mgr.Load())
	_, ok := mgr.Get().Workspace.Shortcuts.Actions["toggle-favorites-systemview"]
	assert.False(t, ok)
	favorites := mgr.Get().Workspace.Shortcuts.Actions["toggle-favorites-sidebar"]
	assert.Empty(t, favorites.Keys)
	assert.Equal(t, "Custom favorites shortcut", favorites.Desc)
}

func TestMigrator_Migrate_UpgradesLegacyFavoritesSidebarDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.shortcuts.actions.toggle-favorites-systemview]
keys = []
desc = "Toggle Favorites in right split"
`), 0o644))

	migrator := NewMigrator()
	result, err := migrator.CheckMigration()
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.MissingKeys, "workspace.shortcuts.actions.toggle-favorites-sidebar")
	assert.Contains(t, result.MissingKeys, "workspace.shortcuts.actions.toggle-current-page-favorite")

	changes, err := migrator.DetectChanges()
	require.NoError(t, err)
	assertContainsChange(t, changes, port.KeyChangeRenamed,
		"workspace.shortcuts.actions.toggle-favorites-systemview",
		"workspace.shortcuts.actions.toggle-favorites-sidebar")
	assertContainsChange(t, changes, port.KeyChangeAdded, "", "workspace.shortcuts.actions.toggle-current-page-favorite")

	applied, err := migrator.Migrate()
	require.NoError(t, err)
	assert.Contains(t, applied, "workspace.shortcuts.actions.toggle-favorites-systemview -> workspace.shortcuts.actions.toggle-favorites-sidebar")
	assert.Contains(t, applied, "workspace.shortcuts.actions.toggle-current-page-favorite")

	raw, err := migrator.readRawConfig(configFile)
	require.NoError(t, err)
	workspace, ok := raw["workspace"].(map[string]any)
	require.True(t, ok)
	shortcuts, ok := workspace["shortcuts"].(map[string]any)
	require.True(t, ok)
	actions, ok := shortcuts["actions"].(map[string]any)
	require.True(t, ok)

	expectedActions := DefaultConfig().Workspace.Shortcuts.Actions
	_, ok = actions["toggle-favorites-systemview"]
	assert.False(t, ok)
	favorites, ok := actions["toggle-favorites-sidebar"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"ctrl+b"}, favorites["keys"])
	assert.Equal(t, expectedActions["toggle-favorites-sidebar"].Desc, favorites["desc"])
	currentPage, ok := actions["toggle-current-page-favorite"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"ctrl+d"}, currentPage["keys"])
	assert.Equal(t, expectedActions["toggle-current-page-favorite"].Desc, currentPage["desc"])

	mgr, err := NewManager()
	require.NoError(t, err)
	require.NoError(t, mgr.Load())
	cfg := mgr.Get()
	require.NotNil(t, cfg)
	_, ok = cfg.Workspace.Shortcuts.Actions["toggle-favorites-systemview"]
	assert.False(t, ok)
	assert.Equal(t, []string{"ctrl+b"}, cfg.Workspace.Shortcuts.Actions["toggle-favorites-sidebar"].Keys)
	assert.Equal(t, []string{"ctrl+d"}, cfg.Workspace.Shortcuts.Actions["toggle-current-page-favorite"].Keys)
}

func writeMigratorUserConfig(t *testing.T, content string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o644))
	return configFile
}

func TestMigrator_DetectChanges_ReportsLegacyOmniboxMaxHistoryDaysRename(t *testing.T) {
	writeMigratorUserConfig(t, "[omnibox]\nmost_visited_days = 0\n")

	changes, err := NewMigrator().DetectChanges()
	require.NoError(t, err)

	found := false
	for _, change := range changes {
		if change.Type == port.KeyChangeRenamed &&
			change.OldKey == "omnibox.most_visited_days" &&
			change.NewKey == "omnibox.max_history_days" {
			found = true
		}
		if change.OldKey == "omnibox.most_visited_days" && change.Type == port.KeyChangeRemoved {
			t.Fatal("legacy key must be reported as a rename, not a removal")
		}
		if change.NewKey == "omnibox.max_history_days" && change.Type == port.KeyChangeAdded {
			t.Fatal("migrated key must be reported as a rename, not an addition")
		}
	}
	assert.True(t, found, "expected legacy omnibox.most_visited_days rename to be reported")
}

func TestMigrator_Migrate_RenamesLegacyOmniboxMaxHistoryDaysPreservingValue(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "zero is preserved", value: "0"},
		{name: "custom value is preserved", value: "7"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configFile := writeMigratorUserConfig(t, "[omnibox]\nmost_visited_days = "+tt.value+"\n")

			applied, err := NewMigrator().Migrate()
			require.NoError(t, err)
			assert.Contains(t, applied, "omnibox.most_visited_days -> omnibox.max_history_days")

			migrated, err := os.ReadFile(configFile)
			require.NoError(t, err)
			assert.Contains(t, string(migrated), "max_history_days = "+tt.value)
			assert.NotContains(t, string(migrated), "most_visited_days")
		})
	}
}

func TestMigrator_Migrate_KeepsNewOmniboxMaxHistoryDaysOverLegacyKey(t *testing.T) {
	configFile := writeMigratorUserConfig(t, "[omnibox]\nmax_history_days = 7\nmost_visited_days = 99\n")

	_, err := NewMigrator().Migrate()
	require.NoError(t, err)

	migrated, err := os.ReadFile(configFile)
	require.NoError(t, err)
	assert.Contains(t, string(migrated), "max_history_days = 7")
	assert.NotContains(t, string(migrated), "most_visited_days")
}

func TestMigrator_Migrate_AddsTabSleepDefaults(t *testing.T) {
	configFile := writeMigratorUserConfig(t, "[omnibox]\nmax_history_days = 7\n")

	m := NewMigrator()
	result, err := m.CheckMigration()
	require.NoError(t, err)
	require.NotNil(t, result)
	for _, key := range []string{
		"tab_sleep.enabled",
		"tab_sleep.delay_minutes",
		"tab_sleep.keep_recent",
		"tab_sleep.never_sleep",
	} {
		assert.Contains(t, result.MissingKeys, key)
	}

	applied, err := m.Migrate()
	require.NoError(t, err)
	assert.Contains(t, applied, "tab_sleep.never_sleep")

	migrated, err := os.ReadFile(configFile)
	require.NoError(t, err)
	assert.Contains(t, string(migrated), "never_sleep = []")

	mgr, err := NewManager()
	require.NoError(t, err)
	require.NoError(t, mgr.Load())
	cfg := mgr.Get()
	assert.False(t, cfg.TabSleep.Enabled)
	assert.Equal(t, 30, cfg.TabSleep.DelayMinutes)
	assert.Equal(t, 3, cfg.TabSleep.KeepRecent)
	assert.Empty(t, cfg.TabSleep.NeverSleep)
	assert.Equal(t, 7, cfg.Omnibox.MaxHistoryDays, "user override kept")

	again, err := m.CheckMigration()
	require.NoError(t, err)
	assert.Nil(t, again, "migration is idempotent, including the empty never_sleep list")
}

func TestMigrator_Migrate_PreservesTabSleepUserValues(t *testing.T) {
	writeMigratorUserConfig(t, `
[tab_sleep]
enabled = true
delay_minutes = 45
keep_recent = 5
never_sleep = ["example.com", "internal.test"]
`)

	m := NewMigrator()
	applied, err := m.Migrate()
	require.NoError(t, err)
	for _, key := range []string{
		"tab_sleep.enabled",
		"tab_sleep.delay_minutes",
		"tab_sleep.keep_recent",
		"tab_sleep.never_sleep",
	} {
		assert.NotContains(t, applied, key)
	}

	mgr, err := NewManager()
	require.NoError(t, err)
	require.NoError(t, mgr.Load())
	cfg := mgr.Get()
	assert.True(t, cfg.TabSleep.Enabled)
	assert.Equal(t, 45, cfg.TabSleep.DelayMinutes)
	assert.Equal(t, 5, cfg.TabSleep.KeepRecent)
	assert.Equal(t, []string{"example.com", "internal.test"}, cfg.TabSleep.NeverSleep)

	again, err := m.CheckMigration()
	require.NoError(t, err)
	assert.Nil(t, again)
}

func TestMigrator_Migrate_AddsKeymapPresetAndBuiltinShortcuts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	configFile, err := GetConfigFile()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(configFile), 0o755))
	// A config written before keymap presets: no keymap, no prefix_mode, and a
	// shortcuts table without the configurable browser actions.
	require.NoError(t, os.WriteFile(configFile, []byte(`
[workspace.shortcuts.actions.quit]
keys = ["ctrl+shift+q"]
desc = "Custom quit"

[workspace.shortcuts.actions.toggle-floating-pane]
keys = ["alt+f"]
desc = "Toggle floating pane"
`), 0o644))

	m := NewMigrator()
	result, err := m.CheckMigration()
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.MissingKeys, "workspace.keymap")
	assert.Contains(t, result.MissingKeys, "workspace.prefix_mode.activation_shortcut")
	assert.Contains(t, result.MissingKeys, "workspace.shortcuts.actions.open-omnibox")

	_, err = m.Migrate()
	require.NoError(t, err)

	mgr, err := NewManager()
	require.NoError(t, err)
	require.NoError(t, mgr.Load())
	cfg := mgr.Get()

	assert.Equal(t, KeymapZellij, cfg.Workspace.Keymap)
	assert.Equal(t, defaultPrefixActivationShortcut, cfg.Workspace.PrefixMode.ActivationShortcut)
	assert.Equal(t, DefaultConfig().Workspace.PrefixMode.Actions, cfg.Workspace.PrefixMode.Actions)
	assert.Equal(t, []string{"ctrl+l"}, cfg.Workspace.Shortcuts.Actions["open-omnibox"].Keys)
	assert.Equal(t, []string{"ctrl+shift+q"}, cfg.Workspace.Shortcuts.Actions["quit"].Keys, "user override kept")

	again, err := m.CheckMigration()
	require.NoError(t, err)
	assert.Nil(t, again, "migration is idempotent")
}
