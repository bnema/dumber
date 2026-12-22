package theme

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGenerateCSS_StackedTitlebarUsesReadableControlText(t *testing.T) {
	tests := []struct {
		name       string
		background string
		text       string
		want       string
	}{
		{"dark background", "#775f79", "#3d303f", "#ffffff"},
		{"light background", "#f0f0f0", "#dddddd", "#000000"},
		{"readable configured text", "#282828", "#eeeeee", "#eeeeee"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			palette := DefaultLightPalette()
			palette.SurfaceVariant = tt.background
			palette.Text = tt.text
			css := GenerateCSS(palette)

			assert.Contains(t, css, "--control-text: "+tt.want+";")
			for _, selector := range []string{
				".stacked-pane-titlebar",
				".stacked-pane-titlebar label",
				".stacked-pane-titlebar image",
			} {
				block := regexp.MustCompile(regexp.QuoteMeta(selector) + `\s*\{[^}]*\}`).FindString(css)
				assert.Contains(t, block, "color: var(--control-text);", selector)
			}

			// Hover and active states must not invalidate the computed contrast.
			stackedCSS := generateStackedPaneCSS(palette)
			assert.NotContains(t, stackedCSS, "shade(var(--surface-variant)")
			hover := regexp.MustCompile(`\.stacked-pane-titlebar\.stacked-pane-title-clickable:hover label\s*\{[^}]*\}`).FindString(css)
			assert.Contains(t, hover, "text-decoration-line: underline;")
			assert.NotContains(t, hover, "color:")
			assert.Contains(t, stackedCSS, "border-left: 0.1875em solid var(--accent);")
		})
	}
}

func TestGenerateCSS_UsesGTKFontForNativeWidgets(t *testing.T) {
	css := GenerateCSSWithScaleAndFonts(DefaultDarkPalette(), 1.0, FontConfig{
		SansFont:      "Fira Sans",
		MonospaceFont: "Fira Code",
		GtkFont:       "Adwaita Sans",
	})

	assert.Contains(t, css, `--font-sans: "Fira Sans", sans-serif;`)
	assert.Contains(t, css, `--font-mono: "Fira Code", monospace;`)
	assert.Contains(t, css, `--font-gtk: "Adwaita Sans", sans-serif;`)
	assert.Contains(t, css, "window, tooltip, popover {\n\tfont-family: var(--font-gtk);\n}")
	assert.NotContains(t, css, "window, tooltip, popover {\n\tfont-family: var(--font-sans);\n}")
}

func TestGenerateCSS_StandaloneOmniboxWindowUsesTransparentBackground(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	if !strings.Contains(css, "window.standalone-omnibox-window") {
		t.Fatalf("expected standalone omnibox window selector in CSS, got %q", css)
	}
	re := regexp.MustCompile(`window\.standalone-omnibox-window\s*\{\s*background-color:\s*transparent\s*;?\s*\}`)
	if !re.MatchString(css) {
		t.Fatalf("expected standalone omnibox window background to be transparent")
	}
}

func TestGenerateCSSFullWithTiming_VimModePulseUsesConfiguredTransitionDuration(t *testing.T) {
	// Vim Mode overlay pulse timings scale from the base transition duration:
	// normal pulse = 3× (150ms -> 450ms), fast pulse = 6× (150ms -> 900ms).
	css := GenerateCSSFullWithTiming(DefaultDarkPalette(), 1.0, DefaultFontConfig(), DefaultModeColors(), 150)

	assert.Contains(t, css, "animation: vim-mode-overlay-pulse-anim-a 450ms ease-in-out;")
	assert.Contains(t, css, "animation: vim-mode-overlay-pulse-fast-anim-a 900ms ease-in-out;")
	assert.NotContains(t, css, "vim-mode-indicator")
}

func TestGenerateCSS_OmniboxHeaderIsOpaque(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	if !strings.Contains(css, ".omnibox-header {") {
		t.Fatalf("expected omnibox header selector in CSS")
	}
	if !strings.Contains(css, "background-color: var(--surface);") {
		t.Fatalf("expected omnibox header to use an opaque surface background")
	}
	if !strings.Contains(css, "background-image: none;") {
		t.Fatalf("expected omnibox header gradient to be disabled")
	}
}

func TestGenerateCSS_OmniboxHeaderBadgeSelectorsExist(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	if !strings.Contains(css, ".omnibox-header-badge {") {
		t.Fatalf("expected omnibox header badge selector in CSS")
	}
}

func TestGenerateCSS_OmniboxHeaderBadgeUsesPassiveNeutralChipStyling(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	badgeRe := regexp.MustCompile(`(?s)\.omnibox-header-badge\s*\{[^}]*background-color:\s*alpha\(var\(--surface-variant\),\s*0\.65\);[^}]*color:\s*var\(--muted\);[^}]*border:\s*0\.0625em solid alpha\(var\(--border\),\s*0\.85\);[^}]*border-radius:\s*0\.1875em;[^}]*padding:\s*0\.0625em 0\.375em;[^}]*font-size:\s*0\.6875em;`)
	if !badgeRe.MatchString(css) {
		t.Fatalf("expected omnibox header badge to use passive neutral chip styling")
	}

	badgeBlock := regexp.MustCompile(`(?s)\.omnibox-header-badge\s*\{[^}]*\}`).FindString(css)
	if strings.Contains(badgeBlock, "background-color: alpha(var(--accent)") {
		t.Fatalf("expected omnibox header badge resting state to avoid accent-based styling")
	}
	if strings.Contains(badgeBlock, "color: var(--accent)") {
		t.Fatalf("expected omnibox header badge resting text to avoid accent color")
	}
}

func TestGenerateCSS_FavoriteRowsOnlyTintTrailingAffordance(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	if !strings.Contains(css, ".omnibox-row.omnibox-row-favorite {") {
		t.Fatalf("expected favorite row selector in CSS")
	}
	if !strings.Contains(css, "border-left: 0.1875em solid var(--warning);") {
		t.Fatalf("expected favorite rows to mark the left edge with the warning color")
	}
	if strings.Contains(css, "border-right: 0.125em solid alpha(var(--warning), 0.55);") {
		t.Fatalf("expected favorite indicator to move off the right edge")
	}
	favoriteMarker := cssRuleBlock(t, css, ".omnibox-row .omnibox-favorite-star")
	if !strings.Contains(favoriteMarker, "color: mix(var(--warning), var(--muted), 0.45);") {
		t.Fatalf("expected favorite marker color to be softened")
	}
	if strings.Contains(css, ".omnibox-row.omnibox-row-favorite .omnibox-favorite-star-slot") {
		t.Fatalf("expected favorite highlight to move off the star slot")
	}
}

func TestGenerateCSS_OmniboxSearchEntryUsesControlSurface(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	containerRe := regexp.MustCompile(`(?s)\.omnibox-container\s*\{[^}]*background-color:\s*var\(--surface\);`)
	if !containerRe.MatchString(css) {
		t.Fatalf("expected omnibox container to use the header surface color")
	}
	entryRe := regexp.MustCompile(`(?s)entry\.omnibox-entry\s*,\s*entry\.omnibox-entry\s*>\s*text\s*\{[^}]*background-color:\s*var\(--surface-variant\);[^}]*background-image:\s*none;[^}]*color:\s*var\(--control-text\);`)
	if !entryRe.MatchString(css) {
		t.Fatalf("expected omnibox entry and its text node to use the control surface fill and readable text")
	}
	ghostBlock := cssRuleBlock(t, css, ".omnibox-ghost")
	assert.Contains(t, ghostBlock, "color: var(--control-text);")
	assert.NotContains(t, ghostBlock, "alpha(var(--control-text)")
	focusedEntryRe := regexp.MustCompile(`(?s)entry\.omnibox-entry:focus[^\{]*,\s*entry\.omnibox-entry:focus-within[^\{]*,\s*entry\.omnibox-entry:focus-visible[^\{]*,\s*entry\.omnibox-entry:focus\s*>\s*text[^\{]*,\s*entry\.omnibox-entry:focus-within\s*>\s*text[^\{]*,\s*entry\.omnibox-entry:focus-visible\s*>\s*text\s*\{[^}]*background-color:\s*shade\(var\(--surface-variant\),\s*1\.08\);`)
	if !focusedEntryRe.MatchString(css) {
		t.Fatalf("expected focused omnibox entry text node to keep a distinct control-surface fill")
	}
	bangActiveRe := regexp.MustCompile(`(?s)entry\.omnibox-entry\.omnibox-entry-bang-active[^\{]*\{[^}]*background-color:\s*shade\(var\(--surface-variant\),\s*1\.08\);`)
	if !bangActiveRe.MatchString(css) {
		t.Fatalf("expected bang-active omnibox entry to keep a distinct control-surface fill")
	}
	if strings.Contains(css, "background-color: alpha(var(--bg), 0.88);") || strings.Contains(css, "background-color: shade(var(--bg), 1.05);") {
		t.Fatalf("expected omnibox entry fills not to derive from the page background")
	}
	scrolledRe := regexp.MustCompile(`(?s)\.omnibox-scrolled\s*\{[^}]*background-color:\s*var\(--surface\);`)
	if !scrolledRe.MatchString(css) {
		t.Fatalf("expected omnibox results area to use the header surface color")
	}
}

func TestGenerateCSS_ContextMenuUsesCompactSingleFrameStyling(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	assert.Contains(t, css, "popover.context-menu-popover > contents {")
	assert.Contains(t, css, ".context-menu {")
	assert.Contains(t, css, ".context-menu button.context-menu-item {")
	assert.Contains(t, css, ".context-menu button.context-menu-item:hover,")
	assert.Contains(t, css, ".context-menu button.context-menu-item:disabled {")
	assert.Contains(t, css, ".context-menu-separator {")

	popoverBlockRe := regexp.MustCompile(`(?s)popover\.context-menu-popover\s*>\s*contents\s*\{[^}]*\}`)
	popoverBlock := popoverBlockRe.FindString(css)
	if popoverBlock == "" {
		t.Fatal("expected context menu popover contents block in CSS")
	}

	assert.Contains(t, popoverBlock, "background-color: var(--surface);")
	assert.Contains(t, popoverBlock, "border: 0.0625em solid alpha(var(--border), 0.85);")
	assert.Contains(t, popoverBlock, "border-radius: 0.25em;")
	assert.Contains(t, popoverBlock, "box-shadow:")

	blockRe := regexp.MustCompile(`(?s)\.context-menu\s*\{[^}]*\}`)
	block := blockRe.FindString(css)
	if block == "" {
		t.Fatal("expected context menu block in CSS")
	}

	assert.NotContains(t, block, "background-color:")
	assert.Contains(t, block, "padding: 0.125em 0;")
	assert.Contains(t, block, "min-width: 10.5em;")
	assert.NotContains(t, block, "border:")
	assert.NotContains(t, block, "border-radius:")
	assert.NotContains(t, block, "box-shadow:")
	assert.NotContains(t, block, "#")
	assert.NotContains(t, block, "black")
	assert.NotContains(t, block, "white")

	itemBlockRe := regexp.MustCompile(`(?s)\.context-menu button\.context-menu-item\s*\{[^}]*\}`)
	itemBlock := itemBlockRe.FindString(css)
	if itemBlock == "" {
		t.Fatal("expected context menu item block in CSS")
	}

	assert.Contains(t, itemBlock, "padding: 0.25em 0.75em;")
	assert.Contains(t, itemBlock, "min-height: 1.75em;")
}

func TestGenerateCSSWithScale_DoesNotEmitRootTextScaling(t *testing.T) {
	css := GenerateCSSWithScale(DefaultDarkPalette(), 1.3)

	assert.NotContains(t, css, "/* UI Scaling (130%) */")
	assert.NotContains(t, css, "window {\n\tfont-size:")
}

func TestGenerateCSSWithScale_DoesNotEmitLineHeightOverrides(t *testing.T) {
	css := GenerateCSSWithScale(DefaultDarkPalette(), 1.3)

	assert.NotContains(t, css, "line-height:")
	assert.NotContains(t, css, "label,\nentry,\nentry > text {\n\tline-height:")
}

func TestGenerateCSSWithScale_UsesOpaqueOmniboxRowBaseBackground(t *testing.T) {
	css := GenerateCSSWithScale(DefaultDarkPalette(), 1.3)

	assert.Contains(t, css, ".omnibox-row {")
	assert.Contains(t, css, "background-color: var(--surface);")
	assert.NotContains(t, css, ".omnibox-row {\n\tpadding: 0.5em 0.75em;\n\tmargin: 0;\n\tborder-radius: 0;\n\tborder-left: 0.1875em solid transparent;\n\tborder-bottom: 0.0625em solid alpha(var(--border), 0.35);\n\tbackground-color: transparent;")
}

func TestGenerateCSSWithScale_UsesMediumWeightForOmniboxSuggestionTitle(t *testing.T) {
	css := GenerateCSSWithScale(DefaultDarkPalette(), 1.3)

	assert.Contains(t, css, ".omnibox-suggestion-title {")
	assert.Contains(t, css, "font-weight: 500;")
	assert.NotContains(t, css, ".omnibox-suggestion-title {\n\tfont-size: 0.875em;\n\tcolor: var(--text);\n\tfont-weight: 400;")
}

func TestGenerateCSS_AuxiliaryWidgetDimensionsUseScalableUnits(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	selectors := []string{
		".loading-skeleton-spinner",
		".loading-skeleton-logo",
		".loading-skeleton-version",
		"progressbar.osd",
		"progressbar.osd trough",
		"progressbar.osd progress",
	}
	pxDimension := regexp.MustCompile(`(?m)^\s*(?:-gtk-icon-size|font-size|min-width|min-height|padding|margin|border-radius):[^;]*\dpx`)
	for _, selector := range selectors {
		block := cssRuleBlock(t, css, selector)
		assert.NotRegexp(t, pxDimension, block, selector)
		assert.Regexp(t, `\d(?:\.\d+)?em`, block, selector)
	}
}

func TestGenerateCSS_StackedPaneTitlebarKeepsCompactVerticalChrome(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	titlebar := cssRuleBlock(t, css, ".stacked-pane-titlebar")
	assert.Contains(t, titlebar, "padding: 4px 0.5em;")
	assert.NotRegexp(t, `(?m)^\s*padding-(?:top|bottom):[^;]*em`, titlebar)
	// Small fonts keep the 24px floor; larger fonts follow the 1em + 6px floor.
	tab, row, _ := compactRowHeights(t, css, 12)
	assert.Equal(t, 33, row)
	assert.Equal(t, tab, row)

	closeButton := cssRuleBlock(t, css, ".stacked-pane-close-button")
	assert.Contains(t, closeButton, "padding: 3px;")
	assert.Contains(t, closeButton, "margin: 0 2px;")
	assert.Contains(t, closeButton, "min-height: 15px;")
	assert.NotRegexp(t, `(?m)^\s*(?:padding|margin|min-height):[^;]*em`, closeButton)

	// Text and horizontal sizing still follow GTK font scaling.
	label := cssRuleBlock(t, css, ".stacked-pane-titlebar label")
	assert.Contains(t, label, "font-size: 0.75em;")
	assert.Contains(t, closeButton, "min-width: 1.3636em;")
}

func TestGenerateCSS_OmniboxOuterBordersUseScalableEmUnits(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	base := cssRuleBlock(t, css, ".omnibox-container")
	baseWidth := cssBorderWidthEm(t, base)
	assert.InDelta(t, 0.09375, baseWidth, 0.000001)

	command := cssRuleBlock(t, css, ".omnibox-container.omnibox-style-command")
	commandWidth := cssBorderWidthEm(t, command)
	assert.Greater(t, commandWidth, baseWidth)

	for _, style := range []string{"multiplexer", "minimal"} {
		block := cssRuleBlock(t, css, ".omnibox-container.omnibox-style-"+style)
		assert.NotRegexp(t, `(?m)^\s*border(?:-width)?:`, block)
	}
}

func cssBorderWidthEm(t *testing.T, block string) float64 {
	t.Helper()
	match := regexp.MustCompile(`(?m)^\s*border:\s*([0-9.]+)em\s`).FindStringSubmatch(block)
	if len(match) != 2 {
		t.Fatalf("CSS rule does not define an em border: %s", block)
	}
	width, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		t.Fatalf("parse border width %q: %v", match[1], err)
	}
	return width
}

func TestGenerateCSS_SelectedFavoritesKeepWarningBorderInEveryStyle(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	for _, style := range []string{"multiplexer", "command", "minimal"} {
		selectedSelector := ".omnibox-style-" + style + " .omnibox-row:selected"
		favoriteSelector := ".omnibox-style-" + style + " .omnibox-row.omnibox-row-favorite:selected"
		favoriteBlock := cssRuleBlock(t, css, favoriteSelector)
		assert.Contains(t, favoriteBlock, "var(--warning)", style)
		assert.Greater(t, strings.Index(css, favoriteSelector), strings.Index(css, selectedSelector), style)
	}

	minimal := cssRuleBlock(t, css, ".omnibox-style-minimal .omnibox-row.omnibox-row-favorite:selected")
	assert.Contains(t, minimal, "border-left: 0.125em solid var(--warning);")

	multiplexer := cssRuleBlock(t, css, ".omnibox-style-multiplexer .omnibox-row.omnibox-row-favorite:selected")
	assert.Contains(t, multiplexer, "box-shadow: 0.1875em 0 0 var(--warning) inset;")
}

func TestGenerateCSS_OmniboxIncludesVisualConcepts(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	for _, style := range []string{"multiplexer", "command", "minimal"} {
		assert.Contains(t, css, ".omnibox-container.omnibox-style-"+style)
	}
	assert.Contains(t, css, ".omnibox-style-multiplexer .omnibox-header-btn.omnibox-header-active")
	assert.Contains(t, css, ".omnibox-style-command .omnibox-header-badge")
	assert.Contains(t, css, ".omnibox-style-command .omnibox-favorite-star")
	assert.Contains(t, css, ".omnibox-style-command entry.omnibox-entry")
	minimalFavorite := cssRuleBlock(t, css, ".omnibox-style-minimal .omnibox-favorite-star")
	assert.Contains(t, minimalFavorite, "color: var(--warning);")
	assert.Contains(t, css, ".omnibox-style-minimal .omnibox-shortcut-badge")
}

// compactRowHeights evaluates the generated compact row CSS for a font size in
// px, the way GTK sizes the rows: content box = max(floor, 1em + extra)
// rounded up to whole pixels, then whole-pixel padding and the row line.
func compactRowHeights(t *testing.T, css string, fontPx float64) (tab, titlebar, emptyBar int) {
	t.Helper()
	content := func(block string) float64 {
		m := regexp.MustCompile(`min-height: max\((\d+)px, calc\(1em \+ (\d+)px\)\);`).FindStringSubmatch(block)
		if m == nil {
			t.Fatalf("expected shared compact min-height in %q", block)
		}
		floor, _ := strconv.Atoi(m[1])
		contentExtra, _ := strconv.Atoi(m[2])
		return math.Max(float64(floor), fontPx+float64(contentExtra))
	}
	chrome := func(block string) int {
		m := regexp.MustCompile(`padding: (\d+)px [^;]+;`).FindStringSubmatch(block)
		b := regexp.MustCompile(`border-bottom: (\d+)px solid`).FindStringSubmatch(block)
		if m == nil || b == nil {
			t.Fatalf("expected whole-pixel vertical padding and bottom border in %q", block)
		}
		padding, _ := strconv.Atoi(m[1])
		border, _ := strconv.Atoi(b[1])
		return 2*padding + border
	}
	tabBlock := cssRuleBlock(t, css, "button.tab-button")
	titleBlock := cssRuleBlock(t, css, ".stacked-pane-titlebar")
	tab = int(math.Ceil(content(tabBlock))) + chrome(tabBlock)
	titlebar = int(math.Ceil(content(titleBlock))) + chrome(titleBlock)

	bar := cssRuleBlock(t, css, ".tab-bar")
	m := regexp.MustCompile(`min-height: calc\(max\((\d+)px, calc\(1em \+ (\d+)px\)\) \+ (\d+)px\);`).FindStringSubmatch(bar)
	if m == nil {
		t.Fatalf("expected compact row min-height on .tab-bar, got %q", bar)
	}
	floor, _ := strconv.Atoi(m[1])
	contentExtra, _ := strconv.Atoi(m[2])
	extra, _ := strconv.Atoi(m[3])
	emptyBar = int(math.Ceil(math.Max(float64(floor), fontPx+float64(contentExtra)) + float64(extra)))
	return tab, titlebar, emptyBar
}

func TestGenerateCSS_CompactRowsShareHeightAtAllFontSizes(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	// Font sizes in px for GTK "Sans N" at 96 dpi (N * 4/3). Expected values
	// match GTK 4.24 measurements of the tab bar and a stacked titlebar.
	for _, tc := range []struct {
		name   string
		fontPx float64
		want   int
	}{
		{"Sans 9", 12, 33},
		{"Sans 11", 14.667, 33},
		{"Sans 20", 26.667, 42},
		{"Sans 32", 42.667, 58},
	} {
		tab, titlebar, emptyBar := compactRowHeights(t, css, tc.fontPx)
		assert.Equal(t, tc.want, tab, tc.name+" tab button")
		assert.Equal(t, tc.want, titlebar, tc.name+" stacked titlebar")
		assert.Equal(t, tc.want, emptyBar, tc.name+" empty tab bar")
	}
}

func TestGenerateCSS_TabBarInsetIsMeasuredNotStyled(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	// The window sizes the inset from the measured bar; a static CSS inset
	// would drift from the real bar height.
	assert.NotContains(t, css, "content-area-tabbar-inset")
	assert.Contains(t, cssRuleBlock(t, css, ".tab-bar"), "border: none;")
	assert.Contains(t, cssRuleBlock(t, css, ".tab-bar"), "padding: 0;")
}

func TestGenerateCSS_TabBarDrawsFullWidthContentSeparator(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	// The separator is an inset shadow on the content side, so it spans the
	// whole bar without adding height.
	top := cssRuleBlock(t, css, ".tab-bar.tab-bar-top")
	assert.Contains(t, top, "box-shadow: inset 0 -1px var(--border);")
	bottom := cssRuleBlock(t, css, ".tab-bar.tab-bar-bottom")
	assert.Contains(t, bottom, "box-shadow: inset 0 1px var(--border);")
	for _, block := range []string{top, bottom} {
		assert.NotRegexp(t, `(?m)^\s*(?:border|padding|min-height)`, block)
	}

	// Bottom-bar buttons move their row line to the content-facing edge,
	// keeping the same vertical chrome as top-bar buttons.
	bottomButton := cssRuleBlock(t, css, ".tab-bar-bottom button.tab-button")
	assert.Contains(t, bottomButton, "border-bottom: none;")
	assert.Contains(t, bottomButton, "border-top: 1px solid var(--border);")
	bottomActive := cssRuleBlock(t, css, ".tab-bar-bottom button.tab-button.tab-button-active")
	assert.Contains(t, bottomActive, "border-top-color: var(--accent);")
}

func TestGenerateCSS_TabButtonsMatchCompactStackedTitlebars(t *testing.T) {
	for _, scale := range []float64{1, 1.5, 2} {
		css := GenerateCSSWithScale(DefaultDarkPalette(), scale)
		tab := cssRuleBlock(t, css, "button.tab-button")
		titlebar := cssRuleBlock(t, css, ".stacked-pane-titlebar")
		for _, property := range []string{"padding", "min-height", "border-bottom"} {
			re := regexp.MustCompile(`(?m)^\s*` + property + `:[^;]*;`)
			assert.Equal(t, re.FindString(titlebar), re.FindString(tab), property)
		}
		for _, selector := range []string{".tab-title", ".stacked-pane-titlebar label"} {
			label := cssRuleBlock(t, css, selector)
			assert.Contains(t, label, "font-size: 0.75em;")
			assert.Contains(t, label, "font-weight: 400;")
		}
		active := cssRuleBlock(t, css, "button.tab-button.tab-button-active")
		assert.Contains(t, active, "border-bottom-color: var(--accent);")
		assert.NotContains(t, active, "border-bottom:")
	}
}

func cssRuleBlock(t *testing.T, css, selector string) string {
	t.Helper()
	re := regexp.MustCompile(regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`)
	matches := re.FindStringSubmatch(css)
	if len(matches) != 2 {
		t.Fatalf("expected %s selector in generated CSS", selector)
	}
	return matches[1]
}

func TestGenerateCSS_TouchpadNavigationIndicatorFadesWholeOverlay(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	baseBlock := cssRuleBlock(t, css, ".touchpad-navigation-indicator")
	assert.Contains(t, baseBlock, "opacity: 1;")
	assert.Contains(t, baseBlock, "filter: blur(0px);")
	assert.Contains(t, baseBlock, "backdrop-filter: blur(0.75em);")
	assert.Contains(t, baseBlock, "transition: opacity 220ms ease-out,")
	assert.Contains(t, baseBlock, "filter 220ms ease-out,")
	assert.Contains(t, baseBlock, "backdrop-filter 220ms ease-out,")
	assert.Contains(t, baseBlock, "box-shadow 220ms ease-out;")

	hidingBlock := cssRuleBlock(t, css, ".touchpad-navigation-indicator.hiding")
	assert.Contains(t, hidingBlock, "opacity: 0;")
	assert.Contains(t, hidingBlock, "filter: blur(0.0625em);")
	assert.Contains(t, hidingBlock, "box-shadow:")
}

func TestGenerateCSS_DoesNotEmitUnsupportedGTKProperties(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())

	assert.NotContains(t, css, "pointer-events:")
	assert.NotContains(t, css, "text-align:")
}

func TestGenerateCSS_SessionContainerHasNoMinWidth(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	block := cssRuleBlock(t, css, ".session-manager-container")
	assert.NotContains(t, block, "min-width:")
	assert.Contains(t, block, "background-color: var(--surface);")
}

func TestVimModeUsesOwnColor(t *testing.T) {
	css := generateVimModeCSS(120)
	if strings.Contains(css, "--pane-mode-color") || !strings.Contains(css, "--vim-mode-color") {
		t.Fatalf("Vim mode CSS must use Vim color")
	}
	if !strings.Contains(generateModeLegendCSS(), "var(--vim-mode-color)") {
		t.Fatal("legend missing Vim color")
	}
	if !strings.Contains(DefaultModeColors().ToCSSVars(), "--vim-mode-color: #F7768E") {
		t.Fatal("palette missing Vim color")
	}
}

func TestModeLegendCSSStylesToasterPillAndBand(t *testing.T) {
	css := generateModeLegendCSS()
	for _, mode := range []string{"pane", "vim", "resize", "tab", "session", "prefix"} {
		assert.Contains(t, css, ".mode-toaster-pill.mode-toaster-"+mode+" {", mode)
		assert.Contains(t, css, ".omnibox-container.mode-legend-panel.mode-legend-"+mode+" {", mode)
	}
	for _, class := range []string{".mode-toaster-chevron", ".mode-toaster-interactive", ".mode-legend-columns", ".mode-legend-column", ".mode-legend-hint"} {
		assert.Contains(t, css, class)
	}
	assert.NotContains(t, css, "mode-legend-title", "the legend no longer has its own heading")
	assert.NotContains(t, css, "mode-legend-content", "the flow box is gone")
	assert.NotContains(t, GenerateCSS(DefaultDarkPalette()), ".toast-vim-mode", "modes no longer reuse the generic toast")
}

func TestModalChromeMatchesOmniboxVariants(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	for _, modal := range []string{"session-manager", "permission-popup"} {
		for _, style := range []string{"", "command", "multiplexer", "minimal"} {
			t.Run(modal+"/"+style, func(t *testing.T) {
				omniboxSelector := ".omnibox-container"
				popupSelector := "." + modal + "-container"
				if style != "" {
					omniboxSelector += ".omnibox-style-" + style
					popupSelector = ".omnibox-style-" + style + popupSelector
				}
				omnibox := cssRuleBlock(t, css, omniboxSelector)
				popup := cssRuleBlock(t, css, popupSelector)
				assert.Equal(t, strings.TrimSpace(omnibox), strings.TrimSpace(popup))
				assert.NotContains(t, popup, "width:")
			})
		}
	}
}

func TestSessionRowsUseTintInsteadOfNativeSelection(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	wrapper := cssRuleBlock(t, css, ".session-manager-list > row.session-manager-row-wrapper:hover")
	assert.Contains(t, wrapper, "background-color: transparent;")
	assert.Contains(t, wrapper, "border: none;")
	command := cssRuleBlock(t, css, ".omnibox-style-command .session-manager-row")
	assert.Contains(t, command, "border: none;")
	assert.Contains(t, command, "margin: 0.125em 0.375em;")
	selected := cssRuleBlock(t, css, ".omnibox-style-command .session-manager-row-wrapper:selected .session-manager-row")
	assert.Contains(t, selected, "alpha(var(--accent), 0.12)")
	buttons := cssRuleBlock(t, css, ".omnibox-style-command .permission-popup-btn")
	assert.Contains(t, buttons, "border-radius: 0.375em;")
}

func TestCommandModalsUseCalmTypographyAndSpacing(t *testing.T) {
	css := GenerateCSS(DefaultDarkPalette())
	for _, selector := range []string{".omnibox-style-command.session-manager-container", ".omnibox-style-command.permission-popup-container"} {
		// The shared shell comes first; the later local rule controls typography.
		assert.Contains(t, css, selector+" {\n\tfont-family: var(--font-gtk);\n}")
	}
	title := cssRuleBlock(t, css, ".session-title")
	assert.Contains(t, title, "font-size: 0.875em;")
	assert.Contains(t, title, "font-weight: 500;")
	assert.NotContains(t, title, "font-mono")
	rows := cssRuleBlock(t, css, ".omnibox-style-command .session-manager-row")
	assert.Contains(t, rows, "padding: 0.625em 0.875em;")
	assert.Contains(t, rows, "min-height: 0;")
	assert.Contains(t, css, ".session-manager-list > row:focus-visible {\n\toutline: none;")
	assert.NotContains(t, css, ".session-status")
	subtitle := cssRuleBlock(t, css, ".session-subtitle")
	assert.Contains(t, subtitle, "color: var(--muted);")
	assert.Contains(t, cssRuleBlock(t, css, ".session-details"), "padding:")
	footer := cssRuleBlock(t, css, ".session-manager-footer")
	assert.Contains(t, footer, "font-family: var(--font-gtk);")
	key := cssRuleBlock(t, css, ".session-manager-key")
	assert.Contains(t, key, "font-family: var(--font-mono);")
}
