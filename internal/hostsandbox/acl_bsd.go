//go:build unix && !linux && !darwin

package hostsandbox

func aclLetsOthersWrite(string, uint32, func(gid uint32) bool) bool { return false }
