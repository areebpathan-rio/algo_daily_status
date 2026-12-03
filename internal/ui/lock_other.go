//go:build !windows

package ui

// AcquireWorkerLock is a no-op on non-Windows platforms.
func AcquireWorkerLock() (func(), error) {
	return func() {}, nil
}
