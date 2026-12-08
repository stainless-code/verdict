package testenv

import (
	"io/fs"
	"os"
)

// PastSystemTemp is writable with the system temp directory passing: every test
// directory sits below it, and Linux shares it. A suite whose real processes
// start below such a directory installs it over the shared-directory rule.
func PastSystemTemp(writable func(fs.FileInfo) bool) func(fs.FileInfo) bool {
	temp, err := os.Stat(os.TempDir())
	return func(info fs.FileInfo) bool {
		return (err != nil || !os.SameFile(info, temp)) && writable(info)
	}
}
