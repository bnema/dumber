package component

import (
	"context"
	"os"
	"sync"
	"testing"

	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gobject"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/assert"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/ui/gtktest"
)

// runWindowTest runs fn with a sidebar in a real window that takes the focus.
// It is opt-in, so that a plain go test never opens windows on the desktop in
// use: run make test-gtk-windows on an isolated display.
func runWindowTest(t *testing.T, fn func(h *controlsReleaseHarness)) {
	t.Helper()
	if os.Getenv("DUMBER_GTK_WINDOW_TESTS") != "1" {
		t.Skip("opens real windows: set DUMBER_GTK_WINDOW_TESTS=1 on an isolated display")
	}
	gtktest.RunOnMain(t, func() {
		h, done := newControlsReleaseHarness()
		defer done()
		// Focus is only reported in an active window.
		if !assert.True(t, iterateUntil(h.window.IsActive), "the display must activate the test window") {
			return
		}
		fn(h)
	})
}

type controlsReleaseHarness struct {
	fs *FavoritesSidebar
	uc *fakeFavoritesSidebarUC

	window *gtk.Window

	mu   sync.Mutex
	idle []glib.SourceFunc
}

// newControlsReleaseHarness builds a real sidebar in a window, so that controls
// can hold the focus while they are removed. GTK main thread only.
func newControlsReleaseHarness() (*controlsReleaseHarness, func()) {
	tags := []*entity.Tag{{ID: 1, Name: "go"}, {ID: 2, Name: "web"}}
	favorites := []*entity.Favorite{{ID: 1, URL: "https://go.dev", Title: "Go", Tags: []entity.Tag{*tags[0]}}}
	h := &controlsReleaseHarness{uc: &fakeFavoritesSidebarUC{favorites: favorites, tags: tags}}
	h.fs = NewFavoritesSidebar(context.Background(), FavoritesSidebarConfig{FavoritesUC: h.uc})
	h.fs.idleScheduler = func(cb glib.SourceFunc) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.idle = append(h.idle, cb)
	}
	h.fs.allFavorites, h.fs.allTags = favorites, tags
	h.fs.rebuildDisplayRowsLocked()

	window := gtk.NewWindow()
	h.window = window
	window.SetChild(h.fs.Widget())
	h.fs.outerBox.SetVisible(true)
	window.Present()
	h.fs.renderTags()
	h.fs.rebuildList()
	return h, func() {
		h.fs.Destroy()
		window.Destroy()
	}
}

func (h *controlsReleaseHarness) runIdle() {
	h.mu.Lock()
	callbacks := h.idle
	h.idle = nil
	h.mu.Unlock()
	for _, cb := range callbacks {
		cb(0)
	}
}

// iterateUntil runs the main context until done reports true or a deadline
// passes. GTK main thread only.
func iterateUntil(done func() bool) bool {
	expired := false
	expire := glib.SourceFunc(func(uintptr) bool {
		expired = true
		return false
	})
	id := glib.TimeoutAdd(2000, &expire, 0)
	for !done() && !expired {
		glib.MainContextDefault().Iteration(true)
	}
	if !expired {
		glib.SourceRemove(id)
	}
	return done()
}

// assertReleased checks that all widgets get released. GTK keeps a removed
// widget that had the focus until a later turn of the main loop.
func assertReleased(t *testing.T, widgets []*bool, msgAndArgs ...any) {
	t.Helper()
	iterateUntil(func() bool { return gtktest.CountAlive(widgets) == 0 })
	assert.Zero(t, gtktest.CountAlive(widgets), msgAndArgs...)
}

// watchChildren watches everything inside box, but not box itself.
func watchChildren(box *gtk.Box) []*bool {
	return gtktest.WatchTree(&box.Widget)[1:]
}

func click(button *gtk.Button) {
	gobject.SignalEmitByName(&button.Object, "clicked")
}

// firstButton returns the first button of box. The box keeps the only reference.
func firstButton(box *gtk.Box) *gtk.Button {
	child := box.GetFirstChild()
	if child == nil {
		return nil
	}
	child.Unref()
	return gtk.ButtonNewFromInternalPtr(child.GoPointer())
}

func assertNoFormPointers(t *testing.T, fs *FavoritesSidebar) {
	t.Helper()
	assert.Nil(t, fs.formURLEntry)
	assert.Nil(t, fs.formTitleEntry)
	assert.Nil(t, fs.formTagSearch)
	assert.Nil(t, fs.formTagMatches)
	assert.Nil(t, fs.formShortcutEntry)
	assert.Nil(t, fs.formSaveButton)
}

func TestGTKFavoritesSidebarReleasesTagFilters(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs

		old := watchChildren(fs.tagBox)
		assert.GreaterOrEqual(t, len(old), 4)
		fs.renderTags()
		assertReleased(t, old, "redraw releases the buttons")

		old = watchChildren(fs.tagBox)
		fs.focusTagControl(1)
		assert.Equal(t, 1, fs.focusedTagControlIndex())
		click(fs.tagControls[1]) // redraws itself
		assert.Contains(t, fs.selectedTagIDs, entity.TagID(1))
		assertReleased(t, old, "a clicked button is released too")
		assert.Len(t, fs.tagControls, 4)
	})
}

func TestGTKFavoritesSidebarReleasesForm(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs

		fs.beginAddForm()
		old := watchChildren(fs.formBox)
		fs.formURLEntry.GrabFocus()
		assert.True(t, fs.inTextEditContext(), "the focused entry turns text input on")
		assert.True(t, fs.cancelManagement())
		assert.False(t, fs.inTextEditContext(), "text input ends with the removed entry")
		assertNoFormPointers(t, fs)
		assertReleased(t, old, "cancel releases the form")
		assert.NotPanics(t, h.runIdle, "the pending focus idle does nothing")
		assert.False(t, fs.inTextEditContext())
		assert.NotPanics(t, func() { fs.toggleFormTag(2) })

		fs.beginAddForm()
		staleSearch := fs.formTagSearch
		staleSearch.Ref() // its search-changed signal is delayed and still to come
		staleSearch.SetText("web")
		fs.beginEditForm()
		gobject.SignalEmitByName(&staleSearch.Object, "search-changed")
		assert.Equal(t, "✓ go", firstButton(fs.formTagMatches).GetLabel(), "the old search leaves the new form alone")
		staleSearch.Unref()

		old = watchChildren(fs.formBox)
		fs.formTitleEntry.GrabFocus()
		removed := &fs.formTitleEntry.Widget // only compared, never used
		fs.beginEditForm()
		assertReleased(t, old, "reopening releases the previous form")
		// GTK may move the focus to a new entry by itself, never to the old one.
		assert.NotSame(t, removed, fs.textInputWidget)
		h.runIdle()
		assert.Same(t, &fs.formTitleEntry.Widget, fs.textInputWidget, "the focus idle focuses the new form")

		old = watchChildren(fs.formTagMatches)
		assert.NotEmpty(t, old)
		click(firstButton(fs.formTagMatches)) // unselects the only tag
		assert.Empty(t, fs.formTagIDs)
		assertReleased(t, old, "a clicked match is released")
		fs.formTagSearch.SetText("web")
		fs.renderFormTagMatches("web")
		old = watchChildren(fs.formTagMatches)
		click(firstButton(fs.formTagMatches))
		assert.Contains(t, fs.formTagIDs, entity.TagID(2))
		assertReleased(t, old)

		fs.formTitleEntry.SetText(" New title ")
		fs.formShortcutEntry.SetText("4")
		old = watchChildren(fs.formBox)
		click(fs.formSaveButton) // submits and removes itself
		if assert.Len(t, h.uc.updateInputs, 1) && assert.NotNil(t, h.uc.updateInputs[0].ShortcutKey) {
			assert.Equal(t, "New title", h.uc.updateInputs[0].Title)
			assert.Equal(t, 4, *h.uc.updateInputs[0].ShortcutKey)
		}
		assertNoFormPointers(t, fs)
		assertReleased(t, old, "Save releases the form")
	})
}

func TestGTKFavoritesSidebarReleasesTagPrompt(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs

		fs.showCreateTagPrompt()
		old := watchChildren(fs.tagPromptBox)
		assert.True(t, fs.inTextEditContext())
		fs.hideTagPrompt()
		assertReleased(t, old, "hide releases the prompt")
		assert.False(t, fs.inTextEditContext())
		assert.Nil(t, fs.tagNameEntry)
		assert.Nil(t, fs.tagPromptSaveBtn)

		fs.showCreateTagPrompt()
		old = watchChildren(fs.tagPromptBox)
		fs.tagNameEntry.SetText("news")
		gobject.SignalEmitByName(&fs.tagNameEntry.Object, "activate") // removes itself
		assertReleased(t, old)
		assert.Nil(t, fs.tagNameEntry)

		fs.showCreateTagPrompt()
		old = watchChildren(fs.tagPromptBox)
		assert.True(t, fs.showTagBindingPicker())
		assertReleased(t, old, "the picker releases the prompt")
		assert.Nil(t, fs.tagNameEntry)
		assert.Nil(t, fs.tagPromptSaveBtn)
		assert.False(t, fs.inTextEditContext())

		old = watchChildren(fs.tagPromptBox)
		fs.showTagBindingPicker()
		assertReleased(t, old, "redraw releases the picker")

		old = watchChildren(fs.tagPromptBox)
		click(firstButton(fs.tagPromptBox)) // unbinds "go" and removes itself
		if assert.Len(t, h.uc.untagged, 1) {
			assert.Equal(t, entity.TagID(1), h.uc.untagged[0].tagID)
		}
		assertReleased(t, old, "a clicked binding is released")
	})
}

func TestGTKFavoritesSidebarKeepsKeyboardFocus(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs
		settle := func() {
			h.runIdle()
			for glib.MainContextDefault().Iteration(false) {
			}
		}
		for _, step := range []struct {
			name        string
			open, close func()
		}{
			{"tag created", fs.showCreateTagPrompt, func() { fs.createTag("news") }},
			{"prompt canceled", fs.showCreateTagPrompt, func() { fs.cancelManagement() }},
			{"form canceled", fs.beginEditForm, func() { fs.cancelManagement() }},
			{"form saved", fs.beginEditForm, func() { fs.submitForm() }},
		} {
			step.open()
			settle()
			assert.True(t, fs.inTextEditContext(), step.name)
			step.close()
			settle()
			assert.True(t, fs.listBox.HasFocus(), "%s: the list takes the focus back", step.name)
			assert.True(t, fs.listHasFocus(), step.name)
			assert.False(t, fs.inTextEditContext(), step.name)
		}
	})
}

func TestGTKFavoritesSidebarFormSurvivesTagPrompt(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs
		for i, closePrompt := range []func(){
			fs.hideTagPrompt,
			func() { fs.createTag("news") },
			func() {}, // Save with the prompt still open
		} {
			fs.beginEditForm()
			fs.showCreateTagPrompt()
			closePrompt()
			h.runIdle()
			if i < 2 {
				assert.True(t, fs.formModeActive(), "the form is active again")
				assert.True(t, fs.inTextEditContext(), "the form takes the focus back")
			}
			click(fs.formSaveButton)
			assert.Len(t, h.uc.updateInputs, i+1, "Save works")
			assertNoFormPointers(t, fs)
			assert.Nil(t, fs.tagNameEntry)
		}

		fs.beginAddForm()
		fs.showCreateTagPrompt()
		fs.hideTagPrompt()
		assert.Equal(t, favoritesSidebarModeAdd, fs.mode)
	})
}

func TestGTKFavoritesSidebarFormFollowsDirectChanges(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs
		fs.beginEditForm()
		h.runIdle()

		fs.toggleFavoriteTag(1, 2)
		assert.ElementsMatch(t, []entity.TagID{1, 2}, fs.formTagIDsSnapshot(), "a tag added with + is kept by Save")
		fs.toggleFavoriteTag(1, 1)
		assert.ElementsMatch(t, []entity.TagID{2}, fs.formTagIDsSnapshot(), "a removed tag stays removed")
		fs.toggleFavoriteTag(99, 1)
		assert.ElementsMatch(t, []entity.TagID{2}, fs.formTagIDsSnapshot(), "other favorites do not change the form")

		key := 4
		fs.enterShortcutMode()
		assert.True(t, fs.setShortcutKey(&key))
		assert.Equal(t, "4", fs.formShortcutEntry.GetText())
		fs.setShortcutKey(nil)
		assert.Empty(t, fs.formShortcutEntry.GetText())
		fs.setShortcutKey(&key)

		fs.showCreateTagPrompt()
		assert.False(t, fs.handleReturnKey(0), "Enter goes to the focused button, not to the selected favorite")
		assert.True(t, fs.handleReturnKey(gdk.ControlMaskValue), "Ctrl+Enter saves")
		if assert.Len(t, h.uc.updateInputs, 1) && assert.NotNil(t, h.uc.updateInputs[0].ShortcutKey) {
			assert.Equal(t, 4, *h.uc.updateInputs[0].ShortcutKey)
		}
	})
}

func TestGTKFavoritesSidebarDestroyReleasesControls(t *testing.T) {
	runWindowTest(t, func(h *controlsReleaseHarness) {
		fs := h.fs

		fs.beginAddForm()
		fs.showCreateTagPrompt()
		old := append(watchChildren(fs.tagBox), watchChildren(fs.formBox)...)
		old = append(old, watchChildren(fs.tagPromptBox)...)
		assert.True(t, fs.inTextEditContext())

		fs.Destroy()
		assertReleased(t, old, "Destroy releases the controls")
		assert.Nil(t, fs.tagControls)
		assert.Nil(t, fs.tagNameEntry)
		assert.Nil(t, fs.tagPromptSaveBtn)
		assertNoFormPointers(t, fs)
		assert.False(t, fs.inTextEditContext())
		assert.NotPanics(t, h.runIdle)
		assert.NotPanics(t, fs.Destroy)
	})
}
