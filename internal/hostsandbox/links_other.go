//go:build !unix

package hostsandbox

import "io/fs"

// hardLinked reports nothing: no host without unix link counts runs a view.
func hardLinked(fs.FileInfo) bool { return false }

// writable reports nothing: no host without unix owners runs a view.
func writable(string, fs.FileInfo) bool { return false }

// inode is the same for every file here, so [os.SameFile] alone decides.
func inode(fs.FileInfo) uint64 { return 0 }
