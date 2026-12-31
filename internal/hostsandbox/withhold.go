package hostsandbox

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Bounds of what [View.Withhold] adds to the view's own mounts, so that both
// stay below the 9000 arguments that bubblewrap takes.
const (
	maxWithheldEntries = 400
	maxWithheldFiles   = 900
	maxWithheldBytes   = 256 << 10
)

// Withheld is how files outside the credential stores are hidden: the mounts,
// which go before any other below their directories, the rebuilt directories to
// turn read-only once every mount is made, and the files that found no room.
type Withheld struct {
	Argv    []string
	Rebuilt []string
	Left    []string
	entries int
	covers  int
	bytes   int
}

// Withhold hides files, the first ones first, and with them the target of each
// that is a link. A directory that holds one is rebuilt from its other entries,
// so that what the host puts in the file's place, as an editor does when it
// saves, stays out too. Where that takes too many mounts, or the view rebuilds
// something there itself, an empty file covers the one that is there now, and
// one that replaces it shows. It never refuses a launch: a file that is gone,
// or finds no room, is no reason to run nothing.
func (v *View) Withhold(files []string) *Withheld {
	out, rebuilt := &Withheld{}, map[string][]string{}
	for _, dir := range parents(files) {
		argv, ok := v.without(dir, files, maxWithheldEntries-out.entries)
		if ok && out.takes(argv) {
			rebuilt[dir] = argv
			out.entries += len(argv) / mountOperands
		}
	}
	// Outer directories first: a mount over one hides what was mounted below.
	out.Rebuilt = slices.Sorted(maps.Keys(rebuilt))
	for _, dir := range out.Rebuilt {
		out.Argv = append(append(out.Argv, Tmpfs, dir), rebuilt[dir]...)
	}
	for _, file := range files {
		out.cover(file)
	}
	return out
}

func parents(files []string) []string {
	var dirs []string
	for _, file := range files {
		if dir := filepath.Dir(file); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

const mountOperands = 3

func (w *Withheld) takes(argv []string) bool {
	size := 0
	for _, arg := range argv {
		size += len(arg) + 1
	}
	if w.bytes+size > maxWithheldBytes {
		return false
	}
	w.bytes += size
	return true
}

func (w *Withheld) cover(file string) {
	target, err := filepath.EvalSymlinks(file)
	if err != nil || target == file && slices.Contains(w.Rebuilt, filepath.Dir(file)) {
		return
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	mount := []string{ROBind, os.DevNull, target}
	if w.covers == maxWithheldFiles || !w.takes(mount) {
		w.Left = append(w.Left, file)
		return
	}
	w.covers++
	w.Argv = append(w.Argv, mount...)
}

// without is dir's other entries, bound back one by one. An entry with a
// second name may be a credential, which the gate refuses to bind and the
// host's own root shows anyway, so its directory stays as it is.
func (v *View) without(dir string, files []string, room int) ([]string, bool) {
	listed, err := os.ReadDir(dir)
	if err != nil || len(listed) > room || v.plansWithin(dir) {
		return nil, false
	}
	argv := []string{}
	for _, e := range listed {
		path := filepath.Join(dir, e.Name())
		info, err := e.Info()
		switch {
		case err != nil || slices.Contains(files, path):
		case info.Mode()&fs.ModeSymlink != 0:
			argv = append(argv, linkEntry(path)...)
		case !info.IsDir() && hardLinked(info):
			return nil, false
		default:
			argv = append(argv, roBindTryOption, path, path)
		}
	}
	return argv, true
}
