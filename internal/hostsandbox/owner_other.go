//go:build !unix

package hostsandbox

import "io/fs"

// OwnedByAnotherUser is never true where a file carries no user id: Windows
// gives each user a temp directory of their own.
func OwnedByAnotherUser(fs.FileInfo) bool { return false }

// WritableByOthers is never true here either: the mode Go reports on Windows
// says nothing about who may write, which its access lists decide.
func WritableByOthers(string, fs.FileInfo) bool { return false }
