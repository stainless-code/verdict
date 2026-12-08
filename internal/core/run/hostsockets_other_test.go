//go:build !linux

package run

// readKey has no keyring to read outside Linux.
func readKey(string) string { return "none" }
