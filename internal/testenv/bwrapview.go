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
	// The rebuilt directories go between `--ro-bind / /` and /dev.
	start := slices.Index(argv, "--ro-bind") + len([]string{"--ro-bind", "/", "/"})
	end := slices.Index(argv, "--dev")
	closing := slices.Index(argv, "--unshare-net")
	if start > end || end > closing {
		return argv
	}
	// Their read-only remounts are the last mounts.
	remounts := closing
	for remounts-remountArgs >= end && argv[remounts-remountArgs] == remountOption {
		remounts -= remountArgs
	}
	out := slices.Concat(argv[:start], mountsUnder(argv[start:end], base), argv[end:remounts])
	if remounted(argv[remounts:closing], base) {
		out = append(out, remountOption, base)
	}
	return append(out, argv[closing:]...)
}

const (
	tmpfsOption   = "--tmpfs"
	dirOption     = "--dir"
	remountOption = "--remount-ro"
	remountArgs   = 2 // the option and its path
)

// mountsUnder is the mounts of view at or below base.
func mountsUnder(view []string, base string) []string {
	var out []string
	for len(view) > 0 {
		n := min(mountArgs(view[0]), len(view))
		out = append(out, ownMount(view[:n], base)...)
		view = view[n:]
	}
	return out
}

// mountArgs is how many arguments a mount of a view takes, option included.
func mountArgs(option string) int {
	if option == tmpfsOption || option == dirOption {
		return len([]string{option, "destination"})
	}
	return len([]string{option, "source", "destination"})
}

// ownMount is mount when it is at or below base, its `--dir` of base read as a
// tmpfs, and nothing otherwise.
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

// remounted reports whether one of the remounts covers base.
func remounted(remounts []string, base string) bool {
	return base != "" && slices.ContainsFunc(remounts, func(dir string) bool {
		return dir != remountOption && atOrBelow(base, dir)
	})
}

func atOrBelow(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
