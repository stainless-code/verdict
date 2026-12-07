package hostsandbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/jq"
)

// A file the sandbox hides by path can still reach a path it shows: linked or
// moved there after the launch was planned, alone or with a directory above it,
// or already a second name of one. No path rule sees that, so a [Gate] refuses
// a mount that shows any of these.

// Hidden is the files and directories one launch hides.
type Hidden struct {
	own       func(string) bool
	planned   map[uint64][]hiddenFile // what the locations held, by inode number
	above     map[uint64][]hiddenFile // the directories above them, likewise
	locations []string                // resolved
}

// hiddenFile is one file or directory a hidden location holds.
type hiddenFile struct {
	info fs.FileInfo
	path string
}

// NewHidden records what the locations hold, leaving out what own reports. A
// caller takes it before listing what the sandbox shows, so a file moved out of
// a location afterwards is still known.
func NewHidden(locations []string, own func(string) bool) (*Hidden, error) {
	resolved, err := ResolvePaths(locations, false)
	if err != nil {
		return nil, err
	}
	h := &Hidden{own: own, locations: resolved, above: map[uint64][]hiddenFile{}}
	for _, location := range resolved {
		if own == nil || !own(location) {
			h.climb(location)
		}
	}
	h.planned, err = h.read()
	return h, err
}

// climb records the directories above location.
func (h *Hidden) climb(location string) {
	for _, dir := range ancestry(location)[1:] {
		if info, err := os.Lstat(dir); err == nil {
			h.above[inode(info)] = append(h.above[inode(info)], hiddenFile{info: info, path: dir})
		}
	}
}

// shows is what got, mounted at one of at, shows that it must not, "" for
// nothing. A directory above a location is masked below only where it is.
func (h *Hidden) shows(got fs.FileInfo, at ...string) (string, error) {
	if h == nil {
		return "", nil
	}
	path, err := h.named(got)
	switch {
	case err != nil:
		return "", err
	case path != "":
		return path + ", which the sandbox hides,", nil
	}
	if path = elsewhere(h.above, got, at); path != "" {
		return path + ", which holds a credential path,", nil
	}
	return "", nil
}

// elsewhere is the directory of dirs that got is, "" when it is none or is at
// its own path. dirs are not held: a new directory with an old number is only
// refused, or, at that very path, passed as no match would be.
func elsewhere(dirs map[uint64][]hiddenFile, got fs.FileInfo, at []string) string {
	name := ""
	for _, d := range dirs[inode(got)] {
		switch {
		case !os.SameFile(d.info, got):
		case slices.Contains(at, d.path):
			return ""
		default:
			name = d.path
		}
	}
	return name
}

// named is the hidden file got is, "" for none. One with a second name is
// looked for among the files there now as well: a credential written since the
// plan may have been linked out.
func (h *Hidden) named(got fs.FileInfo) (string, error) {
	if path := find(h.planned, got); path != "" || got.IsDir() || !hardLinked(got) {
		return path, nil
	}
	now, err := h.read()
	return find(now, got), err
}

// find is the path of got among files, "" when it is not one. files are not
// held: a match only refuses.
func find(files map[uint64][]hiddenFile, got fs.FileInfo) string {
	for _, f := range files[inode(got)] {
		if os.SameFile(f.info, got) {
			return f.path
		}
	}
	return ""
}

// read lists what the locations hold now.
func (h *Hidden) read() (map[uint64][]hiddenFile, error) {
	found := map[uint64][]hiddenFile{}
	add := func(path string, d fs.DirEntry, err error) error { return h.add(found, path, d, err) }
	for _, location := range h.locations {
		if err := filepath.WalkDir(location, add); err != nil {
			return nil, jq.NewErrf("the sandbox keeps every file of a credential path from showing under another "+
				"name, but cannot read %s (%v); make it readable", location, err)
		}
	}
	return found, nil
}

// add keeps one walked file or directory.
func (h *Hidden) add(found map[uint64][]hiddenFile, path string, d fs.DirEntry, err error) error {
	switch {
	case err != nil:
		return unseen(path, err)
	case h.own != nil && h.own(path):
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	}
	info, err := d.Info()
	if err != nil {
		return unseen(path, err)
	}
	found[inode(info)] = append(found[inode(info)], hiddenFile{info: info, path: path})
	return nil
}

// unseen is err for a path the walk could not learn about, nil when it is gone,
// or is closed by a directory this user cannot write, so can move no file out
// of.
func unseen(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) && closed(path) {
		return nil
	}
	return err
}

// closed reports whether this user cannot change what path holds, or, when
// path cannot be inspected, what its directory does. Group and ACL write
// access count, and an owner can grant itself write.
func closed(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		path = filepath.Dir(path)
		info, err = os.Lstat(path)
	}
	return err == nil && !writable(path, info)
}
