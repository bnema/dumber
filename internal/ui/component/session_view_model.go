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
	Title     string
	Subtitle  string
	Status    string
	Current   bool
	ActiveURI string
}

func newSessionRowModel(info entity.SessionInfo, relativeTime string) sessionRowModel {
	model := sessionRowModel{Title: "No saved pages"}
	if info.State != nil {
		if pane := info.State.ActivePane(); pane != nil {
			model.Title = pane.DisplayTitle()
			model.ActiveURI = pane.URI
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
	daysAgo := calendarDaysBetween(updatedAt.In(now.Location()), now)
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

// calendarDaysBetween counts date changes between two times. It never builds a
// local midnight, which does not exist on some daylight-saving transitions.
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
}

// sessionLayoutGeometry is the allocation state used to detect a settled frame.
type sessionLayoutGeometry struct {
	rowHeight     int
	naturalHeight int
	upper         float64
	pageSize      float64
}

// sessionLayoutSettled reports whether expansion layout has stopped changing.
// The frame limit is a fallback for content that never reaches stable geometry.
func sessionLayoutSettled(previous, current sessionLayoutGeometry, frame, maxFrames int) bool {
	if frame >= maxFrames {
		return true
	}
	if current.rowHeight <= 0 || current.upper <= 0 || current.pageSize <= 0 {
		return false
	}
	// Allocated content must match its current natural measurement and remain
	// unchanged beyond the initial baseline; collapsed allocations are not enough.
	return current.rowHeight == current.naturalHeight && current == previous && frame > 2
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

// sessionModalWidth narrows the modal so it fits in the window.
func sessionModalWidth(width, windowWidth, sideGap int) int {
	if windowWidth <= 2*sideGap {
		return width
	}
	return min(width, windowWidth-2*sideGap)
}

// sessionTopMargin derives the modal's top margin from the allocated host.
// Short hosts give up margin first so the chrome and one row remain visible.
func sessionTopMargin(hostHeight, fallbackHeight int, marginPct float64, chromeHeight, minRowHeight int) int {
	height := hostHeight
	if height <= 0 {
		height = fallbackHeight
	}
	margin := int(float64(height) * marginPct)
	if hostHeight > 0 {
		margin = min(margin, max(0, hostHeight-chromeHeight-minRowHeight))
	}
	return max(0, margin)
}

// sessionListHeightNeedsApply reports whether geometry changed since the last
// applied size. Host and scale changes invalidate even an equal pixel height.
func sessionListHeightNeedsApply(
	height, width, hostWidth, hostHeight int, scale float64,
	appliedHeight, appliedWidth, appliedHostWidth, appliedHostHeight int, appliedScale float64,
) bool {
	return height != appliedHeight || width != appliedWidth ||
		hostWidth != appliedHostWidth || hostHeight != appliedHostHeight || scale != appliedScale
}

// sessionMaxListHeight caps the list so the whole modal fits in the window.
func sessionMaxListHeight(budget, windowHeight, chrome, minHeight int) int {
	if windowHeight <= 0 {
		return budget
	}
	return min(budget, max(windowHeight-chrome, minHeight))
}

// sessionExpandedScrollTarget returns the smallest adjustment that reveals the
// row and reports whether the current upper bound can represent it without
// clamping. A row taller than the viewport is aligned to its top.
func sessionExpandedScrollTarget(current, pageSize, rowTop, rowHeight, upper float64) (float64, bool) {
	if pageSize <= 0 || rowHeight <= 0 {
		return current, true
	}
	value := current
	switch {
	case rowHeight >= pageSize || rowTop < current:
		value = rowTop
	case rowTop+rowHeight > current+pageSize:
		value = rowTop + rowHeight - pageSize
	}
	maxValue := upper - pageSize
	return value, upper > 0 && value >= 0 && value <= maxValue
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
					Title: pane.DisplayTitle(),
					Host:  pane.DisplayHost(),
					URI:   pane.URI,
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
