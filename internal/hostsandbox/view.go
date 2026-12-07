package hostsandbox

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/jq"
)

// bwrap can mount over only what exists, and a mount over a file is detached
// when the host renames a new one onto it. So on Linux a directory a hidden
// location can appear or be replaced in is never bound from the host: the
// sandbox gets an empty one holding, bound back one by one, the entries it had
// at launch, less the hidden ones. What the host creates there during the run
// is not in it, which is what a Seatbelt path denial gives macOS.

// The mount options a rebuilt directory takes.
const (
	dirOption       = "--dir"
	symlinkOption   = "--symlink"
	roBindTryOption = "--ro-bind-try"
	remountOption   = "--remount-ro"
)

// maxViewEntries bounds the entries bound back. bubblewrap takes 9000
// arguments, three an entry, and its mount time grows with the square of
// their number.
const maxViewEntries = 1500

// View is one launch's plan of the directories to rebuild.
type View struct {
	planned  map[string]bool // real directories to rebuild
	hidden   map[string]bool // resolved locations a rebuilt directory leaves out
	counts   map[string]int  // entries bound back, per directory
	replaced []string        // roots the sandbox mounts over itself
	mounted  []string        // tmpfs mounts made, to turn read-only
}

// NewView plans the view that keeps locations, as written and as resolved,
// out of the sandbox, leaving alone one whose resolved path own reports. A
// directory is rebuilt when it holds a location, or the first missing part of
// one, and when it is on the way to one inside a home, where the operator
// renames and recreates directories. replaced are the roots the sandbox mounts
// over itself.
func NewView(locations, homes, replaced []string, own func(string) bool) (*View, error) {
	homes, err := ResolvePaths(homes, true)
	if err != nil {
		return nil, err
	}
	v := &View{planned: map[string]bool{}, hidden: map[string]bool{}, replaced: replaced, counts: map[string]int{}}
	for _, location := range locations {
		if err := v.plan(location, homes, own); err != nil {
			return nil, err
		}
	}
	// A hidden directory is covered whole: rebuilding it would show the rest.
	maps.DeleteFunc(v.planned, func(dir string, _ bool) bool {
		return within(dir, slices.Collect(maps.Keys(v.hidden)))
	})
	return v, nil
}

// plan hides one location and marks the directories to rebuild for it.
func (v *View) plan(location string, homes []string, own func(string) bool) error {
	resolved, walked, err := walk(location)
	if err != nil || own != nil && own(resolved) {
		return err
	}
	v.hidden[resolved] = true
	inHome := slices.DeleteFunc(walked.looked, func(dir string) bool { return !within(dir, homes) })
	for _, dir := range slices.Concat(walked.holding, inHome) {
		v.planned[dir] = true
	}
	return nil
}

// within reports whether path is one of dirs or below one.
func within(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return Within(path, dir) })
}

// Mounts rebuilds every planned directory outside the replaced roots; its
// arguments go straight after `--ro-bind / /`.
func (v *View) Mounts() ([]string, error) {
	return v.rebuild(string(filepath.Separator), func(dir string) bool { return within(dir, v.replaced) })
}

// ReadOnly shows path read-only once the replaced roots are mounted. A planned
// directory is never bound from the host: one [View.Mounts] rebuilt needs
// nothing, one in a replaced root is rebuilt here, and so is every planned
// directory below a path that is bound.
func (v *View) ReadOnly(path string) ([]string, error) {
	var argv []string
	switch {
	case !v.planned[path]:
		argv = []string{ROBind, path, path}
	case !within(path, v.replaced):
		return nil, nil
	}
	below, err := v.rebuild(path, func(string) bool { return false })
	return append(argv, below...), err
}

// Remounts turns the rebuilt directories read-only; it goes after the last
// mount that needs a mount point in one. A directory under one of writable,
// whose bind covers it, has no mount left to turn.
func (v *View) Remounts(writable []string) []string {
	var argv []string
	for _, dir := range v.mounted {
		if !within(dir, writable) {
			argv = append(argv, remountOption, dir)
		}
	}
	return argv
}

// rebuild mounts, parents first, each planned directory at or below under that
// skip lets through and its parent's rebuild does not already make.
func (v *View) rebuild(under string, skip func(string) bool) ([]string, error) {
	var argv []string
	for _, dir := range slices.Sorted(maps.Keys(v.planned)) {
		if !Within(dir, under) || skip(dir) || dir != under && v.planned[filepath.Dir(dir)] {
			continue
		}
		v.mounted = append(v.mounted, dir)
		argv = append(argv, Tmpfs, dir)
		entries, err := v.entries(dir)
		if err != nil {
			return nil, err
		}
		argv = append(argv, entries...)
	}
	return argv, v.bounded()
}

// entries binds back what dir holds now.
func (v *View) entries(dir string) ([]string, error) {
	listed, err := os.ReadDir(dir)
	if err != nil {
		return nil, jq.NewErrf("the sandbox keeps credentials created during the run out of %s by rebuilding it "+
			"from its entries, but cannot list it (%v); make it readable", dir, err)
	}
	var argv []string
	for _, e := range listed {
		args, err := v.entry(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		v.counts[dir] += min(len(args), 1)
		argv = append(argv, args...)
	}
	return argv, nil
}

// entry is one entry's arguments: a planned directory rebuilt in turn, a link
// recreated, anything else bound read-only. A hidden location and a replaced
// root get none, nor does one that is gone or cannot be inspected (a broken
// mount).
func (v *View) entry(path string) ([]string, error) {
	if v.hidden[path] || slices.Contains(v.replaced, path) {
		return nil, nil
	}
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, nil //nolint:nilerr // left out, so the sandbox never sees it
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return nil, nil //nolint:nilerr // as above
		}
		return []string{symlinkOption, target, path}, nil
	case info.IsDir() && v.planned[path]:
		below, err := v.entries(path)
		return append([]string{dirOption, path}, below...), err
	}
	// -try: a file gone before bwrap reaches it must not fail the launch.
	return []string{roBindTryOption, path, path}, nil
}

// bounded refuses a view bwrap could not mount in time, naming the directory
// that holds the most.
func (v *View) bounded() error {
	total, most := 0, ""
	for _, dir := range slices.Sorted(maps.Keys(v.counts)) {
		total += v.counts[dir]
		if v.counts[dir] > v.counts[most] {
			most = dir
		}
	}
	if total <= maxViewEntries {
		return nil
	}
	return jq.NewErrf("the sandbox keeps credentials created during the run out by binding back, one by one, the "+
		"entries of the directories they could appear in, and those hold %d, over its limit of %d; move files out "+
		"of %s (%d entries) into a subdirectory", total, maxViewEntries, most, v.counts[most])
}
