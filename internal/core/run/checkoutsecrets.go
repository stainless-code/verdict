package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/secretfiles"
)

// checkoutSecrets hides, in the checkout itself, the files of the built-in
// secret rule and the review folders, which hold the diff with such files in
// it. The agent's copy has neither, but a tool that takes an absolute path
// reads the checkout too, where the files that git ignores lie as well.
type checkoutSecrets struct {
	secretfiles.Checkout

	given []string
}

func (st *state) checkoutSecrets(ctx context.Context, env []string) (*checkoutSecrets, error) {
	raw, ref := snapshotBytes(st.folder, rawDiffFile)
	if ref != nil {
		return nil, jq.Sealed("read the change", ref)
	}
	found, err := secretfiles.Of(ctx, st.gitText, st.workDir(), string(raw), "the agent")
	if err != nil {
		return nil, err //nolint:wrapcheck // the refusal reads its type
	}
	return &checkoutSecrets{Checkout: *found, given: givenFiles(env)}, nil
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

func (st *state) gitText(ctx context.Context, dir string, args ...string) string {
	return secretfiles.GitBy(st.commander(), st.req.Environ)(ctx, dir, args...)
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
	for _, root := range c.Roots {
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
	return secretfiles.AtOrIn(p, k.dirs) || secretfiles.AtOrIn(contenttree.Resolved(p), k.dirs) ||
		slices.ContainsFunc(k.prefixes, func(s statePath) bool { return s.encloses(p) })
}

func (b *reviewBox) withholdSecrets(view *hostsandbox.View, bin string, hidden []string) (*hostsandbox.Withheld, error) {
	if b.secrets == nil || b.abridged {
		return &hostsandbox.Withheld{}, nil
	}
	keep := b.secrets.kept(b, bin)
	ranks, err := b.secrets.Files(func(p string) bool { return secretfiles.AtOrIn(p, hidden) || keep.has(p) })
	if err != nil {
		return nil, err //nolint:wrapcheck // the refusal reads its type
	}
	out := view.Withhold(ranks[:]...)
	if err := b.judgeLeft(out.Left, ranks[secretfiles.OfChange]); err != nil {
		return nil, err
	}
	for _, dir := range secretfiles.ExistingDirs(b.secrets.States, hidden) {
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
	return &secretfiles.UnhiddenError{Text: fmt.Sprintf("the review sandbox has no room to hide %d secret file(s) that lie in the "+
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
	return slices.ContainsFunc(c.Roots, func(root string) bool {
		rel, err := filepath.Rel(root, path)
		_, ok := c.Change[filepath.ToSlash(rel)]
		return err == nil && ok
	})
}

// seatbelt denies by name, so a file made during the run is covered too. Each
// rule is an expression of its own: sandbox-exec reads no long one.
func (c *checkoutSecrets) seatbelt(b *strings.Builder, box *reviewBox, bin string) error {
	if c == nil {
		return nil
	}
	if err := c.SeatbeltStates(b); err != nil {
		return err //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	except, err := c.kept(box, bin).seatbelt()
	if err != nil {
		return err
	}
	return c.SeatbeltFiles(b, except) //nolint:wrapcheck // as above
}

func (k *kept) seatbelt() (string, error) {
	except, err := secretfiles.Except(k.dirs)
	if err != nil {
		return "", err //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	rules := []string{except}
	for _, s := range k.prefixes {
		filter, err := hostsandbox.SeatbeltRegexFilter(s.path, "")
		if err != nil {
			return "", err //nolint:wrapcheck // as above
		}
		rules = append(rules, "(require-not "+filter+")")
	}
	return strings.Join(rules, ""), nil
}
