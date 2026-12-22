package component

import (
	"fmt"
	"strconv"
	"strings"

	"bnema.dev/puregotk/v4/glib"
	"bnema.dev/puregotk/v4/gtk"

	"bnema.dev/dumber/internal/application/dto"
	"bnema.dev/dumber/internal/domain/entity"
)

type favoritesSidebarMode int

const (
	favoritesSidebarModeNone favoritesSidebarMode = iota
	favoritesSidebarModeAdd
	favoritesSidebarModeEdit
	favoritesSidebarModeCreateTag
	favoritesSidebarModeBindTag
	favoritesSidebarModeShortcut
)

type favoritesSidebarFocusZone int

const (
	favoritesSidebarFocusSearch favoritesSidebarFocusZone = iota
	favoritesSidebarFocusTags
	favoritesSidebarFocusList
	favoritesSidebarFocusForm
	favoritesSidebarFocusConfirm
)

func (fs *FavoritesSidebar) beginAddForm() {
	fs.mu.Lock()
	if fs.destroyed {
		fs.mu.Unlock()
		return
	}
	fs.mode = favoritesSidebarModeAdd
	fs.editingID = 0
	fs.confirmDelete = false
	fs.confirmDeleteID = 0
	fs.setNoticeLocked("Add favorite: URL, title, tags, shortcut 1-9. Press Ctrl+Enter or Save.")
	fs.mu.Unlock()
	fs.renderForm(nil)
	fs.rebuildList()
}

func (fs *FavoritesSidebar) beginEditForm() {
	fav := fs.selectedFavorite()
	if fav == nil {
		fs.setNotice("Select a favorite to edit")
		return
	}
	fs.mu.Lock()
	if fs.destroyed {
		fs.mu.Unlock()
		return
	}
	fs.mode = favoritesSidebarModeEdit
	fs.editingID = fav.ID
	fs.confirmDelete = false
	fs.confirmDeleteID = 0
	fs.setNoticeLocked("Edit favorite: URL is read-only; use + on the selected favorite to manage tags. Press Ctrl+Enter or Save.")
	fs.mu.Unlock()
	fs.renderForm(fav)
	fs.rebuildList()
}

func (fs *FavoritesSidebar) renderForm(fav *entity.Favorite) {
	if fs == nil || fs.formBox == nil {
		return
	}
	fs.clearForm()
	fs.formURLEntry = gtk.NewSearchEntry()
	fs.formTitleEntry = gtk.NewSearchEntry()
	fs.formTagSearch = gtk.NewSearchEntry()
	fs.formTagMatches = gtk.NewBox(gtk.OrientationHorizontalValue, 3)
	fs.formShortcutEntry = gtk.NewSearchEntry()
	fs.mu.Lock()
	fs.formTagIDs = tagIDSet(favoriteTags(fav))
	fs.mu.Unlock()
	entries := []struct {
		entry *gtk.SearchEntry
		label string
	}{
		{entry: fs.formURLEntry, label: "URL"},
		{entry: fs.formTitleEntry, label: "Title"},
		{entry: fs.formTagSearch, label: "Add tags..."},
		{entry: fs.formShortcutEntry, label: "Shortcut"},
	}
	for _, item := range entries {
		if item.entry == nil {
			continue
		}
		placeholder := item.label
		item.entry.SetPlaceholderText(&placeholder)
		fs.trackTextInputFocus(&item.entry.Widget, &fs.formCallbacks)
		appendOwned(fs.formBox, &item.entry.Widget)
	}
	if fs.formTagMatches != nil {
		fs.formTagMatches.AddCssClass("favorites-sidebar-form-tag-matches")
		appendOwned(fs.formBox, &fs.formTagMatches.Widget)
	}
	fs.setupFormTagSearch()
	fs.formSaveButton = gtk.NewButtonWithLabel("Save")
	if fs.formSaveButton != nil {
		cb := func(_ gtk.Button) {
			fs.submitForm()
		}
		fs.formCallbacks = append(fs.formCallbacks, cb)
		fs.formSaveButton.ConnectClicked(&cb)
		appendOwned(fs.formBox, &fs.formSaveButton.Widget)
	}
	if fav != nil {
		fs.formURL = fav.URL
		fs.formTitle = fav.Title
		fs.formShortcut = ""
		if fav.ShortcutKey != nil {
			fs.formShortcut = strconv.Itoa(*fav.ShortcutKey)
		}
		if fs.formURLEntry != nil {
			fs.formURLEntry.SetText(fs.formURL)
			fs.formURLEntry.SetEditable(false)
		}
		if fs.formTitleEntry != nil {
			fs.formTitleEntry.SetText(fs.formTitle)
		}
		if fs.formShortcutEntry != nil {
			fs.formShortcutEntry.SetText(fs.formShortcut)
		}
	} else {
		fs.formURL, fs.formTitle, fs.formShortcut = "", "", ""
	}
	fs.renderFormTagMatches("")
	fs.formBox.SetVisible(true)
	fs.focusForm()
}

func (fs *FavoritesSidebar) focusForm() {
	fs.scheduleIdle(glib.SourceFunc(func(uintptr) bool {
		if fs == nil {
			return false
		}
		fs.mu.RLock()
		mode := fs.mode
		destroyed := fs.destroyed
		fs.mu.RUnlock()
		if destroyed {
			return false
		}
		if mode == favoritesSidebarModeEdit && fs.formTitleEntry != nil {
			fs.formTitleEntry.GrabFocus()
			return false
		}
		if fs.formURLEntry != nil {
			fs.formURLEntry.GrabFocus()
		}
		return false
	}))
}

// openFormMode returns the mode of the displayed form, or none without a form.
func (fs *FavoritesSidebar) openFormMode() favoritesSidebarMode {
	if fs.formSaveButton == nil {
		return favoritesSidebarModeNone
	}
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	if fs.editingID != 0 {
		return favoritesSidebarModeEdit
	}
	return favoritesSidebarModeAdd
}

// formShows reports whether the displayed form edits favoriteID.
func (fs *FavoritesSidebar) formShows(favoriteID entity.FavoriteID) bool {
	if fs.openFormMode() != favoritesSidebarModeEdit {
		return false
	}
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return fs.editingID == favoriteID
}

// clearForm releases the form controls and forgets the pointers to them. Must be
// called without fs.mu: removing a focused entry can run focus handlers.
func (fs *FavoritesSidebar) clearForm() {
	entries := []*gtk.SearchEntry{fs.formURLEntry, fs.formTitleEntry, fs.formTagSearch, fs.formShortcutEntry}
	fs.formURLEntry, fs.formTitleEntry, fs.formTagSearch, fs.formShortcutEntry = nil, nil, nil, nil
	fs.formTagMatches, fs.formSaveButton = nil, nil
	fs.formCallbacks, fs.formTagMatchCallbacks = nil, nil
	clearBoxChildren(fs.formBox)
	for _, entry := range entries {
		if entry != nil {
			fs.forgetTextInput(&entry.Widget)
		}
	}
}

func (fs *FavoritesSidebar) cancelManagement() bool {
	fs.mu.Lock()
	if fs.destroyed {
		fs.mu.Unlock()
		return false
	}
	active := fs.mode != favoritesSidebarModeNone || fs.confirmDelete
	fs.mode = favoritesSidebarModeNone
	fs.editingID = 0
	fs.confirmDelete = false
	fs.confirmDeleteID = 0
	if active {
		fs.setNoticeLocked("")
	}
	fs.mu.Unlock()
	if fs.formBox != nil {
		fs.moveFocusToListFrom(fs.formBox)
		fs.formBox.SetVisible(false)
	}
	fs.clearForm()
	if fs.tagPromptBox != nil {
		fs.hideTagPrompt()
	}
	fs.rebuildList()
	return active
}

func (fs *FavoritesSidebar) submitForm() bool {
	if fs == nil {
		return false
	}
	fs.mu.RLock()
	mode := fs.mode
	id := fs.editingID
	uc := fs.favoritesUC
	ctx := fs.ctx
	fs.mu.RUnlock()
	if mode != favoritesSidebarModeAdd && mode != favoritesSidebarModeEdit {
		mode = fs.openFormMode() // a tag prompt may be open over the form
	}
	if uc == nil || mode == favoritesSidebarModeNone {
		return false
	}
	url, title, shortcutText := fs.formValues()
	tags := fs.formTagIDsSnapshot()
	if mode == favoritesSidebarModeAdd {
		key, err := parseShortcut(shortcutText)
		if err != nil {
			fs.setNotice(err.Error())
			return true
		}
		input := dto.FavoriteCreateInput{URL: url, Title: title, Tags: tags}
		fav, err := uc.AddFavorite(ctx, input)
		if err != nil {
			fs.setNotice(err.Error())
			return true
		}
		if key != nil && fav != nil {
			if err := uc.SetShortcut(ctx, fav.ID, key); err != nil {
				fs.cancelManagement()
				fs.startLoad()
				fs.setNotice("Added favorite, but failed to set shortcut: " + err.Error())
				return true
			}
		}
	} else {
		key, err := parseShortcut(shortcutText)
		if err != nil {
			fs.setNotice(err.Error())
			return true
		}
		_, err = uc.UpdateFavorite(ctx, dto.FavoriteUpdateInput{ID: id, Title: title, ShortcutKey: key, ShortcutKeySet: true})
		if err != nil {
			fs.setNotice(err.Error())
			return true
		}
		if !fs.updateFavoriteTags(id, tags) {
			return true
		}
	}
	fs.cancelManagement()
	fs.startLoad()
	return true
}

func (fs *FavoritesSidebar) enterShortcutMode() {
	fs.setModeNotice(favoritesSidebarModeShortcut, "Shortcut mode: press 1-9 to assign, Backspace/Delete to clear")
}

func (fs *FavoritesSidebar) setModeNotice(mode favoritesSidebarMode, notice string) {
	fs.mu.Lock()
	if !fs.destroyed {
		fs.mode = mode
		fs.confirmDelete = false
		fs.confirmDeleteID = 0
		fs.setNoticeLocked(notice)
	}
	fs.mu.Unlock()
	fs.rebuildList()
}

func (fs *FavoritesSidebar) setShortcutKey(key *int) bool {
	fav := fs.selectedFavorite()
	if fav == nil {
		fs.setNotice("Select a favorite for shortcut")
		return true
	}
	fs.mu.RLock()
	uc := fs.favoritesUC
	ctx := fs.ctx
	fs.mu.RUnlock()
	if uc == nil {
		return true
	}
	if err := uc.SetShortcut(ctx, fav.ID, key); err != nil {
		fs.setNotice(err.Error())
		return true
	}
	// Keep an open form in step, or Save would undo the change.
	if fs.formShows(fav.ID) && fs.formShortcutEntry != nil {
		text := ""
		if key != nil {
			text = strconv.Itoa(*key)
		}
		fs.formShortcutEntry.SetText(text)
	}
	fs.startLoad()
	return true
}

func (fs *FavoritesSidebar) requestDeleteConfirmation() bool {
	fav := fs.selectedFavorite()
	if fav == nil {
		fs.setNotice("Select a favorite to delete")
		return true
	}
	fs.mu.Lock()
	if !fs.destroyed {
		fs.confirmDelete = true
		fs.confirmDeleteID = fav.ID
		fs.setNoticeLocked("Delete selected favorite? Press Delete again to confirm, Esc to cancel.")
	}
	fs.mu.Unlock()
	fs.rebuildList()
	return true
}

func (fs *FavoritesSidebar) formModeActive() bool {
	if fs == nil {
		return false
	}
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return fs.mode == favoritesSidebarModeAdd || fs.mode == favoritesSidebarModeEdit
}

func (fs *FavoritesSidebar) confirmDeleteActive() bool {
	if fs == nil {
		return false
	}
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return fs.confirmDelete
}

func (fs *FavoritesSidebar) confirmDeleteFavorite() bool {
	fav := fs.selectedFavorite()
	if fav == nil {
		return fs.requestDeleteConfirmation()
	}
	fs.mu.RLock()
	confirmed := fs.confirmDelete
	confirmedID := fs.confirmDeleteID
	uc := fs.favoritesUC
	ctx := fs.ctx
	fs.mu.RUnlock()
	if !confirmed || confirmedID != fav.ID {
		return fs.requestDeleteConfirmation()
	}
	if uc == nil {
		return true
	}
	if err := uc.DeleteFavorite(ctx, fav.ID); err != nil {
		fs.setNotice(err.Error())
		return true
	}
	fs.cancelManagement()
	fs.startLoad()
	return true
}

func (fs *FavoritesSidebar) selectedFavorite() *entity.Favorite {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	if len(fs.displayRows) == 1 {
		return fs.displayRows[0].Favorite
	}
	idx := firstSelectableIndex(fs.displayRows)
	if fs.listBox != nil {
		if row := borrowedSelectedRow(fs.listBox); row != nil {
			idx = listBoxRowIndex(row)
		}
	}
	if idx >= 0 && idx < len(fs.displayRows) {
		return fs.displayRows[idx].Favorite
	}
	return nil
}

func (fs *FavoritesSidebar) setNotice(notice string) {
	fs.mu.Lock()
	if !fs.destroyed {
		fs.setNoticeLocked(notice)
	}
	fs.mu.Unlock()
	fs.rebuildList()
}

func (fs *FavoritesSidebar) formValues() (string, string, string) {
	url, title, shortcut := fs.formURL, fs.formTitle, fs.formShortcut
	if fs.formURLEntry != nil {
		url = fs.formURLEntry.GetText()
	}
	if fs.formTitleEntry != nil {
		title = fs.formTitleEntry.GetText()
	}
	if fs.formShortcutEntry != nil {
		shortcut = fs.formShortcutEntry.GetText()
	}
	return strings.TrimSpace(url), strings.TrimSpace(title), strings.TrimSpace(shortcut)
}

func parseShortcut(text string) (*int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	v, err := strconv.Atoi(text)
	if err != nil || v < 1 || v > 9 {
		return nil, fmt.Errorf("invalid shortcut %q (use 1-9)", text)
	}
	return &v, nil
}
