package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"bnema.dev/dumber/internal/application/port/mocks"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/bootstrap"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
	"bnema.dev/dumber/internal/infrastructure/colorscheme"
	"bnema.dev/dumber/internal/infrastructure/config"
	"bnema.dev/dumber/internal/infrastructure/desktop"
	"bnema.dev/dumber/internal/ui"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestReportParallelInitErrorReturnsFailureToCaller(t *testing.T) {
	failure := errors.New("parallel init failed")
	if got := reportParallelInitError(context.Background(), failure); !errors.Is(got, failure) {
		t.Fatalf("reportParallelInitError() = %v, want original failure", got)
	}
}

func TestLaunchModeFromArgs_InstanceBrowse(t *testing.T) {
	for _, args := range [][]string{
		{"dumber", "browse", "--instance", "work", "https://example.com"},
		{"dumber", "browse", "https://example.com", "--instance", "work"},
	} {
		mode, url := launchModeFromArgs(args)
		if mode != launchModeBrowse || url != "https://example.com" {
			t.Fatalf("unexpected instance launch: %s %q", mode, url)
		}
	}
	mode, _ := launchModeFromArgs([]string{"dumber", "browse", "--instance", "work", "--help"})
	if mode != launchModeCLI {
		t.Fatal("instance help must go through Cobra")
	}
}

func TestLaunchModeFromArgs_DetectsStandaloneOmnibox(t *testing.T) {
	mode, _ := launchModeFromArgs([]string{"dumber", "omnibox"})
	if mode != launchModeStandaloneOmnibox {
		t.Fatalf("expected standalone omnibox mode, got %q", mode)
	}
}

func TestLaunchModeFromArgs_DetectsBrowseURL(t *testing.T) {
	mode, browseURL := launchModeFromArgs([]string{"dumber", "browse", "https://example.com"})
	if mode != launchModeBrowse {
		t.Fatalf("expected browse mode, got %q", mode)
	}
	if browseURL != "https://example.com" {
		t.Fatalf("expected browse url to be preserved, got %q", browseURL)
	}
}

func TestLaunchModeFromArgs_BrowseHelpFallsBackToCLI(t *testing.T) {
	mode, browseURL := launchModeFromArgs([]string{"dumber", "browse", "--help"})
	if mode != launchModeCLI {
		t.Fatalf("expected cli mode for browse help, got %q", mode)
	}
	if browseURL != "" {
		t.Fatalf("expected empty browse url for browse help, got %q", browseURL)
	}
}

func TestLaunchModeFromArgs_BrowseExtraPositionalFallsBackToCLI(t *testing.T) {
	mode, browseURL := launchModeFromArgs([]string{"dumber", "browse", "https://example.com", "extra"})
	if mode != launchModeCLI {
		t.Fatalf("expected cli mode for browse extra args, got %q", mode)
	}
	if browseURL != "" {
		t.Fatalf("expected empty browse url for browse extra args, got %q", browseURL)
	}
}

func TestLaunchModeFromArgs_DefaultsToCLI(t *testing.T) {
	mode, browseURL := launchModeFromArgs([]string{"dumber"})
	if mode != launchModeCLI {
		t.Fatalf("expected cli mode, got %q", mode)
	}
	if browseURL != "" {
		t.Fatalf("expected empty browse url, got %q", browseURL)
	}
}

func TestLaunchModeFromArgs_OmniboxHelpFallsBackToCLI(t *testing.T) {
	mode, _ := launchModeFromArgs([]string{"dumber", "omnibox", "--help"})
	if mode != launchModeCLI {
		t.Fatalf("expected cli mode for omnibox help, got %q", mode)
	}
}

func TestLaunchModeFromArgs_OmniboxFlagFallsBackToCLI(t *testing.T) {
	mode, _ := launchModeFromArgs([]string{"dumber", "omnibox", "--bad-flag"})
	if mode != launchModeCLI {
		t.Fatalf("expected cli mode for omnibox flags, got %q", mode)
	}
}

func TestCreateLazyRepositoriesIncludesFaviconRepo(t *testing.T) {
	provider := mocks.NewMockDatabaseProvider(t)
	repos := createLazyRepositories(provider)
	if repos.faviconRepo == nil {
		t.Fatal("expected lazy favicon repository to be wired")
	}
}

func TestFaviconResolverNilHelperAvoidsTypedNilInterface(t *testing.T) {
	var resolver any = faviconResolver(&useCases{})
	if resolver != nil {
		t.Fatalf("expected nil interface-safe resolver, got %#v", resolver)
	}
}

func TestIsCEFSubprocess(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{
			name: "equals form",
			args: []string{"dumber", "--type=renderer"},
			want: true,
		},
		{
			name: "separate value form",
			args: []string{"dumber", "--type", "renderer"},
			want: true,
		},
		{
			name: "equals form with empty value",
			args: []string{"dumber", "--type="},
			want: false,
		},
		{
			name: "bare type",
			args: []string{"dumber", "--type"},
			want: false,
		},
		{
			name: "type followed by flag",
			args: []string{"dumber", "--type", "--unexpected"},
			want: false,
		},
		{
			name: "no type flag",
			args: []string{"dumber", "--unexpected"},
			want: false,
		},
		{
			name: "type flag after user command",
			args: []string{"dumber", "browse", "--type=renderer"},
			want: false,
		},
		{
			name: "type flag not in second argv slot",
			args: []string{"dumber", "browse", "https://example.com", "--type", "renderer"},
			want: false,
		},
		{
			name: "equals form with dash-prefixed value",
			args: []string{"dumber", "--type=--renderer"},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCEFSubprocess(tc.args); got != tc.want {
				t.Fatalf("expected %v, got %v", tc.want, got)
			}
		})
	}
}

func TestResolveCurrentExecutable_ReturnsExecutablePath(t *testing.T) {
	got, err := resolveCurrentExecutable(func() (string, error) {
		return "/usr/bin/dumber", nil
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got != "/usr/bin/dumber" {
		t.Fatalf("expected executable path to be preserved, got %q", got)
	}
}

func TestResolveCurrentExecutable_PropagatesError(t *testing.T) {
	wantErr := errors.New("not found")
	_, err := resolveCurrentExecutable(func() (string, error) {
		return "", wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
}

func TestWebKitGUIStartupDoesNotActivateCEFTrace(t *testing.T) {
	cfg := &config.Config{}
	cfg.Engine.Type = config.EngineTypeWebKit
	activationCalls := 0

	activateCEFStartupTraceForGUI(cfg, startupTiming{}, nil, func(time.Time, time.Time, *zerolog.Logger) {
		activationCalls++
	})

	if activationCalls != 0 {
		t.Fatal("WebKit GUI startup must not initialize, record, or summarize the CEF first-presentation trace")
	}
}

func TestPreInitializeAdwaitaForCEF_InitializesAndMarksDetector(t *testing.T) {
	initResult := &bootstrap.ParallelInitResult{
		AdwaitaDetector: colorscheme.NewAdwaitaDetector(),
	}
	cfg := &config.Config{}
	cfg.Engine.Type = config.EngineTypeCEF

	called := false
	preInitializeAdwaitaForCEF(cfg, initResult, func() {
		called = true
	})

	if !called {
		t.Fatal("expected libadwaita initialization for CEF")
	}
	if !initResult.AdwaitaDetector.Available() {
		t.Fatal("expected adwaita detector to be marked available")
	}
}

func TestPreInitializeAdwaitaForCEF_SkipsNonCEF(t *testing.T) {
	initResult := &bootstrap.ParallelInitResult{
		AdwaitaDetector: colorscheme.NewAdwaitaDetector(),
	}
	cfg := &config.Config{}
	cfg.Engine.Type = config.EngineTypeWebKit

	called := false
	preInitializeAdwaitaForCEF(cfg, initResult, func() {
		called = true
	})

	if called {
		t.Fatal("expected libadwaita initialization to be skipped for non-CEF")
	}
	if initResult.AdwaitaDetector.Available() {
		t.Fatal("expected adwaita detector to remain unavailable")
	}
}

func TestTryForwardBrowseURLToRunningInstance_ForwardsDefaultStartupURL(t *testing.T) {
	relay := mocks.NewMockBrowserLaunchRelay(t)
	relay.EXPECT().DeliverOpenExternalURL(context.Background(), "dumb://history").Return(true, nil)

	forwarded, err := tryForwardBrowseURLToRunningInstance(context.Background(), relay, "dumb://history")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !forwarded {
		t.Fatal("expected default startup URL to be forwarded")
	}
}

func TestTryForwardBrowseURLToRunningInstance_ReturnsTrueOnRelayHit(t *testing.T) {
	relay := mocks.NewMockBrowserLaunchRelay(t)
	relay.EXPECT().DeliverOpenExternalURL(context.Background(), "https://example.com").Return(true, nil)

	forwarded, err := tryForwardBrowseURLToRunningInstance(context.Background(), relay, "https://example.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !forwarded {
		t.Fatal("expected browse URL to be forwarded")
	}
}

func TestTryForwardFreshWindowURLToRunningInstance_UsesFreshWindowRelayAction(t *testing.T) {
	relay := mocks.NewMockBrowserLaunchRelay(t)
	relay.EXPECT().DeliverOpenFreshWindow(context.Background(), "https://example.com").Return(true, nil)

	forwarded, err := tryForwardFreshWindowURLToRunningInstance(context.Background(), relay, "https://example.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !forwarded {
		t.Fatal("expected fresh-window relay delivery to be forwarded")
	}
}

func TestTryForwardBrowseURLToRunningInstance_ReturnsFalseOnRelayMiss(t *testing.T) {
	relay := mocks.NewMockBrowserLaunchRelay(t)
	relay.EXPECT().DeliverOpenExternalURL(context.Background(), "https://example.com").Return(false, nil)

	forwarded, err := tryForwardBrowseURLToRunningInstance(context.Background(), relay, "https://example.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if forwarded {
		t.Fatal("expected browse URL to remain unforwarded")
	}
}

func TestTryForwardBrowseURLToRunningInstance_ReturnsTrueOnUnconfirmedRelayDelivery(t *testing.T) {
	relay := mocks.NewMockBrowserLaunchRelay(t)
	relay.EXPECT().DeliverOpenExternalURL(context.Background(), "https://example.com").Return(true, desktop.ErrBrowserLaunchRelayUnconfirmed)

	forwarded, err := tryForwardBrowseURLToRunningInstance(context.Background(), relay, "https://example.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !forwarded {
		t.Fatal("expected unconfirmed relay delivery to be treated as forwarded")
	}
}

func TestLaunchStandaloneBrowserURL_TreatsUnconfirmedLaunchAsAccepted(t *testing.T) {
	err := launchStandaloneBrowserURL(context.Background(), func(context.Context, string) error {
		return desktop.ErrBrowserLaunchRelayUnconfirmed
	}, "https://example.com")

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestLaunchStandaloneBrowserURL_PropagatesOtherErrors(t *testing.T) {
	wantErr := errors.New("boom")

	err := launchStandaloneBrowserURL(context.Background(), func(context.Context, string) error {
		return wantErr
	}, "https://example.com")

	if !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
}

func TestTryForwardBrowseURLToRunningInstance_PropagatesError(t *testing.T) {
	relay := mocks.NewMockBrowserLaunchRelay(t)
	wantErr := errors.New("relay error")
	relay.EXPECT().DeliverOpenExternalURL(context.Background(), "https://example.com").Return(false, wantErr)

	forwarded, err := tryForwardBrowseURLToRunningInstance(context.Background(), relay, "https://example.com")

	if !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
	if forwarded {
		t.Fatal("expected forwarded to be false on error")
	}
}

func TestOmniboxCombinedLaunchEnvironment(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "omnibox", args: []string{"dumber", "omnibox"}, want: true},
		{name: "browse", args: []string{"dumber", "browse", "https://example.com"}, want: false},
		{name: "cli", args: []string{"dumber"}, want: false},
		{name: "cli with flags", args: []string{"dumber", "browse", "--help"}, want: false},
		{name: "helper excluded", args: []string{"dumber", "--type=renderer"}, want: false},
		{name: "helper with omnibox-like tail excluded", args: []string{"dumber", "--type", "renderer", "omnibox"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := omniboxCombinedLaunchEnvironment(tt.args); got != tt.want {
				t.Fatalf("omniboxCombinedLaunchEnvironment(%q) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

func TestBrowseForwardExitPreservesRestoreOwnership(t *testing.T) {
	failure := errors.New("restore rejected or unknown")
	for _, tt := range []struct {
		delivered bool
		err       error
		restore   bool
		want      int
	}{
		{true, failure, true, 1}, {false, failure, true, 1}, {true, nil, true, 0}, {false, nil, true, -1},
		{true, failure, false, -1}, {false, failure, false, -1}, {true, nil, false, 0},
	} {
		if got := browseForwardExit(tt.delivered, tt.err, tt.restore); got != tt.want {
			t.Errorf("%+v: got %d", tt, got)
		}
	}
}

func TestAutoRestores(t *testing.T) {
	previousURL, previousID := initialURL, restoreSessionID
	t.Cleanup(func() { initialURL, restoreSessionID = previousURL, previousID })

	for name, tt := range map[string]struct {
		off         bool
		url, sessID string
		want        bool
	}{
		"plain launch":     {url: "https://start.example", want: true},
		"explicit page":    {url: "https://clicked.example"},
		"explicit session": {url: "https://start.example", sessID: "20260101_120000_abcd"},
		"setting off":      {off: true, url: "https://start.example"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Session.AutoRestore = !tt.off
			cfg.Workspace.StartupURL = "https://start.example"
			initialURL, restoreSessionID = tt.url, tt.sessID
			if got := autoRestores(cfg); got != tt.want {
				t.Fatalf("autoRestores() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoadAutoRestore_GivesTheUILastSession(t *testing.T) {
	previousURL, previousID := initialURL, restoreSessionID
	t.Cleanup(func() { initialURL, restoreSessionID = previousURL, previousID })

	ended := time.Now()
	tabs := entity.NewTabList()
	tabs.Add(entity.NewTab("tab", "ws", entity.NewPane("pane")))
	last := entity.SnapshotFromWindowTabLists("last", []entity.WindowTabListState{{WindowID: "w", Tabs: tabs}}, 0, ended)
	load := func(t *testing.T, url string, storeErr error) *ui.Dependencies {
		sessions, states := repomocks.NewMockSessionRepository(t), repomocks.NewMockSessionStateRepository(t)
		windows, current := mocks.NewMockBrowserSessionWindows(t), mocks.NewMockCurrentSessionProvider(t)
		if url == "" { // Any other launch must not look for a session.
			windows.EXPECT().AwaitSettled(mock.Anything).Return(nil).Once()
			current.EXPECT().CurrentSessionID().Return("new").Once()
			sessions.EXPECT().ListActiveBrowser(mock.Anything).Return(nil, storeErr).Once()
			if storeErr == nil {
				sessions.EXPECT().GetRecentBrowser(mock.Anything, entity.BrowserProfileDefault, mock.Anything).
					Return([]*entity.Session{{ID: "last", Type: entity.SessionTypeBrowser, EndedAt: &ended}}, nil).Once()
				states.EXPECT().GetSnapshot(mock.Anything, entity.SessionID("last")).Return(last, nil).Once()
			}
		}
		cfg := &config.Config{}
		cfg.Session.AutoRestore = true
		initialURL, restoreSessionID = url, ""
		uiDeps := &ui.Dependencies{AutoRestoreUC: usecase.NewAutoRestoreSessionUseCase(windows, current,
			usecase.NewCleanupSessionsUseCase(sessions, nil, mocks.NewMockSessionLeaseStore(t)),
			usecase.NewGetLastRestorableSessionUseCase(sessions, states), entity.BrowserProfileDefault)}
		loadAutoRestore(context.Background(), cfg, uiDeps)
		return uiDeps
	}
	require.Same(t, last, load(t, "", nil).RestoreState)
	require.Nil(t, load(t, "https://clicked.example", nil).RestoreState)
	require.Nil(t, load(t, "", errors.New("database is locked")).RestoreState)
}
