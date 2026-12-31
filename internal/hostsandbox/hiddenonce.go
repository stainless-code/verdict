package hostsandbox

import (
	"io/fs"
	"os"
	"slices"
)

// mostHeldFiles bounds the open files of [Tries.Hides].
const mostHeldFiles = 1024

// hiddenOnce is one path that a try hid, and the file it was then. held is nil
// where it could not be kept open, info is nil where it was already gone.
type hiddenOnce struct {
	held   *Held
	info   fs.FileInfo
	path   string
	others uint64
}

// Hides is told the paths outside the credential stores that a new plan hides,
// and refuses the plan with a [ChurnError] where it leaves open what an earlier
// one hid. A file that is gone by then could come back while the command runs,
// and one that was renamed is an ordinary file to the new plan. A file deleted
// and written back is hidden again. A nil Tries has no other plan.
func (t *Tries) Hides(paths []string) error {
	if t == nil {
		return nil
	}
	now := placesOf(paths)
	open := slices.IndexFunc(t.files, now.open)
	path := ""
	if open >= 0 {
		path = t.files[open].path
	}
	for _, path := range now.paths {
		t.remember(path, now)
	}
	if open < 0 {
		return nil
	}
	t.made++
	return &ChurnError{path: path, secret: true}
}

// Close lets go of the files that Hides keeps open, once no try is left.
func (t *Tries) Close() {
	for _, f := range t.files {
		f.held.Close()
	}
	t.files, t.latest = nil, nil
}

// remember keeps the file open: only so can a later try tell a file that was
// deleted from one that has another name.
func (t *Tries) remember(path string, now *places) {
	f := &hiddenOnce{path: path, info: now.at[path]}
	if known := t.latest[path]; known != nil && f.info != nil && known.info != nil && os.SameFile(known.info, f.info) {
		return
	}
	if len(t.files) < mostHeldFiles {
		if held, err := Hold(path); err == nil {
			f.held, f.info = held, held.Info
		}
	}
	if f.info != nil {
		here := max(1, now.count(f.info))
		f.others = max(names(f.info), here) - here
	}
	if t.latest == nil {
		t.latest = map[string]*hiddenOnce{}
	}
	t.files, t.latest[path] = append(t.files, f), f
}

// places is what lies at the paths that one plan hides.
type places struct {
	at     map[string]fs.FileInfo
	inodes map[uint64][]fs.FileInfo
	paths  []string
}

func placesOf(paths []string) *places {
	p := &places{at: map[string]fs.FileInfo{}, inodes: map[uint64][]fs.FileInfo{}, paths: CleanUnique(paths)}
	for _, path := range p.paths {
		info, err := os.Lstat(path)
		if err != nil {
			info = nil
		} else {
			p.inodes[inode(info)] = append(p.inodes[inode(info)], info)
		}
		p.at[path] = info
	}
	return p
}

// count is how many hidden paths name the file.
func (p *places) count(info fs.FileInfo) uint64 {
	var n uint64
	for _, there := range p.inodes[inode(info)] {
		if os.SameFile(there, info) {
			n++
		}
	}
	return n
}

// open reports that f's path is not hidden any more, or that its file has a
// name outside the hidden paths that it did not have when it was hidden.
func (p *places) open(f *hiddenOnce) bool {
	if _, hidden := p.at[f.path]; !hidden || f.info == nil {
		return true
	}
	info, here := f.now(p.at[f.path]), p.count(f.info)
	switch {
	case info == nil:
		return true
	case info.IsDir():
		return here == 0 && names(info) > 0
	}
	return names(info) > here+f.others
}

// now is the file as it is now, nil where nobody can say: it is not the one at
// its path, and was not kept open.
func (f *hiddenOnce) now(there fs.FileInfo) fs.FileInfo {
	if f.held != nil {
		if info, err := f.held.file.Stat(); err == nil {
			return info
		}
	}
	if there != nil && os.SameFile(there, f.info) {
		return there
	}
	return nil
}
