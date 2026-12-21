package asynccallback

import (
	"testing"

	"bnema.dev/puregotk/v4/glib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewOneShot_ReleasesItsSlotWhenItRuns(t *testing.T) {
	// More operations than there are callback slots.
	const operations = 2500
	calls := 0
	for i := range operations {
		cb := NewOneShot(func(resPtr uintptr) {
			calls++
			assert.Equal(t, uintptr(i), resPtr)
		})
		require.NotZero(t, glib.NewCallback(cb))
		(*cb)(0, uintptr(i), 0)
		require.Error(t, glib.UnrefCallback(cb), "the slot must already be released")
	}
	assert.Equal(t, operations, calls)
}
