// Package target is the one resolver every pull-request verb shares for its
// `<owner/repo> <pr>` positionals. A pasted pull or merge request URL stands
// for the pair (and implies the provider); an omitted pair is inferred from
// local state first: the `origin` remote for the repository, and a bundle
// already recorded under .verdict/state for the current branch's pull
// request. Only a verb that already talks to the host (Request.HostLookup) may
// then ask the host CLI for the branch's open pull request, and its answer is
// trusted only after the strict checks in lookup.go. Nothing is guessed: an
// unmapped host, an ambiguous branch, or an unreadable checkout refuses with
// the exact arguments to pass.
package target

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	gitTimeout      = 10 * time.Second
	gitCap          = 4096
	bundleScanLimit = 2048
	sentinel        = "--"
	flagProvider    = "--provider"
)

var providerFlagVerbs = map[string]bool{"fetch": true, "threads": true, "drain": true, "pr-wait": true}

// Request is one invocation's positionals as the front door split them.
type Request struct {
	Env        map[string]string
	Repo, Pr   string
	Verb       string
	PrArg      string
	Rest       []string
	RepoOnly   bool
	HostLookup bool
}

func (q *Request) prArg() string {
	if q.PrArg == "" {
		return "<pr>"
	}
	return q.PrArg
}

func (q *Request) targetArgs(repo string) string {
	if q.RepoOnly {
		return repo
	}
	return repo + " " + q.prArg()
}

func (q *Request) remedyMessage(msg string) string {
	if providerFlagVerbs[q.Verb] {
		return msg
	}
	head, _, ok := strings.Cut(msg, " — pass --provider")
	if ok {
		return head
	}
	return msg
}

func (q *Request) remedyArgs(repo string) string {
	args := q.targetArgs(repo)
	if providerFlagVerbs[q.Verb] {
		args += " --provider <name>"
	}
	return args
}

// Deps carries the two seams inference reads through, so tests script git and
// the checkout root.
type Deps struct {
	Commander core.Commander
	RepoRoot  func(context.Context) (string, error)
}

// Resolved is the target the verb runs against. Note is non-empty exactly when
// the target was derived rather than typed, so the front door can echo it.
// Refusal is set whenever the target could not be settled, so a resolved
// invocation always carries a complete pair (or, for a repo-only verb, a repo)
// or a refusal, never an empty one.
type Resolved struct {
	Refusal  *core.RefusalError
	Repo, Pr string
	Host     string
	provider string
	Note     string
	Rest     []string
}

// Resolve applies the target rules to one invocation.
func Resolve(ctx context.Context, d Deps, q *Request) Resolved {
	out := &Resolved{Repo: q.Repo, Pr: q.Pr, Rest: q.Rest}
	route(ctx, d, q, out)
	switch {
	case ctx.Err() != nil:
		out.Refusal = &core.RefusalError{Code: "canceled", Message: "canceled before target resolution completed"}
	case out.Refusal == nil && incomplete(q, out):
		local := ""
		if !prOnly[q.Verb] {
			local = newestLocal(ctx, d)
		}
		out.Refusal = missingTarget(q, out, local)
	case out.Refusal == nil:
		out.Refusal = hostConflict(out.provider, out.Host, q.Env, q)
	}
	return *out
}

func route(ctx context.Context, d Deps, q *Request, out *Resolved) {
	switch {
	case core.IsTargetURL(q.Repo):
		fromURL(q, out)
	case q.RepoOnly:
		if q.Repo == "" {
			fromOrigin(ctx, d, q, out, "")
		}
	case q.Repo == "" && q.Pr == "":
		inferBoth(ctx, d, q, out)
	case q.Pr == "" && core.ValidPrNumber(q.Repo):
		out.Repo, out.Pr = "", q.Repo
		fromOrigin(ctx, d, q, out, q.Repo)
	case q.Pr == "":
		inferPr(ctx, d, q, out, &found{repo: q.Repo})
	}
}

func incomplete(q *Request, out *Resolved) bool {
	return out.Repo == "" || (!q.RepoOnly && out.Pr == "")
}

func missingTarget(q *Request, out *Resolved, local string) *core.RefusalError {
	switch {
	case q.RepoOnly:
		return core.TargetUnresolved("no <owner/repo> given and none could be read from a git checkout's origin remote; "+
			"pass the target: verdict %s <owner/repo>", q.Verb)
	case out.Repo == "" && out.Pr != "":
		return core.TargetUnresolved("pull request %s has no <owner/repo> and none could be read from a git checkout's origin remote; "+
			"pass the target: verdict %s <owner/repo> %s", out.Pr, q.Verb, out.Pr)
	case out.Repo != "":
		return core.TargetUnresolved("no pull request number given for %s and none could be inferred without a checkout on a branch; "+
			"pass the target: verdict %s %s %s", out.Repo, q.Verb, out.Repo, q.prArg())
	}
	if local != "" {
		return core.TargetUnresolved("no target given, and none can be inferred without an origin remote; "+
			"the newest local review here is: verdict %s %s", q.Verb, local)
	}
	return core.TargetUnresolved("no target given and none could be inferred (that needs a git checkout with an origin remote); "+
		"pass the target: verdict %s <owner/repo> %s, or a pull request URL", q.Verb, q.prArg())
}

// prOnly are the verbs that refuse a local review.
var prOnly = map[string]bool{
	"post": true, "ready": true, "pr-wait": true, "threads": true, "threads resolve": true, "adopt": true, "calibrate": true,
	"drain": true, "fetch": true,
}

// newestLocal is the target of the local review fetched last, "" without one.
// It is named and never taken: a command must not act on another review than
// the one that is meant.
func newestLocal(ctx context.Context, d Deps) string {
	if d.RepoRoot == nil {
		return ""
	}
	root, err := d.RepoRoot(ctx)
	if err != nil {
		return ""
	}
	state, newest, at := readcommon.StateDir(root), "", time.Time{}
	for _, e := range allEntries(state) {
		if target, fetched := localReview(state, e); target != "" && fetched.After(at) {
			newest, at = target, fetched
		}
	}
	return newest
}

// allEntries is none where the folder has more than are read: one that was not
// read could be newer.
func allEntries(dir string) []os.DirEntry {
	entries, more, err := readcommon.ReadDirLimit(dir, bundleScanLimit)
	if err != nil || more {
		return nil
	}
	return entries
}

// What is named is made to be copied into a shell, and the folder can come with
// somebody else's repository.
var (
	plainRepo = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*(?:/[A-Za-z0-9_.][A-Za-z0-9_.-]*)+$`)
	plainName = regexp.MustCompile(`^local-[A-Za-z0-9_.-]+$`)
)

// localReview is "" for what is none, and for one that a backtest made.
func localReview(state string, e os.DirEntry) (target string, fetched time.Time) {
	dir := state + "/" + e.Name()
	if !e.IsDir() || !strings.HasPrefix(e.Name(), "local-") || readcommon.IsRegularNoFollow(dir+"/"+readcommon.BacktestMarkerFile) {
		return "", time.Time{}
	}
	info, err := os.Lstat(dir + "/source.json")
	repo := readcommon.BundleProject(dir)
	if err != nil || !plainRepo.MatchString(repo) || !plainName.MatchString(e.Name()) {
		return "", time.Time{}
	}
	return repo + " " + e.Name(), info.ModTime()
}

func fromURL(q *Request, out *Resolved) {
	out.Repo, out.Pr = "", ""
	if q.Pr != "" {
		out.Refusal = &core.RefusalError{Code: core.CodeBadTargetURL, Message: core.Msgf(
			"the pull request URL already names its number; drop %q and pass the URL alone", q.Pr)}
		return
	}
	t, ref := core.ParseTargetURLForVerb(q.Repo, q.Env, providerFlagVerbs[q.Verb], q.RepoOnly)
	if ref != nil {
		out.Refusal = ref
		return
	}
	out.Repo, out.Note = t.Repo, describe(t.Repo, t.Pr, t.Provider, "from the URL")
	out.Host, out.provider = t.Host, t.Provider
	if !q.RepoOnly {
		out.Pr = t.Pr
	}
	if providerFlagVerbs[q.Verb] {
		out.Rest, out.Refusal = withProvider(q.Rest, t.Provider)
	}
}

func withProvider(rest []string, provider string) ([]string, *core.RefusalError) {
	head, tail := rest, []string(nil)
	if at := slices.Index(rest, sentinel); at >= 0 {
		head, tail = rest[:at], rest[at:]
	}
	out, seen, ref := normalizeProvider(head, provider)
	if ref != nil {
		return rest, ref
	}
	if !seen {
		out = slices.Concat([]string{flagProvider, provider}, out)
	}
	return slices.Concat(out, tail), nil
}

func normalizeProvider(args []string, provider string) (out []string, seen bool, ref *core.RefusalError) {
	for i := 0; i < len(args); i++ {
		got, spaced, ok := providerOperand(args, i)
		if !ok {
			out = append(out, args[i])
			continue
		}
		if got != provider {
			return nil, false, &core.RefusalError{Code: core.CodeBadTargetURL, Message: core.Msgf(
				"the URL is a %s pull request but --provider says %s; drop --provider, or pass the URL's own host", provider, got)}
		}
		seen = true
		out = append(out, flagProvider, got)
		if spaced {
			i++
		}
	}
	return out, seen, nil
}

func providerOperand(rest []string, i int) (value string, spaced, ok bool) {
	if rest[i] == flagProvider && i+1 < len(rest) {
		return rest[i+1], true, true
	}
	value, ok = strings.CutPrefix(rest[i], flagProvider+"=")
	return value, false, ok
}

func describe(repo, pr, provider, how string) string {
	target := repo
	if pr != "" {
		target += "#" + pr
	}
	if provider != "" {
		return fmt.Sprintf("target: %s (%s, %s)", target, provider, how)
	}
	return fmt.Sprintf("target: %s (%s)", target, how)
}

type found struct{ repo, provider, host string }

func fromOrigin(ctx context.Context, d Deps, q *Request, out *Resolved, pr string) {
	f, ok := originRepo(ctx, d, q, out)
	if !ok {
		return
	}
	out.Repo, out.Pr = f.repo, pr
	out.Host, out.provider = f.host, f.provider
	out.Note = describe(f.repo, pr, f.provider, "repository from the origin remote")
}

func inferBoth(ctx context.Context, d Deps, q *Request, out *Resolved) {
	if f, ok := originRepo(ctx, d, q, out); ok {
		inferPr(ctx, d, q, out, f)
	}
}

func inferPr(ctx context.Context, d Deps, q *Request, out *Resolved, f *found) {
	branch, ok := currentBranch(ctx, d)
	if !ok {
		return
	}
	hint := fmt.Sprintf("verdict %s %s", q.Verb, q.targetArgs(f.repo))
	if branch == "" {
		out.Refusal = core.TargetUnresolved("HEAD is detached, so no branch names a pull request; pass the target: %s", hint)
		return
	}
	hits, more := branchBundles(ctx, d, f, branch)
	labels := make([]string, len(hits))
	for i, h := range hits {
		labels[i] = h.label
	}
	switch {
	case more:
		out.Refusal = core.TargetUnresolved(
			"too many bundles under .verdict/state to match branch %q to one pull request; pass the target: %s", branch, hint)
	case len(hits) == 0 && q.HostLookup && f.host != "":
		inferFromHost(ctx, d, q, out, f, branch, hint)
	case len(hits) == 0:
		out.Refusal = core.TargetUnresolved("no bundle under .verdict/state records branch %q as the head of a pull request "+
			"for %s; fetch it first, or pass the target: %s", branch, f.repo, hint)
	case len(hits) > 1:
		out.Refusal = core.TargetUnresolved("branch %q heads more than one recorded pull request (%s); pass the one you mean: %s",
			branch, strings.Join(labels, ", "), hint)
	default:
		out.Repo, out.Pr = f.repo, hits[0].num
		out.Host, out.provider = f.host, f.provider
		out.Note = describe(f.repo, hits[0].num, f.provider,
			fmt.Sprintf("inferred from branch %q recorded in .verdict/state/%s", branch, hits[0].num))
	}
}

func inferFromHost(ctx context.Context, d Deps, q *Request, out *Resolved, f *found, branch, hint string) {
	if ref := hostConflict(f.provider, f.host, q.Env, q); ref != nil {
		out.Refusal = ref
		return
	}
	pr, ref := hostPr(ctx, d, q, f, branch, hint)
	if ref != nil {
		out.Refusal = ref
		return
	}
	out.Repo, out.Pr = f.repo, pr
	out.Host, out.provider = f.host, f.provider
	out.Note = describe(f.repo, pr, f.provider, fmt.Sprintf("from %s for branch %q", f.host, branch))
	if providerFlagVerbs[q.Verb] {
		out.Rest = defaultProvider(q.Rest, f.provider)
	}
}

func defaultProvider(rest []string, provider string) []string {
	head := rest
	if at := slices.Index(rest, sentinel); at >= 0 {
		head = rest[:at]
	}
	for i := range head {
		if _, _, ok := providerOperand(head, i); ok {
			return rest
		}
	}
	return slices.Concat([]string{flagProvider, provider}, rest)
}

// SpaceProviderFlag rewrites a "--provider=x" before the sentinel to the
// spaced form every verb's flag parser takes, so a verb's own flag check can
// run on a URL invocation before the URL's provider has been resolved.
func SpaceProviderFlag(rest []string) []string {
	out := make([]string, 0, len(rest)+1)
	for i, a := range rest {
		if a == sentinel {
			return append(out, rest[i:]...)
		}
		if v, ok := strings.CutPrefix(a, flagProvider+"="); ok {
			out = append(out, flagProvider, v)
			continue
		}
		out = append(out, a)
	}
	return out
}

type branchHit struct {
	num   string
	label string
}

func branchBundles(ctx context.Context, d Deps, f *found, branch string) (hits []branchHit, more bool) {
	root, err := d.RepoRoot(ctx)
	if err != nil {
		return nil, false
	}
	state := readcommon.StateDir(root)
	entries, full, err := readcommon.ReadDirLimit(state, bundleScanLimit)
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		if hit, ok := entryHit(state, e, f, branch); ok {
			hits = append(hits, hit)
		}
	}
	slices.SortFunc(hits, func(a, b branchHit) int {
		return cmp.Or(cmp.Compare(len(a.num), len(b.num)), strings.Compare(a.num, b.num))
	})
	return hits, full
}

func entryHit(state string, e os.DirEntry, f *found, branch string) (branchHit, bool) {
	if !e.IsDir() || !core.ValidPrNumber(e.Name()) {
		return branchHit{}, false
	}
	return bundleHit(state+"/"+e.Name(), e.Name(), f, branch)
}

func bundleHit(dir, num string, f *found, branch string) (branchHit, bool) {
	b := readcommon.OpenBundle(dir)
	if cmp.Or(b.StrField("headRefName"), b.StrField("head_ref")) != branch {
		return branchHit{}, false
	}
	if proj := readcommon.BundleProject(dir); proj != "" && !strings.EqualFold(proj, f.repo) {
		return branchHit{}, false
	}
	if host := readcommon.BundleHost(dir); host != "" && f.host != "" && host != f.host {
		return branchHit{}, false
	}
	label := num
	if state := b.State(); state != "" {
		label += " (" + state + ")"
	}
	return branchHit{num: num, label: label}, true
}

func originRepo(ctx context.Context, d Deps, q *Request, out *Resolved) (f *found, ok bool) {
	raw, ok := git(ctx, d, "config", "--get", "remote.origin.url")
	if !ok || raw == "" {
		return nil, false
	}
	provider, repo, rerr := core.RemoteTarget(raw, q.Env)
	if rerr != nil {
		out.Refusal = core.TargetUnresolved(
			"%s; or pass the target: verdict %s %s", q.remedyMessage(rerr.Message), q.Verb, q.remedyArgs("<owner/repo>"))
		return nil, false
	}
	return &found{repo: repo, provider: provider, host: core.RemoteHost(raw)}, true
}

func currentBranch(ctx context.Context, d Deps) (name string, ok bool) {
	return git(ctx, d, "branch", "--show-current")
}

func git(ctx context.Context, d Deps, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	res, err := d.Commander.Run(ctx, &core.Command{Argv: gitcmd.Argv("", args...), Env: gitcmd.Env(nil), OutputCap: gitCap})
	if err != nil || res.ExitCode != 0 || res.StdoutTruncated || ctx.Err() != nil {
		return "", false
	}
	return strings.TrimSpace(res.Stdout), true
}
