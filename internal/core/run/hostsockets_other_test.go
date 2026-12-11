//go:build !linux

package run

func readKey(string) string { return "none" }
