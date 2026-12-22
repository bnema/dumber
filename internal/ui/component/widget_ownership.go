package component

import "bnema.dev/puregotk/v4/gtk"

// puregotk constructors and getters hand the caller a reference of its own.
// The helpers below drop it once a parent holds the widget, so removing the
// widget from its parent releases it. The Go pointer stays usable only while
// the widget has a parent: never keep it past a removal.

// appendOwned appends a newly created child to box and hands it our reference.
func appendOwned(box *gtk.Box, child *gtk.Widget) {
	box.Append(child)
	child.Unref()
}

// setOwnedRowChild sets a newly created child on row and hands it our reference.
func setOwnedRowChild(row *gtk.ListBoxRow, child *gtk.Widget) {
	row.SetChild(child)
	child.Unref()
}

// appendOwnedRow appends a newly created row to listBox and hands it our reference.
func appendOwnedRow(listBox *gtk.ListBox, row *gtk.ListBoxRow) {
	listBox.Append(&row.Widget)
	row.Unref()
}

// appendStaticRow appends a row that only shows label, a newly created widget,
// and cannot be selected.
func appendStaticRow(listBox *gtk.ListBox, label *gtk.Label) {
	row := gtk.NewListBoxRow()
	if row == nil {
		label.Unref()
		return
	}
	row.SetSelectable(false)
	row.SetCanFocus(false)
	row.SetActivatable(false)
	setOwnedRowChild(row, &label.Widget)
	appendOwnedRow(listBox, row)
}

// borrowedRowAt returns the row at index, or nil. The list keeps the only
// reference: do not use the row after the list may have been rebuilt.
func borrowedRowAt(listBox *gtk.ListBox, index int) *gtk.ListBoxRow {
	row := listBox.GetRowAtIndex(index)
	if row != nil {
		row.Unref()
	}
	return row
}

// borrowedSelectedRow returns the selected row, or nil, under the same rule as
// borrowedRowAt.
func borrowedSelectedRow(listBox *gtk.ListBox) *gtk.ListBoxRow {
	row := listBox.GetSelectedRow()
	if row != nil {
		row.Unref()
	}
	return row
}
