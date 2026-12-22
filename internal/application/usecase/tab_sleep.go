package usecase

import (
	"sort"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
	domainurl "bnema.dev/dumber/internal/domain/url"
)

// TabSleepCandidate describes the tab state needed for a sleeping decision.
type TabSleepCandidate struct {
	ID      entity.TabID
	Visible bool // shown in its window
	Asleep  bool
	Blocked bool     // the engine reports that a page must stay alive
	URIs    []string // one per pane
}

// TabSleepUseCase tracks tab usage and decides which hidden tabs are due to
// sleep. It is called only on the GTK thread and deliberately has no mutex.
type TabSleepUseCase struct {
	now      func() time.Time
	lastUsed map[entity.TabID]time.Time
	// lastBlocked restarts the delay when a blocker ends: a playlist must not stop in
	// the silence between two songs.
	lastBlocked map[entity.TabID]time.Time
}

// NewTabSleepUseCase creates a tab-sleep policy. A nil clock means time.Now.
func NewTabSleepUseCase(now func() time.Time) *TabSleepUseCase {
	if now == nil {
		now = time.Now
	}
	return &TabSleepUseCase{
		now:         now,
		lastUsed:    make(map[entity.TabID]time.Time),
		lastBlocked: make(map[entity.TabID]time.Time),
	}
}

// TabUsed records that id was just shown.
func (uc *TabSleepUseCase) TabUsed(id entity.TabID) {
	uc.lastUsed[id] = uc.now()
}

// Due returns hidden tabs whose inactivity delay elapsed and which are not
// asleep, blocked, protected by KeepRecent, or exempted by NeverSleep.
func (uc *TabSleepUseCase) Due(cfg entity.TabSleepConfig, tabs []TabSleepCandidate) []entity.TabID {
	if !cfg.Enabled {
		clear(uc.lastUsed)
		clear(uc.lastBlocked)
		return nil
	}

	now := uc.now()
	present := make(map[entity.TabID]struct{}, len(tabs))
	hidden := make([]int, 0, len(tabs))
	for i, tab := range tabs {
		present[tab.ID] = struct{}{}
		_, seen := uc.lastUsed[tab.ID]
		if tab.Visible || !seen {
			uc.lastUsed[tab.ID] = now
		}
		if tab.Blocked {
			uc.lastBlocked[tab.ID] = now
		}
		if !tab.Visible {
			hidden = append(hidden, i)
		}
	}
	for id := range uc.lastUsed {
		if _, ok := present[id]; !ok {
			delete(uc.lastUsed, id)
			delete(uc.lastBlocked, id)
		}
	}

	sort.SliceStable(hidden, func(i, j int) bool {
		return uc.lastUsed[tabs[hidden[i]].ID].After(uc.lastUsed[tabs[hidden[j]].ID])
	})
	keepRecent := max(0, min(cfg.KeepRecent, len(hidden)))
	protected := make(map[entity.TabID]struct{}, keepRecent)
	for _, index := range hidden[:keepRecent] {
		protected[tabs[index].ID] = struct{}{}
	}

	var due []entity.TabID
	delay := time.Duration(cfg.DelayMinutes) * time.Minute
	for _, tab := range tabs {
		if tab.Visible || tab.Asleep || tab.Blocked {
			continue
		}
		if _, ok := protected[tab.ID]; ok {
			continue
		}
		if now.Sub(uc.lastUsed[tab.ID]) < delay || now.Sub(uc.lastBlocked[tab.ID]) < delay {
			continue
		}
		if tabSleepURIExempt(tab.URIs, cfg.NeverSleep) {
			continue
		}
		due = append(due, tab.ID)
	}
	return due
}

func tabSleepURIExempt(uris, neverSleep []string) bool {
	for _, uri := range uris {
		if domainurl.URIHostMatchesAny(uri, neverSleep) {
			return true
		}
	}
	return false
}
