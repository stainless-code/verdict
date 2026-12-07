//go:build !unix

package run

import "io/fs"

// ownedByAnotherUser is never true where a file carries no user id: Windows
// gives each user a temp directory of their own.
func ownedByAnotherUser(fs.FileInfo) bool { return false }
