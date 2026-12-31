package run

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

func changedSnapshot(tree string) error {
	return jq.NewErrf("the shared review snapshot at %s changed after it was taken — a launch wrote "+
		"outside its own copy, so no later launch is copied from it", tree)
}

// spelled names the sums as the disk names the files. One that ignores case or
// normal form can give a file another path than the index has. It refuses a
// file that verdict did not write, and the lack of one that it did.
func spelled(sums contenttree.Sums, dir string) error {
	seen, extra := map[string]bool{}, map[string]fs.FileInfo{}
	if err := walkRel(dir, func(_, rel string, d fs.DirEntry) error {
		if d.IsDir() {
			return nil
		}
		seen[rel] = true
		if _, ok := sums[rel]; ok {
			return nil
		}
		info, err := d.Info()
		extra[rel] = info
		return err //nolint:wrapcheck // sealed below
	}); err != nil {
		return jq.Sealed("read the snapshot", err)
	}
	for rel, sum := range sums {
		if seen[rel] {
			continue
		}
		disk := namedOnDisk(filepath.Join(dir, filepath.FromSlash(rel)), extra)
		if disk == "" {
			return changedSnapshot(dir)
		}
		delete(sums, rel)
		delete(extra, disk)
		sums[disk] = sum
		seen[disk] = true
	}
	if len(extra) > 0 {
		return changedSnapshot(dir)
	}
	return nil
}

func namedOnDisk(name string, files map[string]fs.FileInfo) string {
	info, err := os.Lstat(name)
	if err != nil {
		return ""
	}
	for rel, file := range files {
		if hostsandbox.SameFile(info, file) {
			return rel
		}
	}
	return ""
}

// allCopied is false if a file of the first copy has other bytes than
// verdict wrote, is gone, or was never written by it. left is what this copy
// leaves out.
func allCopied(sums contenttree.Sums, copied map[string]stamp, left map[string]bool) bool {
	return asWrittenFirst(sums, copied) && noneGone(sums, copied, left)
}

func asWrittenFirst(sums contenttree.Sums, copied map[string]stamp) bool {
	for rel, file := range copied {
		if sum, ok := sums[rel]; !ok || sum != file.sum {
			return false
		}
	}
	return true
}

func noneGone(sums contenttree.Sums, copied map[string]stamp, left map[string]bool) bool {
	for rel := range sums {
		if _, ok := copied[rel]; !ok && !leftOutAbove(rel, left) {
			return false
		}
	}
	return true
}

func leftOutAbove(rel string, left map[string]bool) bool {
	for ; rel != here; rel = path.Dir(rel) {
		if left[rel] {
			return true
		}
	}
	return false
}
