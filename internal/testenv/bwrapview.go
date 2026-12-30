package testenv

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// InReplacedRoot reports whether dir is under a root verdict's Linux sandbox
// replaces with its own, as a temporary directory usually is. The roots are
// written out here so an expected argv never comes from the code under test.
func InReplacedRoot(dir string) bool {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	roots := []string{"/tmp", "/run", "/dev", "/proc"}
	if info, err := os.Lstat("/var/run"); err == nil && info.IsDir() {
		roots = append(roots, "/var/run")
	}
	return slices.ContainsFunc(roots, func(root string) bool { return atOrBelow(dir, root) })
}

// OwnView is a bwrap argv with the directories it rebuilds cut to what lies at
// or below base, none for "". With a temporary directory outside the replaced
// roots the sandbox rebuilds that too, binding back whatever else is in it,
// which no test can spell. What is left under base reads as when base is the
// outermost directory rebuilt: a tmpfs, turned read-only before the closing
// flags.
func OwnView(argv []string, base string) []string {
	start := slices.Index(argv, "--ro-bind") + len([]string{"--ro-bind", "/", "/"})
	end := slices.Index(argv, "--dev")
	closing := slices.Index(argv, "--unshare-net")
	if start > end || end > closing {
		return argv
	}
	remounts := closing
	for remounts-remountArgs >= end && argv[remounts-remountArgs] == remountOption {
		remounts -= remountArgs
	}
	view := argv[start:end]
	out := slices.Concat(argv[:start], mountsUnder(view, base), argv[end:remounts])
	if remounted(argv[remounts:closing], base) {
		out = append(out, remountOption, base)
	}
	if base == "" {
		out = append(out, besideView(argv[remounts:closing], view)...)
	}
	return append(out, argv[closing:]...)
}

// besideView keeps the remounts of directories the view did not rebuild.
func besideView(remounts, view []string) []string {
	var out []string
	for pair := range slices.Chunk(remounts, remountArgs) {
		if at := slices.Index(view, pair[1]); at < 1 || view[at-1] != tmpfsOption {
			out = append(out, pair...)
		}
	}
	return out
}

const (
	tmpfsOption   = "--tmpfs"
	dirOption     = "--dir"
	remountOption = "--remount-ro"
	remountArgs   = 2
)

func mountsUnder(view []string, base string) []string {
	var out []string
	for len(view) > 0 {
		n := min(mountArgs(view[0]), len(view))
		out = append(out, ownMount(view[:n], base)...)
		view = view[n:]
	}
	return out
}

func mountArgs(option string) int {
	if option == tmpfsOption || option == dirOption {
		return len([]string{option, "destination"})
	}
	return len([]string{option, "source", "destination"})
}

func ownMount(mount []string, base string) []string {
	at := mount[len(mount)-1]
	switch {
	case base == "" || !atOrBelow(at, base):
		return nil
	case mount[0] == dirOption && at == base:
		return []string{tmpfsOption, at}
	}
	return mount
}

func remounted(remounts []string, base string) bool {
	return base != "" && slices.ContainsFunc(remounts, func(dir string) bool {
		return dir != remountOption && atOrBelow(base, dir)
	})
}

func atOrBelow(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
