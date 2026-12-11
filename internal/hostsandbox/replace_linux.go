package hostsandbox

import "os"

func replaceable(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && writable(dir, info)
}
