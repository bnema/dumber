package component

import (
	"context"
	"testing"

	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/puregotk/v4/gdk"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/assert"
)

// selectedRowIndex returns the index of the selected row, or -1.
func selectedRowIndex(listBox *gtk.ListBox) int {
	return listBoxRowIndex(borrowedSelectedRow(listBox))
}

func TestGTKTabPickerKeyboardSelection(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		var chosen []TabPickerItem
		tp := NewTabPicker(ctx, TabPickerConfig{OnSelect: func(item TabPickerItem) { chosen = append(chosen, item) }})
		defer tp.Destroy()
		items := []TabPickerItem{{TabID: "a", Title: "A"}, {TabID: "b", Title: "B"}, {IsNew: true, Index: -1}}
		tp.Show(ctx, items)

		for _, step := range []struct {
			key  int
			want int
		}{{gdk.KEY_Down, 1}, {gdk.KEY_j, 2}, {gdk.KEY_Down, 0}, {gdk.KEY_Up, 2}, {gdk.KEY_k, 1}} {
			assert.True(t, tp.handleKeyPress(uint(step.key)))
			assert.Equal(t, step.want, tp.selectedIndex)
			assert.Equal(t, step.want, selectedRowIndex(tp.listBox))
		}
		tp.handleKeyPress(uint(gdk.KEY_Return))
		assert.False(t, tp.IsVisible())

		tp.Show(ctx, items)
		tp.handleKeyPress(uint(gdk.KEY_2))
		tp.Show(ctx, items)
		tp.handleKeyPress(uint(gdk.KEY_n))
		assert.Equal(t, []TabPickerItem{items[1], items[1], items[2]}, chosen)
	})
}

func TestGTKTabPickerReleasesRows(t *testing.T) {
	gtktest.RunOnMain(t, func() {
		ctx := context.Background()
		tp := NewTabPicker(ctx, TabPickerConfig{})
		items := []TabPickerItem{{TabID: "a", Title: "A"}, {TabID: "b", Title: "B"}, {IsNew: true, Index: -1}}

		tp.Show(ctx, items)
		rows := watchRows(t, tp.listBox)
		assert.Len(t, rows, 9, "row, box and label for each item")
		assert.Equal(t, len(rows), gtktest.CountAlive(rows))
		tp.listBox.SelectRow(borrowedRowAt(tp.listBox, 1))
		assert.Equal(t, 1, tp.selectedIndex)

		tp.populateList()
		assert.Zero(t, gtktest.CountAlive(rows), "repopulating releases the previous rows")
		assert.Equal(t, 0, selectedRowIndex(tp.listBox))
		assert.Equal(t, 0, tp.selectedIndex)

		rows = watchRows(t, tp.listBox)
		tp.Hide(ctx)
		assert.Zero(t, gtktest.CountAlive(rows), "hiding releases the rows")

		tp.Show(ctx, items)
		rows = watchRows(t, tp.listBox)
		tp.Destroy()
		tp.Destroy()
		assert.Zero(t, gtktest.CountAlive(rows), "destroying releases the rows")
		assert.False(t, tp.IsVisible())
	})
}
