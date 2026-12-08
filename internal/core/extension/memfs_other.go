//go:build !linux

package extensioncore

// onDisk has nothing to ask: no other sandbox mounts a memory filesystem.
func onDisk(string) error { return nil }
