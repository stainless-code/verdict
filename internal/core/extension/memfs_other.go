//go:build !linux

package extensioncore

func onDisk(string) error { return nil }
