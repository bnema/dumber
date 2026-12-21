package ui

import (
	"context"
	"fmt"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	domainurl "bnema.dev/dumber/internal/domain/url"
	"bnema.dev/dumber/internal/logging"
	"bnema.dev/dumber/internal/ui/window"
	"bnema.dev/puregotk/v4/gtk"
)

func (a *App) createBrowserWindow(ctx context.Context, initialURL string) (*browserWindow, error) {
	a.noteWindowOpening()
	created, err := a.buildBrowserWindow(ctx, initialURL)
	if err != nil {
		a.noteWindowClosing("")
	}
	return created, err
}

func (a *App) buildBrowserWindow(ctx context.Context, initialURL string) (*browserWindow, error) {
	log := logging.FromContext(ctx)
	log.Debug().
		Str("url_host", logging.SafeURLHost(initialURL)).
		Bool("using_factory", a.browserWindowFactory != nil).
		Int("window_count_before", len(a.browserWindows)).
		Msg("ui: create browser window started")

	if a.browserWindowFactory != nil {
		created, err := a.browserWindowFactory(ctx, initialURL)
		if err != nil {
			log.Warn().Err(err).
				Str("url_host", logging.SafeURLHost(initialURL)).
				Msg("ui: browser window factory failed")
			return nil, err
		}
		created.ensureTabs()
		a.wireBrowserWindowActivationTracking(created)
		created.initChrome(ctx, a)
		return created, nil
	}

	runtimeCfg := a.runtimeConfigSnapshot().UI
	mainWindow, err := window.New(ctx, a.gtkApp, runtimeCfg.Workspace.TabBarPosition)
	if err != nil {
		log.Warn().Err(err).
			Str("url_host", logging.SafeURLHost(initialURL)).
			Msg("ui: GTK browser window shell creation failed")
		return nil, err
	}
	browserWindow := &browserWindow{
		id:         a.generateWindowID(),
		initialURL: initialURL,
		tabs:       entity.NewTabList(),
		mainWindow: mainWindow,
	}
	a.wireBrowserWindowActivationTracking(browserWindow)
	if a.mainWindow == nil {
		a.mainWindow = mainWindow
	}

	closeRequestCb := func(_ gtk.Window) bool {
		log.Info().Msg("browser window close requested")
		a.removeBrowserWindow(browserWindow.id)
		return false
	}
	mainWindow.Window().ConnectCloseRequest(&closeRequestCb)

	a.initBrowserWindowOverlays(mainWindow, browserWindow, runtimeCfg)
	a.wireBrowserWindowPermissionIndicator(browserWindow)
	if a.kbDispatcher != nil {
		a.initBrowserWindowInput(ctx, browserWindow)
	}
	if a.tabCoord != nil {
		a.wireBrowserWindowTabBar(ctx, browserWindow)
	}
	browserWindow.initChrome(ctx, a)

	// Apply GTK CSS styling from theme manager.
	if a.deps == nil || a.deps.Theme == nil {
		return browserWindow, nil
	}
	if display := mainWindow.Window().GetDisplay(); display != nil {
		a.deps.Theme.ApplyToDisplay(ctx, display)
	}
	log.Debug().
		Str("window_id", browserWindow.id).
		Str("url_host", logging.SafeURLHost(initialURL)).
		Msg("ui: create browser window completed")
	return browserWindow, nil
}

func (a *App) openInitialBrowserWindowShell(ctx context.Context, initialURL string) error {
	log := logging.FromContext(ctx)
	created, err := a.createBrowserWindow(ctx, initialURL)
	if err != nil {
		log.Warn().Err(err).
			Str("url_host", logging.SafeURLHost(initialURL)).
			Int("window_count_after", len(a.browserWindows)).
			Msg("ui: initial browser window shell creation failed")
		return err
	}
	a.registerBrowserWindow(created)
	log.Debug().
		Str("window_id", created.id).
		Str("url_host", logging.SafeURLHost(initialURL)).
		Msg("ui: initial browser window shell registered")
	a.activateBrowserWindow(created)
	return nil
}

// OpenInstance opens a dedicated window for a logical instance, or focuses the
// existing window and opens the requested URL there. All instances owned by an
// App share the same engine and CEF request context.
func (a *App) OpenInstance(ctx context.Context, name, url string) error {
	if name == "" {
		return fmt.Errorf("instance name must not be empty")
	}
	url = domainurl.Normalize(url)
	return a.dispatchWindowURLWork(ctx, "ui.open_instance", url, func(ctx context.Context) error {
		if a.instanceWindows == nil {
			a.instanceWindows = make(map[string]string)
		}
		if windowID := a.instanceWindows[name]; windowID != "" {
			if existing := a.browserWindows[windowID]; existing != nil {
				a.activateBrowserWindow(existing)
				return a.openExternalURLInWindowOnMainThread(ctx, url, existing)
			}
			delete(a.instanceWindows, name)
		}

		before := make(map[string]struct{}, len(a.browserWindows))
		for id := range a.browserWindows {
			before[id] = struct{}{}
		}
		if err := a.openFreshWindow(ctx, url); err != nil {
			return err
		}
		for id := range a.browserWindows {
			if _, existed := before[id]; !existed {
				a.instanceWindows[name] = id
				return nil
			}
		}
		return fmt.Errorf("instance %q did not create a browser window", name)
	})
}

func (a *App) openExternalURLInWindowOnMainThread(ctx context.Context, url string, target *browserWindow) error {
	if target == nil {
		return fmt.Errorf("target browser window is nil")
	}
	a.activateBrowserWindow(target)
	return a.openExternalURLInFocusedWindow(ctx, url, entity.ExternalLinksConfig{
		Behavior: entity.ExternalLinkBehaviorTabbed,
	})
}

func (a *App) openFreshWindow(ctx context.Context, url string) error {
	log := logging.FromContext(ctx)
	log.Debug().
		Str("url_host", logging.SafeURLHost(url)).
		Int("window_count_before", len(a.browserWindows)).
		Bool("has_tab_coord", a.tabCoord != nil).
		Bool("has_tabs_uc", a.tabsUC != nil).
		Msg("ui: open fresh window started")

	restore := a.restoresOnReopen(url)
	created, err := a.createBrowserWindow(ctx, url)
	if err != nil {
		log.Warn().Err(err).
			Str("url_host", logging.SafeURLHost(url)).
			Int("window_count_after", len(a.browserWindows)).
			Msg("ui: open fresh window could not create browser window")
		return err
	}
	log.Debug().
		Str("window_id", created.id).
		Str("url_host", logging.SafeURLHost(url)).
		Msg("ui: open fresh window created browser window shell")
	a.registerBrowserWindow(created)
	log.Debug().
		Str("window_id", created.id).
		Int("window_count_after_register", len(a.browserWindows)).
		Msg("ui: open fresh window registered browser window")
	if restore {
		a.restoreIntoReopenedWindow(created, url)
		return nil
	}

	var openErr error
	path := "tabs_uc"
	if a.tabCoord != nil {
		path = "tab_coord"
		log.Debug().Str("window_id", created.id).Msg("ui: creating initial tab for fresh window via tab coordinator")
		openErr = a.openFreshWindowWithTabCoord(ctx, url, created)
	} else if a.tabsUC == nil {
		log.Debug().Str("window_id", created.id).Msg("ui: activating fresh browser window without tab use case")
		a.activateBrowserWindow(created)
		return nil
	} else {
		log.Debug().Str("window_id", created.id).Msg("ui: creating initial tab for fresh window via tabs use case")
		openErr = a.openFreshWindowWithTabsUC(ctx, url, created)
	}
	if openErr != nil {
		log.Warn().Err(openErr).
			Str("window_id", created.id).
			Str("path", path).
			Int("window_count_after", len(a.browserWindows)).
			Msg("ui: open fresh window initial tab creation failed")
		return openErr
	}
	log.Debug().
		Str("window_id", created.id).
		Str("path", path).
		Msg("ui: activating fresh browser window after tab creation")
	a.activateBrowserWindow(created)
	return nil
}

func (a *App) openFreshWindowWithTabCoord(ctx context.Context, url string, created *browserWindow) error {
	log := logging.FromContext(ctx)
	previousTarget := a.tabCoord.CurrentTarget()
	target := a.ensureTabTargetForBrowserWindow(created)
	a.tabCoord.SetCurrentTarget(target)
	defer func() {
		a.tabCoord.SetCurrentTarget(previousTarget)
	}()

	log.Debug().
		Str("window_id", created.id).
		Str("url_host", logging.SafeURLHost(url)).
		Msg("ui: tab coordinator create started for fresh window")
	createdTab, createErr := a.tabCoord.Create(ctx, target, url)
	if createErr != nil {
		log.Warn().Err(createErr).
			Str("window_id", created.id).
			Msg("ui: tab coordinator create failed for fresh window; rolling back window")
		a.removeBrowserWindow(created.id)
		if created.mainWindow != nil {
			created.mainWindow.Destroy()
		}
		return createErr
	}
	log.Debug().
		Str("window_id", created.id).
		Str("tab_id", string(createdTab.ID)).
		Msg("ui: tab coordinator create completed for fresh window")
	if a.workspaceViews[createdTab.ID] == nil {
		log.Warn().
			Str("window_id", created.id).
			Str("tab_id", string(createdTab.ID)).
			Msg("ui: fresh window tab has no workspace view; rolling back window")
		if createdTabs := a.tabListForBrowserWindow(created); createdTabs != nil {
			createdTabs.Remove(createdTab.ID)
		}
		if created.mainWindow != nil {
			if tabBar := created.mainWindow.TabBar(); tabBar != nil {
				tabBar.RemoveTab(createdTab.ID)
				if activeTab := a.activeTabForBrowserWindow(created); activeTab != nil {
					tabBar.SetActive(activeTab.ID)
				}
			}
		}
		a.removeBrowserWindow(created.id)
		if created.mainWindow != nil {
			created.mainWindow.Destroy()
		}
		return fmt.Errorf("workspace view not created for tab %s", createdTab.ID)
	}
	a.setBrowserWindowForTab(createdTab.ID, created)
	// Tab was already created in the per-window TabList via tabCoord.Create;
	// active state is managed by TabList.SetActive.
	if created.mainWindow != nil {
		created.mainWindow.Show()
	}
	return nil
}

func (a *App) openFreshWindowWithTabsUC(ctx context.Context, url string, created *browserWindow) error {
	log := logging.FromContext(ctx)
	log.Debug().
		Str("window_id", created.id).
		Str("url_host", logging.SafeURLHost(url)).
		Msg("ui: tabs use case create started for fresh window")
	output, err := a.tabsUC.Create(ctx, usecase.CreateTabInput{
		TabList:    a.tabs,
		InitialURL: url,
	})
	if err != nil {
		log.Warn().Err(err).
			Str("window_id", created.id).
			Msg("ui: tabs use case create failed for fresh window; rolling back window")
		a.removeBrowserWindow(created.id)
		if created.mainWindow != nil {
			created.mainWindow.Destroy()
		}
		return err
	}
	log.Debug().
		Str("window_id", created.id).
		Str("tab_id", string(output.Tab.ID)).
		Msg("ui: tabs use case create completed for fresh window")
	a.setBrowserWindowForTab(output.Tab.ID, created)
	// Mirror the tabsUC-created tab into the new browser window's tab list.
	// This path uses the tabs usecase directly instead of tabCoord.Create,
	// so the per-window TabList must be populated explicitly.
	a.ensureTabListForBrowserWindow(created).Add(output.Tab)
	if a.widgetFactory != nil || a.workspaceViewCreateOverride != nil {
		a.createWorkspaceView(ctx, output.Tab)
		a.switchWorkspaceView(ctx, output.Tab.ID)
	}
	if a.workspaceViews[output.Tab.ID] == nil {
		log.Warn().
			Str("window_id", created.id).
			Str("tab_id", string(output.Tab.ID)).
			Msg("ui: fresh window tabs use case tab has no workspace view; rolling back window")
		if createdTabs := a.tabListForBrowserWindow(created); createdTabs != nil {
			createdTabs.Remove(output.Tab.ID)
		}
		if a.tabs != nil {
			a.tabs.Remove(output.Tab.ID)
		}
		if created.mainWindow != nil {
			if tabBar := created.mainWindow.TabBar(); tabBar != nil {
				tabBar.RemoveTab(output.Tab.ID)
				if activeTab := a.activeTabForBrowserWindow(created); activeTab != nil {
					tabBar.SetActive(activeTab.ID)
				}
			}
		}
		a.removeBrowserWindow(created.id)
		if created.mainWindow != nil {
			created.mainWindow.Destroy()
		}
		return fmt.Errorf("workspace view not created for tab %s", output.Tab.ID)
	}
	if created.mainWindow != nil {
		created.mainWindow.Show()
	}
	return nil
}
