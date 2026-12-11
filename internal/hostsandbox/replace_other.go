//go:build !linux

package hostsandbox

func replaceable(string) bool { return false }
