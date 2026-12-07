//go:build !linux

package hostsandbox

// replaceable reports nothing: only bubblewrap, on Linux, mounts a view.
func replaceable(string) bool { return false }
