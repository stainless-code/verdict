package run

import (
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/jq"
)

// sieve decides, before a file of the checkout is opened, whether the copy that
// every agent's own is made from holds it, and keeps the names of what it holds
// back.
type sieve struct {
	root     string
	rule     *withheld
	patterns [][]string
	dirs     map[string]string // the entry of the agent configuration that covers a directory
	links    []string
	secrets  maskedConfig
	config   maskedConfig
	folded   []string // taken names that a filesystem may know by another spelling
}

func newSieve(root string, rule *withheld) *sieve {
	return &sieve{
		root: root, rule: rule, patterns: configPatterns(agentcatalog.ProjectConfigPaths()), dirs: map[string]string{},
	}
}

func (s *sieve) take(f contenttree.File) bool {
	if stateOrGit(f.Path, f.Kind == contenttree.Module) {
		return false
	}
	covered := s.covered(path.Dir(f.Path)) != ""
	if f.Kind == contenttree.Link {
		s.links = append(s.links, f.Path)
		return false
	}
	if pattern, ok := s.rule.covers(f.Path); ok && f.Kind != contenttree.Module {
		s.secrets.add(f.Path, pattern)
		return false
	}
	if covered {
		return false
	}
	if entry := matchedConfig(s.root, strings.Split(f.Path, slash), s.patterns); entry != "" {
		s.config.add(f.Path, entry)
		return false
	}
	if !ascii(f.Path) {
		s.folded = append(s.folded, f.Path)
	}
	return true
}

// covered is the entry that covers dir or a directory above it. The highest one
// is named, once.
func (s *sieve) covered(dir string) string {
	if dir == here {
		return ""
	}
	entry, known := s.dirs[dir]
	if known {
		return entry
	}
	if entry = s.covered(path.Dir(dir)); entry == "" {
		if entry = matchedConfig(s.root, strings.Split(dir, slash), s.patterns); entry != "" {
			s.config.add(dir, entry)
		}
	}
	s.dirs[dir] = entry
	return entry
}

// missed refuses a copy on a filesystem that knows one of its names as agent
// configuration, where that of the checkout does not.
func (s *sieve) missed(dir string) error {
	for _, name := range s.folded {
		segs := strings.Split(name, slash)
		for i := range segs {
			if entry := matchedConfig(dir, segs[:i+1], s.patterns); entry != "" {
				return jq.NewErrf("%s would be the agent configuration %s in the temp directory", name, entry)
			}
		}
	}
	return nil
}

func ascii(name string) bool {
	return !strings.ContainsFunc(name, func(r rune) bool { return r > unicode.MaxASCII })
}

// stateOrGit reports what no copy of the tree holds: verdict's own state, which
// comes from the review folder, and anything git would take for a repository.
// Segments compare case-insensitively: APFS and NTFS fold case.
func stateOrGit(rel string, dir bool) bool {
	if slices.ContainsFunc(strings.Split(rel, slash), func(seg string) bool { return strings.EqualFold(seg, gitDir) }) {
		return true
	}
	return contenttree.HasPathPrefixFold(rel, stateRel) || (strings.EqualFold(rel, config.VerdictDir) && !dir)
}
