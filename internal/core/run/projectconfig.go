package run

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Nothing in the reviewed tree may change how the review agent runs. Leaving
// those paths out of the copy is stronger than starting the agent somewhere
// else: an agent loads nested configuration as it reads into a tree, wherever
// it started, and a file that is not there loads under no flag, trust setting,
// or release of the CLI. The bundle's diff still carries every change to them.

// maskedConfig is what a copy left out: its paths, and the catalog entries
// they matched. Only the entries reach the agent, since a tree path is the
// author's text.
type maskedConfig struct {
	paths   []string
	entries []string
}

// add records one path left out and the entry it matched.
func (m *maskedConfig) add(rel, entry string) {
	m.paths = append(m.paths, rel)
	m.entries = append(m.entries, entry)
}

// sorted is a copy of m in order, each entry once.
func (m *maskedConfig) sorted() maskedConfig {
	out := maskedConfig{paths: slices.Clone(m.paths), entries: slices.Clone(m.entries)}
	slices.Sort(out.paths)
	slices.Sort(out.entries)
	out.entries = slices.Compact(out.entries)
	return out
}

// maskProjectConfig removes every agent configuration path below dir, at any
// depth. It runs after the snapshot's links are gone, so nothing it removes
// leads elsewhere.
func maskProjectConfig(dir string) (maskedConfig, error) {
	var masked maskedConfig
	patterns := configPatterns(agentcatalog.ProjectConfigPaths())
	err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		entry := matchedConfig(dir, strings.Split(rel, slash), patterns)
		if entry == "" {
			return nil
		}
		masked.add(rel, entry)
		if err := storepath.RemoveAll(p); err != nil {
			return err //nolint:wrapcheck // sealed below
		}
		return skipEntry(d)
	})
	if err != nil {
		return maskedConfig{}, jq.Sealed("leave the tree's agent configuration out", err)
	}
	return masked.sorted(), nil
}

// configPatterns splits each declared path into its names.
func configPatterns(paths []string) [][]string {
	patterns := make([][]string, len(paths))
	for i, p := range paths {
		patterns[i] = strings.Split(p, slash)
	}
	return patterns
}

// matchedConfig is the catalog entry the path of names segs below root ends
// in, "" when it ends in none.
func matchedConfig(root string, segs []string, patterns [][]string) string {
	for _, pattern := range patterns {
		if endsIn(root, segs, pattern) {
			return strings.Join(pattern, slash)
		}
	}
	return ""
}

// endsIn reports whether the last names of segs are pattern's.
func endsIn(root string, segs, pattern []string) bool {
	start := len(segs) - len(pattern)
	if start < 0 {
		return false
	}
	for i, name := range slices.Backward(pattern) {
		if !sameName(root, segs[:start+i], segs[start+i], name) {
			return false
		}
	}
	return true
}

// anyRun is the glob a declared name may hold.
const anyRun = "*"

// globbed reports whether got matches want, whose anyRun stands for any run
// of characters, in any case. Upper then lower folds what APFS and NTFS do in
// the letters such a name spells (`ſ` is `s`).
func globbed(got, want string) bool {
	fold := func(s string) string { return strings.ToLower(strings.ToUpper(s)) }
	ok, err := path.Match(fold(want), fold(got))
	return err == nil && ok
}

// sameName reports whether a CLI asking for want would open the entry got in
// the directory parent below root. Case never tells them apart; for a name
// outside ASCII the filesystem is asked, since APFS also folds ligatures
// (`bunﬁg.toml` opens as `bunfig.toml`).
func sameName(root string, parent []string, got, want string) bool {
	if strings.Contains(want, anyRun) {
		return globbed(got, want)
	}
	if strings.EqualFold(got, want) {
		return true
	}
	if !strings.ContainsFunc(got, func(r rune) bool { return r > unicode.MaxASCII }) {
		return false
	}
	dir := filepath.Join(root, filepath.Join(parent...))
	have, haveErr := os.Lstat(filepath.Join(dir, got))
	asked, askedErr := os.Lstat(filepath.Join(dir, want))
	return haveErr == nil && askedErr == nil && os.SameFile(have, asked)
}

// foreignOwner decides whose configuration above a view refuses the launch.
// It is a seam only because a test cannot give a file to another user.
var foreignOwner = ownedByAnotherUser

// foreignConfigAbove is the first agent configuration path another user owns
// in a directory above cwd, "" when there is none. Some CLIs walk to the
// filesystem root, and a shared temp directory is writable by every user.
// Your own and the system's configuration up there is yours to load.
func foreignConfigAbove(cwd string) string {
	paths := agentcatalog.ProjectConfigPaths()
	for dir := filepath.Dir(cwd); ; dir = filepath.Dir(dir) {
		if name := foreignConfigIn(dir, paths); name != "" || filepath.Dir(dir) == dir {
			return name
		}
	}
}

// OthersWrite decides which directory above an unsandboxed process refuses it.
// It is a seam, as foreignOwner is, and exported for the suites of the packages
// that launch through this one, whose directories lie in a shared temp.
var OthersWrite = writableByOthers

// sharedAbove is the first directory above cwd that another user can write to,
// "" when there is none. foreignConfigAbove sees only what is there when it
// looks; a process outside verdict's sandbox that walks upward would also load
// what appears afterwards.
func sharedAbove(cwd string) string {
	return firstWritable(contenttree.Resolved(cwd), os.Stat, OthersWrite)
}

// firstWritable walks the directories above cwd up to the filesystem root. One
// that cannot be read about counts: nothing shows that it is private.
func firstWritable(cwd string, stat func(string) (fs.FileInfo, error), writes func(fs.FileInfo) bool) string {
	for dir := filepath.Dir(cwd); ; dir = filepath.Dir(dir) {
		if info, err := stat(dir); err != nil || writes(info) {
			return dir
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}

// refuseShared refuses to start an unsandboxed process in cwd below a directory
// another user can write to. A test double that starts no process has nothing
// to refuse.
func (st *state) refuseShared(cwd string) error {
	if !core.StartsHostProcesses(st.commander()) {
		return nil
	}
	dir := sharedAbove(cwd)
	if dir == "" {
		return nil
	}
	return jq.NewErrf("%s can be written by another user and is above the directory the agent would start in, "+
		"unsandboxed, where it could load what they put there; move the temp or cache directory (TMPDIR, "+
		"XDG_CACHE_HOME) somewhere private", dir)
}

// foreignConfigIn is the first of paths below dir that another user owns.
func foreignConfigIn(dir string, paths []string) string {
	for _, p := range paths {
		for _, name := range namedBelow(dir, p) {
			if info, err := os.Lstat(name); err == nil && foreignOwner(info) {
				return name
			}
		}
	}
	return ""
}

// namedBelow is what the declared path p names below dir: that path, or, for
// a glob in its last name, every entry there that matches. A directory that
// cannot be listed names none.
func namedBelow(dir, p string) []string {
	parent, last := path.Split(p)
	at := filepath.Join(dir, filepath.FromSlash(parent))
	if !strings.Contains(last, anyRun) {
		return []string{filepath.Join(at, last)}
	}
	entries, _ := os.ReadDir(at) //nolint:errcheck // an unlistable directory names nothing
	var names []string
	for _, e := range entries {
		if globbed(e.Name(), last) {
			names = append(names, filepath.Join(at, e.Name()))
		}
	}
	return names
}

// refuseAbove says why nothing starts below the configuration name; variable
// is what moves the directory elsewhere.
func refuseAbove(name, variable string) error {
	return jq.NewErrf("%s is agent configuration another user owns, above the directory the agent would "+
		"start in, where it could load it; remove it or set %s to a private directory", name, variable)
}

// maskedNote tells the agent what its copy lacks, so an absent file is not
// reported as a finding. The prompt is the argv's last entry (argvFor).
func maskedNote(argv, entries []string) []string {
	if len(entries) == 0 || len(argv) == 0 {
		return argv
	}
	noted := slices.Clone(argv)
	noted[len(noted)-1] += "\nYour copy of the tree leaves out agent configuration (" + strings.Join(entries, ", ") +
		"): read changes to those files in full.diff, and do not report them as missing.\n"
	return noted
}

// warnMasked names, once per run, the agent configuration the review snapshot
// leaves out.
func (st *state) warnMasked(paths []string) {
	if len(paths) == 0 {
		return
	}
	msg := core.Msgf("the review snapshot leaves out the tree's agent configuration: %s — nothing in the "+
		"reviewed tree changes how the agent runs; full.diff still carries their changes", capList(paths))
	if !slices.Contains(st.warnings, msg) {
		st.warn(msg)
	}
}
