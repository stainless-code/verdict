// Package secretfiles finds the secret files of a checkout and the folders
// that hold raw diffs, so that a sandbox can hide them where they lie. A
// command in a sandbox gets a copy without them, but one that takes an absolute
// path reads the checkout too, where the files that git ignores are as well.
package secretfiles

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	walkLimit = 20 * time.Second
	slash     = "/"
	gitDir    = ".git"
	stateRel  = config.VerdictDir + "/" + config.StateDirName
)

// Git runs git in dir and returns what it printed, "" where it failed.
type Git func(ctx context.Context, dir string, args ...string) string

// GitBy runs git with the commander, and answers "" outside a checkout.
func GitBy(commander core.Commander, environ []string) Git {
	return func(ctx context.Context, dir string, args ...string) string {
		if !contenttree.InCheckout(dir) || commander == nil {
			return ""
		}
		res, err := commander.Run(ctx, &core.Command{Argv: gitcmd.Argv(dir, args...), Env: gitcmd.Env(environ)})
		if err != nil || res.ExitCode != 0 {
			return ""
		}
		return res.Stdout
	}
}

// Checkout is where to look: a checkout and every other worktree of its
// repository, with the review folders in each.
type Checkout struct {
	// Tracked and Blobs have git answer for the checkout, each time only until
	// the walk's limit.
	Tracked func(until time.Time, root string) map[string]bool
	Blobs   func(until time.Time, root string, names []string) map[string]string
	// Change names the content that a change gives each of its files.
	Change map[string]string
	// Reader is who could read what stays, in a refusal: "the agent".
	Reader string
	Roots  []string
	States []string
}

// UnhiddenError refuses to start beside secret files that cannot be hidden.
type UnhiddenError struct{ Text string }

// Error implements error.
func (e *UnhiddenError) Error() string { return e.Text }

// Of finds the worktrees of the checkout in dir. The diff names the files that
// a change brings itself, "" where that makes no difference.
func Of(ctx context.Context, git Git, dir, diff, reader string) (*Checkout, error) {
	linked, err := worktrees(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	trees := hostsandbox.CleanUnique(resolvedPaths(append([]string{dir}, linked...)))
	out := &Checkout{Change: ChangedBlobs(diff), Reader: reader}
	out.reads(ctx, git)
	for _, tree := range trees {
		out.States = append(out.States, filepath.Join(tree, filepath.FromSlash(stateRel)))
		if !below(tree, trees) {
			out.Roots = append(out.Roots, tree)
		}
	}
	return out, nil
}

// Worktrees are the main checkout, every linked one and dir itself, each once
// and by its real name. dir is there also with an error.
func Worktrees(ctx context.Context, git Git, dir string) ([]string, error) {
	linked, err := worktrees(ctx, git, dir)
	return hostsandbox.CleanUnique(resolvedPaths(append([]string{dir}, linked...))), err
}

func below(path string, roots []string) bool {
	return slices.ContainsFunc(roots, func(root string) bool { return hostsandbox.Within(path, root) && path != root })
}

func (c *Checkout) reads(ctx context.Context, git Git) {
	c.Tracked = func(until time.Time, root string) map[string]bool {
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		return trackedFiles(ctx, git, root)
	}
	c.Blobs = func(until time.Time, root string, names []string) map[string]string {
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		return blobs(ctx, git, root, names)
	}
}

// ChangedBlobs has the git name of the content that the change gives each of
// its files, empty where the diff does not say.
func ChangedBlobs(diff string) map[string]string {
	blobs := map[string]string{}
	hunks.Cut(diff, func(f *hunks.File, section string) bool {
		blobs[f.Path] = ""
		if blob := newBlob(section); len(blob) >= shortestBlob {
			blobs[f.Path] = blob
		}
		return false
	})
	return blobs
}

func newBlob(section string) string {
	header, _, _ := strings.Cut(section, "\n@@")
	for line := range strings.Lines(header) {
		if names, ok := strings.CutPrefix(line, "index "); ok {
			_, blob, _ := strings.Cut(strings.TrimSpace(names), "..")
			blob, _, _ = strings.Cut(blob, " ")
			return blob
		}
	}
	return ""
}

const shortestBlob = 7

func resolvedPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, contenttree.Resolved(p))
	}
	return out
}

// worktrees are the main checkout and every linked one, none outside a
// checkout.
func worktrees(ctx context.Context, git Git, dir string) ([]string, error) {
	list := []string{"worktree", "list", "--porcelain"}
	if listed := git(ctx, dir, append(list, "-z")...); listed != "" {
		return worktreePaths(strings.Split(listed, "\x00")), nil
	}
	listed := git(ctx, dir, list...)
	if listed == "" && contenttree.InCheckout(dir) {
		return nil, &UnhiddenError{Text: "git could not list the worktrees of this repository, so the secret files in the " +
			"others cannot be hidden; nothing ran: look at what 'git worktree list' says"}
	}
	return worktreeLines(listed)
}

// worktreeLines reads the list of a git before 2.36, which knows no -z and
// writes a line break in a path as it is.
func worktreeLines(listed string) ([]string, error) {
	if listed != "" && !plainWorktrees.MatchString(listed) {
		return nil, &UnhiddenError{Text: "git lists a worktree of this repository whose path cannot be told from the " +
			"rest of the list, so the secret files in it cannot be hidden; nothing ran: git 2.36 or later can tell, and " +
			"so can this one once no worktree has a line break in its path"}
	}
	return worktreePaths(strings.Split(listed, "\n")), nil
}

var plainWorktrees = regexp.MustCompile(`^(?:worktree .+\n(?:bare|HEAD [0-9a-f]+\n(?:detached|branch .+))\n` +
	`(?:locked(?: .*)?\n)?(?:prunable(?: .*)?\n)?\n)+$`)

func worktreePaths(fields []string) []string {
	var out []string
	for _, field := range fields {
		if dir, ok := strings.CutPrefix(field, "worktree "); ok {
			out = append(out, dir)
		}
	}
	return out
}

func trackedFiles(ctx context.Context, git Git, root string) map[string]bool {
	out := map[string]bool{}
	for name := range strings.SplitSeq(git(ctx, root, "ls-files", "-z"), "\x00") {
		out[name] = true
	}
	return out
}

// blobs asks git for the name of each file's content as it is on the disk.
func blobs(ctx context.Context, git Git, root string, names []string) map[string]string {
	out := map[string]string{}
	for batch := range slices.Chunk(names, blobBatch) {
		listed := strings.Fields(git(ctx, root, slices.Concat([]string{"hash-object", "--no-filters", "--"}, batch)...))
		if len(listed) != len(batch) {
			continue
		}
		for i, name := range batch {
			out[name] = listed[i]
		}
	}
	return out
}

const blobBatch = 500

// The order in which files get what room the sandbox has. The first three are
// yours, and a review does not start with one of them readable. The last are
// what the change brings, byte for byte: whoever wrote it knows them, and it
// must not be able to push yours out by bringing many.
const (
	Untracked = iota
	Installed
	Tracked
	OfChange
	Ranks
)

// Files are the secret files below the roots by rank, without those that keep
// names.
func (c *Checkout) Files(keep func(string) bool) (ranks [Ranks][]string, err error) {
	walk := secretWalk{rules: exclude.Secrets(), keep: keep, states: c.States, until: time.Now().Add(walkLimit)}
	for _, root := range c.Roots {
		walk.root, walk.found = root, nil
		//nolint:errcheck // only a stop at the time limit ends the walk
		_ = filepath.WalkDir(root, walk.visit)
		if walk.late {
			return ranks, &UnhiddenError{Text: core.Msgf("%q is too large to look through for secret files in %s, and %s "+
				"could read those that were not found by their absolute path; nothing ran", root, walkLimit, c.Reader)}
		}
		if len(walk.found) == 0 {
			continue
		}
		c.rank(root, walk.found, walk.until, &ranks)
	}
	return ranks, nil
}

// rank asks what is in a file, not what the change says of it: a change that
// names your .env does not make it the change's. Only a regular file is read:
// the change can bring a link to a device that never ends. One not read by
// until counts as yours.
func (c *Checkout) rank(root string, found []string, until time.Time, ranks *[Ranks][]string) {
	named := slices.DeleteFunc(slices.Clone(found), func(rel string) bool {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		return c.Change[rel] == "" || err != nil || !info.Mode().IsRegular()
	})
	tracked, blobs := c.Tracked(until, root), c.Blobs(until, root, named)
	for _, rel := range found {
		rank := Untracked
		switch {
		case c.Change[rel] != "" && strings.HasPrefix(blobs[rel], c.Change[rel]):
			rank = OfChange
		case tracked[rel]:
			rank = Tracked
		case slices.Contains(strings.Split(rel, slash), "node_modules"):
			rank = Installed
		}
		ranks[rank] = append(ranks[rank], filepath.Join(root, filepath.FromSlash(rel)))
	}
}

type secretWalk struct {
	until  time.Time
	keep   func(string) bool
	root   string
	rules  []exclude.Rule
	states []string
	found  []string
	late   bool
}

// visit passes over a folder that it cannot list. The agent cannot list it
// either, though it can open a file there whose name it knows.
func (w *secretWalk) visit(p string, d fs.DirEntry, err error) error {
	switch {
	case time.Now().After(w.until):
		w.late = true
		return fs.SkipAll
	case err != nil && (d == nil || !d.IsDir()):
		return nil
	case err != nil, d.IsDir() && (d.Name() == gitDir || slices.Contains(w.states, p)):
		return fs.SkipDir
	case d.IsDir():
		return nil
	}
	rel := filepath.ToSlash(strings.TrimPrefix(p[len(w.root):], string(filepath.Separator)))
	if _, secret := exclude.SecretRule(w.rules, rel, ""); secret && !w.keep(p) {
		w.found = append(w.found, rel)
	}
	return nil
}

// AtOrIn reports whether p is one of dirs or lies in one.
func AtOrIn(p string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return hostsandbox.Within(p, dir) })
}

// ExistingDirs are the folders among paths, each once and by its real name,
// without those that are hidden already.
func ExistingDirs(paths, hidden []string) []string {
	var out []string
	for _, path := range paths {
		dir, err := filepath.EvalSymlinks(path)
		if err == nil && readcommon.IsDir(dir) && !slices.Contains(out, dir) && !AtOrIn(dir, hidden) {
			out = append(out, dir)
		}
	}
	return out
}

// SeatbeltStates denies reading the review folders.
func (c *Checkout) SeatbeltStates(b *strings.Builder) error {
	for _, state := range hostsandbox.ExpandRealpaths(c.States) {
		// A state folder that is a link leads to one of any name.
		tree, name := strings.CutSuffix(state, filepath.FromSlash(stateRel))
		tail := "(/|$)"
		if name {
			tail = globRegex(stateRel) + tail
		}
		if err := hostsandbox.SeatbeltRegex(b, "deny file-read*", tree, tail); err != nil {
			return err //nolint:wrapcheck // the shared builder's message is the refusal's reason
		}
	}
	return nil
}

// SeatbeltFiles denies reading the secret files, except where [Except] says.
func (c *Checkout) SeatbeltFiles(b *strings.Builder, except string) error {
	secret, cleared := Regexes(exclude.Secrets())
	for _, root := range hostsandbox.ExpandRealpaths(c.Roots) {
		at := strings.TrimSuffix(root, slash) + slash
		deny, err := regexFilters(at, secret)
		if err != nil {
			return err
		}
		allow, err := regexFilters(at, cleared)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "(deny file-read* (require-all (require-any %s)(require-not (require-any %s))%s))", deny, allow, except)
	}
	return nil
}

func regexFilters(path string, tails []string) (string, error) {
	var b strings.Builder
	for _, tail := range tails {
		filter, err := hostsandbox.SeatbeltRegexFilter(path, tail)
		if err != nil {
			return "", err //nolint:wrapcheck // the shared builder's message is the refusal's reason
		}
		b.WriteString(filter)
	}
	return b.String(), nil
}

// Regexes spells the rules, and the ones that clear a name again, as
// expressions on the path below a checkout. A rule folds the case of ASCII.
func Regexes(rules []exclude.Rule) (secret, cleared []string) {
	for _, rule := range rules {
		if expression := globRegex(rule.Pattern) + "$"; rule.Negate {
			cleared = append(cleared, expression)
		} else {
			secret = append(secret, expression)
		}
	}
	return secret, cleared
}

func globRegex(pattern string) string {
	var out strings.Builder
	for _, r := range pattern {
		switch {
		case r == '*':
			out.WriteString(".*")
		case r >= 'a' && r <= 'z':
			out.WriteString("[" + string(r) + strings.ToUpper(string(r)) + "]")
		default:
			out.WriteString(hostsandbox.SeatbeltRegexQuote(string(r)))
		}
	}
	return out.String()
}

// Except is the part of a seatbelt rule that leaves dirs readable.
func Except(dirs []string) (string, error) {
	var b strings.Builder
	for _, dir := range hostsandbox.ExpandRealpaths(dirs) {
		filter, err := hostsandbox.SeatbeltRegexFilter(dir, "(/|$)")
		if err != nil {
			return "", err //nolint:wrapcheck // the shared builder's message is the refusal's reason
		}
		b.WriteString("(require-not " + filter + ")")
	}
	return b.String(), nil
}
