//go:build !unix

package hostsandbox

import "io/fs"

// hardLinked reports nothing: no host without unix link counts runs a view.
func hardLinked(fs.FileInfo) bool { return false }
