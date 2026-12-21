package webkit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/infrastructure/runtimeprofile"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestEngineBuildContextOptions_UsesResolvedWebKitPaths(t *testing.T) {
	profile := runtimeprofile.Profile{
		Mode:   runtimeprofile.ModeDev,
		Engine: "webkit",
		EnginePaths: runtimeprofile.EnginePaths{
			RootDir: filepath.Join(t.TempDir(), "engines", "webkit"),
		},
	}

	wkOpts := engineBuildContextOptions(port.EngineOptions{}, profile, WebKitEngineConfig{}, &config.ResolvedPerformanceSettings{})
	require.Equal(t, profile.WebKitDataDir(), wkOpts.DataDir)
	require.Equal(t, profile.WebKitCacheDir(), wkOpts.CacheDir)
}

func TestEngineBuildContextOptions_PrefersExplicitEngineOptionsDirs(t *testing.T) {
	profile := runtimeprofile.Profile{
		Mode:   runtimeprofile.ModeDev,
		Engine: "webkit",
		EnginePaths: runtimeprofile.EnginePaths{
			RootDir: filepath.Join(t.TempDir(), "engines", "webkit"),
		},
	}

	wkOpts := engineBuildContextOptions(port.EngineOptions{DataDir: "/tmp/data", CacheDir: "/tmp/cache"}, profile, WebKitEngineConfig{}, &config.ResolvedPerformanceSettings{})
	require.Equal(t, "/tmp/data", wkOpts.DataDir)
	require.Equal(t, "/tmp/cache", wkOpts.CacheDir)
}

func TestNewEngine_RegistersWebKitTypesOnceAfterEnvironmentSetup(t *testing.T) {
	t.Setenv("GSK_RENDERER", "")
	original := ensureWebKitTypesRegistered
	t.Cleanup(func() { ensureWebKitTypesRegistered = original })

	var rendererAtRegistration []string
	ensureWebKitTypesRegistered = func() {
		rendererAtRegistration = append(rendererAtRegistration, os.Getenv("GSK_RENDERER"))
	}

	// An empty profile has no data directory, so NewEngine stops right after the
	// registration, before any native call.
	engine, err := NewEngine(
		context.Background(), &config.Config{}, port.EngineOptions{}, runtimeprofile.Profile{},
		WebKitEngineConfig{GSKRenderer: "cairo"}, entity.EngineSettingsPayload{},
		nil, nil, nil, nil, nil, nil, zerolog.Nop(),
	)

	require.ErrorContains(t, err, "data directory")
	require.Nil(t, engine)
	require.Equal(t, []string{"cairo"}, rendererAtRegistration)
}
