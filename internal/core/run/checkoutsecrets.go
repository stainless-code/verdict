package run

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// checkoutSecrets hides the files of the built-in secret rule in the checkout
// itself. The agent's copy has none of them, but a tool that takes an absolute
// path reads the checkout too, where the files that git ignores lie as well.
type checkoutSecrets struct {
	roots []string
	given []string
}

const checkoutWalkLimit = 20 * time.Second

func (st *state) checkoutSecrets(ctx context.Context, env []string) *checkoutSecrets {
	roots := hostsandbox.CleanUnique(resolvedPaths(append([]string{st.workDir()}, st.worktrees(ctx)...)))
	out := &checkoutSecrets{given: givenFiles(env)}
	for _, root := range roots {
		if !under(root, roots) {
			out.roots = append(out.roots, root)
		}
	}
	return out
}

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
func (st *state) worktrees(ctx context.Context) []string {
	if !contenttree.InCheckout(st.workDir()) || st.commander() == nil {
		return nil
	}
	res, err := st.commander().Run(ctx, &core.Command{
		Argv: gitcmd.Argv(st.workDir(), "worktree", "list", "--porcelain"), Env: gitcmd.Env(st.req.Environ),
	})
	if err != nil || res.ExitCode != 0 {
		return nil
	}
	var out []string
	for line := range strings.Lines(res.Stdout) {
		if dir, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "worktree "); ok {
			out = append(out, dir)
		}
	}
	return out
}

// files are the ones to hide, what a dependency brought last: that is where
// the many are, and seldom one that is yours.
func (c *checkoutSecrets) files(keep func(string) bool) (found []string, late bool) {
	walk := secretWalk{rules: exclude.Secrets(), keep: keep, until: time.Now().Add(checkoutWalkLimit)}
	for _, root := range c.roots {
		walk.root = root
		//nolint:errcheck // what cannot be listed the agent cannot read either
		_ = filepath.WalkDir(root, walk.visit)
	}
	slices.SortStableFunc(walk.found, func(a, b string) int { return cmp.Compare(installed(a), installed(b)) })
	return walk.found, walk.late
}

type secretWalk struct {
	until time.Time
	keep  func(string) bool
	root  string
	rules []exclude.Rule
	found []string
	late  bool
}

func (w *secretWalk) visit(p string, d fs.DirEntry, err error) error {
	switch {
	case time.Now().After(w.until):
		w.late = true
		return fs.SkipAll
	case err != nil && (d == nil || !d.IsDir()):
		return nil
	case err != nil, d.IsDir() && d.Name() == gitDir:
		return fs.SkipDir
	case d.IsDir():
		return nil
	}
	rel := filepath.ToSlash(strings.TrimPrefix(p[len(w.root):], string(filepath.Separator)))
	if _, secret := secretPattern(w.rules, rel); secret && !w.keep(p) {
		w.found = append(w.found, p)
	}
	return nil
}

func atOrIn(p string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return hostsandbox.Within(p, dir) })
}

func installed(p string) int {
	if slices.Contains(strings.Split(p, string(filepath.Separator)), "node_modules") {
		return 1
	}
	return 0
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

func (b *reviewBox) withholdSecrets(view *hostsandbox.View, bin string, hidden []string) *hostsandbox.Withheld {
	if b.secrets == nil || b.abridged {
		return &hostsandbox.Withheld{}
	}
	keep := b.secrets.kept(b, bin)
	files, late := b.secrets.files(func(p string) bool { return atOrIn(p, hidden) || keep.has(p) })
	out := view.Withhold(files)
	if late {
		b.notes = append(b.notes, core.Msgf("the checkout is too large to look through for secret files in %s: an agent "+
			"can read those that were not found by their absolute path", checkoutWalkLimit))
	}
	if len(out.Left) > 0 {
		b.notes = append(b.notes, core.Msgf("the checkout has more secret files than the review sandbox can hide: an "+
			"agent can read %d of them by their absolute path: %s", len(out.Left), capList(out.Left)))
	}
	return out
}

// seatbelt denies by name, so a file made during the run is covered too. Each
// rule is an expression of its own: sandbox-exec reads no long one.
func (c *checkoutSecrets) seatbelt(b *strings.Builder, box *reviewBox, bin string) error {
	if c == nil {
		return nil
	}
	except, err := c.kept(box, bin).seatbelt()
	if err != nil {
		return err
	}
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
