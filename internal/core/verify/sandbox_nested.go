package verifycore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

const sandboxNestedMaxDirs = 200_000

type sandboxNested struct {
	dotgits  []string
	gitlinks []string
}

func sandboxFindNested(root sandboxGitRoot, index string, maxDirs int) (sandboxNested, *core.RefusalError) {
	var nested sandboxNested
	walk := sandboxNestedWalk{root: root, nested: &nested, maxDirs: maxDirs}
	if ref := walk.run(); ref != nil {
		return sandboxNested{}, ref
	}
	if index == "" {
		return nested, nil
	}
	gitlinks, ref := sandboxUnpopulatedGitlinks(root, index)
	nested.gitlinks = gitlinks
	return nested, ref
}

type sandboxNestedWalk struct {
	nested  *sandboxNested
	root    sandboxGitRoot
	dirs    int
	maxDirs int
}

func (w *sandboxNestedWalk) run() *core.RefusalError {
	err := filepath.WalkDir(w.root.real, func(path string, d fs.DirEntry, err error) error {
		if ref := w.visit(path, d, err); ref != nil {
			return ref
		}
		if d != nil && d.IsDir() && d.Name() == sandboxGitName {
			return filepath.SkipDir
		}
		return nil
	})
	var ref *core.RefusalError
	if err != nil && !errors.As(err, &ref) {
		ref = sandboxGitInspectRefusal(w.root.real, err)
	}
	return ref
}

func (w *sandboxNestedWalk) visit(path string, d fs.DirEntry, err error) *core.RefusalError {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return sandboxGitInspectRefusal(path, err)
	case d.IsDir():
		if w.dirs++; w.dirs > w.maxDirs {
			return sandboxUnavailable(fmt.Sprintf("the reviewed root %s holds more than %d directories, too many to "+
				"search for nested git repositories — verify a smaller checkout, or run the review in a throwaway "+
				"VM or container", w.root.repo, w.maxDirs))
		}
	}
	if d.Name() != sandboxGitName || path == filepath.Join(w.root.real, sandboxGitName) {
		return nil
	}
	if d.Type()&fs.ModeSymlink != 0 {
		return sandboxGitSymlinkedDotRefusal(path)
	}
	w.nested.dotgits = append(w.nested.dotgits, path)
	return nil
}

func sandboxUnpopulatedGitlinks(root sandboxGitRoot, index string) ([]string, *core.RefusalError) {
	links, present, reason := sandboxGitlinks(index)
	switch {
	case !present:
		return nil, nil
	case reason != "":
		return nil, sandboxUnavailable(fmt.Sprintf("could not read the git index %s (%s), so its submodule paths "+
			"cannot be protected", index, reason))
	}
	var unpopulated []string
	for _, link := range links {
		dir := filepath.Join(root.real, filepath.FromSlash(link))
		if _, err := os.Lstat(filepath.Join(dir, sandboxGitName)); err == nil {
			continue
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return nil, sandboxUnavailable(fmt.Sprintf("the submodule path %s is missing or not a directory, so the "+
				"command could create it as a submodule git would enter — check the submodule out (`git submodule "+
				"update --init`) or remove it, or verify a fresh clone", dir))
		}
		unpopulated = append(unpopulated, dir)
	}
	return unpopulated, nil
}

func sandboxNestedPins(path string, root sandboxGitRoot, pinned map[string]bool) (anchors []string, ok bool) {
	base := root.real
	rel, inside := sandboxRelInside(base, path)
	if !inside {
		base = root.repo
		if rel, inside = sandboxRelInside(base, path); !inside {
			return nil, false
		}
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if pinned[filepath.Join(root.repo, parts[0])] || pinned[filepath.Join(root.real, parts[0])] {
		return nil, false
	}
	for i := 1; i < len(parts); i++ {
		anchors = append(anchors, filepath.Join(append([]string{base}, parts[:i]...)...))
	}
	return anchors, true
}
