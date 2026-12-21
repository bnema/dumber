package runtimeprofile

import (
	"path/filepath"
	"testing"

	"bnema.dev/dumber/internal/domain/entity"
	"github.com/stretchr/testify/require"
)

func testCEFProfile(t *testing.T) Profile {
	t.Helper()
	root := t.TempDir()
	return Profile{
		Mode:   ModeProd,
		Engine: engineCEF,
		EnginePaths: EnginePaths{
			RootDir: filepath.Join(root, "state", "engines", "cef"),
		},
		Shared: SharedPaths{DataDir: filepath.Join(root, "data")},
	}
}

func TestWithBrowserProfileSeparatesCEFStorageAndIPC(t *testing.T) {
	base := testCEFProfile(t)
	runtimeBase := "/tmp/dumber-profile-test"
	profile, err := base.WithBrowserProfile("work", runtimeBase)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(base.EnginePaths.RootDir, "profiles", "work", "cef"), profile.CEFUserDataDir())
	require.Equal(t, filepath.Join(runtimeBase, "dumber", "profiles", "work", browserLaunchSocketName), profile.IPC.BrowserLaunchSocket)
	require.Equal(t, base.Shared, profile.Shared)
}

func TestWithEphemeralBrowserProfileCreatesUniqueRoots(t *testing.T) {
	base := testCEFProfile(t)
	runtimeBase := "/tmp/dumber-ephemeral-test"
	first, err := base.WithEphemeralBrowserProfile(runtimeBase)
	require.NoError(t, err)
	second, err := base.WithEphemeralBrowserProfile(runtimeBase)
	require.NoError(t, err)
	require.NotEqual(t, first.InstanceRoot, second.InstanceRoot)
	require.Equal(t, filepath.Join(first.InstanceRoot, "cef"), first.CEFUserDataDir())
}

func TestAllowsIdleRuntime(t *testing.T) {
	base := testCEFProfile(t)
	require.True(t, base.AllowsIdleRuntime())

	named, err := base.WithBrowserProfile("work", "/tmp/dumber-idle-test")
	require.NoError(t, err)
	require.True(t, named.AllowsIdleRuntime())

	ephemeral, err := base.WithEphemeralBrowserProfile("/tmp/dumber-idle-test")
	require.NoError(t, err)
	require.False(t, ephemeral.AllowsIdleRuntime())

	webkit := base
	webkit.Engine = "webkit"
	require.False(t, webkit.AllowsIdleRuntime())
}

func TestBrowserProfileIdentity(t *testing.T) {
	base := Profile{Engine: engineCEF}
	require.Equal(t, entity.BrowserProfileDefault, base.BrowserProfile)
	seen := map[entity.BrowserProfile]bool{base.BrowserProfile: true}
	for _, name := range []string{"work", "home", "ephemeral", "default"} {
		named, err := base.WithBrowserProfile(name, "/tmp/dumber-test")
		require.NoError(t, err)
		require.False(t, seen[named.BrowserProfile], "%q shares the identity of another profile", name)
		require.True(t, named.BrowserProfile.AllowsAutoRestore())
		seen[named.BrowserProfile] = true
	}
	ephemeral, err := base.WithEphemeralBrowserProfile("/tmp/dumber-test")
	require.NoError(t, err)
	require.False(t, ephemeral.BrowserProfile.AllowsAutoRestore())
	require.False(t, seen[ephemeral.BrowserProfile])
}
