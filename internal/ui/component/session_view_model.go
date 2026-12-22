package component

import (
	"strconv"
	"strings"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
)

const (
	sessionSubtitleHostLimit = 3
	sessionThisWeekMinDays   = 2
	sessionThisWeekMaxDays   = 6
	calendarSecondsPerDay    = 86400
)

// sessionRowModel contains the presentation of one session summary row.
type sessionRowModel struct {
	Title    string
	Subtitle string
	Status   string
	Current  bool
	HasPane  bool
}

func newSessionRowModel(info entity.SessionInfo, relativeTime string) sessionRowModel {
	model := sessionRowModel{Title: "No saved pages"}
	if info.State != nil {
		if pane := info.State.ActivePane(); pane != nil {
			model.Title = pane.DisplayTitle()
			model.HasPane = true
			model.Subtitle = sessionDomainsSubtitle(info.State.Domains())
		}
	}
	if info.IsCurrent {
		model.Status = "Current"
		model.Current = true
	} else if !info.UpdatedAt.IsZero() {
		model.Status = relativeTime
	}
	return model
}

func sessionDomainsSubtitle(domains []string) string {
	if len(domains) == 0 {
		return ""
	}
	visible := domains
	if len(visible) > sessionSubtitleHostLimit {
		visible = visible[:sessionSubtitleHostLimit]
	}
	subtitle := strings.Join(visible, " · ")
	if remaining := len(domains) - len(visible); remaining > 0 {
		subtitle += " +" + strconv.Itoa(remaining)
	}
	return subtitle
}

// sessionGroupLabel classifies exited sessions by calendar days in the viewer's zone.
func sessionGroupLabel(updatedAt, now time.Time) string {
	if updatedAt.IsZero() {
		return "Older"
	}
	loc := now.Location()
	updatedDay := dateOnly(updatedAt.In(loc))
	nowDay := dateOnly(now.In(loc))
	// Compare successive local midnights instead of elapsed 24-hour periods,
	// which differ across daylight-saving transitions.
	daysAgo := calendarDaysBetween(updatedDay, nowDay)
	switch daysAgo {
	case 0:
		return "Today"
	case 1:
		return "Yesterday"
	default:
		if daysAgo >= sessionThisWeekMinDays && daysAgo <= sessionThisWeekMaxDays {
			return "This week"
		}
		return "Older"
	}
}

func dateOnly(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, t.Location())
}

func calendarDaysBetween(start, end time.Time) int {
	startYear, startMonth, startDay := start.Date()
	endYear, endMonth, endDay := end.Date()
	// Normalize the calendar fields to UTC so elapsed duration is exactly 24
	// hours per day, regardless of the viewer's DST transitions.
	startUTC := time.Date(startYear, startMonth, startDay, 0, 0, 0, 0, time.UTC)
	endUTC := time.Date(endYear, endMonth, endDay, 0, 0, 0, 0, time.UTC)
	return int(endUTC.Unix()/calendarSecondsPerDay - startUTC.Unix()/calendarSecondsPerDay)
}

// sessionListEntry is either a non-selectable group header or a session row.
type sessionListEntry struct {
	Header       string
	SessionIndex int
}

// buildSessionListEntries preserves use-case order and emits each group once.
func buildSessionListEntries(sessions []entity.SessionInfo, now time.Time) []sessionListEntry {
	entries := make([]sessionListEntry, 0, len(sessions)+4)
	openHeaderWritten := false
	lastExitedGroup := ""
	for i, info := range sessions {
		if info.IsCurrent || info.IsActive {
			if !openHeaderWritten {
				entries = append(entries, sessionListEntry{Header: "Open", SessionIndex: -1})
				openHeaderWritten = true
			}
			entries = append(entries, sessionListEntry{SessionIndex: i})
			continue
		}

		group := sessionGroupLabel(info.UpdatedAt, now)
		if group != lastExitedGroup {
			entries = append(entries, sessionListEntry{Header: group, SessionIndex: -1})
			lastExitedGroup = group
		}
		entries = append(entries, sessionListEntry{SessionIndex: i})
	}
	return entries
}

// sessionDetailModel is the flattened, display-ready content of an expanded row.
type sessionDetailModel struct {
	Pages []sessionDetailPage
}

type sessionDetailPage struct {
	WindowHeading string
	TabHeading    string
	Title         string
	Host          string
	URI           string
	HasPage       bool
}

func sessionContentHeight(naturalHeight, maxHeight int) int {
	if naturalHeight <= 0 {
		return 0
	}
	if maxHeight > 0 && naturalHeight > maxHeight {
		return maxHeight
	}
	return naturalHeight
}

// sessionExpandedScrollValue returns the smallest adjustment that reveals the row.
// A row taller than the viewport is aligned to its top.
func sessionExpandedScrollValue(current, pageSize, rowTop, rowHeight float64) float64 {
	if pageSize <= 0 || rowHeight <= 0 {
		return current
	}
	if rowHeight >= pageSize || rowTop < current {
		return rowTop
	}
	if rowBottom := rowTop + rowHeight; rowBottom > current+pageSize {
		return rowBottom - pageSize
	}
	return current
}

func newSessionDetailModel(state *entity.SessionState) sessionDetailModel {
	if state == nil {
		return sessionDetailModel{}
	}
	windows := state.WindowSnapshots()
	multipleWindows := len(windows) > 1
	var model sessionDetailModel
	previousWindow := -1
	previousTab := -1
	for windowIndex, window := range windows {
		multipleTabs := len(window.Tabs) > 1
		for tabIndex, tab := range window.Tabs {
			for _, pane := range tab.Workspace.Root.Panes() {
				page := sessionDetailPage{
					Title:   pane.DisplayTitle(),
					Host:    pane.DisplayHost(),
					URI:     pane.URI,
					HasPage: true,
				}
				if multipleWindows && windowIndex != previousWindow {
					page.WindowHeading = "Window " + strconv.Itoa(windowIndex+1)
				}
				if multipleTabs && (windowIndex != previousWindow || tabIndex != previousTab) {
					page.TabHeading = "Tab " + strconv.Itoa(tabIndex+1)
				}
				previousWindow = windowIndex
				previousTab = tabIndex
				model.Pages = append(model.Pages, page)
			}
		}
	}
	return model
}
