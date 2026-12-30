package reviewstate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	// listCap bounds one listing. It holds paths and ids, never content.
	listCap     = 64 << 20
	gitlinkMode = "160000"
	fileMode    = "100"
	noMode      = "000000"
	nul         = "\x00"
	newline     = "\n"
	space       = " "
	ownerOnly   = 0o600
	dirtyLink   = " with changes of its own"
	optCached   = "--cached"
	optStdin    = "--stdin"
	optNUL      = "-z"
	fromStdin   = "--pathspec-from-file=-"
	stdinNUL    = "--pathspec-file-nul"
	// everySubmodule lists a submodule whatever its `ignore` setting says.
	everySubmodule = "--ignore-submodules=none"
)

// Git reads one checkout. It never writes its index, and what it hashes goes to
// a throwaway object directory. It always takes the environment of the process:
// a setting such as core.autocrlf can come from there, and the fetch and every
// later check have to see the same one.
type Git struct {
	Cmdr core.Commander
	// Root is a directory in the checkout. Pathspecs are relative to it, and all
	// other paths to the top of the checkout.
	Root string
}

// Selection is what a review reads of a checkout.
type Selection struct {
	// Show reads the change a reviewer sees, with these arguments of git diff in
	// this environment. The list of what the review read comes from the same
	// index with the same arguments, so neither can hold what the other does not.
	// A file that a git filter makes unreadable is shown as it is on disk.
	Show func(env, args []string) error
	// Tree is the tree a staged review reads, "" for any other.
	Tree string
	// Pathspecs narrow the review of a working tree or the index.
	Pathspecs []string
	// Scanned are the files a scan reads, tracked or not.
	Scanned []string
	Scan    bool
}

// stateDir holds verdict's own working files. No review reads them, so where a
// repository tracks them, no commit may change them under a review.
var stateDir = config.VerdictDir + "/" + config.StateDirName

// diffArgs select what is reviewed of the change between two versions.
func (sel *Selection) diffArgs(versions ...string) []string {
	specs := sel.Pathspecs
	if len(specs) == 0 {
		specs = []string{":(top)"}
	}
	return slices.Concat(versions, []string{"--"}, specs, []string{":(top,icase,exclude)" + stateDir})
}

// Capture reads the state of a checkout against base, a commit or a tree.
func (g Git) Capture(ctx context.Context, base string, sel *Selection) (*State, error) {
	from := g
	g, err := g.top(ctx)
	if err != nil {
		return nil, err
	}
	if sel.Tree != "" {
		return g.captureStaged(ctx, base, sel, from)
	}
	index, err := g.entries(ctx, nil, optCached, base)
	if err != nil {
		return nil, err
	}
	state := &State{Index: index}
	err = g.withThrowaway(ctx, sel.Scanned, func(env []string) error {
		if state.Worktree, err = g.worktree(ctx, env, base); err != nil {
			return err
		}
		return g.selected(ctx, from, env, base, sel, state)
	})
	if err != nil {
		return nil, err
	}
	return state, nil
}

func (g Git) selected(ctx context.Context, from Git, env []string, base string, sel *Selection, state *State) error {
	if !sel.Scan {
		v := view{env: env, versions: []string{optCached, base}}
		var err error
		if state.Reviewed, err = from.entries(ctx, env, sel.diffArgs(v.versions...)...); err != nil {
			return err
		}
		return g.present(ctx, from, base, sel, v, state, env)
	}
	state.Reviewed = Entries{}
	for _, path := range sel.Scanned {
		if entry, differs := state.Worktree[path]; differs {
			state.Reviewed[path] = entry
		}
	}
	return nil
}

func (g Git) captureStaged(ctx context.Context, base string, sel *Selection, from Git) (*State, error) {
	index, err := g.entries(ctx, nil, base, sel.Tree)
	if err != nil {
		return nil, err
	}
	v := view{versions: []string{base, sel.Tree}}
	reviewed, err := from.entries(ctx, nil, sel.diffArgs(v.versions...)...)
	if err != nil {
		return nil, err
	}
	state := &State{Index: index, Reviewed: reviewed}
	return state, g.present(ctx, from, base, sel, v, state, nil)
}

// Check compares the checkout as it is now with want.
func (g Git) Check(ctx context.Context, base string, want *State, rule Rule) ([]Problem, error) {
	g, err := g.top(ctx)
	if err != nil {
		return nil, err
	}
	head, err := g.entries(ctx, nil, base, g.headOr(ctx, base))
	if err != nil {
		return nil, err
	}
	now := &State{}
	if now.Index, err = g.entries(ctx, nil, optCached, base); err != nil {
		return nil, err
	}
	if rule.Staged {
		return rule.Compare(want, now, head), nil
	}
	err = g.withThrowaway(ctx, want.files(), func(env []string) error {
		now.Worktree, err = g.worktree(ctx, env, base)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rule.Compare(want, now, head), nil
}

// Head lists the paths HEAD differs from base in, with its entry of each. On a
// branch with no commit it holds nothing.
func (g Git) Head(ctx context.Context, base string) (Entries, error) {
	g, err := g.top(ctx)
	if err != nil {
		return nil, err
	}
	return g.entries(ctx, nil, base, g.headOr(ctx, base))
}

// Between lists the paths two commits differ in, with the later one's entry.
func (g Git) Between(ctx context.Context, earlier, later string) (Entries, error) {
	g, err := g.top(ctx)
	if err != nil {
		return nil, err
	}
	return g.entries(ctx, nil, earlier, later)
}

// Listed names the paths that differ between two commits, below paths when it
// holds any.
func (g Git) Listed(ctx context.Context, earlier, later string, paths []string) ([]string, error) {
	listed, err := g.entries(ctx, nil, slices.Concat([]string{earlier, later, "--"}, paths)...)
	return slices.Sorted(maps.Keys(listed)), err
}

// top is g at the top of its checkout, where a listed path can be opened.
func (g Git) top(ctx context.Context) (Git, error) {
	out, err := g.run(ctx, nil, nil, "rev-parse", "--show-toplevel")
	if top := strings.TrimSuffix(out, newline); top != "" {
		g.Root = top
	}
	return g, err
}

// files are the paths the fetch found content at. One may have left the index
// since; it is still what the review read.
func (s *State) files() []string {
	var out []string
	for _, path := range slices.Sorted(maps.Keys(s.Worktree)) {
		if !strings.HasPrefix(s.Worktree[path], noMode) {
			out = append(out, path)
		}
	}
	return out
}

// inCheckout spares git a run where no repository can be: a review of a pull
// request needs none.
func (g Git) inCheckout() bool {
	if os.Getenv("GIT_DIR") != "" {
		return true
	}
	for dir := g.under("."); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// At is the entry of path in rev, a commit or a tree, and [NoFile] when rev has
// no such file.
func (g Git) At(ctx context.Context, rev, path string) (string, error) {
	if !g.inCheckout() {
		return "", jq.NewErrf("not in a git checkout")
	}
	raw, err := g.run(ctx, nil, nil, "ls-tree", optNUL, "--full-tree", rev, "--", path)
	if err != nil {
		return "", err
	}
	meta, _, _ := strings.Cut(raw, "\t")
	kind, id, found := strings.Cut(meta, " blob ")
	if !found {
		kind, id, found = strings.Cut(meta, " commit ")
	}
	if !found {
		return NoFile, nil
	}
	return kind + space + id, nil
}

// Content is the text of path in the version that entry names. What no object
// holds yet is read from the checkout, and only if it still is that version.
func (g Git) Content(ctx context.Context, entry, path string) (string, bool) {
	_, id, found := strings.Cut(entry, space)
	if !found || !strings.HasPrefix(entry, fileMode) {
		return "", false
	}
	if text, err := g.run(ctx, nil, nil, "cat-file", "blob", id); err == nil {
		return text, true
	}
	g, err := g.top(ctx)
	if err != nil {
		return "", false
	}
	raw, err := noblock.ReadFile(filepath.Join(g.Root, filepath.FromSlash(path)))
	if err != nil {
		return "", false
	}
	now, err := g.run(ctx, nil, bytes.NewReader(raw), "hash-object", optStdin, "--path="+path)
	return string(raw), err == nil && strings.TrimSpace(now) == id
}

// NoFile stands for the entry of a path that a version does not hold.
const NoFile = "no file"

// Version is the entry of path that the review of an uncommitted state read, or
// "" when the state says nothing about it: the base commit has that one.
func (s *State) Version(path string) string {
	entry, listed := s.Worktree[path]
	if s.Worktree == nil {
		entry, listed = s.Index[path]
	}
	if listed && strings.HasPrefix(entry, noMode) {
		return NoFile
	}
	return entry
}

// headOr is HEAD, or the empty tree on a branch with no commit.
func (g Git) headOr(ctx context.Context, base string) string {
	if _, err := g.run(ctx, nil, nil, "rev-parse", "--verify", "-q", "HEAD^{tree}"); err == nil {
		return "HEAD"
	}
	if tree, err := g.EmptyTree(ctx); err == nil {
		return tree
	}
	return base
}

// EmptyTree is the id of the tree that holds nothing.
func (g Git) EmptyTree(ctx context.Context) (string, error) {
	out, err := g.run(ctx, nil, strings.NewReader(""), "hash-object", "-t", "tree", optStdin)
	return strings.TrimSpace(out), err
}

// worktree reads the throwaway index, which holds the working tree as git would
// commit it. A submodule with changes of its own has no blob for them, so its
// entry says that it has some.
func (g Git) worktree(ctx context.Context, env []string, base string) (Entries, error) {
	out, err := g.entries(ctx, env, optCached, base)
	if err != nil {
		return nil, err
	}
	raw, err := g.run(ctx, env, nil, "diff", "--raw", optNUL, "--no-abbrev", "--no-renames")
	if err != nil {
		return nil, err
	}
	for path, entry := range parseRaw(raw) {
		if strings.HasPrefix(entry, gitlinkMode) {
			out[path] = strings.TrimPrefix(out[path]+dirtyLink, space)
		}
	}
	maps.DeleteFunc(out, func(path, _ string) bool { return contenttree.HasPathPrefixFold(path, stateDir) })
	return out, nil
}

// entries lists the paths two versions differ in, with the newer entry of each.
func (g Git) entries(ctx context.Context, env []string, args ...string) (Entries, error) {
	raw, err := g.run(ctx, env, nil, slices.Concat([]string{
		"diff", "--raw", optNUL, "--no-abbrev", "--no-renames", everySubmodule,
	}, args)...)
	if err != nil {
		return nil, err
	}
	out := parseRaw(raw)
	return out, g.dropOwn(ctx, out)
}

// parseRaw reads `:<old mode> <mode> <old id> <id> <status>` NUL `<path>` NUL.
func parseRaw(raw string) Entries {
	const newMode, newID, status, fields = 1, 3, 4, 5
	out := Entries{}
	records := strings.Split(raw, nul)
	for i := 0; i+1 < len(records); i += 2 {
		field := strings.Fields(records[i])
		if len(field) != fields {
			continue
		}
		entry := field[newMode] + space + field[newID]
		if field[status] == "U" {
			entry = "unmerged"
		}
		out[records[i+1]] = entry
	}
	return out
}

// dropOwn leaves out the ignore file verdict itself puts into a checkout, so
// `git add -A` after a review does not end it.
func (g Git) dropOwn(ctx context.Context, entries Entries) error {
	entry, listed := entries[config.GitignorePath]
	if !listed {
		return nil
	}
	own, err := g.run(ctx, nil, strings.NewReader(config.GeneratedGitignore), "hash-object", optStdin)
	if err == nil && entry == "100644 "+strings.TrimSpace(own) {
		delete(entries, config.GitignorePath)
	}
	return err
}

// withThrowaway hands use the environment of an index that holds every tracked
// file, and each of also, as it is on disk.
func (g Git) withThrowaway(ctx context.Context, also []string, use func(env []string) error) error {
	dir, err := os.MkdirTemp("", "verdict-state-")
	if err != nil {
		return jq.Sealed("create a throwaway index", err)
	}
	defer func() { _ = storepath.RemoveAll(dir) }()
	paths, err := g.run(ctx, nil, nil, "rev-parse", "--git-path", "index", "--git-path", "objects")
	if err != nil {
		return err
	}
	index, objects, _ := strings.Cut(strings.TrimSuffix(paths, newline), newline)
	if err := copyIndex(g.under(index), filepath.Join(dir, "index")); err != nil {
		return sealedCopy(err)
	}
	env := []string{
		indexVar + filepath.Join(dir, "index"), "GIT_OBJECT_DIRECTORY=" + dir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quotedPath(g.under(objects)),
	}
	if err := g.fill(ctx, env, also); err != nil {
		return err
	}
	return use(env)
}

func (g Git) fill(ctx context.Context, env, also []string) error {
	if err := g.trustNoBit(ctx, env); err != nil {
		return err
	}
	if _, err := g.run(ctx, env, nil, "add", "-u"); err != nil {
		return err
	}
	files := slices.DeleteFunc(slices.Clone(also), func(path string) bool { return !g.onDisk(path, false) })
	hidden, err := g.hiddenSubmodules(ctx, env)
	if err != nil {
		return err
	}
	if files = append(files, hidden...); len(files) == 0 {
		return nil
	}
	_, err = g.run(ctx, env, nulled(files), "--literal-pathspecs", "add", "-f", fromStdin, stdinNUL)
	return err
}

// hiddenSubmodules are those that `git add -u` left alone for their `ignore`
// setting, although another commit is checked out.
func (g Git) hiddenSubmodules(ctx context.Context, env []string) ([]string, error) {
	moved, err := g.entries(ctx, env)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(moved, func(_, entry string) bool { return !strings.HasPrefix(entry, gitlinkMode) })
	return slices.Sorted(maps.Keys(moved)), nil
}

// onDisk reports whether the checkout has something at path, a directory only
// when dirs asks for one: `git add` would take in all it holds.
func (g Git) onDisk(path string, dirs bool) bool {
	info, err := os.Lstat(filepath.Join(g.Root, filepath.FromSlash(path)))
	return err == nil && (dirs || !info.IsDir())
}

// trustNoBit clears assume-unchanged and skip-worktree on every file that is on
// disk: the review reads the file, not the promise.
func (g Git) trustNoBit(ctx context.Context, env []string) error {
	listed, err := g.run(ctx, env, nil, "ls-files", "-v", optNUL)
	if err != nil {
		return err
	}
	assumed := func(tag string) bool { return strings.ToUpper(tag) != tag }
	if err := g.clearBit(ctx, env, listed, "--no-assume-unchanged", assumed); err != nil {
		return err
	}
	return g.clearBit(ctx, env, listed, "--no-skip-worktree", func(tag string) bool { return strings.EqualFold(tag, "S") })
}

func (g Git) clearBit(ctx context.Context, env []string, listed, option string, set func(tag string) bool) error {
	var paths []string
	for record := range strings.SplitSeq(listed, nul) {
		if tag, path, _ := strings.Cut(record, space); set(tag) && g.onDisk(path, true) {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	_, err := g.run(ctx, env, nulled(paths), "update-index", option, optNUL, optStdin)
	return err
}

func nulled(paths []string) io.Reader { return strings.NewReader(strings.Join(paths, nul) + nul) }

func sealedCopy(err error) error { return jq.Sealed("copy the index", err) }

// copyIndex keeps the index's time: git takes a file for unchanged when its
// size and time match and it is older than the index.
func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // sealed by withThrowaway
	}
	raw, err := os.ReadFile(from)
	if err != nil {
		return err //nolint:wrapcheck // likewise
	}
	if err := os.WriteFile(to, raw, ownerOnly); err != nil { //nolint:gosec // to is in verdict's own temporary directory
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime()) //nolint:wrapcheck // likewise
}

func (g Git) under(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(g.Root, path)
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// quotedPath is path as one entry of a git path list.
func quotedPath(path string) string {
	const quote = `"`
	if !strings.ContainsAny(path, quote+string(os.PathListSeparator)) {
		return path
	}
	return quote + strings.NewReplacer(`\`, `\\`, quote, `\"`).Replace(path) + quote
}

// run returns the command's stdout alone. A commander may merge what git warns
// about into the result, so stdout goes to a sink of its own.
func (g Git) run(ctx context.Context, env []string, stdin io.Reader, args ...string) (string, error) {
	const off = "false"
	// Without core.sparseCheckout git add takes a file outside a sparse checkout
	// that is on disk. --sparse does the same, but only from git 2.34 on. A file
	// that is not on disk keeps its skip-worktree bit and is no deleted one.
	base := gitcmd.WithConfig(gitcmd.ReviewEnv(), "core.safecrlf", off, "core.splitIndex", off, "core.sparseCheckout", off,
		"core.looseCompression", "1")
	sink := &capped{}
	res, err := g.Cmdr.Run(ctx, &core.Command{
		Argv: gitcmd.Argv(g.Root, args...), Env: slices.Concat(base, []string{"GIT_OPTIONAL_LOCKS=0"}, env),
		Stdin: stdin, StdoutSink: sink, OutputCap: listCap,
	})
	if err != nil {
		return "", jq.Sealed("git "+verb(args), err)
	}
	if !res.StdoutStreamed {
		_, _ = sink.Write([]byte(res.Stdout)) //nolint:errcheck // it never fails
	}
	switch {
	case res.ExitCode != 0:
		said, _, _ := strings.Cut(strings.TrimSpace(res.Stderr), newline)
		return "", jq.NewErrf("git %s exited %d: %s", verb(args), res.ExitCode, said)
	case sink.over || res.StdoutTruncated:
		return "", jq.NewErrf("git %s listed more than %d bytes", verb(args), listCap)
	}
	return sink.text.String(), nil
}

// verb is the subcommand behind any global option.
func verb(args []string) string {
	return args[max(slices.IndexFunc(args, func(arg string) bool { return !strings.HasPrefix(arg, "-") }), 0)]
}

type capped struct {
	text strings.Builder
	over bool
}

// Write implements [io.Writer].
func (c *capped) Write(p []byte) (int, error) {
	if c.text.Len()+len(p) > listCap {
		c.over = true
		return len(p), nil
	}
	c.text.Write(p)
	return len(p), nil
}
