package indexcore

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
)

const pathSeparator = "/"

// GitHub's CODEOWNERS search order: the first file present at the tree wins.
var codeownersLocations = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

type ownerRule struct {
	re     *regexp.Regexp
	owners []string
}

type codeownersFile struct {
	source      string
	rules       []ownerRule
	unsupported int
}

const codeownersWarning = "» index: CODEOWNERS has %d rule line(s) the index does not evaluate " +
	"(negation, escape, or character class); those lines match nothing"

func (st *state) readCodeowners(
	ctx context.Context, dir string, entries []treeEntry,
) (*codeownersFile, *core.RefusalError) {
	entry, source, ok := codeownersEntry(entries)
	if !ok {
		return nil, nil
	}
	blobs, ref := st.gitBatch(ctx, dir, []string{entry.Blob})
	if ref != nil {
		return nil, ref
	}
	src, ok := blobs[entry.Blob]
	if !ok {
		return nil, &core.RefusalError{
			Code: codeIndexFailed, Message: core.Msgf("git cat-file did not return %s (%s)", source, entry.Blob),
		}
	}
	rules, unsupported := parseCodeowners(string(src))
	return &codeownersFile{source: source, rules: rules, unsupported: unsupported}, nil
}

func codeownersEntry(entries []treeEntry) (treeEntry, string, bool) {
	for _, location := range codeownersLocations {
		if entry, ok := entryByPath(entries, location); ok {
			return entry, location, true
		}
	}
	return treeEntry{}, "", false
}

func entryByPath(entries []treeEntry, p string) (treeEntry, bool) {
	for _, e := range entries {
		if e.Path == p {
			return e, true
		}
	}
	return treeEntry{}, false
}

func parseCodeowners(src string) ([]ownerRule, int) {
	var rules []ownerRule
	unsupported := 0
	for line := range strings.SplitSeq(src, "\n") {
		line = strings.TrimSpace(stripOwnerComment(line))
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		re, ok := compileOwnerPattern(fields[0])
		if !ok {
			unsupported++
			continue
		}
		owners := make([]string, 0, len(fields)-1)
		owners = append(owners, fields[1:]...)
		rules = append(rules, ownerRule{re: re, owners: owners})
	}
	return rules, unsupported
}

// stripOwnerComment cuts one line at its first unescaped `#`: GitHub reads the
// rest as a comment, while `\#` keeps the character in the pattern.
func stripOwnerComment(line string) string {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '#':
			return line[:i]
		}
	}
	return line
}

// compileOwnerPattern turns one GitHub-style path pattern into a matcher. A
// leading slash anchors at the repository root; a pattern with no slash matches
// a path segment at any depth; a trailing slash matches everything below the
// directory, and a pattern without one also owns the descendants of a file or
// directory by that name — unless its last segment is a wildcard, which names
// files only (`docs/*` owns `docs/a.md`, never `docs/a/b.md`). `*` stays inside
// one segment, `**` crosses segments only in gitignore's three positional forms
// (`**/`, `/**`, `/**/`) and is a plain `*` anywhere else, `?` matches one
// character, and `\#` writes a literal `#`. Negation, other escapes, a leading
// `\#`, and character classes are refused here so the caller can warn about
// them.
func compileOwnerPattern(pattern string) (*regexp.Regexp, bool) {
	if !ownerPatternShape(pattern) {
		return nil, false
	}
	dir := strings.HasSuffix(pattern, pathSeparator)
	pattern = strings.TrimSuffix(pattern, pathSeparator)
	anchored := strings.HasPrefix(pattern, pathSeparator) || strings.Contains(pattern, pathSeparator)
	pattern = strings.TrimPrefix(pattern, pathSeparator)
	if pattern == "" {
		return nil, false
	}
	body := ownerGlob(pattern)
	last := pattern[strings.LastIndex(pattern, pathSeparator)+1:]
	descend := ""
	if !strings.ContainsAny(last, "*?") {
		descend = "(?:/.*)?"
	}
	var expr string
	switch {
	case dir && anchored:
		expr = "^" + body + "/.*$"
	case dir:
		expr = "(?:^|/)" + body + "/.*$"
	case anchored:
		expr = "^" + body + descend + "$"
	default:
		expr = "(?:^|/)" + body + descend + "$"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, false
	}
	return re, true
}

// ownerPatternShape reports a pattern the matcher evaluates: no negation, no
// character class, no escape other than the literal `#`, and no leading `\#`,
// which GitHub's CODEOWNERS parser reads as a comment rather than a pattern.
func ownerPatternShape(pattern string) bool {
	return pattern != "" && !strings.HasPrefix(pattern, "!") &&
		!strings.HasPrefix(pattern, `\#`) &&
		!strings.ContainsAny(pattern, `[]`) && !hasUnknownEscape(pattern)
}

func hasUnknownEscape(pattern string) bool {
	for i := 0; i < len(pattern); i++ {
		if pattern[i] != '\\' {
			continue
		}
		if i+1 < len(pattern) && pattern[i+1] == '#' {
			i++
			continue
		}
		return true
	}
	return false
}

const ownerGlobDoubleStar = "**"

func ownerGlob(pattern string) string {
	var sb strings.Builder
	for i := 0; i < len(pattern); {
		rest := pattern[i:]
		switch {
		case strings.HasPrefix(rest, ownerGlobDoubleStar):
			n, fragment := ownerDoubleStar(pattern, i)
			sb.WriteString(fragment)
			i += n
		case rest[0] == '*':
			sb.WriteString("[^/]*")
			i++
		case rest[0] == '?':
			sb.WriteString("[^/]")
			i++
		case strings.HasPrefix(rest, `\#`):
			sb.WriteString("#")
			i += len(`\#`)
		default:
			_, size := utf8.DecodeRuneInString(rest)
			sb.WriteString(regexp.QuoteMeta(rest[:size]))
			i += size
		}
	}
	return sb.String()
}

func ownerDoubleStar(pattern string, i int) (int, string) {
	switch {
	case strings.HasPrefix(pattern[i:], "**/") && (i == 0 || pattern[i-1] == pathSeparator[0]):
		return len("**/"), "(?:.*/)?"
	case pattern[i:] == ownerGlobDoubleStar && i > 0 && pattern[i-1] == pathSeparator[0]:
		return len(ownerGlobDoubleStar), ".*"
	default:
		return len(ownerGlobDoubleStar), "[^/]*"
	}
}

func matchOwners(rules []ownerRule, p string) []string {
	var owners []string
	for i := range rules {
		if rules[i].re.MatchString(p) {
			owners = rules[i].owners
		}
	}
	return owners
}

func (st *state) ownersAt(
	ctx context.Context, dir string, entries []treeEntry, p string,
) (*Target, *core.RefusalError) {
	target := &Target{Path: p}
	file, ref := st.readCodeowners(ctx, dir, entries)
	if ref != nil {
		return nil, ref
	}
	if file == nil {
		return target, nil
	}
	target.OwnersSource = file.source
	target.Owners = matchOwners(file.rules, p)
	if file.unsupported > 0 {
		st.warn(core.Msgf(codeownersWarning, file.unsupported))
	}
	return target, nil
}

func normalizePath(p string) string {
	p = strings.TrimPrefix(strings.TrimSpace(filepath.ToSlash(p)), "./")
	if p == "" {
		return ""
	}
	p = path.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return ""
	}
	return p
}

func (st *state) owners(ctx context.Context) (*Response, *core.RefusalError) {
	p := normalizePath(st.req.Path)
	if p == "" {
		return nil, &core.RefusalError{Code: codeBadFlags, Message: "index owners wants one repository path"}
	}
	root := st.sourceRoot()
	st.trust = st.readTrust(ctx, root)
	tree, commit, ref := st.queryRef(ctx, root)
	if ref != nil {
		return nil, ref
	}
	stale := st.warnStale(ctx, root, tree)
	entries, ref := st.lsTree(ctx, root, tree)
	if ref != nil {
		return nil, ref
	}
	if _, ok := entryByPath(entries, p); !ok {
		return nil, &core.RefusalError{
			Code: codeBadFlags, Message: core.Msgf("index owners: %s is not a file at %s", p, tree),
		}
	}
	target, ref := st.ownersAt(ctx, root, entries, p)
	if ref != nil {
		return nil, ref
	}
	st.line(ownerLine(target, tree))
	return &Response{
		At:   st.req.TimeUTC(),
		Next: "run verdict index co-changed " + quotePath(p) + " to see what moves with it",
		Data: &Data{
			Kind: QueryOwners, Path: p, Tree: tree, Commit: commit, Stale: stale, Target: target,
		},
	}, nil
}

func ownerLine(target *Target, tree string) string {
	switch {
	case target.OwnersSource == "":
		return fmt.Sprintf("index: %s has no owners: no CODEOWNERS at %s", quotePath(target.Path), tree)
	case target.Owners == nil:
		return fmt.Sprintf("index: %s has no owner rule in %s at %s",
			quotePath(target.Path), target.OwnersSource, tree)
	case len(target.Owners) == 0:
		return fmt.Sprintf("index: %s has no owners: the last matching rule in %s names none (at %s)",
			quotePath(target.Path), target.OwnersSource, tree)
	default:
		return fmt.Sprintf("index: %s owned by %s (from %s at %s)",
			quotePath(target.Path), strings.Join(target.Owners, " "), target.OwnersSource, tree)
	}
}
