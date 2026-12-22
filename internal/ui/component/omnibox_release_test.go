package component

import (
	"context"
	"testing"

	"bnema.dev/dumber/internal/ui/gtktest"
	"github.com/stretchr/testify/assert"
)

func releaseTestSuggestions() []Suggestion {
	return []Suggestion{
		{URL: "https://example.com", Title: "Example", IsFavorite: true},
		{URL: "https://example.org", Title: "Example org"},
	}
}

func TestGTKOmniboxReleasesRows(t *testing.T) {
	modes := map[string]func(o *Omnibox){
		"suggestions": func(o *Omnibox) {
			o.updateSuggestions(releaseTestSuggestions(), "")
		},
		"favorites": func(o *Omnibox) {
			o.viewMode = ViewModeFavorites
			o.updateFavorites([]Favorite{{ID: 1, URL: "https://example.com", Title: "Example"}}, "")
		},
		"bangs": func(o *Omnibox) {
			o.updateBangSuggestions([]BangSuggestion{{Key: "g", Description: "Search"}})
		},
	}
	releases := map[string]func(o *Omnibox){
		"rebuild":    func(o *Omnibox) { o.rebuildList() },
		"remove all": func(o *Omnibox) { o.listBox.RemoveAll() },
		"hide": func(o *Omnibox) {
			o.visible = true
			o.Hide(o.ctx)
		},
		"destroy": func(o *Omnibox) { o.Destroy() },
	}

	for modeName, populate := range modes {
		for releaseName, release := range releases {
			t.Run(modeName+"/"+releaseName, func(t *testing.T) {
				gtktest.RunOnMain(t, func() {
					o := NewOmnibox(context.Background(), OmniboxConfig{})
					if !assert.NotNil(t, o) {
						return
					}
					defer o.Destroy()

					populate(o)
					o.selectIndex(0)
					widgets := watchRows(t, o.listBox)
					assert.NotEmpty(t, widgets)
					assert.Equal(t, len(widgets), gtktest.CountAlive(widgets))

					release(o)
					assert.Zero(t, gtktest.CountAlive(widgets), "removed rows are released")
				})
			})
		}
	}
}

func TestGTKOmniboxSelectionAndFavoriteStar(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		o := NewOmnibox(context.Background(), OmniboxConfig{})
		if !assert.NotNil(t, o) {
			return
		}
		defer o.Destroy()
		o.updateSuggestions(releaseTestSuggestions(), "")
		widgets := watchRows(t, o.listBox)

		o.selectIndex(1)
		if selected := borrowedSelectedRow(o.listBox); assert.NotNil(t, selected) {
			assert.Equal(t, 1, listBoxRowIndex(selected))
		}
		assert.Equal(t, 1, o.selectedIndex)
		o.selectPrevious()
		assert.Equal(t, 0, o.selectedIndex)

		o.listBox.Allocate(400, 400, -1, nil)
		o.selectedIndex, o.hasNavigated = -1, false
		o.handleListHoverSelection(1)
		assert.Equal(t, 0, o.selectedIndex, "hover selects the row under the pointer")

		row := borrowedRowAt(o.listBox, 1)
		slot := favoriteStarSlotForRow(row)
		if !assert.NotNil(t, slot) {
			return
		}
		for range 2 {
			o.updateRowFavoriteIndicator(1, "https://example.org", true)
			assert.True(t, row.HasCssClass("omnibox-row-favorite"))
			assert.True(t, slot.GetVisible())
			star := gtktest.WatchTree(t, &slot.Widget)[1:]
			assert.Len(t, star, 1)

			o.updateRowFavoriteIndicator(1, "https://example.org", false)
			assert.False(t, row.HasCssClass("omnibox-row-favorite"))
			assert.False(t, slot.GetVisible())
			assert.Zero(t, gtktest.CountAlive(star), "the removed star is released")
		}

		o.listBox.RemoveAll()
		assert.Zero(t, gtktest.CountAlive(widgets), "removed rows are released")
	})
}

func TestGTKOmniboxDestroyTwiceLeavesEntryAlone(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		o := NewOmnibox(context.Background(), OmniboxConfig{})
		if !assert.NotNil(t, o) {
			return
		}
		o.updateSuggestions(releaseTestSuggestions(), "")
		o.selectIndex(0) // removing a selected row emits row-selected
		o.entry.SetText("exa")
		o.realInput, o.ghostSuffix, o.insertCompletion = "exa", "", true

		o.Destroy()
		assert.Equal(t, "exa", o.entry.GetText(), "releasing the rows adds no ghost text")
		assert.NotPanics(t, o.Destroy)
		assert.NotPanics(t, func() { o.updateRowFavoriteIndicator(0, "https://example.com", true) })
	})
}
