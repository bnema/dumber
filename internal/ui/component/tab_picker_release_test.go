package component

import (
	"context"
	"testing"

	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/puregotk/v4/gtk"
	"github.com/stretchr/testify/assert"
)

// selectedRowIndex returns the index of the selected row, or -1.
func selectedRowIndex(listBox *gtk.ListBox) int {
	return listBoxRowIndex(borrowedSelectedRow(listBox))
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
