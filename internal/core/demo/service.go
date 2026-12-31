// Package democore is the demo domain service: one zero-config review of a
// public GitHub pull request or of the caller's own working tree, composed from
// the shipped fetch → run → record services and confined to a disposable temp
// directory. It never writes in the caller's tree and never publishes.
package democore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/core/reviewflow"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	codeAgentMissing         = "agent-missing"
	codeNotARepo             = "not-a-repo"
	codeBadRange             = "bad-range"
	codeFetchFailed          = "fetch-failed"
	codeUpstreamDiffTooLarge = "upstream-diff-too-large"
	msgUpstreamDiffTooLarge  = "upstream refused the diff (host will not render it)"
	codeMissingTool          = "missing-tool"

	verbName             = "demo"
	providerGitHub       = "github"
	localName            = "demo"
	findersOne           = "1"
	ghHostname           = "github.com"
	ghAuthStatus         = "auth"
	ghStatusVerb         = "status"
	ghHostFlag           = "--hostname"
	ghNoRefresh          = "--no-refresh"
	ghActive             = "--active"
	ghUnknownFlag        = "unknown flag"
	binGh                = "gh"
	binCurl              = "curl"
	originRemote         = "origin"
	fetchedViaGit        = "git"
	parentsRange         = "HEAD~1..HEAD"
	msgNothingToReview   = "nothing to review: clean tree and a root commit — make a change, then re-run `verdict demo`"
	msgUntrackedExcluded = "untracked files are not part of this review — stage them to include them, then re-run `verdict demo`"
	msgNoCheckout        = "demo needs a public pull request URL or a git repository: " +
		"pass https://github.com/<owner>/<repo>/pull/<n>, or run inside a git repository"
	msgGhAnon   = "gh is not signed in for github.com — reading the public API anonymously"
	tempPattern = "verdict-demo-*"
	slugSep     = "/"
)

var ghAuthLadder = [][]string{
	{ghAuthStatus, ghStatusVerb, ghHostFlag, ghHostname, ghActive, ghNoRefresh},
	{ghAuthStatus, ghStatusVerb, ghHostFlag, ghHostname, ghActive},
	{ghAuthStatus, ghStatusVerb, ghHostFlag, ghHostname, ghNoRefresh},
	{ghAuthStatus, ghStatusVerb, ghHostFlag, ghHostname},
}

// Request is the demo service invocation.
type Request struct { //nolint:govet // field grouping documents the request surface
	core.ReadRequest
	SettingsPath string `json:"-"`
	Effective    core.Effective
	// Target is the optional `<public-github-pr-url>` positional; empty asks
	// for the local mode.
	Target string
	// Agent is the operator's --agent override; empty auto-detects.
	Agent string
	// TimeoutRaw is --timeout: the launcher's watchdog budget in seconds.
	TimeoutRaw string
	// Checkout is the reviewed checkout; "" for a URL review.
	Checkout string `json:"-"`
	// CallerRoot is the caller's git top level, or "" outside a repository.
	CallerRoot string `json:"-"`
	// TmpRoot is the parent of the disposable directory.
	TmpRoot string `json:"-"`
	// LookPath is the injected PATH probe the agent detection uses.
	LookPath func(string) (string, error) `json:"-"`
	// Commander runs the host and git reads; AgentCommander runs the
	// launcher's watchdog spawn.
	Commander      fetchcore.Commander `json:"-"`
	AgentCommander core.Commander      `json:"-"`
	Environ        []string            `json:"-"`
	Human          io.Writer           `json:"-"`
	Diag           io.Writer           `json:"-"`
	Warnings       []string
	// SpendPolicy is the operator's personal spend policy, as `run` reads it.
	SpendPolicy *spend.Policy `json:"-"`
	JSONMode    bool
	Keep        bool
	// AllowAgentTooling and AllowAgentShell are run's --allow-agent-tooling
	// and --allow-agent-shell flags.
	AllowAgentTooling bool
	AllowAgentShell   bool
	// RemoveAll deletes the disposable directory; nil reads
	// [storepath.RemoveAll].
	RemoveAll func(string) error `json:"-"`
}

// Response carries the demo outcome.
type Response struct { //nolint:govet // field grouping documents the response surface
	Repo     string
	Pr       string
	At       string
	Data     *Data
	Body     string `json:"-"`
	Header   string `json:"-"`
	Facts    string `json:"-"`
	Topology string `json:"-"`
	// TopologyAppended reports that the human render must add the topology
	// block.
	TopologyAppended bool `json:"-"`
	// Steps is the human "next" block: what to run after the demo.
	Steps    []string `json:"-"`
	Next     string   `json:"-"`
	Warnings []string
}

// Run executes `demo [<public-github-pr-url>] [--agent <name>] [--keep]
// [--json]`.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return nil, canceled()
	}
	target, agent, ref := prepare(req)
	if ref != nil {
		return nil, ref
	}
	if target != nil {
		ctx = core.WithHost(ctx, ghHostname)
	}
	dir, ref := tempRoot(req)
	if ref != nil {
		return nil, ref
	}
	resp := &Response{At: req.TimeUTC()}
	defer removeTemp(req, dir, resp)
	started := nowOf(req)

	b, fetched, ref := fetchBundle(ctx, req, target, dir)
	if ref != nil {
		return nil, ref
	}
	resp.Warnings = stageWarnings(resp.Warnings, fetched.Warnings)
	b.optIns = optIns(req)
	ran, ref := launch(ctx, req, &b, agent, resp.Warnings)
	if ref != nil {
		return nil, ref
	}
	resp.Warnings = stageWarnings(resp.Warnings, ran.Warnings)
	recorded, ref := recordBundle(ctx, req, &b, resp.Warnings)
	if ref != nil {
		return nil, ref
	}
	resp.Warnings = stageWarnings(resp.Warnings, recorded.Warnings)
	resp.Repo, resp.Pr = b.repo, b.pr
	fillResponse(resp, req, &b, outcome{fetched: fetched, ran: ran, record: recorded}, started)
	return resp, nil
}

func prepare(req *Request) (*Target, string, *core.RefusalError) {
	var target *Target
	if strings.TrimSpace(req.Target) != "" {
		parsed, ref := ParseTarget(req.Target)
		if ref != nil {
			return nil, "", ref
		}
		target = &parsed
	}
	agent := req.Agent
	if agent == "" {
		row, ok := detectAgent(req.LookPath)
		if !ok {
			return nil, "", noAgentRefusal()
		}
		agent = row.Name
	}
	return target, agent, nil
}

// The path is resolved through symlinks before anything is written: a macOS
// TMPDIR reaches the volume through /var, and the store's no-follow writes
// refuse a path whose parent is a link.
func tempRoot(req *Request) (string, *core.RefusalError) {
	checkout, ref := protectedCheckout(req)
	if ref != nil {
		return "", ref
	}
	if ref := tempParentRefusal(req, checkout); ref != nil {
		return "", ref
	}
	created, err := storepath.MkdirTemp(req.TmpRoot, tempPattern)
	if err != nil {
		return "", &core.RefusalError{
			Code:    codeFetchFailed,
			Message: core.Msgf("could not create the demo's temp directory: %v", err),
		}
	}
	dir, ref := resolveTempDir(created)
	if ref != nil {
		return "", ref
	}
	if ref := tempDirRefusal(req, dir, checkout); ref != nil {
		return "", ref
	}
	return dir, nil
}

func tempDirRefusal(req *Request, dir, checkout string) *core.RefusalError {
	if checkout == "" || !inside(dir, checkout) {
		return nil
	}
	if err := removeAllOf(req)(dir); err != nil {
		_ = err
	}
	return &core.RefusalError{
		Code: codeFetchFailed,
		Message: core.Msgf("the demo's temp directory %s resolved inside the checkout %s"+
			" — point TMPDIR outside the checkout", dir, checkout),
	}
}

func protectedCheckout(req *Request) (string, *core.RefusalError) {
	root := req.Checkout
	if root == "" {
		root = req.CallerRoot
	}
	if root == "" {
		return "", nil
	}
	return resolvedDir(root)
}

func tempParentRefusal(req *Request, checkout string) *core.RefusalError {
	if checkout == "" {
		return nil
	}
	parent := req.TmpRoot
	if parent == "" {
		parent = os.TempDir()
	}
	resolved, ref := resolvedDir(parent)
	if ref != nil {
		return ref
	}
	if inside(resolved, checkout) {
		return &core.RefusalError{
			Code: codeFetchFailed,
			Message: core.Msgf("the demo's temp parent %s is inside the checkout %s"+
				" — point TMPDIR outside the checkout", resolved, checkout),
		}
	}
	return nil
}

func resolvedDir(path string) (string, *core.RefusalError) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", &core.RefusalError{
			Code:    codeFetchFailed,
			Message: core.Msgf("could not resolve %s: %v", path, err),
		}
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", &core.RefusalError{
			Code:    codeFetchFailed,
			Message: core.Msgf("could not resolve %s: %v", abs, err),
		}
	}
	return resolved, nil
}

func inside(dir, path string) bool {
	if dir == path {
		return true
	}
	return strings.HasPrefix(dir, strings.TrimSuffix(path, string(filepath.Separator))+string(filepath.Separator))
}

func resolveTempDir(created string) (string, *core.RefusalError) {
	dir, err := filepath.EvalSymlinks(created)
	if err != nil {
		_ = storepath.RemoveAll(created)
		return "", &core.RefusalError{
			Code:    codeFetchFailed,
			Message: core.Msgf("could not resolve the demo's temp directory: %v", err),
		}
	}
	return dir, nil
}

func removeTemp(req *Request, dir string, resp *Response) {
	if req.Keep {
		req.Warn(keptMessage + dir)
		resp.Warnings = append(resp.Warnings, keptMessage+dir)
		return
	}
	if err := removeAllOf(req)(dir); err != nil {
		msg := fmt.Sprintf("could not remove %s: %v", dir, err)
		req.Warn(msg)
		resp.Warnings = append(resp.Warnings, msg)
	}
}

func removeAllOf(req *Request) func(string) error {
	if req.RemoveAll != nil {
		return req.RemoveAll
	}
	return storepath.RemoveAll
}

type bundle struct {
	dir        string
	repo       string
	pr         string
	fetchedVia string
	checkout   string
	rangeSpec  string
	optIns     string
}

func (b *bundle) dryRun() bool { return b.checkout == "" }

func fetchBundle(
	ctx context.Context, req *Request, target *Target, dir string,
) (bundle, *fetchcore.Response, *core.RefusalError) {
	if target != nil {
		return fetchRemote(ctx, req, *target, dir)
	}
	return fetchLocal(ctx, req, dir)
}

func fetchRemote(
	ctx context.Context, req *Request, target Target, dir string,
) (bundle, *fetchcore.Response, *core.RefusalError) {
	signedIn := ghSignedIn(ctx, req)
	if !signedIn && present(req.LookPath, binGh) {
		req.Warn(msgGhAnon)
	}
	resp, ref := flowOf(req).FetchPR(ctx, &reviewflow.Bundle{Dir: dir, Repo: target.Slug(), Pr: target.Pr},
		&fetchcore.Flags{Provider: providerGitHub, PublicRead: !signedIn, NoRepoLayer: true}, req.Warnings)
	if ref != nil {
		return bundle{}, nil, remoteRefusal(ref)
	}
	via := binGh
	if !signedIn {
		via = fetchedViaPublicAPI
	}
	return bundle{dir: dir, repo: target.Slug(), pr: target.Pr, fetchedVia: via}, resp, nil
}

func remoteRefusal(ref *core.RefusalError) *core.RefusalError {
	if ref.Code == codeUpstreamDiffTooLarge {
		ref.Message = msgUpstreamDiffTooLarge
	}
	return ref
}

func fetchLocal(ctx context.Context, req *Request, dir string) (bundle, *fetchcore.Response, *core.RefusalError) {
	if req.Checkout == "" {
		return bundle{}, nil, &core.RefusalError{Code: codeNotARepo, Message: msgNoCheckout}
	}
	flags, ref := localMode(ctx, req)
	if ref != nil {
		return bundle{}, nil, ref
	}
	flags.RepoLayerRoot = req.Checkout
	slug := originSlug(ctx, req)
	resp, ref := flowOf(req).FetchLocal(ctx, &reviewflow.Bundle{Dir: dir, Repo: slug, Pr: localName}, &flags, req.Warnings)
	if ref != nil {
		return bundle{}, nil, ref
	}
	return bundle{
		dir: dir, repo: slug, pr: localName, fetchedVia: fetchedViaGit,
		checkout: req.Checkout, rangeSpec: flags.RangeSpec,
	}, resp, nil
}

func localMode(ctx context.Context, req *Request) (fetchcore.LocalFlags, *core.RefusalError) {
	dirty, ref := gitDirty(ctx, req)
	if ref != nil {
		return fetchcore.LocalFlags{}, ref
	}
	if dirty {
		return fetchcore.LocalFlags{}, nil
	}
	parent, ref := hasParentCommit(ctx, req)
	if ref != nil {
		return fetchcore.LocalFlags{}, ref
	}
	if !parent {
		return fetchcore.LocalFlags{}, &core.RefusalError{Code: codeBadRange, Message: msgNothingToReview}
	}
	if hasUntracked(ctx, req) {
		req.Warn(msgUntrackedExcluded)
	}
	return fetchcore.LocalFlags{RangeSpec: parentsRange}, nil
}

func hasUntracked(ctx context.Context, req *Request) bool {
	res, err := runGit(ctx, req, readcommon.UntrackedArgs...)
	return err == nil && res.ExitCode == 0 && len(readcommon.UntrackedPaths(res.Stdout)) > 0
}

func gitDirty(ctx context.Context, req *Request) (bool, *core.RefusalError) {
	res, err := runGit(ctx, req, "-c", "diff.autoRefreshIndex=false", "diff", "--quiet", "HEAD")
	if ctx.Err() != nil {
		return false, canceled()
	}
	if err != nil {
		return false, gitRefusal(err)
	}
	switch res.ExitCode {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		if unborn(ctx, req) {
			return false, core.NoCommitRefusal(codeFetchFailed)
		}
		return false, &core.RefusalError{
			Code:    codeFetchFailed,
			Message: core.Msgf("could not read the working tree: %s", headText(res.Stderr)),
		}
	}
}

// unborn reports a repository whose branch holds no commit yet.
func unborn(ctx context.Context, req *Request) bool {
	res, err := runGit(ctx, req, "rev-parse", "--verify", "-q", "HEAD")
	return err == nil && res.ExitCode == 1 && strings.TrimSpace(res.Stdout) == ""
}

func hasParentCommit(ctx context.Context, req *Request) (bool, *core.RefusalError) {
	res, err := runGit(ctx, req, "rev-parse", "--verify", "HEAD~1^{commit}")
	if ctx.Err() != nil {
		return false, canceled()
	}
	if err != nil {
		return false, gitRefusal(err)
	}
	return res.ExitCode == 0, nil
}

func originSlug(ctx context.Context, req *Request) string {
	res, err := runGit(ctx, req, "remote", "get-url", originRemote)
	if err == nil && res.ExitCode == 0 {
		if slug, ok := parseSlug(strings.TrimSpace(res.Stdout)); ok {
			return slug
		}
	}
	return "local" + slugSep + checkoutName(req.Checkout)
}

func parseSlug(raw string) (string, bool) {
	trimmed := strings.TrimSuffix(strings.TrimSuffix(raw, "/"), ".git")
	switch {
	case strings.Contains(trimmed, "://"):
		_, after, _ := strings.Cut(trimmed, "://")
		_, path, ok := strings.Cut(after, "/")
		return twoSegments(path, ok)
	case strings.Contains(trimmed, "@"):
		_, path, ok := strings.Cut(trimmed, ":")
		return twoSegments(path, ok)
	default:
		return twoSegments(trimmed, true)
	}
}

func checkoutName(checkout string) string {
	if abs, err := filepath.Abs(checkout); err == nil {
		return filepath.Base(abs)
	}
	return filepath.Base(checkout)
}

func twoSegments(path string, ok bool) (string, bool) {
	if !ok {
		return "", false
	}
	parts := strings.Split(strings.Trim(path, slugSep), slugSep)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	return parts[0] + slugSep + parts[1], true
}

func runGit(ctx context.Context, req *Request, args ...string) (core.Result, error) {
	res, err := req.Commander.Run(ctx, &core.Command{Argv: gitcmd.Argv("", args...), Env: gitcmd.Env(nil)})
	if err != nil {
		return res, err //nolint:wrapcheck // the seam error is mapped at the caller
	}
	return res, nil
}

func gitRefusal(err error) *core.RefusalError {
	if _, ok := errors.AsType[*core.MissingToolError](err); ok {
		return &core.RefusalError{Code: codeMissingTool, Message: "git is not on PATH"}
	}
	return &core.RefusalError{Code: codeFetchFailed, Message: core.Msgf("could not read the working tree: %s", err.Error())}
}

func ghSignedIn(ctx context.Context, req *Request) bool {
	if err := req.Commander.LookPath(binGh); err != nil {
		return false
	}
	return ghLadderSignedIn(ctx, req)
}

func ghLadderSignedIn(ctx context.Context, req *Request) bool {
	for _, args := range ghAuthLadder {
		res, err := req.Commander.Run(ctx, &core.Command{Argv: append([]string{binGh}, args...)})
		if err == nil && res.ExitCode == 0 {
			return true
		}
		if err != nil || !strings.Contains(res.Stderr, ghUnknownFlag) {
			return false
		}
	}
	return false
}

func present(look func(string) (string, error), tool string) bool {
	if look == nil {
		return false
	}
	_, err := look(tool)
	return err == nil
}

func watchdogBudget(raw string) string {
	if raw == "" {
		return runcore.DefaultTimeoutS
	}
	return raw
}

func launch(
	ctx context.Context, req *Request, b *bundle, agent string, warnings []string,
) (*core.RunResponse, *core.RefusalError) {
	flow := flowOf(req)
	flow.SpendReceipt, flow.SpendRepository = true, reviewedRepository(ctx, req, b)
	return flow.Run(ctx, b.flow(), reviewflow.Launch{
		Agent: agent, FindersRaw: findersOne, TimeoutRaw: watchdogBudget(req.TimeoutRaw),
		AllowAgentTooling: req.AllowAgentTooling,
		AllowAgentShell:   req.AllowAgentShell,
	}, warnings)
}

// reviewedRepository is where the cost of the demo counts: its own folder is no
// repository, and gone afterwards.
func reviewedRepository(ctx context.Context, req *Request, b *bundle) string {
	if b.checkout == "" {
		return strings.ToLower(ghHostname + "/" + b.repo)
	}
	return core.RepositoryName(ctx, req.Commander, b.checkout)
}

func recordBundle(
	ctx context.Context, req *Request, b *bundle, warnings []string,
) (*recordcore.Response, *core.RefusalError) {
	return flowOf(req).Record(ctx, b.flow(), reviewflow.RecordOptions{DryRun: b.dryRun()}, warnings)
}

func stageWarnings(acc, echoed []string) []string {
	return dedupe(union(acc, echoed))
}

func union(acc, next []string) []string {
	return append(append([]string{}, acc...), next...)
}

func flowOf(req *Request) *reviewflow.Flow {
	return &reviewflow.Flow{
		ReadRequest:    req.ReadRequest,
		SettingsPath:   req.SettingsPath,
		Effective:      req.Effective,
		Commander:      req.Commander,
		AgentCommander: req.AgentCommander,
		LookPath:       req.LookPath,
		Environ:        req.Environ,
		Human:          req.Human,
		Diag:           req.Diag,
		JSONMode:       req.JSONMode,
		SpendPolicy:    req.SpendPolicy,
	}
}

func (b *bundle) flow() *reviewflow.Bundle {
	return &reviewflow.Bundle{Dir: b.dir, Repo: b.repo, Pr: b.pr, Checkout: b.checkout}
}

func canceled() *core.RefusalError {
	return &core.RefusalError{Code: "canceled", Message: "canceled before demo completed"}
}

func nowOf(req *Request) time.Time {
	if req.Runtime != nil && req.Now != nil {
		return req.Now()
	}
	return time.Now()
}

func headText(stderr string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	return line
}
