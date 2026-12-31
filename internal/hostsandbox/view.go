package hostsandbox

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/stainless-code/verdict/internal/jq"
)

// bwrap can mount over only what exists, and a mount moves with what it covers
// when the host renames it. So on Linux a directory a hidden location, or one
// of its ancestors, can appear or be replaced in is never bound from the host:
// the sandbox gets an empty one holding, bound back one by one, the entries it
// had at launch, less the hidden ones. What the host creates there during the run
// is not in it, which is what a Seatbelt path denial gives macOS.

const (
	dirOption       = "--dir"
	symlinkOption   = "--symlink"
	roBindTryOption = "--ro-bind-try"
	remountOption   = "--remount-ro"
)

// maxViewEntries bounds the entries bound back. bubblewrap takes 9000
// arguments, three an entry, and its mount time grows with the square of
// their number. maxViewBytes bounds what those arguments weigh: each names its
// entry's path twice, and the kernel refuses to start a command whose
// arguments and environment pass its limit, 2 MiB on a default Linux.
const (
	maxViewEntries = 1500
	maxViewBytes   = 1 << 20
)

// View is one launch's plan of the directories to rebuild.
type View struct {
	planned  map[string]string
	hidden   map[string]bool
	counts   map[string]int
	linked   []hiddenFile
	aliases  []fs.FileInfo
	dirs     []fs.FileInfo
	replaced []string
	mounted  []string
	bytes    int
	// arguments is how many the mounts so far take.
	arguments int
	looked    bool
}

// NewView plans the view that keeps locations, as written and as resolved,
// out of the sandbox, leaving alone one whose resolved path own reports. A
// directory is rebuilt when it holds a location, or the first missing part of
// one, and when it is on the way to one and either inside a home or one this
// user can write or owns, so that the next step could be renamed and replaced.
// replaced are the roots the sandbox mounts over itself.
func NewView(locations, homes, replaced []string, own func(string) bool) (*View, error) {
	return newView(locations, homes, replaced, own, replaceable)
}

func newView(locations, homes, replaced []string, own, writable func(string) bool) (*View, error) {
	homes, err := ResolvePaths(homes, true)
	if err != nil {
		return nil, err
	}
	v := &View{planned: map[string]string{}, hidden: map[string]bool{}, replaced: replaced, counts: map[string]int{}}
	for _, location := range locations {
		if err := v.plan(location, homes, own, writable); err != nil {
			return nil, err
		}
	}
	maps.DeleteFunc(v.planned, func(dir, _ string) bool {
		return within(dir, slices.Collect(maps.Keys(v.hidden)))
	})
	v.aliases, v.dirs = identities(v.hidden), identities(v.planned)
	return v, nil
}

func identities[V any](paths map[string]V) []fs.FileInfo {
	var infos []fs.FileInfo
	for path := range paths {
		if info, err := os.Lstat(path); err == nil {
			infos = append(infos, info)
		}
	}
	return infos
}

func atOrBelow(path, dir string) bool {
	if Within(path, dir) {
		return true
	}
	want, err := os.Lstat(dir)
	return err == nil && slices.ContainsFunc(ancestry(path), func(at string) bool {
		info, err := os.Lstat(at)
		return err == nil && os.SameFile(info, want)
	})
}

func ancestry(path string) []string {
	all := []string{path}
	for up := filepath.Dir(path); up != path; path, up = up, filepath.Dir(up) {
		all = append(all, up)
	}
	return all
}

func among(info fs.FileInfo, infos []fs.FileInfo) bool {
	return slices.ContainsFunc(infos, func(other fs.FileInfo) bool { return os.SameFile(info, other) })
}

func (v *View) plan(location string, homes []string, own, writable func(string) bool) error {
	resolved, walked, err := walk(location)
	if err != nil || own != nil && own(resolved) {
		return err
	}
	v.hidden[resolved] = true
	passed := slices.DeleteFunc(walked.looked, func(dir string) bool {
		return !within(dir, homes) && (dir == string(filepath.Separator) || !writable(dir))
	})
	for _, dir := range slices.Concat(walked.holding, passed) {
		v.planned[dir] = location
	}
	return nil
}

// Holds names a location that binding dir whole would show: one at or below
// it, now or once the host creates it. A bind of a host directory shows what
// the host writes there, so such a directory is never bound writable or under
// another name.
func (v *View) Holds(dir string) (string, bool) {
	for _, hidden := range slices.Sorted(maps.Keys(v.hidden)) {
		if atOrBelow(hidden, dir) {
			return hidden, true
		}
	}
	for _, planned := range slices.Sorted(maps.Keys(v.planned)) {
		if atOrBelow(planned, dir) {
			return v.planned[planned], true
		}
	}
	return "", false
}

// Covering names the hidden location path is, or is inside.
func (v *View) Covering(path string) (string, bool) {
	for _, hidden := range slices.Sorted(maps.Keys(v.hidden)) {
		if atOrBelow(path, hidden) {
			return hidden, true
		}
	}
	return "", false
}

func (v *View) rebuilds(dir string) bool {
	_, ok := v.planned[dir]
	return ok
}

func within(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return Within(path, dir) })
}

// Mounts rebuilds every planned directory outside the replaced roots; its
// arguments go straight after `--ro-bind / /`.
func (v *View) Mounts() ([]string, error) {
	return v.rebuild("", func(dir string) bool { return within(dir, v.replaced) })
}

// ReadOnly shows path read-only once the replaced roots are mounted, deciding
// by where it leads. A directory with a planned one at or below it is never
// bound from the host: outside the replaced roots [View.Mounts] already shows
// it read-only and rebuilt, and inside one it is rebuilt here. A link to a
// hidden location gets nothing, as a bind of it would show it under the link's
// name.
func (v *View) ReadOnly(path string) ([]string, error) {
	physical, err := ResolvePath(path)
	if err != nil {
		return nil, err
	}
	if _, hidden := v.Covering(physical); hidden && physical != path {
		return nil, nil
	}
	if !v.plansWithin(physical) {
		return []string{ROBind, path, path}, nil
	}
	var argv []string
	if within(physical, v.replaced) {
		argv, err = v.restore(physical)
	}
	if physical != path && within(path, v.replaced) {
		argv = append(argv, symlinkOption, physical, path)
	}
	return argv, err
}

func (v *View) restore(dir string) ([]string, error) {
	var argv []string
	if !v.rebuilds(dir) {
		argv = []string{ROBind, dir, dir}
	}
	below, err := v.rebuild(dir, func(string) bool { return false })
	return append(argv, below...), err
}

func (v *View) plansWithin(dir string) bool {
	return slices.ContainsFunc(slices.Collect(maps.Keys(v.planned)), func(planned string) bool {
		return atOrBelow(planned, dir)
	})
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

func (v *View) rebuild(under string, skip func(string) bool) ([]string, error) {
	var argv []string
	for _, dir := range v.below(under) {
		if skip(dir) || dir != under && v.rebuilds(filepath.Dir(dir)) {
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
	v.weigh(argv)
	return argv, v.bounded()
}

func (v *View) below(under string) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(v.planned)), func(dir string) bool {
		return under != "" && !Within(dir, under)
	})
}

func (v *View) weigh(argv []string) {
	v.arguments += len(argv)
	for _, arg := range argv {
		v.bytes += len(arg) + 1
	}
}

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

func (v *View) entry(path string) ([]string, error) {
	if v.hidden[path] || slices.Contains(v.replaced, path) {
		return nil, nil
	}
	info, err := os.Lstat(path)
	switch {
	case err == nil && v.otherSpelling(info):
		return nil, nil
	case err != nil:
		return nil, nil //nolint:nilerr // left out, so the sandbox never sees it
	case info.Mode()&fs.ModeSymlink != 0:
		return linkEntry(path), nil
	case info.IsDir() && (v.rebuilds(path) || among(info, v.dirs)):
		below, err := v.entries(path)
		return append([]string{dirOption, path}, below...), err
	}
	return v.boundBack(path, info)
}

func (v *View) otherSpelling(info fs.FileInfo) bool {
	return (info.IsDir() || !hardLinked(info)) && among(info, v.aliases)
}

func linkEntry(path string) []string {
	target, err := os.Readlink(path)
	if err != nil {
		return nil
	}
	return []string{symlinkOption, target, path}
}

func (v *View) boundBack(path string, info fs.FileInfo) ([]string, error) {
	if !info.IsDir() && hardLinked(info) {
		if err := v.otherName(path, info); err != nil {
			return nil, err
		}
	}
	// -try: a file gone before bwrap reaches it must not fail the launch.
	return []string{roBindTryOption, path, path}, nil
}

func (v *View) otherName(path string, info fs.FileInfo) error {
	if err := v.findLinked(); err != nil {
		return jq.NewErrf("%s has more than one name, and the sandbox cannot check that none of them is a "+
			"credential (%v); make the credential stores readable, or remove the extra link", path, err)
	}
	for _, hidden := range v.linked {
		if os.SameFile(info, hidden.info) {
			return jq.NewErrf("%s is a hard link to the credential file %s, so showing it would show the "+
				"credential; remove that link, or make it a copy", path, hidden.path)
		}
	}
	return nil
}

func (v *View) findLinked() error {
	if v.looked {
		return nil
	}
	for _, location := range slices.Sorted(maps.Keys(v.hidden)) {
		if err := filepath.WalkDir(location, v.collect); err != nil {
			return err //nolint:wrapcheck // names the unreadable path
		}
	}
	v.looked = true
	return nil
}

func (v *View) collect(path string, d fs.DirEntry, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && d.IsDir():
		return nil
	case err != nil:
		return err
	}
	info, err := d.Info()
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err //nolint:wrapcheck // names the unreadable path
	case hardLinked(info):
		v.linked = append(v.linked, hiddenFile{info: info, path: path})
	}
	return nil
}

// TooLong words err, a bwrap launch the kernel refused to start because its
// arguments and environment are too long, with remedy; nil for any other. The
// view's own bound cannot see the environment.
func TooLong(err error, remedy string) error {
	if !errors.Is(err, syscall.E2BIG) {
		return nil
	}
	return jq.NewErrf("the sandbox could not start (%v): its mounts name every path they hide or bind back, and "+
		"with the environment they pass what the kernel takes; nothing ran: %s", err, remedy)
}

func (v *View) bounded() error {
	total, most := 0, ""
	for _, dir := range slices.Sorted(maps.Keys(v.counts)) {
		total += v.counts[dir]
		if v.counts[dir] > v.counts[most] {
			most = dir
		}
	}
	if total <= maxViewEntries && v.bytes <= maxViewBytes {
		return nil
	}
	if total <= maxViewEntries {
		return jq.NewErrf("the sandbox keeps credentials created during the run out by binding back, one by one, "+
			"the entries of the directories they could appear in, and naming those takes %d bytes of arguments, "+
			"over its limit of %d; move files out of %s (%d entries) into a subdirectory",
			v.bytes, maxViewBytes, most, v.counts[most])
	}
	return jq.NewErrf("the sandbox keeps credentials created during the run out by binding back, one by one, the "+
		"entries of the directories they could appear in, and those hold %d, over its limit of %d; move files out "+
		"of %s (%d entries) into a subdirectory", total, maxViewEntries, most, v.counts[most])
}
