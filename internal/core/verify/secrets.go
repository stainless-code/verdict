package verifycore

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/secretfiles"
)

// checkoutSecrets hides the secret files and the review folders of the checkout
// from the command, which runs in a copy without them and could still read them
// by their absolute path. A review hides the same from its agent.
type checkoutSecrets struct {
	*secretfiles.Checkout

	tries *hostsandbox.Tries
	left  []string
}

func (st *state) checkoutSecrets(ctx context.Context, commander core.Commander) (*checkoutSecrets, *core.RefusalError) {
	if !st.req.Sandbox {
		return nil, nil
	}
	found, err := secretfiles.Of(ctx, secretfiles.GitBy(commander, st.req.Environ), st.req.RepoRootPath(), "", "the command")
	if err != nil {
		return nil, unavailable(err)
	}
	st.tries = new(hostsandbox.Tries)
	return &checkoutSecrets{Checkout: found, tries: st.tries}, nil
}

// readable is what the command works with: its own copy, and what
// verify.share lends it from the checkout.
func (in sandboxInputs) readable(repo string) []string {
	return append(sharedReals(in.sharedDirs()), repo)
}

// withhold is the Linux half. What git ignores must find room. What it tracks
// is in the command's copy as well, and what a package brought is no secret of
// yours, so those are hidden as far as the room goes, and named otherwise.
func (c *checkoutSecrets) withhold(view *hostsandbox.View, readable, hidden []string) (*hostsandbox.Withheld, *core.RefusalError) {
	if c == nil {
		return &hostsandbox.Withheld{}, nil
	}
	ranks, err := c.Files(func(p string) bool { return secretfiles.AtOrIn(p, hidden) || secretfiles.AtOrIn(p, readable) })
	if err != nil {
		return nil, unavailable(err)
	}
	out := view.Withhold(ranks[:]...)
	if ref := c.judgeLeft(out.Left, ranks[secretfiles.Untracked]); ref != nil {
		return nil, ref
	}
	for _, dir := range secretfiles.ExistingDirs(c.States, hidden) {
		out.Argv = append(out.Argv, hostsandbox.Tmpfs, dir)
		out.Rebuilt = append(out.Rebuilt, dir)
		out.Hidden = append(out.Hidden, dir)
	}
	return out, unavailable(c.tries.Hides(out.Hidden))
}

// judgeLeft refuses files that git ignores, and keeps the others to name them.
func (c *checkoutSecrets) judgeLeft(left, ignored []string) *core.RefusalError {
	c.left = left
	yours := slices.DeleteFunc(slices.Clone(left), func(p string) bool { return !slices.Contains(ignored, p) })
	if len(yours) == 0 {
		return nil
	}
	return sandboxUnavailable(core.Msgf("the sandbox has no room to hide %d secret file(s) that git ignores in the checkout, "+
		"and the command could read them by their absolute path: %s", len(yours), core.Trusted(someOf(yours))))
}

// seatbelt is the macOS half. It denies by name, so a file made while the
// command runs is covered too.
func (c *checkoutSecrets) seatbelt(b *strings.Builder, readable []string) error {
	if c == nil {
		return nil
	}
	if err := c.SeatbeltStates(b); err != nil {
		return err //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	except, err := secretfiles.Except(readable)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	return c.SeatbeltFiles(b, except) //nolint:wrapcheck // as above
}

const msgOtherProjects = "» sandbox: the secret files (.env, *.pem and the like) of this checkout and its worktrees are hidden; " +
	"those of other projects on this machine stay readable by their full path"

func (st *state) sayWhatStaysReadable(sb *sandbox, secrets *checkoutSecrets) {
	if !sb.full() {
		return
	}
	st.human(msgOtherProjects)
	if len(secrets.left) > 0 {
		st.warn(core.Msgf("the sandbox had no room to hide %d secret file(s) that git tracks or a package brought, so the command "+
			"can read them by their absolute path: %s", len(secrets.left), someOf(secrets.left)))
	}
}

const namedSecrets = 5

func someOf(paths []string) string {
	shown := make([]string, 0, namedSecrets)
	for _, path := range paths[:min(len(paths), namedSecrets)] {
		shown = append(shown, strconv.Quote(path))
	}
	out := strings.Join(shown, ", ")
	if more := len(paths) - len(shown); more > 0 {
		out += " and " + strconv.Itoa(more) + " more"
	}
	return out
}
