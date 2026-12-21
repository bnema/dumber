//go:build !(linux && (amd64 || arm64))

package sigstack

// Repair is a no-op outside linux/amd64 and linux/arm64.
func Repair(_ ...int) Result { return Result{} }

// Snapshot is empty outside linux/amd64 and linux/arm64.
type Snapshot struct{}

// Capture is a no-op outside linux/amd64 and linux/arm64.
func Capture(_ ...int) Snapshot { return Snapshot{} }

// Restore is a no-op outside linux/amd64 and linux/arm64.
func (Snapshot) Restore() error { return nil }
