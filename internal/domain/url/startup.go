package url

import "strings"

const defaultBrowserStartupURL = "dumb://home"

// DefaultBrowserStartupURL is the user-facing destination used when the browser
// opens without an explicit or configured URL. Engine implementations may still
// use their own technical bootstrap URL (for example, about:blank) before
// navigating here.
func DefaultBrowserStartupURL() string {
	return defaultBrowserStartupURL
}

// ResolveBrowserStartupURL returns the explicit URL when provided, otherwise
// the configured startup URL, otherwise DefaultBrowserStartupURL.
func ResolveBrowserStartupURL(explicit, configured string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		return trimmed
	}
	return defaultBrowserStartupURL
}

// OpensStartupPage reports whether opening requested shows the startup page, so that
// the launch asked for no particular page. An empty requested URL does.
func OpensStartupPage(requested, configured string) bool {
	return Normalize(ResolveBrowserStartupURL(requested, configured)) ==
		Normalize(ResolveBrowserStartupURL("", configured))
}
