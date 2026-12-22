package entity

import (
	"net/url"
	"strings"

	domainurl "bnema.dev/dumber/internal/domain/url"
)

// WindowSnapshots returns the session's windows in their stored order.
// Legacy sessions are represented by a single window containing their flat tabs.
func (s *SessionState) WindowSnapshots() []WindowSnapshot {
	if s == nil {
		return nil
	}
	if s.Version >= SessionStateVersion {
		if len(s.Windows) == 0 {
			return nil
		}
		return s.Windows
	}
	if len(s.Tabs) == 0 {
		return nil
	}
	return []WindowSnapshot{{
		Tabs:           s.Tabs,
		ActiveTabIndex: s.ActiveTabIndex,
	}}
}

// CountTabs returns the total number of tabs across all session windows.
func (s *SessionState) CountTabs() int {
	count := 0
	for _, window := range s.WindowSnapshots() {
		count += len(window.Tabs)
	}
	return count
}

// Panes returns the leaf panes in depth-first order.
func (n *PaneNodeSnapshot) Panes() []*PaneSnapshot {
	if n == nil {
		return nil
	}
	if n.Pane != nil {
		return []*PaneSnapshot{n.Pane}
	}

	var panes []*PaneSnapshot
	for _, child := range n.Children {
		panes = append(panes, child.Panes()...)
	}
	return panes
}

// ActivePane returns the active window's active tab's selected pane.
// Invalid indexes and missing pane selections fall back to the first available pane.
func (s *SessionState) ActivePane() *PaneSnapshot {
	windows := s.WindowSnapshots()
	if len(windows) == 0 {
		return nil
	}

	windowIndex := clampSnapshotIndex(s.ActiveWindowIndex, len(windows))
	window := windows[windowIndex]
	if len(window.Tabs) == 0 {
		return firstSessionPane(windows)
	}

	tabIndex := clampSnapshotIndex(window.ActiveTabIndex, len(window.Tabs))
	tab := window.Tabs[tabIndex]
	panes := tab.Workspace.Root.Panes()
	for _, pane := range panes {
		if pane.ID == tab.Workspace.ActivePaneID {
			return pane
		}
	}
	if len(panes) > 0 {
		return panes[0]
	}
	return firstSessionPane(windows)
}

func clampSnapshotIndex(index, length int) int {
	if index < 0 || index >= length {
		return 0
	}
	return index
}

func firstSessionPane(windows []WindowSnapshot) *PaneSnapshot {
	for _, window := range windows {
		for _, tab := range window.Tabs {
			if panes := tab.Workspace.Root.Panes(); len(panes) > 0 {
				return panes[0]
			}
		}
	}
	return nil
}

// Domains returns distinct display hosts, starting with the active pane's host.
// Remaining hosts follow window, tab, and depth-first pane order.
func (s *SessionState) Domains() []string {
	windows := s.WindowSnapshots()
	if len(windows) == 0 {
		return nil
	}

	var domains []string
	seen := make(map[string]struct{})
	add := func(pane *PaneSnapshot) {
		host := pane.DisplayHost()
		if host == "" {
			return
		}
		if _, ok := seen[host]; ok {
			return
		}
		seen[host] = struct{}{}
		domains = append(domains, host)
	}

	add(s.ActivePane())
	for _, window := range windows {
		for _, tab := range window.Tabs {
			for _, pane := range tab.Workspace.Root.Panes() {
				add(pane)
			}
		}
	}
	return domains
}

// DisplayHost returns a lower-case HTTP(S) hostname without its port or www prefix.
func (p *PaneSnapshot) DisplayHost() string {
	if p == nil {
		return ""
	}

	rawURI := strings.TrimSpace(p.URI)
	parsed, err := url.Parse(rawURI)
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return domainurl.DisplayDomain(parsed.Hostname())
}

// DisplayTitle returns the trimmed title, falling back to the display host and URI.
func (p *PaneSnapshot) DisplayTitle() string {
	if p == nil {
		return ""
	}
	if title := strings.TrimSpace(p.Title); title != "" {
		return title
	}
	if host := p.DisplayHost(); host != "" {
		return host
	}
	return p.URI
}
