package hostsandbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/jq"
)

// Hidden is the files and directories one launch hides.
type Hidden struct {
	own       func(string) bool
	earlier   []*Hidden
	planned   map[uint64][]hiddenFile
	above     map[uint64][]hiddenFile
	locations []string
}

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

func (h *Hidden) climb(location string) {
	for _, dir := range ancestry(location)[1:] {
		if info, err := os.Lstat(dir); err == nil {
			h.above[inode(info)] = append(h.above[inode(info)], hiddenFile{info: info, path: dir})
		}
	}
}

func (h *Hidden) shows(got fs.FileInfo, at ...string) (string, error) {
	if h == nil {
		return "", nil
	}
	for _, tried := range h.earlier {
		if shows, err := tried.shows(got, at...); err != nil || shows != "" {
			return shows, err
		}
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

func (h *Hidden) named(got fs.FileInfo) (string, error) {
	if path := find(h.planned, got); path != "" || got.IsDir() || !hardLinked(got) {
		return path, nil
	}
	now, err := h.read()
	return find(now, got), err
}

func find(files map[uint64][]hiddenFile, got fs.FileInfo) string {
	for _, f := range files[inode(got)] {
		if os.SameFile(f.info, got) {
			return f.path
		}
	}
	return ""
}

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

func unseen(path string, err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) && closed(path) {
		return nil
	}
	return err
}

func closed(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		path = filepath.Dir(path)
		info, err = os.Lstat(path)
	}
	return err == nil && !writable(path, info)
}
