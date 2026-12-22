package usecase

import (
	"testing"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
	"github.com/stretchr/testify/require"
)

type tabSleepClock struct {
	now time.Time
}

func (c *tabSleepClock) Now() time.Time { return c.now }

func (c *tabSleepClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func TestTabSleepUseCaseDue(t *testing.T) {
	start := time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC)
	baseCfg := entity.TabSleepConfig{Enabled: true, DelayMinutes: 30, KeepRecent: 0}
	oldTab := TabSleepCandidate{ID: "old"}
	otherOldTab := TabSleepCandidate{ID: "other"}

	tests := []struct {
		name string
		run  func(*testing.T, *tabSleepClock, *TabSleepUseCase)
	}{
		{
			name: "just under and exactly at delay",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				uc.TabUsed(oldTab.ID)
				clock.Advance(30*time.Minute - time.Nanosecond)
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
				clock.Advance(time.Nanosecond)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
			},
		},
		{
			name: "visible tab counts as used and is not due",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				uc.TabUsed(oldTab.ID)
				clock.Advance(31 * time.Minute)
				visible := oldTab
				visible.Visible = true
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{visible}))
				clock.Advance(30*time.Minute - time.Nanosecond)
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
				clock.Advance(time.Nanosecond)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
			},
		},
		{
			name: "first sight starts delay",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				clock.Advance(time.Hour)
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
			},
		},
		{
			name: "keep recent zero",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				uc.TabUsed(oldTab.ID)
				clock.Advance(31 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
			},
		},
		{
			name: "keep recent protects only most recently used hidden tabs",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.KeepRecent = 1
				uc.TabUsed(oldTab.ID)
				clock.Advance(time.Minute)
				uc.TabUsed(otherOldTab.ID)
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(cfg, []TabSleepCandidate{oldTab, otherOldTab}))
			},
		},
		{
			name: "visible tabs do not consume keep recent",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.KeepRecent = 1
				uc.TabUsed(oldTab.ID)
				clock.Advance(time.Minute)
				uc.TabUsed(otherOldTab.ID)
				clock.Advance(30 * time.Minute)
				visible := TabSleepCandidate{ID: "visible", Visible: true}
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(cfg, []TabSleepCandidate{visible, otherOldTab, oldTab}))
			},
		},
		{
			name: "ties keep input order for ranking and due results",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.KeepRecent = 1
				first := TabSleepCandidate{ID: "first"}
				second := TabSleepCandidate{ID: "second"}
				third := TabSleepCandidate{ID: "third"}
				require.Empty(t, uc.Due(cfg, []TabSleepCandidate{first, second, third}))
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{second.ID, third.ID}, uc.Due(cfg, []TabSleepCandidate{first, second, third}))
				require.Equal(t, []entity.TabID{first.ID, third.ID}, uc.Due(cfg, []TabSleepCandidate{second, first, third}))
			},
		},
		{
			name: "due results follow input order rather than recency",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				uc.TabUsed(oldTab.ID)
				clock.Advance(time.Minute)
				uc.TabUsed(otherOldTab.ID)
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID, otherOldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab, otherOldTab}))
			},
		},
		{
			name: "blocked and asleep tabs are not due without keep recent protection",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				blocked := TabSleepCandidate{ID: "blocked", Blocked: true}
				asleep := TabSleepCandidate{ID: "asleep", Asleep: true}
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{blocked, asleep, oldTab}))
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{blocked, asleep, oldTab}))
			},
		},
		{
			name: "blocked tab counts in ranking but is not due",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.KeepRecent = 1
				blocked := TabSleepCandidate{ID: "blocked", Blocked: true}
				due := TabSleepCandidate{ID: "due"}
				uc.TabUsed(due.ID)
				clock.Advance(time.Minute)
				uc.TabUsed(blocked.ID)
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{due.ID}, uc.Due(cfg, []TabSleepCandidate{due, blocked}))
			},
		},
		{
			name: "asleep tab counts in ranking but is not due",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.KeepRecent = 1
				asleep := TabSleepCandidate{ID: "asleep", Asleep: true}
				due := TabSleepCandidate{ID: "due"}
				uc.TabUsed(due.ID)
				clock.Advance(time.Minute)
				uc.TabUsed(asleep.ID)
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{due.ID}, uc.Due(cfg, []TabSleepCandidate{due, asleep}))
			},
		},
		{
			name: "never sleep exact subdomain lookalike and one pane of two",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.NeverSleep = []string{"Proton.Me."}
				exact := TabSleepCandidate{ID: "exact", URIs: []string{"https://PROTON.ME./mail"}}
				subdomain := TabSleepCandidate{ID: "subdomain", URIs: []string{"https://mail.proton.me/"}}
				lookalike := TabSleepCandidate{ID: "lookalike", URIs: []string{"https://notproton.me/"}}
				onePane := TabSleepCandidate{ID: "one-pane", URIs: []string{"https://example.com/", "https://mail.proton.me/"}}
				invalid := TabSleepCandidate{ID: "invalid", URIs: []string{"https://exa mple.com/%zz", "about:blank", "file:///tmp/a", "dumb://"}}
				require.Empty(t, uc.Due(cfg, []TabSleepCandidate{exact, subdomain, lookalike, onePane, invalid}))
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{lookalike.ID, invalid.ID}, uc.Due(cfg, []TabSleepCandidate{exact, subdomain, lookalike, onePane, invalid}))
			},
		},
		{
			name: "never sleep tab counts in keep recent ranking",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				cfg := baseCfg
				cfg.KeepRecent = 1
				cfg.NeverSleep = []string{"proton.me"}
				exempt := TabSleepCandidate{ID: "exempt", URIs: []string{"https://proton.me/"}}
				due := TabSleepCandidate{ID: "due"}
				uc.TabUsed(due.ID)
				clock.Advance(time.Minute)
				uc.TabUsed(exempt.ID)
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{due.ID}, uc.Due(cfg, []TabSleepCandidate{due, exempt}))
			},
		},
		{
			name: "closed tab is forgotten and starts over if it returns",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				uc.TabUsed(oldTab.ID)
				clock.Advance(31 * time.Minute)
				require.Empty(t, uc.Due(baseCfg, nil))
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
			},
		},
		{
			name: "disable then enable starts every delay again",
			run: func(t *testing.T, clock *tabSleepClock, uc *TabSleepUseCase) {
				uc.TabUsed(oldTab.ID)
				clock.Advance(31 * time.Minute)
				disabled := baseCfg
				disabled.Enabled = false
				require.Nil(t, uc.Due(disabled, []TabSleepCandidate{oldTab}))
				clock.Advance(time.Hour)
				require.Empty(t, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
				clock.Advance(30 * time.Minute)
				require.Equal(t, []entity.TabID{oldTab.ID}, uc.Due(baseCfg, []TabSleepCandidate{oldTab}))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &tabSleepClock{now: start}
			uc := NewTabSleepUseCase(clock.Now)
			tt.run(t, clock, uc)
		})
	}
}

func TestNewTabSleepUseCaseNilClock(t *testing.T) {
	uc := NewTabSleepUseCase(nil)
	require.NotNil(t, uc.now)
	uc.TabUsed("tab")
	require.False(t, uc.lastUsed["tab"].IsZero())
}

func TestTabSleepUseCase_DelayRestartsWhenBlockerEnds(t *testing.T) {
	now := time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC)
	uc := NewTabSleepUseCase(func() time.Time { return now })
	cfg := entity.TabSleepConfig{Enabled: true, DelayMinutes: 30}
	uc.TabUsed("music")

	now = now.Add(2 * time.Hour)
	require.Empty(t, uc.Due(cfg, []TabSleepCandidate{{ID: "music", Blocked: true}}))
	now = now.Add(29 * time.Minute)
	require.Empty(t, uc.Due(cfg, []TabSleepCandidate{{ID: "music"}}), "silence between two songs")
	now = now.Add(time.Minute)
	require.Equal(t, []entity.TabID{"music"}, uc.Due(cfg, []TabSleepCandidate{{ID: "music"}}))
}
