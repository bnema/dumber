package usecase

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSplitFits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		direction SplitDirection
		width     int
		minWidth  int
		want      bool
	}{
		{name: "wide enough", direction: SplitRight, width: 1600, minWidth: 1200, want: true},
		{name: "exactly the minimum", direction: SplitRight, width: 1200, minWidth: 1200, want: true},
		{name: "too narrow right", direction: SplitRight, width: 1199, minWidth: 1200, want: false},
		{name: "too narrow left", direction: SplitLeft, width: 800, minWidth: 1200, want: false},
		{name: "vertical split ignores width", direction: SplitDown, width: 800, minWidth: 1200, want: true},
		{name: "check disabled", direction: SplitRight, width: 300, minWidth: 0, want: true},
		{name: "unknown width", direction: SplitRight, width: 0, minWidth: 1200, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, SplitFits(tt.direction, tt.width, tt.minWidth))
		})
	}
}
