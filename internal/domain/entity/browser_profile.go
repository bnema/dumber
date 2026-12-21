package entity

// BrowserProfile identifies the browser data (cookies, site storage) a session used.
// Sessions of all profiles share one database.
type BrowserProfile string

const (
	// BrowserProfileDefault is the regular profile.
	BrowserProfileDefault BrowserProfile = ""
	// BrowserProfileEphemeral stands for every temporary profile. Their data is deleted
	// at exit, so no two of them are the same one.
	BrowserProfileEphemeral BrowserProfile = "ephemeral"
)

// NamedBrowserProfile returns the identity of a persistent profile chosen by name.
// No name can collide with the other profiles.
func NamedBrowserProfile(name string) BrowserProfile {
	return BrowserProfile("profile:" + name)
}

// AllowsAutoRestore reports whether sessions of the profile may be opened again
// without being asked for.
func (p BrowserProfile) AllowsAutoRestore() bool {
	return p != BrowserProfileEphemeral
}
