package component

import (
	"testing"
	"time"

	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/assert"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/gtktest"
)

func TestGTKHistorySidebarReleasesRows(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.Local)
		entries := []*entity.HistoryEntry{
			{ID: 1, URL: "https://one.example", LastVisited: now.Add(-5 * time.Minute)},
			{ID: 2, URL: "https://two.example", LastVisited: now.Add(-48 * time.Hour)},
		}

		var idle []glib.SourceFunc
		runIdle := func() {
			for len(idle) > 0 {
				cb := idle[0]
				idle = idle[1:]
				cb(0)
			}
		}
		listBox := gtk.NewListBox()
		defer listBox.Unref()
		hs := newTestSidebarSearchHarness()
		hs.listBox = listBox
		hs.visible = true
		hs.now = func() time.Time { return now }
		hs.idleScheduler = func(cb glib.SourceFunc) { idle = append(idle, cb) }

		hs.totalLoaded = len(entries)
		hs.setDisplayGroupsLocked(groupHistoryByDayAt(entries, now))
		hs.rebuildList()

		// header, entry, header, entry
		listBox.SelectRow(borrowedRowAt(listBox, 3))
		hs.preserveScrollAndSelection()
		old := watchRows(listBox)
		assert.Greater(t, len(old), 4)
		hs.rebuildList()
		assert.Zero(t, gtktest.CountAlive(old), "rebuild releases the entry and header rows")
		assert.Equal(t, 3, selectedRowIndex(listBox), "selection is restored")

		now = now.Add(10 * time.Minute)
		hs.updateRelativeTimeLabelsOnMain()
		if assert.Len(t, hs.relativeTimeLabelBinds, len(entries)) {
			for i, binding := range hs.relativeTimeLabelBinds {
				assert.Equal(t, relativeTimeAt(entries[i].LastVisited, now), binding.label.GetText())
			}
		}

		old = watchRows(listBox)
		hs.scheduleClearList()
		runIdle()
		assert.Zero(t, gtktest.CountAlive(old), "scheduled clear releases the rows")
		assert.Empty(t, hs.relativeTimeLabelBinds)
		assert.NotPanics(t, hs.updateRelativeTimeLabelsOnMain)

		hs.setDisplayGroupsLocked(nil)
		for _, loading := range []bool{false, true} {
			hs.totalLoaded, hs.isLoading = 1, false // empty row
			if loading {
				hs.totalLoaded, hs.isLoading = 0, true
			}
			hs.rebuildList()
			old = watchRows(listBox)
			assert.Len(t, old, 2, "row and label")
			hs.rebuildList()
			assert.Zero(t, gtktest.CountAlive(old), "loading=%v", loading)
		}

		hs.setDisplayGroupsLocked(groupHistoryByDayAt(entries, now))
		hs.rebuildList()
		old = watchRows(listBox)
		hs.Destroy()
		assert.Zero(t, gtktest.CountAlive(old), "Destroy releases the rows")
		assert.NotPanics(t, hs.Destroy)
	})
}

func TestGTKFavoritesSidebarReleasesRows(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		shortcut := 3
		favorites := []*entity.Favorite{
			{ID: 1, URL: "https://one.example", ShortcutKey: &shortcut, Tags: []entity.Tag{{ID: 1, Name: "go"}}},
			{ID: 2, URL: "https://two.example"},
		}
		listBox := gtk.NewListBox()
		defer listBox.Unref()
		fs := newFavoritesSidebarHarness(favorites, nil)
		fs.listBox = listBox
		fs.allFavorites = favorites
		fs.rebuildDisplayRowsLocked()
		fs.setNoticeLocked("notice")
		fs.rebuildList()

		old := watchRows(listBox)
		// Row, box, title, subtitle box, URL, badge, tag box and chip; then 5 and 2.
		assert.Len(t, old, 15)
		listBox.SelectRow(borrowedRowAt(listBox, 1))
		fs.rebuildList()
		assert.Zero(t, gtktest.CountAlive(old), "rebuild releases favorite and notice rows")
		assert.Equal(t, 0, selectedRowIndex(listBox), "a rebuild selects the first favorite")

		old = watchRows(listBox)
		fs.displayRows = nil
		fs.rebuildList()
		assert.Zero(t, gtktest.CountAlive(old))

		old = watchRows(listBox)
		assert.Len(t, old, 2, "a lone notice row and its label")
		fs.rebuildDisplayRowsLocked()
		fs.rebuildList()
		assert.Zero(t, gtktest.CountAlive(old), "rebuild releases a lone notice row")

		old = watchRows(listBox)
		fs.Destroy()
		assert.Zero(t, gtktest.CountAlive(old), "Destroy releases the rows")
		assert.NotPanics(t, fs.Destroy)
	})
}
