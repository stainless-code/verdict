package testenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// PastSystemTemp is writable with the system temp directory and the directories
// above it passing: every test directory sits below them, Linux shares /tmp,
// and a TMPDIR of your own can sit inside it. A suite whose real processes
// start below such a directory installs it over the shared-directory rule.
// What a test itself makes below the temp directory is still judged.
func PastSystemTemp(writable func(string, fs.FileInfo) bool) func(string, fs.FileInfo) bool {
	above := ancestry(os.TempDir())
	return func(path string, info fs.FileInfo) bool {
		return !slices.ContainsFunc(above, func(dir fs.FileInfo) bool { return os.SameFile(info, dir) }) &&
			writable(path, info)
	}
}

// ancestry is dir and every directory above it, by the name given and as it
// resolves.
func ancestry(dir string) []fs.FileInfo {
	names := upward(filepath.Clean(dir))
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		names = append(names, upward(resolved)...)
	}
	var out []fs.FileInfo
	for _, name := range names {
		if info, err := os.Stat(name); err == nil {
			out = append(out, info)
		}
	}
	return out
}

// upward is the clean path name and the names above it.
func upward(name string) []string {
	if parent := filepath.Dir(name); parent != name {
		return append([]string{name}, upward(parent)...)
	}
	return []string{name}
}
