package run

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// checkoutSecrets hides, in the checkout itself, the files of the built-in
// secret rule and the review folders, which hold the diff with such files in
// it. The agent's copy has neither, but a tool that takes an absolute path
// reads the checkout too, where the files that git ignores lie as well.
type checkoutSecrets struct {
	tracked func(until time.Time, root string) map[string]bool
	blobs   func(until time.Time, root string, names []string) map[string]string
	change  map[string]string
	roots   []string
	states  []string
	given   []string
}

const checkoutWalkLimit = 20 * time.Second

func (st *state) checkoutSecrets(ctx context.Context, env []string) (*checkoutSecrets, error) {
	raw, ref := snapshotBytes(st.folder, rawDiffFile)
	if ref != nil {
		return nil, jq.Sealed("read the change", ref)
	}
	linked, err := st.worktrees(ctx)
	if err != nil {
		return nil, err
	}
	trees := hostsandbox.CleanUnique(resolvedPaths(append([]string{st.workDir()}, linked...)))
	out := &checkoutSecrets{given: givenFiles(env), change: changedBlobs(string(raw))}
	st.reads(ctx, out)
	for _, tree := range trees {
		out.states = append(out.states, filepath.Join(tree, filepath.FromSlash(stateRel)))
		if !under(tree, trees) {
			out.roots = append(out.roots, tree)
		}
	}
	return out, nil
}

// reads has git answer for the checkout, each time only until the walk's limit.
func (st *state) reads(ctx context.Context, c *checkoutSecrets) {
	c.tracked = func(until time.Time, root string) map[string]bool {
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		return st.trackedFiles(ctx, root)
	}
	c.blobs = func(until time.Time, root string, names []string) map[string]string {
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		return st.blobs(ctx, root, names)
	}
}

// changedBlobs has the git name of the content that the change gives each of
// its files, empty where the diff does not say.
func changedBlobs(diff string) map[string]string {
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

// loginVars name files that an agent connects or signs in with. No other
// variable opens a file: direnv, for one, exports the path of your .envrc.
var loginVars = []string{
	"AWS_CA_BUNDLE", "CLAUDE_CODE_CLIENT_CERT", "CLAUDE_CODE_CLIENT_KEY", "CURL_CA_BUNDLE",
	"GOOGLE_APPLICATION_CREDENTIALS", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", sslCertFile,
}

func givenFiles(env []string) []string {
	var out []string
	for _, name := range loginVars {
		value := hostsandbox.EnvLookup(env, name)
		if info, err := os.Stat(value); err == nil && filepath.IsAbs(value) && info.Mode().IsRegular() {
			out = append(out, contenttree.Resolved(value))
		}
	}
	return out
}

func resolvedPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, contenttree.Resolved(p))
	}
	return out
}

// worktrees are the main checkout and every linked one. A repository that git
// cannot list has only the one under review.
func (st *state) worktrees(ctx context.Context) ([]string, error) {
	list := []string{"worktree", "list", "--porcelain"}
	if listed := st.gitText(ctx, st.workDir(), append(list, "-z")...); listed != "" {
		return worktreePaths(strings.Split(listed, "\x00")), nil
	}
	return worktreeLines(st.gitText(ctx, st.workDir(), list...))
}

// worktreeLines reads the list of a git before 2.36, which knows no -z and
// writes a line break in a path as it is.
func worktreeLines(listed string) ([]string, error) {
	if listed != "" && !plainWorktrees.MatchString(listed) {
		return nil, &unhiddenError{text: "git lists a worktree of this repository whose path cannot be told from the " +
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

func (st *state) trackedFiles(ctx context.Context, root string) map[string]bool {
	out := map[string]bool{}
	for name := range strings.SplitSeq(st.gitText(ctx, root, "ls-files", "-z"), "\x00") {
		out[name] = true
	}
	return out
}

// blobs asks git for the name of each file's content as it is on the disk.
func (st *state) blobs(ctx context.Context, root string, names []string) map[string]string {
	out := map[string]string{}
	for batch := range slices.Chunk(names, blobBatch) {
		listed := strings.Fields(st.gitText(ctx, root, slices.Concat([]string{"hash-object", "--no-filters", "--"}, batch)...))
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

func (st *state) gitText(ctx context.Context, dir string, args ...string) string {
	if !contenttree.InCheckout(dir) || st.commander() == nil {
		return ""
	}
	res, err := st.commander().Run(ctx, &core.Command{Argv: gitcmd.Argv(dir, args...), Env: gitcmd.Env(st.req.Environ)})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return res.Stdout
}

// The order in which files get what room the sandbox has. The first three are
// yours, and a review does not start with one of them readable. The last are
// what the change brings, byte for byte: whoever wrote it knows them, and it
// must not be able to push yours out by bringing many.
const (
	secretUntracked = iota
	secretInstalled
	secretTracked
	secretOfChange
	secretRanks
)

func (c *checkoutSecrets) files(keep func(string) bool) (ranks [secretRanks][]string, err error) {
	walk := secretWalk{rules: exclude.Secrets(), keep: keep, states: c.states, until: time.Now().Add(checkoutWalkLimit)}
	for _, root := range c.roots {
		walk.root, walk.found = root, nil
		//nolint:errcheck // only a stop at the time limit ends the walk
		_ = filepath.WalkDir(root, walk.visit)
		if walk.late {
			return ranks, &unhiddenError{text: core.Msgf("%q is too large to look through for secret files in %s, and the "+
				"agent could read those that were not found by their absolute path; nothing ran", root, checkoutWalkLimit)}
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
func (c *checkoutSecrets) rank(root string, found []string, until time.Time, ranks *[secretRanks][]string) {
	named := slices.DeleteFunc(slices.Clone(found), func(rel string) bool {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		return c.change[rel] == "" || err != nil || !info.Mode().IsRegular()
	})
	tracked, blobs := c.tracked(until, root), c.blobs(until, root, named)
	for _, rel := range found {
		rank := secretUntracked
		switch {
		case c.change[rel] != "" && strings.HasPrefix(blobs[rel], c.change[rel]):
			rank = secretOfChange
		case tracked[rel]:
			rank = secretTracked
		case slices.Contains(strings.Split(rel, slash), "node_modules"):
			rank = secretInstalled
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
	if _, secret := secretPattern(w.rules, rel); secret && !w.keep(p) {
		w.found = append(w.found, rel)
	}
	return nil
}

func atOrIn(p string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return hostsandbox.Within(p, dir) })
}

// kept are the paths whose files stay readable: what the agent keeps its login
// and settings in, the files that it connects with, and the folder of the
// checkout that it is installed in, which holds the certificates it trusts.
type kept struct {
	dirs     []string
	prefixes []statePath
}

func (c *checkoutSecrets) kept(b *reviewBox, bin string) *kept {
	out := &kept{dirs: append(c.installs(bin), c.given...)}
	for _, s := range slices.Concat(b.state, b.readOnly, b.dirs) {
		if s.prefix {
			out.prefixes = append(out.prefixes, s)
			continue
		}
		out.dirs = append(out.dirs, s.path)
	}
	return out
}

func (c *checkoutSecrets) installs(bin string) []string {
	var out []string
	for _, root := range c.roots {
		for _, at := range []string{bin, contenttree.Resolved(bin)} {
			rel, below := strings.CutPrefix(at, root+string(filepath.Separator))
			if top, _, nested := strings.Cut(rel, string(filepath.Separator)); below && nested && bin != "" {
				out = append(out, filepath.Join(root, top))
			}
		}
	}
	return out
}

func (k *kept) has(p string) bool {
	return atOrIn(p, k.dirs) || atOrIn(contenttree.Resolved(p), k.dirs) ||
		slices.ContainsFunc(k.prefixes, func(s statePath) bool { return s.encloses(p) })
}

func (b *reviewBox) withholdSecrets(view *hostsandbox.View, bin string, hidden []string) (*hostsandbox.Withheld, error) {
	if b.secrets == nil || b.abridged {
		return &hostsandbox.Withheld{}, nil
	}
	keep := b.secrets.kept(b, bin)
	ranks, err := b.secrets.files(func(p string) bool { return atOrIn(p, hidden) || keep.has(p) })
	if err != nil {
		return nil, err
	}
	out := view.Withhold(ranks[:]...)
	if err := b.judgeLeft(out.Left, ranks[secretOfChange]); err != nil {
		return nil, err
	}
	for _, dir := range existingDirs(b.secrets.states, hidden) {
		out.Argv = append(out.Argv, hostsandbox.Tmpfs, dir)
		out.Rebuilt = append(out.Rebuilt, dir)
		out.Hidden = append(out.Hidden, dir)
	}
	if err := b.tries.Hides(out.Hidden); err != nil {
		return nil, err //nolint:wrapcheck // the retry reads its type
	}
	return out, nil
}

func (b *reviewBox) judgeLeft(left, ofChange []string) error {
	theirs := slices.DeleteFunc(slices.Clone(left), func(p string) bool { return !slices.Contains(ofChange, p) })
	if yours := len(left) - len(theirs); yours > 0 {
		return b.secrets.noRoom(left[:yours])
	}
	if len(theirs) > 0 {
		b.notes = append(b.notes, core.Msgf("the change brings more secret files than the review sandbox has room to "+
			"hide: the agent can read %d of them by their absolute path, as the change has them: %s", len(theirs), capList(quoted(theirs))))
	}
	return nil
}

type unhiddenError struct{ text string }

// Error implements error.
func (e *unhiddenError) Error() string { return e.text }

// noRoom says whose files are left. The ones that the change names too may be
// its own, where the diff does not say what is in them.
func (c *checkoutSecrets) noRoom(left []string) error {
	var yours, named []string
	for _, path := range left {
		if c.named(path) {
			named = append(named, path)
		} else {
			yours = append(yours, path)
		}
	}
	var parts []string
	if len(yours) > 0 {
		parts = append(parts, core.Msgf("%d that the change does not touch (%s)", len(yours), capList(quoted(yours))))
	}
	if len(named) > 0 {
		parts = append(parts, core.Msgf("%d that the change names too (%s)", len(named), capList(quoted(named))))
	}
	return &unhiddenError{text: fmt.Sprintf("the review sandbox has no room to hide %d secret file(s) that lie in the "+
		"checkout, and the agent could read them by their absolute path: %s; nothing ran", len(left), strings.Join(parts, ", and "))}
}

// quoted keeps a file's name from reading like the words around it: the change
// under review can choose it.
func quoted(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, strconv.Quote(path))
	}
	return out
}

func (c *checkoutSecrets) named(path string) bool {
	return slices.ContainsFunc(c.roots, func(root string) bool {
		rel, err := filepath.Rel(root, path)
		_, ok := c.change[filepath.ToSlash(rel)]
		return err == nil && ok
	})
}

func existingDirs(paths, hidden []string) []string {
	var out []string
	for _, path := range paths {
		dir, err := filepath.EvalSymlinks(path)
		if err == nil && readcommon.IsDir(dir) && !slices.Contains(out, dir) && !atOrIn(dir, hidden) {
			out = append(out, dir)
		}
	}
	return out
}

// seatbelt denies by name, so a file made during the run is covered too. Each
// rule is an expression of its own: sandbox-exec reads no long one.
func (c *checkoutSecrets) seatbelt(b *strings.Builder, box *reviewBox, bin string) error {
	if c == nil {
		return nil
	}
	if err := c.seatbeltStates(b); err != nil {
		return err
	}
	except, err := c.kept(box, bin).seatbelt()
	if err != nil {
		return err
	}
	return c.seatbeltFiles(b, except)
}

func (c *checkoutSecrets) seatbeltStates(b *strings.Builder) error {
	for _, state := range hostsandbox.ExpandRealpaths(c.states) {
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

func (c *checkoutSecrets) seatbeltFiles(b *strings.Builder, except string) error {
	secret, cleared := secretRegexes(exclude.Secrets())
	for _, root := range hostsandbox.ExpandRealpaths(c.roots) {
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

func (k *kept) seatbelt() (string, error) {
	var b strings.Builder
	keep := func(path, tail string) error {
		filter, err := hostsandbox.SeatbeltRegexFilter(path, tail)
		b.WriteString("(require-not " + filter + ")")
		return err //nolint:wrapcheck // as above
	}
	for _, dir := range hostsandbox.ExpandRealpaths(k.dirs) {
		if err := keep(dir, "(/|$)"); err != nil {
			return "", err
		}
	}
	for _, s := range k.prefixes {
		if err := keep(s.path, ""); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// secretRegexes spells the rules, and the ones that clear a name again, as
// expressions on the path below a checkout. A rule folds the case of ASCII.
func secretRegexes(rules []exclude.Rule) (secret, cleared []string) {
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
