// Package contenttree names checkout content by git tree id and rebuilds it
// elsewhere. A verify receipt is bound to the tree the command ran on, and
// record and post compare that tree with the tree they grade, so "verified"
// means this exact content, whatever HEAD, the index, or the working tree
// say later.
//
// The content is the paths in the index — what a working-tree bundle's diff
// covers: tracked files and intent-to-add (`git add -N`) entries — each with
// its working-tree bytes cleaned as `git add` cleans them: git's built-in
// conversions (core.autocrlf, core.eol, the text/eol attributes, ident,
// working-tree-encoding) apply, so a CRLF checkout of an LF commit names that
// commit's tree. No program runs: every configured filter driver is switched
// off for the call ([gitcmd.FilterOptions]), so a path a clean or process
// filter (git-lfs included) would handle is named by its working-tree bytes,
// and no fsmonitor or hook runs. A snapshot holds the committed form — the
// blobs the tree names, so LF line endings wherever the commit has them —
// except the paths git's checkout expands (ident, working-tree-encoding),
// which it writes as git's built-in checkout does, with every filter driver
// still off, and which its re-check cleans back to their blobs. Untracked
// and ignored files are outside the content, as they are outside the
// bundle, and the command sees no dependency or config the checkout keeps
// in ignored files.
//
// Naming writes the blobs and the tree into the repository's object store —
// only the indexed files', never an untracked or ignored file's — and a
// snapshot adds one unreferenced commit, which git's normal gc collects.
// Every index write goes through a throwaway index: the user's index, refs,
// and working tree are never written.
package contenttree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

var excluded = []string{
	config.VerdictDir + "/" + config.StateDirName,
	config.VerdictDir + "/loop",
	config.GitignorePath,
}

// ErrUnresolved marks a revision the repository does not hold.
var ErrUnresolved = jq.NewErr("revision not in the local repository")

// Git runs the reads against one checkout root through an injected commander.
// Env is the base child environment (nil inherits the process environment).
type Git struct {
	Cmdr    core.Commander
	recheck *recheck
	Root    string
	Env     []string
}

// recheck is set where Root is a working tree that verdict made and git cannot
// tell by itself.
type recheck struct {
	gitDir     string
	attributes string // [Git.attributesFor]
	reclean    []string
	fresh      bool // its files are the checkout's bytes, which git has not cleaned
}

// Content is what a snapshot holds and what it left out.
type Content struct {
	Tree      string
	Untracked []string
	Ignored   []string
	Gitlinks  []string
	Filtered  []Filtered
}

// Worktree returns the tree id of the checkout's content: every index path's
// working-tree bytes, a path deleted from disk left out, and verdict's
// state at its index version.
func (g Git) Worktree(ctx context.Context) (string, error) {
	g, err := g.absolute()
	if err != nil {
		return "", err
	}
	entries, kept, err := g.list(ctx)
	if err != nil {
		return "", err
	}
	tree, _, err := g.name(ctx, entries, kept, "")
	return tree, err
}

// Snapshot copies the checkout's content into dest (an absent or empty
// directory) and names exactly the bytes it copied, so the name and the copy
// cannot disagree however the checkout changes meanwhile. dest becomes a
// detached linked worktree of an unreferenced commit of that tree, with its
// index read from the tree, so git works inside it; before returning, dest
// is named again and must still be that tree. No branch or ref is created;
// RemoveCheckout undoes it.
func (g Git) Snapshot(ctx context.Context, dest string) (content Content, err error) {
	g, err = g.absolute()
	if err != nil {
		return Content{}, err
	}
	staging, err := storepath.MkdirTemp(filepath.Dir(dest), filepath.Base(dest)+".staging-")
	if err != nil {
		return Content{}, jq.Sealed("create the staging directory", err)
	}
	defer func() { err = errors.Join(err, RemoveTree(staging)) }()
	entries, kept, err := g.list(ctx)
	if err != nil {
		return Content{}, err
	}
	content.Gitlinks = gitlinks(entries)
	var st staged
	if content.Tree, st, err = g.name(ctx, entries, kept, staging); err != nil {
		return Content{}, err
	}
	content.Filtered = st.filtered
	if err := g.materialize(ctx, content.Tree, staging, dest, st.expanded); err != nil {
		return Content{}, err
	}
	content.Untracked, content.Ignored = g.leftOut(ctx)
	return content, nil
}

func (g Git) materialize(ctx context.Context, tree, staging, dest string, expanded []string) error {
	commit, err := g.commitTree(ctx, tree)
	if err != nil {
		return err
	}
	// --no-checkout: git writes no file, so no smudge filter or checkout
	// hook could run; the staged bytes move in instead.
	if _, err := g.runEnv(ctx, nil, cmdWorktree, "add", "--no-checkout", "--detach", "--quiet", dest, commit); err != nil {
		return err
	}
	attributes, err := g.attributesFor(ctx, staging)
	if err != nil {
		return err
	}
	in := Git{Cmdr: g.Cmdr, Root: dest, Env: g.Env, recheck: &recheck{reclean: expanded, attributes: attributes}}
	in, err = in.fill(ctx, staging, runtime.GOOS)
	if err != nil {
		return err
	}
	got, err := in.Worktree(ctx)
	if err != nil {
		return err
	}
	if got != tree {
		return jq.NewErrf("the snapshot at %s holds tree %s, not the %s it was made from", dest, got, tree)
	}
	return nil
}

func (g Git) commitTree(ctx context.Context, tree string) (string, error) {
	res, err := g.runEnv(ctx, identity, "commit-tree", tree, "-m", "verdict verify snapshot")
	if err != nil {
		return "", err
	}
	return objectID("commit-tree", res.Stdout)
}

func (g Git) fill(ctx context.Context, staging, goos string) (Git, error) {
	pointer, err := linkedCheckout(g.Root)
	if err != nil {
		return g, err
	}
	if name := aliasingEntry(staging, goos); name != "" {
		return g, jq.NewErrf("the content holds %q, which names the snapshot's .git", name)
	}
	if err := moveEntries(staging, g.Root); err != nil {
		return g, err
	}
	if after, err := linkedCheckout(g.Root); err != nil || !bytes.Equal(after, pointer) {
		return g, jq.NewErrf("the snapshot's .git at %s changed while its content moved in", g.Root)
	}
	pinned := recheck{}
	if g.recheck != nil {
		pinned = *g.recheck
	}
	pinned.gitDir = adminDir(g.Root, pointer)
	g.recheck = &pinned
	_, err = g.runEnv(ctx, nil, "read-tree", "HEAD")
	return g, err
}

// aliasingEntry is the first top-level entry of staging that names .git — in
// any case, as APFS and NTFS fold it, or on Windows as a short (8.3) name
// such as GIT~1 that NTFS may resolve to it — "" when none does.
func aliasingEntry(staging, goos string) string {
	names, err := os.ReadDir(staging)
	if err != nil {
		return ""
	}
	for _, d := range names {
		if gitAlias(d.Name(), goos) {
			return d.Name()
		}
	}
	return ""
}

func gitAlias(name, goos string) bool {
	if strings.EqualFold(name, ".git") {
		return true
	}
	upper := strings.ToUpper(name)
	return goos == goosWindows && strings.HasPrefix(upper, "GIT~") && len(upper) > len("GIT~") &&
		strings.Trim(upper[len("GIT~"):], "0123456789") == ""
}

func adminDir(root string, pointer []byte) string {
	dir := strings.TrimSpace(strings.TrimPrefix(string(pointer), "gitdir: "))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir
}

func (g Git) absolute() (Git, error) {
	root, err := filepath.Abs(g.Root)
	if err != nil {
		return g, jq.Sealed("resolve "+g.Root, err)
	}
	g.Root = root
	return g, nil
}

// Commit returns the tree id of rev, or ErrUnresolved when the repository
// does not hold it.
func (g Git) Commit(ctx context.Context, rev string) (string, error) {
	res, err := g.exec(ctx, "rev-parse", "--verify", "-q", rev+"^{tree}")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", ErrUnresolved
	}
	return objectID("rev-parse", res.Stdout)
}

func objectID(op, out string) (string, error) {
	id := strings.TrimSpace(out)
	if (len(id) == sha1Hex || len(id) == sha256Hex) && strings.Trim(id, "0123456789abcdef") == "" {
		return id, nil
	}
	return "", jq.NewErrf("git %s printed %q, not an object id", op, truncate(id))
}

func truncate(s string) string {
	if len(s) > sha256Hex {
		return s[:sha256Hex] + "…"
	}
	return s
}

const (
	sha1Hex   = 40
	sha256Hex = 64
)

var identity = []string{
	"GIT_AUTHOR_NAME=verdict", "GIT_AUTHOR_EMAIL=verdict@localhost",
	"GIT_COMMITTER_NAME=verdict", "GIT_COMMITTER_EMAIL=verdict@localhost",
}

func linkedCheckout(dest string) ([]byte, error) {
	dotgit := filepath.Join(dest, ".git")
	info, err := os.Lstat(dotgit)
	if err != nil || !info.Mode().IsRegular() {
		return nil, jq.NewErrf("git worktree add left no .git file at %s", dest)
	}
	raw, err := os.ReadFile(dotgit)
	if err != nil {
		return nil, jq.Sealed("read "+dotgit, err)
	}
	if !strings.HasPrefix(string(raw), "gitdir: ") {
		return nil, jq.NewErrf("%s is not a linked worktree's gitdir: file", dotgit)
	}
	return raw, nil
}

// RemoveCheckout removes a Snapshot's worktree, including read-only files.
// While ctx is live, it also asks Git to remove the registration.
func (g Git) RemoveCheckout(ctx context.Context, dest string) error {
	if err := ctx.Err(); err != nil {
		return errors.Join(err, RemoveTree(dest)) //nolint:wrapcheck // preserve cancellation and any cleanup failure
	}
	_, err := g.runEnv(ctx, nil, cmdWorktree, "remove", "--force", dest)
	if rerr := RemoveTree(dest); err == nil && rerr != nil {
		err = rerr
	}
	if perr := g.Prune(ctx); err == nil {
		err = perr
	}
	return err
}

// Prune drops the registration of every linked worktree whose directory is
// gone — a snapshot stranded by a killed run.
func (g Git) Prune(ctx context.Context) error {
	_, err := g.runEnv(ctx, nil, cmdWorktree, "prune")
	return err
}
