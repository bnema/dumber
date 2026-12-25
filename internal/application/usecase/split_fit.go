package usecase

// SplitFits reports whether an area of the given width can be split in direction.
// Only left/right splits narrow the panes, so others always fit. A minWidth of 0
// disables the check, and an unknown width (0, not laid out yet) is accepted.
func SplitFits(direction SplitDirection, width, minWidth int) bool {
	if direction != SplitLeft && direction != SplitRight {
		return true
	}
	return minWidth <= 0 || width <= 0 || width >= minWidth
}
