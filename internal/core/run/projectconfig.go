package run

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

// Nothing in the reviewed tree may change how the review agent runs. Leaving
// those paths out of the copy is stronger than starting the agent somewhere
// else: an agent loads nested configuration as it reads into a tree, wherever
// it started, and a file that is not there loads under no flag, trust setting,
// or release of the CLI. The bundle's diff still carries every change to them.

// maskedConfig is what one snapshot left out: the tree's paths, and the
// catalog entries they matched. Only the entries reach the agent, since a
// tree path is the author's text.
type maskedConfig struct {
	paths   []string
	entries []string
}

// maskProjectConfig removes every agent configuration path below dir, at any
// depth. It runs after the snapshot's links are gone, so nothing it removes
// leads elsewhere.
func maskProjectConfig(dir string) (maskedConfig, error) {
	var masked maskedConfig
	patterns := configPatterns()
	err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		entry := matchedConfig(dir, strings.Split(rel, slash), patterns)
		if entry == "" {
			return nil
		}
		masked.paths = append(masked.paths, rel)
		masked.entries = append(masked.entries, entry)
		if err := os.RemoveAll(p); err != nil {
			return err //nolint:wrapcheck // sealed below
		}
		return skipEntry(d)
	})
	if err != nil {
		return maskedConfig{}, jq.Sealed("leave the tree's agent configuration out", err)
	}
	slices.Sort(masked.paths)
	slices.Sort(masked.entries)
	masked.entries = slices.Compact(masked.entries)
	return masked, nil
}

// configPatterns is the catalog's list, each path split into its names.
func configPatterns() [][]string {
	paths := agentcatalog.ProjectConfigPaths()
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

// sameName reports whether a CLI asking for want would open the entry got in
// the directory parent below root. Case never tells them apart; for a name
// outside ASCII the filesystem is asked, since APFS also folds ligatures
// (`bunﬁg.toml` opens as `bunfig.toml`).
func sameName(root string, parent []string, got, want string) bool {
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

// foreignConfigIn is the first of paths below dir that another user owns.
func foreignConfigIn(dir string, paths []string) string {
	for _, p := range paths {
		name := filepath.Join(dir, filepath.FromSlash(p))
		if info, err := os.Lstat(name); err == nil && foreignOwner(info) {
			return name
		}
	}
	return ""
}

// refuseAbove says why nothing starts below the configuration name.
func refuseAbove(name string) error {
	return jq.NewErrf("%s is agent configuration another user owns, above the directory the agent would "+
		"start in, where it could load it; remove it or set TMPDIR to a private directory", name)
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
