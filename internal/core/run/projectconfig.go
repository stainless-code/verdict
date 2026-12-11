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
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

type maskedConfig struct {
	paths   []string
	entries []string
}

func (m *maskedConfig) add(rel, entry string) {
	m.paths = append(m.paths, rel)
	m.entries = append(m.entries, entry)
}

func (m *maskedConfig) sorted() maskedConfig {
	out := maskedConfig{paths: slices.Clone(m.paths), entries: slices.Clone(m.entries)}
	slices.Sort(out.paths)
	slices.Sort(out.entries)
	out.entries = slices.Compact(out.entries)
	return out
}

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

func configPatterns(paths []string) [][]string {
	patterns := make([][]string, len(paths))
	for i, p := range paths {
		patterns[i] = strings.Split(p, slash)
	}
	return patterns
}

func matchedConfig(root string, segs []string, patterns [][]string) string {
	for _, pattern := range patterns {
		if endsIn(root, segs, pattern) {
			return strings.Join(pattern, slash)
		}
	}
	return ""
}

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

const anyRun = "*"

// Upper then lower folds what APFS and NTFS do in
// the letters such a name spells (`ſ` is `s`).
func globbed(got, want string) bool {
	fold := func(s string) string { return strings.ToLower(strings.ToUpper(s)) }
	ok, err := path.Match(fold(want), fold(got))
	return err == nil && ok
}

// Outside ASCII the filesystem is asked, since APFS also folds ligatures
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

var foreignOwner = hostsandbox.OwnedByAnotherUser

func foreignConfigAbove(cwd string) string {
	paths := agentcatalog.ProjectConfigPaths()
	for dir := filepath.Dir(cwd); ; dir = filepath.Dir(dir) {
		if name := foreignConfigIn(dir, paths); name != "" || filepath.Dir(dir) == dir {
			return name
		}
	}
}

// OthersWrite decides which directory above an unsandboxed process refuses it.
var OthersWrite = hostsandbox.WritableByOthers

func sharedAbove(cwd string) string {
	return hostsandbox.FirstWritable(contenttree.Resolved(cwd), os.Stat, OthersWrite)
}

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

func refuseAbove(name, variable string) error {
	return jq.NewErrf("%s is agent configuration another user owns, above the directory the agent would "+
		"start in, where it could load it; remove it or set %s to a private directory", name, variable)
}

func maskedNote(argv, entries []string) []string {
	if len(entries) == 0 || len(argv) == 0 {
		return argv
	}
	noted := slices.Clone(argv)
	noted[len(noted)-1] += "\nYour copy of the tree leaves out agent configuration (" + strings.Join(entries, ", ") +
		"): read changes to those files in full.diff, and do not report them as missing.\n"
	return noted
}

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
