//go:build !unix

package hostsandbox

import "io/fs"

func hardLinked(fs.FileInfo) bool { return false }

func writable(string, fs.FileInfo) bool { return false }

func inode(fs.FileInfo) uint64 { return 0 }

func names(fs.FileInfo) uint64 { return 0 }
