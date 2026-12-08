// Package sandboxmsg holds what verdict says about a sandbox it cannot build,
// for the test helper that reads it back. It imports nothing, because the
// sandbox packages' own tests import that helper.
package sandboxmsg

// BwrapMissing is why a Linux host with no bubblewrap has no review sandbox.
const BwrapMissing = "bubblewrap (bwrap) is not on PATH"
