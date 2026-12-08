package hostsandbox

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/jq"
)

// FirstWritable is the first directory above cwd, up to the filesystem root,
// that writes reports. One that cannot be read about counts: nothing shows
// that it is private.
func FirstWritable(cwd string, stat func(string) (fs.FileInfo, error), writes func(string, fs.FileInfo) bool) string {
	for dir := filepath.Dir(cwd); ; dir = filepath.Dir(dir) {
		if info, err := stat(dir); err != nil || writes(dir, info) {
			return dir
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}

// Replaceable is the first directory a lookup of path goes through, links
// followed, or what it leads to, that writes reports, "" when there is none:
// whoever can write one of them can put something else at path.
func Replaceable(path string, writes func(string, fs.FileInfo) bool) (string, error) {
	resolved, walked, err := walk(path)
	if err != nil {
		return "", err
	}
	for _, name := range append(uniquePaths(walked.looked), resolved) {
		info, err := os.Stat(name)
		if err != nil {
			return "", jq.Sealed("inspect "+name, err)
		}
		if writes(name, info) {
			return name, nil
		}
	}
	return "", nil
}

// CacheHome is the user cache directory env names on goos: XDG_CACHE_HOME when
// absolute, else the platform's own, as [os.UserCacheDir] names it —
// %LocalAppData% on Windows, under HOME elsewhere — "" when none is set.
func CacheHome(env map[string]string, goos string) string {
	if xdg := env["XDG_CACHE_HOME"]; filepath.IsAbs(xdg) {
		return xdg
	}
	home := env["HOME"]
	switch {
	case goos == "windows":
		if local := env["LOCALAPPDATA"]; filepath.IsAbs(local) {
			return local
		}
		return ""
	case !filepath.IsAbs(home):
		return ""
	case goos == "darwin":
		return filepath.Join(home, "Library", "Caches")
	}
	return filepath.Join(home, ".cache")
}
