package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/bootstrap"
	"bnema.dev/dumber/internal/cli/cmd"
	"bnema.dev/dumber/internal/domain/build"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/domain/repository"
	domainurl "bnema.dev/dumber/internal/domain/url"
	"bnema.dev/dumber/internal/infrastructure/cache"
	infracef "bnema.dev/dumber/internal/infrastructure/cef"
	"bnema.dev/dumber/internal/infrastructure/clipboard"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/infrastructure/deps"
	"bnema.dev/dumber/internal/infrastructure/desktop"
	renderenv "bnema.dev/dumber/internal/infrastructure/env"
	infrafavicon "bnema.dev/dumber/internal/infrastructure/favicon"
	"bnema.dev/dumber/internal/infrastructure/filesystem"
	"bnema.dev/dumber/internal/infrastructure/homeconfig"
	"bnema.dev/dumber/internal/infrastructure/homehtml"
	"bnema.dev/dumber/internal/infrastructure/homehttp"
	"bnema.dev/dumber/internal/infrastructure/idle"
	"bnema.dev/dumber/internal/infrastructure/persistence/sqlite"
	"bnema.dev/dumber/internal/infrastructure/process"
	"bnema.dev/dumber/internal/infrastructure/runtimeprofile"
	"bnema.dev/dumber/internal/infrastructure/runtimewatch"
	"bnema.dev/dumber/internal/infrastructure/snapshot"
	"bnema.dev/dumber/internal/infrastructure/systemviewfiles"
	"bnema.dev/dumber/internal/infrastructure/textinput"
	"bnema.dev/dumber/internal/infrastructure/updater"
	"bnema.dev/dumber/internal/infrastructure/xdg"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui"
	"bnema.dev/dumber/internal/ui/adapter"
	"bnema.dev/dumber/internal/ui/component"
	"bnema.dev/dumber/internal/ui/theme"
	cef "bnema.dev/purego-cef/cef"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/rs/zerolog"
)

// Build-time variables (set via ldflags).
var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

// initialURL holds the URL to open on startup (from browse command).
var initialURL string

// restoreSessionID holds the session ID to restore on startup.
var restoreSessionID string

// browserLaunchRelay is shared for early browse handoff and in-app browser launches.
var browserLaunchRelay port.BrowserLaunchRelay

type launchMode string

const (
	launchModeCLI               launchMode = "cli"
	launchModeBrowse            launchMode = "browse"
	launchModeStandaloneOmnibox launchMode = "omnibox"
)

func launchModeFromArgs(args []string) (launchMode, string) {
	if len(args) > 1 {
		switch args[1] {
		case "browse":
			url, _, ok := cmd.ParseBrowseArgs(args[2:])
			if !ok {
				return launchModeCLI, ""
			}
			return launchModeBrowse, url
		case "omnibox":
			if len(args) > 2 {
				return launchModeCLI, ""
			}
			return launchModeStandaloneOmnibox, ""
		}
	}

	return launchModeCLI, ""
}

func tryForwardBrowseURLToRunningInstance(ctx context.Context, relay port.BrowserLaunchRelay, browseURL string) (bool, error) {
	return tryForwardBrowserURLToRunningInstance(ctx, relay, browseURL, func(ctx context.Context, url string) (bool, error) {
		return relay.DeliverOpenExternalURL(ctx, url)
	})
}

func tryForwardFreshWindowURLToRunningInstance(ctx context.Context, relay port.BrowserLaunchRelay, browseURL string) (bool, error) {
	return tryForwardBrowserURLToRunningInstance(ctx, relay, browseURL, func(ctx context.Context, url string) (bool, error) {
		return relay.DeliverOpenFreshWindow(ctx, url)
	})
}

func tryForwardBrowserURLToRunningInstance(
	ctx context.Context,
	relay port.BrowserLaunchRelay,
	browseURL string,
	deliver func(context.Context, string) (bool, error),
) (bool, error) {
	if relay == nil {
		return false, nil
	}

	delivered, err := deliver(ctx, browseURL)
	if delivered {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

func launchStandaloneBrowserURL(ctx context.Context, launch func(context.Context, string) error, uri string) error {
	if launch == nil {
		return fmt.Errorf("browser launcher is not configured")
	}
	if err := launch(ctx, uri); err != nil {
		if errors.Is(err, desktop.ErrBrowserLaunchRelayUnconfirmed) || errors.Is(err, desktop.ErrBrowserLaunchUnconfirmed) {
			return nil
		}
		return err
	}
	return nil
}

func resolveBrowserLaunchRelay(cfg *config.Config) (port.BrowserLaunchRelay, error) {
	profile, err := bootstrap.ResolveRuntimeProfile(cfg)
	if err != nil {
		return nil, err
	}
	return desktop.NewBrowserLaunchRelay(profile.IPC), nil
}

func configureBrowserLaunchRelay(cfg *config.Config) {
	relay, err := resolveBrowserLaunchRelay(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to resolve browser launch relay profile: %v\n", err)
		browserLaunchRelay = nil
		return
	}
	browserLaunchRelay = relay
}

type startupTiming struct {
	processEntry   time.Time
	configComplete time.Time
}

func main() {
	if err := bootstrap.ApplyDevelopmentEnvironment(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "dumber: %v\n", err)
		os.Exit(1)
	}

	// purego callbacks cross foreign CEF/GTK stacks. Go stack shrinking can
	// invalidate frames retained across those boundaries and make the GC abort
	// with "traceback did not unwind completely". Re-exec once so the runtime
	// sees the safety setting before it creates any goroutine or CEF subprocess.
	// The standalone omnibox may additionally need a layer-shell preload; both
	// changes are computed together there so they cost at most one re-exec.
	if omniboxCombinedLaunchEnvironment(os.Args) {
		if err := ensureOmniboxLaunchEnvironment(); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "dumber: %v\n", err)
			os.Exit(1)
		}
	} else if err := ensureRuntimeSafety(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "dumber: %v\n", err)
		os.Exit(1)
	}

	// CEF is not known until configuration is complete. Keep these neutral
	// timestamps so a CEF GUI trace can be seeded truthfully without creating
	// one for WebKit, the standalone omnibox, CLI, or CEF helper processes.
	timing := startupTiming{processEntry: time.Now()}

	// CEF subprocess handling: when CEF re-launches this binary with
	// --type=renderer/gpu/etc, we must call ExecuteProcess before anything
	// else (Cobra, config, arg stripping). We only treat a leading Chromium
	// helper-process --type flag as a subprocess marker rather than scanning
	// the full argv, so normal user commands like `dumber browse --type=foo`
	// are not misclassified.
	if isCEFSubprocess(os.Args) {
		runtime.LockOSThread()
		executed, exitCode, err := cef.ExecuteSubprocessWithApp(infracef.NewSubprocessApp())
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "cef: ExecuteSubprocessWithApp: %v\n", err)
			os.Exit(1)
		}
		if executed {
			os.Exit(exitCode)
		}
		runtime.UnlockOSThread()
		// If Chromium-style helper args were present but purego-cef declined to
		// handle them as a subprocess, drop them before normal startup so Cobra
		// and the GUI bootstrap do not choke on unknown --type/... flags.
		os.Args = os.Args[:1]
	}

	enableCrashForensics()

	mode, browseURL := launchModeFromArgs(os.Args)
	// Run GUI mode for browse command
	if mode == launchModeBrowse {
		cfg := initConfig()
		timing.configComplete = time.Now()
		browseArgs, ok := cmd.ParseBrowseLaunchArgs(os.Args[2:])
		if !ok {
			cmd.Execute()
			return
		}
		if cfg.Engine.ResolveEngineType() == config.EngineTypeCEF || browseArgs.Instance != "" ||
			browseArgs.Profile != "" || browseArgs.Ephemeral {
			os.Exit(runInstanceGUI(cfg, timing, browseArgs))
			return
		}
		configureBrowserLaunchRelay(cfg)
		startupURL := domainurl.ResolveBrowserStartupURL(browseURL, cfg.Workspace.StartupURL)
		freshWindow := os.Getenv(desktop.FreshWindowLaunchEnvVar) == "1"
		if freshWindow {
			_ = os.Unsetenv(desktop.FreshWindowLaunchEnvVar)
		}
		forward := tryForwardBrowseURLToRunningInstance
		if freshWindow {
			forward = tryForwardFreshWindowURLToRunningInstance
		}

		if forwarded, err := restoreAwareForwarder(forward, browserLaunchRelay)(
			context.Background(), browserLaunchRelay, startupURL,
		); browseForwardExit(forwarded, err, os.Getenv(desktop.RestoreSessionEnvVar) != "") >= 0 {
			os.Exit(reportBrowseForwardResult(forwarded, err))
		} else if err != nil {
			fmt.Fprintf(
				os.Stderr,
				"warning: failed to forward browse URL %q to a running instance, falling back to a new process: %v\n",
				startupURL,
				err,
			)
		}

		initialURL = startupURL
		restoreSessionID = os.Getenv(desktop.RestoreSessionEnvVar)
		os.Args = os.Args[:1]
		os.Exit(runGUI(cfg, timing))
		return
	}

	if mode == launchModeStandaloneOmnibox {
		os.Exit(runStandaloneOmnibox())
		return
	}

	// Pass build info to CLI
	cmd.SetBuildInfo(build.Info{
		Version:   version,
		Commit:    commit,
		BuildDate: buildDate,
		GoVersion: runtime.Version(),
	})

	// Default: run CLI (shows help if no subcommand)
	cmd.Execute()
}

// browseForwardExit keeps URL fallback behavior but never retries restore errors.
func browseForwardExit(delivered bool, err error, restore bool) int {
	if restore && err != nil {
		return 1
	}
	if delivered && err == nil {
		return 0
	}
	return -1
}

func reportBrowseForwardResult(delivered bool, err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "dumber: restore session: %v\n", err)
		return 1
	}
	return browseForwardExit(delivered, nil, true)
}

func restoreAwareForwarder(
	forward func(context.Context, port.BrowserLaunchRelay, string) (bool, error),
	relay port.BrowserLaunchRelay,
) func(context.Context, port.BrowserLaunchRelay, string) (bool, error) {
	id := entity.SessionID(os.Getenv(desktop.RestoreSessionEnvVar))
	if id == "" {
		return forward
	}
	return func(ctx context.Context, _ port.BrowserLaunchRelay, _ string) (bool, error) {
		restorer, ok := relay.(port.SessionRestoreRelay)
		if !ok {
			return false, fmt.Errorf("relay does not support restoration")
		}
		return restorer.DeliverRestoreSession(ctx, id)
	}
}

func setAlreadyRunningRelaunchHandler(engine port.Engine, app *ui.App, ctx context.Context, log *zerolog.Logger) {
	if relaunchSetter, ok := engine.(port.AlreadyRunningAppRelaunchHandlerSetter); ok {
		relaunchSetter.SetAlreadyRunningAppRelaunchHandler(func(url string) {
			if err := app.OpenExternalURL(ctx, url); err != nil {
				log.Warn().Err(err).Str("url", url).Msg("failed to open relaunch external URL")
			}
		})
	}
}

func runGUI(cfg *config.Config, timing startupTiming) int {
	return runGUIWithProfile(cfg, timing, runtimeprofile.Profile{})
}

func runInstanceGUI(cfg *config.Config, timing startupTiming, args cmd.BrowseArgs) int {
	profile, err := bootstrap.ResolveRuntimeProfile(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dumber: resolve runtime profile: %v\n", err)
		return 1
	}
	if args.Profile != "" {
		profile, err = bootstrap.NewBrowserProfile(cfg, args.Profile)
	} else if args.Ephemeral {
		profile, err = bootstrap.NewEphemeralBrowserProfile(cfg)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "dumber: %v\n", err)
		return 1
	}
	if profile.Engine != config.EngineTypeCEF {
		fmt.Fprintln(os.Stderr, "dumber: --instance requires the CEF engine")
		return 1
	}
	browserLaunchRelay = desktop.NewBrowserLaunchRelay(profile.IPC)
	startupURL := domainurl.ResolveBrowserStartupURL(args.URL, cfg.Workspace.StartupURL)
	freshWindow := os.Getenv(desktop.FreshWindowLaunchEnvVar) == "1"
	if freshWindow {
		_ = os.Unsetenv(desktop.FreshWindowLaunchEnvVar)
	}
	instanceName := args.Instance
	// The elected first launch owns the shared profile host. Its initial browser
	// window is registered for the instance after GTK activation below.
	initialURL = startupURL
	restoreSessionID = os.Getenv(desktop.RestoreSessionEnvVar)
	if err := os.Setenv("DUMBER_INITIAL_INSTANCE", instanceName); err != nil {
		fmt.Fprintf(os.Stderr, "dumber: set initial instance: %v\n", err)
		return 1
	}
	defer func() { _ = os.Unsetenv("DUMBER_INITIAL_INSTANCE") }()
	os.Args = os.Args[:1]
	var code int
	var launchErr error
	run := func() int { return runGUIWithProfile(cfg, timing, profile) }
	if restoreSessionID != "" {
		code, launchErr = bootstrap.DeliverRestoreOrRunWithInstanceRelay(
			context.Background(), profile, browserLaunchRelay, entity.SessionID(restoreSessionID), run,
		)
	} else {
		code, launchErr = bootstrap.DeliverOrRunWithInstanceRelay(
			context.Background(), profile, browserLaunchRelay, instanceName, startupURL, freshWindow, run,
		)
	}

	if launchErr != nil && (restoreSessionID != "" || !errors.Is(launchErr, desktop.ErrBrowserLaunchRelayUnconfirmed)) {
		fmt.Fprintf(os.Stderr, "dumber: start or deliver to CEF profile host: %v\n", launchErr)
	}
	if args.Ephemeral {
		if removeErr := os.RemoveAll(profile.InstanceRoot); removeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to remove ephemeral browser profile: %v\n", removeErr)
		}
	}
	return code
}

// Return rather than os.Exit so the named IPC reservation is released on failure.
func reportGUIStackError(log *zerolog.Logger, err error) int {
	log.Error().Err(err).Msg("failed to initialize database/webkit")
	return 1
}

//nolint:funlen // Startup orchestration is intentionally linear to preserve cleanup ordering.
func runGUIWithProfile(cfg *config.Config, timing startupTiming, profile runtimeprofile.Profile) int {
	bootstrap.ApplyGTKIMModuleFallbackDefault(os.Stderr)

	runtime.LockOSThread()
	component.SetSkeletonVersion(version)
	timer := bootstrap.NewStartupTimer()

	if cfg == nil {
		cfg = initConfig()
		timing.configComplete = time.Now()
		configureBrowserLaunchRelay(cfg)
	}
	timer.Mark("config")

	ctx := initStartupContext(cfg)
	crashOutputCleanup, crashOutputErr := bootstrap.EnableCrashOutput(bootstrap.ResolveLogDir(cfg))
	if crashOutputErr != nil {
		logging.FromContext(ctx).Warn().Err(crashOutputErr).Msg("failed to enable crash output file")
	}
	defer crashOutputCleanup()
	activateCEFStartupTraceForGUI(cfg, timing, logging.FromContext(ctx), infracef.ActivateStartupTrace)
	applyCEFRenderStackDefault(ctx, cfg)
	timer.Mark("logger")
	bootstrapLog := logging.FromContext(ctx)

	initResult, err := runParallelInitPhase(ctx, cfg, profile)
	if err != nil {
		return 1
	}
	timer.MarkDuration("parallel_phase", initResult.Duration)

	preInitializeAdwaitaForCEF(cfg, initResult, func() {
		logging.FromContext(ctx).Info().Msg("pre-initializing libadwaita before CEF multi-threaded loop")
		ui.EnsureAdwaitaInitialized()
	})

	needsEagerDB := restoreSessionID != "" || cfg.Session.AutoRestore

	engine, repos, dbCleanup, err := initStackAndRepos(ctx, cfg, initResult, needsEagerDB)
	if err != nil {
		return reportGUIStackError(bootstrapLog, err)
	}
	if dbCleanup != nil {
		defer dbCleanup()
	}
	timer.Mark("db_webkit_parallel")

	ctx, browserSession, sessionCleanup, err := initBrowserSession(ctx, cfg, repos)
	if err != nil {
		return reportBrowserSessionStartupError(bootstrapLog, err)
	}
	defer sessionCleanup()
	bootstrap.LogResolvedTheme(ctx, initResult.ResolvedTheme)
	timer.Mark("session")

	log := logging.FromContext(ctx)
	stopWatch := runtimewatch.Start(ctx, runtimewatch.ConfigFromEnv(os.Getenv), log)
	defer stopWatch()
	logCoreDumpLimits(ctx)

	engine.SetHandlerContext(ctx)

	useCases := createUseCases(ctx, repos, cfg)
	defer useCases.Close()
	if needsEagerDB {
		handleAutoRestore(ctx, cfg, useCases, browserSession.Session.ID)
	}

	idleInhibitor := idle.NewPortalInhibitor(ctx)
	defer closeIdleInhibitor(idleInhibitor)
	timer.Mark("use_cases")

	app, err := buildAndConfigureApp(ctx, cfg, initResult, engine, repos, useCases, idleInhibitor, browserSession)
	if err != nil {
		log.Error().Err(err).Msg("failed to create application")
		return 1
	}
	// Latch the bounded-residency timeout once at startup.
	ui.LatchResidencyTimeoutForApp(app, cfg.Engine.CEF.IdleRuntimeTimeoutMs, initResult.RuntimeProfile.AllowsIdleRuntime())
	setAlreadyRunningRelaunchHandler(engine, app, ctx, log)
	timer.Mark("ui_deps")
	timer.Log(ctx)

	setupSignalHandler(ctx, app)

	return app.Run(ctx, os.Args)
}

func runStandaloneOmnibox() int {
	maybeReexecStandaloneOmniboxWithLayerShell()

	bootstrap.ApplyGTKIMModuleFallbackDefault(os.Stderr)
	runtime.LockOSThread()
	component.SetSkeletonVersion(version)

	cfg := initConfig()
	configureBrowserLaunchRelay(cfg)
	ctx := initStartupContext(cfg)
	applyCEFRenderStackDefault(ctx, cfg)

	initResult, err := runParallelInitPhase(ctx, cfg, runtimeprofile.Profile{})
	if err != nil {
		return 1
	}

	preInitializeAdwaitaForCEF(cfg, initResult, ui.EnsureAdwaitaInitialized)

	// Standalone omnibox intentionally skips browser-engine initialization.
	// When the main browser is already running under CEF, spinning up another CEF
	// engine for the omnibox process triggers Chromium's already-running-app
	// relaunch path and can turn the `omnibox` subcommand into a bogus browser
	// URL (`omnibox/`). The standalone omnibox only needs repos/use cases/theme;
	// actual browser navigation is handed off via LaunchBrowserURL.
	repos, dbCleanup, err := initStandaloneOmniboxRepos()
	if err != nil {
		logging.FromContext(ctx).Error().Err(err).Msg("failed to initialize standalone omnibox repositories")
		return 1
	}
	if dbCleanup != nil {
		defer dbCleanup()
	}

	useCases := createUseCases(ctx, repos, cfg)
	defer useCases.Close()
	uiDeps, err := buildUIDependencies(
		ctx,
		cfg,
		initResult.RuntimeProfile,
		initResult.ThemeManager,
		initResult.ResolveThemeUC,
		initResult.ExternalThemeSource,
		initResult.ExternalThemeWatcher,
		initResult.ColorResolver,
		initResult.AdwaitaDetector,
		nil,
		repos,
		useCases,
		nil,
		nil,
		nil,
	)
	if err != nil {
		logging.FromContext(ctx).Error().Err(err).Msg("failed to initialize standalone omnibox UI dependencies")
		return 1
	}
	runtimeCfg := ui.NewStandaloneOmniboxRuntime(ctx, uiDeps, nil)

	return ui.RunStandaloneOmnibox(ctx, runtimeCfg)
}

func applyCEFRenderStackDefault(ctx context.Context, cfg *config.Config) {
	if cfg == nil || cfg.Engine.ResolveEngineType() != config.EngineTypeCEF {
		return
	}
	logger := logging.NewPortLogger(ctx)
	infracef.ApplyConfiguredRenderStackEnvironment(string(cfg.Engine.CEF.CEFRenderStack()), logger)
	infracef.ApplyDefaultHardwareDecodeEnvironment(ctx, infracef.HardwareDecodeEnvironmentOptions{
		EngineType:               cfg.Engine.ResolveEngineType(),
		HardwareDecodingDisabled: cfg.Media.HardwareDecodingMode == config.HardwareDecodingDisable,
		RenderingEnvManager:      renderenv.NewManager(),
		Logger:                   logger,
	})
}

func preInitializeAdwaitaForCEF(cfg *config.Config, initResult *bootstrap.ParallelInitResult, initAdwaita func()) {
	if cfg == nil || initResult == nil || initAdwaita == nil {
		return
	}
	if cfg.Engine.ResolveEngineType() != config.EngineTypeCEF {
		return
	}

	initAdwaita()
	if initResult.AdwaitaDetector != nil {
		initResult.AdwaitaDetector.MarkAvailable()
	}
}

// omniboxCombinedLaunchEnvironment reports whether argv selects the
// standalone omnibox outside a classified CEF helper subprocess. CEF helpers
// keep safety-only handling and the early helper routing below; they are
// excluded from omnibox preload handling.
func omniboxCombinedLaunchEnvironment(args []string) bool {
	if isCEFSubprocess(args) {
		return false
	}
	mode, _ := launchModeFromArgs(args)
	return mode == launchModeStandaloneOmnibox
}

// ensureOmniboxLaunchEnvironment computes safety (GODEBUG) and layer-shell
// preload (LD_PRELOAD) changes together and applies at most one self-exec.
// A safety-required exec failure is fatal; a preload-only exec failure keeps
// the existing best-effort behavior and continues without preload.
func ensureOmniboxLaunchEnvironment() error {
	if isCEFSubprocess(os.Args) {
		return ensureRuntimeSafety()
	}
	environ, safetyChange := process.MergeRuntimeSafety(os.Environ())
	envMap := environSliceToMap(environ)
	preloadChange := false
	if bootstrap.ShouldPreloadLayerShell(envMap) {
		if libraryPath := bootstrap.LayerShellLibraryPath(); libraryPath != "" {
			envMap = bootstrap.LayerShellPreloadEnv(envMap, libraryPath)
			environ = environMapToSlice(envMap)
			preloadChange = true
		}
	}
	if !safetyChange && !preloadChange {
		return nil
	}
	execPath, err := resolveCurrentExecutable(os.Executable)
	if err != nil {
		if safetyChange {
			return fmt.Errorf("resolve executable for launch environment re-exec: %w", err)
		}
		_, _ = fmt.Fprintf(os.Stderr, "Failed to resolve standalone omnibox executable path: %v\n", err)
		return nil
	}
	// #nosec G702 -- execPath comes from os.Executable(), not user input.
	if err := syscall.Exec(execPath, os.Args, environ); err != nil {
		if safetyChange {
			return fmt.Errorf("launch environment re-exec: %w", err)
		}
		_, _ = fmt.Fprintf(os.Stderr, "Failed to re-exec standalone omnibox with layer-shell preload: %v\n", err)
		return nil
	}
	return nil
}

func environSliceToMap(environ []string) map[string]string {
	env := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		env[key] = value
	}
	return env
}

func environMapToSlice(env map[string]string) []string {
	envSlice := make([]string, 0, len(env))
	for key, value := range env {
		envSlice = append(envSlice, key+"="+value)
	}
	return envSlice
}

func maybeReexecStandaloneOmniboxWithLayerShell() {
	// Classified CEF helpers never take the omnibox preload path; early
	// helper routing in main owns those processes.
	if isCEFSubprocess(os.Args) {
		return
	}
	env := bootstrap.CurrentEnvMap()
	if !bootstrap.ShouldPreloadLayerShell(env) {
		return
	}

	libraryPath := bootstrap.LayerShellLibraryPath()
	if libraryPath == "" {
		return
	}

	env = bootstrap.LayerShellPreloadEnv(env, libraryPath)
	envSlice := make([]string, 0, len(env))
	for key, value := range env {
		envSlice = append(envSlice, key+"="+value)
	}

	execPath, err := resolveCurrentExecutable(os.Executable)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to resolve standalone omnibox executable path: %v\n", err)
		return
	}

	// #nosec G702 -- execPath comes from os.Executable(), not user input; this re-execs the current binary with adjusted preload env.
	if err := syscall.Exec(execPath, os.Args, envSlice); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to re-exec standalone omnibox with layer-shell preload: %v\n", err)
		return
	}
}

func resolveCurrentExecutable(executable func() (string, error)) (string, error) {
	return executable()
}

func activateCEFStartupTraceForGUI(
	cfg *config.Config,
	timing startupTiming,
	logger *zerolog.Logger,
	activate func(time.Time, time.Time, *zerolog.Logger),
) {
	if cfg == nil || cfg.Engine.ResolveEngineType() != config.EngineTypeCEF {
		return
	}
	activate(timing.processEntry, timing.configComplete, logger)
}

func runParallelInitPhase(ctx context.Context, cfg *config.Config, profile runtimeprofile.Profile) (*bootstrap.ParallelInitResult, error) {
	initResult, err := bootstrap.RunParallelInit(bootstrap.ParallelInitInput{
		Ctx:            ctx,
		Config:         cfg,
		RuntimeProfile: profile,
	})
	if err != nil {
		return nil, reportParallelInitError(ctx, err)
	}
	return initResult, nil
}

func reportBrowserSessionStartupError(log *zerolog.Logger, err error) int {
	if err == nil {
		return 0
	}
	log.Error().Err(err).Msg("failed to start session")
	return 1
}

func initBrowserSession(
	ctx context.Context,
	cfg *config.Config,
	repos *repositories,
) (context.Context, *bootstrap.BrowserSession, func(), error) {
	deferPersist := restoreSessionID == "" && !cfg.Session.AutoRestore
	browserSession, sessionCtx, err := bootstrap.StartBrowserSession(ctx, cfg, repos.session, deferPersist)
	if err != nil {
		return ctx, nil, nil, err
	}
	cleanup := func() {
		_ = browserSession.End(sessionCtx)
		if browserSession.LogCleanup != nil {
			browserSession.LogCleanup()
		}
	}
	return sessionCtx, browserSession, cleanup, nil
}

func closeIdleInhibitor(inhibitor port.IdleInhibitor) {
	if inhibitor != nil {
		_ = inhibitor.Close()
	}
}

func buildAndConfigureApp(
	ctx context.Context,
	cfg *config.Config,
	initResult *bootstrap.ParallelInitResult,
	engine port.Engine,
	repos *repositories,
	useCases *useCases,
	idleInhibitor port.IdleInhibitor,
	browserSession *bootstrap.BrowserSession,
) (*ui.App, error) {
	uiDeps, err := buildUIDependencies(
		ctx, cfg, initResult.RuntimeProfile, initResult.ThemeManager,
		initResult.ResolveThemeUC, initResult.ExternalThemeSource,
		initResult.ExternalThemeWatcher, initResult.ColorResolver, initResult.AdwaitaDetector,
		engine, repos, useCases, idleInhibitor, browserSession.Lifecycle, browserSession.CrashReports(),
	)
	if err != nil {
		return nil, err
	}
	uiDeps.SessionWindows = browserSession.Lifecycle
	uiDeps.ReopenRestoreUC = usecase.NewRestoreReopenedSessionUseCase(
		browserSession.Lifecycle, browserSession.Lifecycle, useCases.lastRestorable)
	configureDeferredInit(uiDeps, cfg, browserSession)
	if initResult.RuntimeProfile.InstanceRoot != "" {
		uiDeps.ApplicationID = ui.AppID + ".instance." + initResult.RuntimeProfile.InstanceAppIDSuffix
	}
	return ui.New(uiDeps)
}

func initStartupContext(cfg *config.Config) context.Context {
	deps.ApplyPrefixEnv(cfg.Engine.WebKit.Prefix)
	bootstrapLogger := logging.NewFromConfigValuesWithTimeFormat(
		cfg.Logging.Level,
		cfg.Logging.Format,
		logging.ConsoleTimeFormat,
	)
	bootstrapLogger.Info().
		Str("version", version).
		Str("commit", commit).
		Str("build_date", buildDate).
		Msg("starting dumber")
	ctx := logging.WithContext(context.Background(), bootstrapLogger)
	return ctx
}

func initStackAndRepos(
	ctx context.Context,
	cfg *config.Config,
	initResult *bootstrap.ParallelInitResult,
	needsEagerDB bool,
) (port.Engine, *repositories, func(), error) {
	if needsEagerDB {
		// Parallel phase 2: Database + engine initialize concurrently
		dbEngine, err := bootstrap.RunParallelDBEngine(bootstrap.ParallelDBEngineInput{
			Ctx:                 ctx,
			Config:              cfg,
			RuntimeProfile:      initResult.RuntimeProfile,
			ThemeManager:        initResult.ThemeManager,
			ExternalThemeSource: initResult.ExternalThemeSource,
			ColorResolver:       initResult.ColorResolver,
		})
		if err != nil {
			return nil, nil, nil, err
		}
		return dbEngine.Engine, createRepositories(dbEngine.DB), dbEngine.DBCleanup, nil
	}

	log := logging.FromContext(ctx)

	// Non-restore browser startup uses the same lazy provider throughout:
	// create it before engine initialization and warm it in an owned
	// background task so slow database initialization overlaps CEF startup
	// instead of blocking the GTK main context on first access. The detached
	// warmup context preserves values without letting shutdown cancellation
	// poison the cached initialization result; Close waits for the warmup to
	// settle before releasing the connection.
	lazyDB, err := bootstrap.CreateLazyDatabase()
	if err != nil {
		return nil, nil, nil, err
	}
	lazyDB.Warmup(context.WithoutCancel(ctx))

	engine, err := bootstrap.BuildEngine(bootstrap.EngineInput{
		Ctx:                 ctx,
		Config:              cfg,
		RuntimeProfile:      initResult.RuntimeProfile,
		ThemeManager:        initResult.ThemeManager,
		ExternalThemeSource: initResult.ExternalThemeSource,
		ColorResolver:       initResult.ColorResolver,
		Logger:              *log,
	})
	if err != nil {
		_ = lazyDB.Close()
		return nil, nil, nil, err
	}

	dbCleanup := func() { _ = lazyDB.Close() }
	return engine, createLazyRepositories(lazyDB), dbCleanup, nil
}

func initStandaloneOmniboxRepos() (*repositories, func(), error) {
	lazyDB, err := bootstrap.CreateLazyDatabase()
	if err != nil {
		return nil, nil, err
	}
	dbCleanup := func() { _ = lazyDB.Close() }
	return createLazyRepositories(lazyDB), dbCleanup, nil
}

func configureDeferredInit(
	uiDeps *ui.Dependencies,
	cfg *config.Config,
	session *bootstrap.BrowserSession,
) {
	if uiDeps == nil {
		return
	}

	// If session was already persisted (not deferred), mark snapshot service ready immediately
	// via callback that will be set by the app after initialization
	sessionAlreadyPersisted := session == nil || session.Persist == nil

	uiDeps.OnFirstWebViewShown = func(cbCtx context.Context) {
		logger := logging.FromContext(cbCtx)
		bgCtx := logging.WithContext(context.Background(), *logger)
		go func() {
			result := bootstrap.RunDeferredInit(bootstrap.DeferredInitInput{
				Ctx:    bgCtx,
				Config: cfg,
			})
			logDeferredInitResults(bgCtx, result)
		}()

		if sessionAlreadyPersisted {
			// Session was persisted eagerly, notify immediately
			if uiDeps.OnSessionPersisted != nil {
				uiDeps.OnSessionPersisted(session.Session.ID)
			}
		} else if session.Persist != nil {
			// Session persist is deferred, notify after it completes
			go func() {
				if persistErr := session.Persist(bgCtx); persistErr != nil {
					logger.Error().Err(persistErr).Msg("deferred session persistence failed")
				} else {
					if uiDeps.OnCrashReportsDetected != nil {
						if reports := session.CrashReports(); len(reports) > 0 {
							uiDeps.OnCrashReportsDetected(reports)
						}
					}
					if uiDeps.OnSessionPersisted != nil {
						uiDeps.OnSessionPersisted(session.Session.ID)
					}
				}
			}()
		}
	}
}

func initConfig() *config.Config {
	if err := config.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize configuration: %v\n", err)
		os.Exit(1)
	}
	return config.Get()
}

func reportParallelInitError(ctx context.Context, err error) error {
	log := logging.FromContext(ctx)
	if runtimeErr, ok := err.(*bootstrap.RuntimeRequirementsError); ok {
		runtimeErr.LogDetails(ctx)
		log.Error().Err(runtimeErr).
			Str("hint", "Run: dumber doctor (and set runtime.prefix for /opt installs)").
			Msg("runtime requirements not met")
		return err
	}
	log.Error().Err(err).Msg("initialization failed")
	return err
}

func logDeferredInitResults(ctx context.Context, result bootstrap.DeferredInitResult) {
	log := logging.FromContext(ctx)
	if result.RuntimeErr != nil {
		if runtimeErr, ok := result.RuntimeErr.(*bootstrap.RuntimeRequirementsError); ok {
			runtimeErr.LogDetails(ctx)
			log.Warn().Err(runtimeErr).
				Str("hint", "Run: dumber doctor (and set runtime.prefix for /opt installs)").
				Msg("runtime requirements not met")
		} else {
			log.Warn().Err(result.RuntimeErr).Msg("runtime requirements check failed")
		}
	}
	if result.MediaErr != nil {
		log.Warn().Err(result.MediaErr).Msg("media check failed")
	}
	log.Debug().Dur("duration", result.Duration).Msg("deferred init complete")
}

func handleAutoRestore(
	ctx context.Context,
	cfg *config.Config,
	uc *useCases,
	currentSessionID entity.SessionID,
) {
	if !cfg.Session.AutoRestore || restoreSessionID != "" {
		return
	}
	log := logging.FromContext(ctx)
	out, err := uc.lastRestorable.Execute(ctx, usecase.GetLastRestorableSessionInput{
		ExcludeSessionID: currentSessionID,
	})
	if err != nil {
		log.Warn().Err(err).Msg("auto-restore: failed to find restorable session")
		return
	}
	if out.SessionID != "" {
		restoreSessionID = string(out.SessionID)
		log.Info().
			Str("session_id", restoreSessionID).
			Int("tabs", len(out.State.Tabs)).
			Msg("auto-restore: found last session")
	}
}

func setupSignalHandler(ctx context.Context, app *ui.App) {
	log := logging.FromContext(ctx)
	// SIGHUP has its own channel: signal.Notify drops signals when a channel is
	// full, so a burst of them must not take the place of a SIGTERM.
	terminate := make(chan os.Signal, 2)
	hangup := make(chan os.Signal, 1)
	signal.Notify(terminate, os.Interrupt, syscall.SIGTERM)
	// Closing the launching terminal quits gracefully too, unless the process
	// was started with SIGHUP ignored (nohup).
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(hangup, syscall.SIGHUP)
	}
	go handleTermination(terminate, hangup,
		func(sig os.Signal) {
			log.Info().Str("signal", sig.String()).Msg("received interrupt, quitting gracefully")
			app.Quit()
		},
		func(sig os.Signal) {
			log.Warn().Str("signal", sig.String()).Msg("received second interrupt, forcing exit")
			signal.Stop(terminate)
			os.Exit(1)
		},
	)
}

// handleTermination calls quit on the first signal, then force on the next one
// from terminate. A hangup can start the quit but never force it: closing a
// terminal under an interactive shell delivers SIGHUP twice.
//
// It keeps listening after quit so a second Ctrl+C doesn't go to the default
// handler (immediate process kill) before GTK shutdown + CEF cleanup can finish.
func handleTermination(terminate, hangup <-chan os.Signal, quit, force func(os.Signal)) {
	select {
	case sig := <-terminate:
		quit(sig)
	case sig := <-hangup:
		quit(sig)
	}
	force(<-terminate)
}

// repositories groups infrastructure layer repository implementations.
type repositories struct {
	history      repository.HistoryRepository
	favorite     repository.FavoriteRepository
	tag          repository.TagRepository
	zoom         repository.ZoomRepository
	permission   port.PermissionRepository
	session      repository.SessionRepository
	sessionState repository.SessionStateRepository
	faviconRepo  port.FaviconRepository
}

func createRepositories(db *sql.DB) *repositories {
	return &repositories{
		history:      sqlite.NewHistoryRepository(db),
		favorite:     sqlite.NewFavoriteRepository(db),
		tag:          sqlite.NewTagRepository(db),
		zoom:         sqlite.NewZoomRepository(db),
		permission:   sqlite.NewPermissionRepository(db),
		session:      sqlite.NewSessionRepository(db),
		sessionState: sqlite.NewSessionStateRepository(db),
		faviconRepo:  sqlite.NewFaviconRepository(db),
	}
}

func createLazyRepositories(provider port.DatabaseProvider) *repositories {
	return &repositories{
		history:      sqlite.NewLazyHistoryRepository(provider),
		favorite:     sqlite.NewLazyFavoriteRepository(provider),
		tag:          sqlite.NewLazyTagRepository(provider),
		zoom:         sqlite.NewLazyZoomRepository(provider),
		permission:   sqlite.NewLazyPermissionRepository(provider),
		session:      sqlite.NewLazySessionRepository(provider),
		sessionState: sqlite.NewLazySessionStateRepository(provider),
		faviconRepo:  sqlite.NewLazyFaviconRepository(provider),
	}
}

// useCases groups application layer use case implementations.
type useCases struct {
	tabs            *usecase.ManageTabsUseCase
	panes           *usecase.ManagePanesUseCase
	history         *usecase.SearchHistoryUseCase
	favorites       *usecase.ManageFavoritesUseCase
	zoom            *usecase.ManageZoomUseCase
	permission      *usecase.HandlePermissionUseCase
	navigate        *usecase.NavigateUseCase
	historyRecorder *usecase.HistoryRecorderUseCase
	copyURL         *usecase.CopyURLUseCase
	snapshot        *usecase.SnapshotSessionUseCase
	lastRestorable  *usecase.GetLastRestorableSessionUseCase
	checkUpdate     *usecase.CheckUpdateUseCase
	applyUpdate     *usecase.ApplyUpdateUseCase
	clipboard       port.Clipboard
	favicon         *infrafavicon.Service
	faviconUC       *usecase.FaviconUseCase
}

func (uc *useCases) Close() {
	if uc == nil {
		return
	}
	if uc.faviconUC != nil {
		uc.faviconUC.Close()
	}
	if uc.historyRecorder == nil {
		return
	}
	uc.historyRecorder.Close()
}

func createUseCases(ctx context.Context, repos *repositories, cfg *config.Config) *useCases {
	const idAlphabetSize = 26
	idCounter := uint64(0)
	idGenerator := func() string {
		idCounter++
		return fmt.Sprintf("%c%d", 'a'+rune(idCounter%idAlphabetSize), idCounter/idAlphabetSize)
	}

	clipboardAdapter := clipboard.New()
	faviconCacheDir, _ := config.GetFaviconCacheDir()
	faviconService := infrafavicon.NewService(faviconCacheDir)
	var faviconUC *usecase.FaviconUseCase
	if repos.faviconRepo != nil {
		faviconUC = usecase.NewFaviconUseCase(usecase.FaviconDeps{
			Repository: repos.faviconRepo,
			BlobStore:  infrafavicon.NewBlobStoreFromCache(faviconService.Cache()),
			Converter:  infrafavicon.NewImageConverter(),
			Fetcher:    infrafavicon.NewFetcher(),
			Scheduler:  infrafavicon.NewRefreshScheduler(),
			// Owned lifetime: the use case derives a cancelable scope
			// for background refresh, aborted by Close on shutdown.
			Background: ctx,
		})
	}
	xdgDirs, _ := config.GetXDGDirs()
	stateDir, _ := config.GetStateDir()
	defaultZoom := cfg.DefaultWebpageZoom
	zoomCache := cache.NewLRU[string, *entity.ZoomLevel](cfg.Engine.ZoomCacheSize)

	buildInfo := build.Info{
		Version:   version,
		Commit:    commit,
		BuildDate: buildDate,
		GoVersion: runtime.Version(),
	}
	updateChecker := updater.NewGitHubChecker()
	updateDownloader := updater.NewGitHubDownloader()
	updateApplier := updater.NewApplier(stateDir)
	localPaths := filesystem.New()

	// Permission use case will be initialized later with dialog presenter
	permissionUC := usecase.NewHandlePermissionUseCase(repos.permission, nil, logging.FromContext)
	historyUC := usecase.NewSearchHistoryUseCase(repos.history)
	historyRecorderUC := usecase.NewHistoryRecorderUseCase(repos.history, nil)
	// App setup passes HistoryRecorderUC into NavigationCoordinatorWithHistoryRecorder
	// so LoadCommitted callbacks record history through NavigationCoordinator.RecordHistory.
	historyUC.SetHistoryMutationCoordinator(historyRecorderUC)

	return &useCases{
		tabs:            usecase.NewManageTabsUseCase(idGenerator, localPaths),
		panes:           usecase.NewManagePanesUseCase(idGenerator, localPaths),
		history:         historyUC,
		favorites:       usecase.NewManageFavoritesUseCase(repos.favorite, repos.tag),
		zoom:            usecase.NewManageZoomUseCase(repos.zoom, defaultZoom, zoomCache),
		permission:      permissionUC,
		navigate:        usecase.NewNavigateUseCase(defaultZoom),
		historyRecorder: historyRecorderUC,
		copyURL:         usecase.NewCopyURLUseCase(clipboardAdapter),
		snapshot:        usecase.NewSnapshotSessionUseCase(repos.sessionState),
		lastRestorable:  usecase.NewGetLastRestorableSessionUseCase(repos.session, repos.sessionState),
		checkUpdate:     usecase.NewCheckUpdateUseCase(updateChecker, updateApplier, buildInfo),
		applyUpdate:     usecase.NewApplyUpdateUseCase(updateDownloader, updateApplier, xdgDirs.CacheHome),
		clipboard:       clipboardAdapter,
		favicon:         faviconService,
		faviconUC:       faviconUC,
	}
}

// isCEFSubprocess returns true when argv begins with a Chromium helper-process
// --type flag, indicating this process was spawned by CEF as a renderer, GPU,
// or utility subprocess.
func isCEFSubprocess(args []string) bool {
	if len(args) < 2 {
		return false
	}

	if after, ok := strings.CutPrefix(args[1], "--type="); ok {
		value := after
		return value != "" && !strings.HasPrefix(value, "-")
	}

	return args[1] == "--type" &&
		len(args) > 2 &&
		args[2] != "" &&
		!strings.HasPrefix(args[2], "-")
}

func faviconResolver(uc *useCases) port.FaviconResolver {
	if uc == nil || uc.faviconUC == nil {
		return nil
	}
	return uc.faviconUC
}

func legacyFaviconService(uc *useCases) port.FaviconService {
	if uc == nil || uc.faviconUC != nil {
		return nil
	}
	return uc.favicon
}

// homeSitesHistory avoids passing a typed nil use case as an interface.
func homeSitesHistory(uc *useCases) port.HomeSitesHistory {
	if uc == nil || uc.history == nil {
		return nil
	}
	return uc.history
}

func buildUIDependencies(
	ctx context.Context,
	cfg *config.Config,
	runtimeProfile runtimeprofile.Profile,
	themeManager *theme.Manager,
	resolveThemeUC *usecase.ResolveThemeUseCase,
	externalThemeSource port.ConfigurableExternalThemeSource,
	externalThemeWatcher port.ExternalThemeWatcher,
	colorResolver port.ColorSchemeResolver,
	adwaitaDetector port.ToolkitAvailabilityNotifier,
	engine port.Engine,
	repos *repositories,
	uc *useCases,
	idleInhibitor port.IdleInhibitor,
	currentSession port.CurrentSessionProvider,
	startupCrashReports []string,
) (*ui.Dependencies, error) {
	var filterManager port.FilterManager
	if fmp, ok := engine.(port.FilterManagerProvider); ok {
		filterManager = fmp.InternalFilterManager()
	}

	handlerDeps, err := bootstrap.BuildHandlerDeps(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to build handler deps: %w", err)
	}

	focusProvider := textinput.NewFocusProvider()
	browserLauncher := desktop.NewBrowserLauncher(browserLaunchRelay)
	runtimeConfig := bootstrap.NewRuntimeConfigProvider(cfg, config.GetManager())
	localPaths := filesystem.New()

	var (
		systemViewUserStyle   port.SystemViewUserStyle
		systemViewFileWatcher port.SystemViewFileWatcher
	)
	if configDir, dirErr := config.GetConfigDir(); dirErr != nil {
		logging.FromContext(ctx).Warn().Err(dirErr).Msg("system view user files disabled: no config dir")
	} else {
		systemViewUserStyle = systemviewfiles.NewUserStyle(configDir)
		systemViewFileWatcher = systemviewfiles.NewWatcher(configDir)
		homeConfig := homeconfig.New(configDir)
		homeIcons := wireHomeIcons(ctx, engine, homeConfig, configDir)
		handlerDeps.Home = usecase.NewHomeUseCase(usecase.HomeDeps{
			Source:       homeConfig,
			Runtime:      runtimeConfig,
			History:      homeSitesHistory(uc),
			Opener:       desktop.FileOpener{},
			HTTP:         homehttp.New(),
			Status:       homehttp.NewProber(),
			Templates:    homehtml.Renderer{},
			LookupEnv:    os.LookupEnv,
			IconVersions: homeIcons,
			EmbedOrigins: homeEmbedOriginSetter(engine),
		})
	}

	uiDeps := &ui.Dependencies{
		Ctx:                   ctx,
		RuntimeConfig:         runtimeConfig,
		InitialURL:            initialURL,
		RestoreSessionID:      restoreSessionID,
		StartupCrashReports:   startupCrashReports,
		Theme:                 themeManager,
		ResolveThemeUC:        resolveThemeUC,
		ExternalThemeSource:   externalThemeSource,
		ExternalThemeWatcher:  externalThemeWatcher,
		ColorResolver:         colorResolver,
		AdwaitaDetector:       adwaitaDetector,
		SystemViewUserStyle:   systemViewUserStyle,
		SystemViewFileWatcher: systemViewFileWatcher,
		XDG: xdg.New(
			runtimeProfile.Mode == runtimeprofile.ModeDev,
			bootstrap.ResolveXDGRuntimeDir(runtimeProfile),
		),
		Engine:                    engine,
		FilterManager:             filterManager,
		HistoryRepo:               repos.history,
		FavoriteRepo:              repos.favorite,
		ZoomRepo:                  repos.zoom,
		PermissionRepo:            repos.permission,
		TabsUC:                    uc.tabs,
		PanesUC:                   uc.panes,
		HistoryUC:                 uc.history,
		FavoritesUC:               uc.favorites,
		ZoomUC:                    uc.zoom,
		PermissionUC:              uc.permission,
		NavigateUC:                uc.navigate,
		HistoryRecorderUC:         uc.historyRecorder,
		CopyURLUC:                 uc.copyURL,
		Clipboard:                 uc.clipboard,
		FaviconService:            legacyFaviconService(uc),
		FaviconResolver:           faviconResolver(uc),
		SystemviewFaviconResolver: faviconResolver(uc),
		FaviconAdapterConfig: adapter.FaviconAdapterConfig{
			IsInternalURL:      infrafavicon.IsInternalURL,
			InternalDomain:     infrafavicon.InternalDomain,
			NormalizedIconSize: infrafavicon.NormalizedIconSize,
			GetLogoBytes:       infrafavicon.GetLogoBytes,
		},
		IdleInhibitor:    idleInhibitor,
		SessionRepo:      repos.session,
		SessionStateRepo: repos.sessionState,
		CurrentSession:   currentSession,
		SnapshotUC:       uc.snapshot,
		SnapshotServiceFactory: func(provider port.WindowStateProvider, intervalMs int) port.SnapshotService {
			return snapshot.NewService(uc.snapshot, provider, intervalMs)
		},
		CheckUpdateUC:       uc.checkUpdate,
		ApplyUpdateUC:       uc.applyUpdate,
		FileSystem:          localPaths,
		LocalPathResolver:   localPaths,
		AccentFocusProvider: focusProvider,
		NewGTKEntryTarget: func(entry *gtk.SearchEntry) port.TextInputTarget {
			return textinput.NewGTKEntryTarget(entry)
		},
		LaunchExternalURL: desktop.LaunchExternalURL,
		LaunchBrowserURL: func(navCtx context.Context, uri string) error {
			return launchStandaloneBrowserURL(navCtx, browserLauncher.LaunchFreshWindowURL, uri)
		},
		BrowserLaunchRelay: browserLaunchRelay,
		MigrationChecker:   config.NewMigrator(),
		HandlerDeps:        *handlerDeps,
	}

	return uiDeps, nil
}
