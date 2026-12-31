package hostsandbox

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Bounds of what [View.Withhold] adds to the view's own mounts. bubblewrap
// takes 9000 arguments, of which reservedArguments are for everything else.
const (
	bwrapArguments     = 9000
	reservedArguments  = 900
	maxWithheldEntries = 400
	maxWithheldBytes   = 512 << 10
	mountOperands      = 3
)

// Withheld is how files outside the credential stores are hidden: the mounts,
// which go before any other below their directories, the rebuilt directories to
// turn read-only once every mount is made, the paths hidden by them, and the
// files that found no room.
type Withheld struct {
	Hidden  []string
	Argv    []string
	Rebuilt []string
	Left    []string
}

type withholding struct {
	view    *View
	hide    map[string]bool
	rebuilt map[string][]string
	covers  [][]string
	hidden  []string
	left    []string
	entries int
	room    int
	bytes   int
}

// Withhold hides the files of every group, a group only with what the ones
// before it left, and with each file the target of one that is a link. A
// directory that holds one is rebuilt from its other entries, so that what the
// host puts in the file's place, as an editor does when it saves, stays out
// too. Where that takes too many mounts, or the view rebuilds something there
// itself, an empty file covers the one that is there now, and one that
// replaces it shows. A file that is gone needs no hiding.
func (v *View) Withhold(groups ...[]string) *Withheld {
	w := &withholding{
		view: v, hide: map[string]bool{}, rebuilt: map[string][]string{},
		room: bwrapArguments - reservedArguments - v.arguments, bytes: maxWithheldBytes,
	}
	for _, file := range slices.Concat(groups...) {
		w.hide[file] = true
	}
	for _, files := range groups {
		w.group(files)
	}
	out := &Withheld{Hidden: w.hidden, Left: w.left, Rebuilt: slices.Sorted(maps.Keys(w.rebuilt))}
	// Outer directories first: a mount over one hides what was mounted below.
	for _, dir := range out.Rebuilt {
		out.Argv = append(append(out.Argv, Tmpfs, dir), w.rebuilt[dir]...)
	}
	out.Argv = append(out.Argv, slices.Concat(w.covers...)...)
	return out
}

func (w *withholding) group(files []string) {
	held := map[string]int{}
	for _, file := range files {
		held[filepath.Dir(file)]++
	}
	for _, file := range files {
		dir := filepath.Dir(file)
		if held[dir] > 0 {
			w.rebuild(dir, held[dir])
			held[dir] = 0
		}
	}
	for _, file := range files {
		w.cover(file)
	}
}

// rebuild takes no more mounts than it saves, or some of maxWithheldEntries.
func (w *withholding) rebuild(dir string, files int) {
	argv, ok := w.without(dir)
	entries := len(argv)/mountOperands + 1
	if _, done := w.rebuilt[dir]; done || !ok || entries > files && w.entries+entries > maxWithheldEntries ||
		!w.takes(append(argv, Tmpfs, dir, remountOption, dir)) {
		return
	}
	if entries > files {
		w.entries += entries
	}
	w.rebuilt[dir] = argv
}

func (w *withholding) takes(argv []string) bool {
	size := 0
	for _, arg := range argv {
		size += len(arg) + 1
	}
	if len(argv) > w.room || size > w.bytes {
		return false
	}
	w.room -= len(argv)
	w.bytes -= size
	return true
}

func (w *withholding) cover(file string) {
	target, err := filepath.EvalSymlinks(file)
	_, gone := w.rebuilt[filepath.Dir(file)]
	if gone {
		w.hidden = append(w.hidden, file)
	}
	if err != nil || gone && target == file {
		return
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	mount := []string{ROBind, os.DevNull, target}
	if !w.takes(mount) {
		w.left = append(w.left, file)
		return
	}
	w.covers = append(w.covers, mount)
	w.hidden = append(w.hidden, file, target)
}

// without is dir's other entries, bound back one by one. An entry with a
// second name may be a credential, which the gate refuses to bind and the
// host's own root shows anyway, so its directory stays as it is.
func (w *withholding) without(dir string) ([]string, bool) {
	listed, err := os.ReadDir(dir)
	if err != nil || w.view.plansWithin(dir) {
		return nil, false
	}
	argv := []string{}
	for _, e := range listed {
		path := filepath.Join(dir, e.Name())
		info, err := e.Info()
		switch {
		case err != nil || w.hide[path]:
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
