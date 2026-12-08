//go:build unix && !linux && !darwin

package hostsandbox

// aclLetsOthersWrite reports nothing: verdict is not shipped here and reads no
// access list, so the mode alone decides.
func aclLetsOthersWrite(string, uint32, func(gid uint32) bool) bool { return false }
