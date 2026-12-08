//go:build !unix

package run

import "io/fs"

// ownedByAnotherUser is never true where a file carries no user id: Windows
// gives each user a temp directory of their own.
func ownedByAnotherUser(fs.FileInfo) bool { return false }

// writableByOthers is never true here either: the mode Go reports on Windows
// says nothing about who may write, which its access lists decide.
func writableByOthers(fs.FileInfo) bool { return false }
