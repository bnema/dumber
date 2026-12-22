package component

import (
	"bnema.dev/dumber/internal/ui/gtktest"
	"bnema.dev/puregotk/v4/gtk"
)

// watchRows watches every row of listBox and their descendants.
func watchRows(listBox *gtk.ListBox) []*bool {
	var widgets []*bool
	for i := 0; ; i++ {
		row := borrowedRowAt(listBox, i)
		if row == nil {
			return widgets
		}
		widgets = append(widgets, gtktest.WatchTree(&row.Widget)...)
	}
}

// selectedRowIndex returns the index of the selected row, or -1.
func selectedRowIndex(listBox *gtk.ListBox) int {
	return listBoxRowIndex(borrowedSelectedRow(listBox))
}
