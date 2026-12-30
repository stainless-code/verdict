package hostsandbox

// ReviewHead is how bubblewrap starts the filesystem of a review: the host's
// own, read-only.
func ReviewHead() []string { return []string{ROBind, "/", "/"} }

// ReviewSpaces are the namespaces a review gets of its own, and no capability:
// a verdict run as root would hand it on to undo the mounts.
func ReviewSpaces() []string {
	return []string{"--dev", devicesRoot, "--proc", "/proc", "--unshare-pid", CapDrop, everyCapability}
}

// ReviewNetwork gives a review a network of its own.
const ReviewNetwork = "--unshare-net"

// ReviewProbe is the smallest launch that needs from a host what a review
// needs. verdict doctor runs it, and so does the step init --ci writes, so
// neither can call a host ready that run refuses.
func ReviewProbe() []string {
	return append(append(ReviewHead(), ReviewSpaces()...), ReviewNetwork, "true")
}
