// Package fetchcore is the fetch/fetch-local domain service: the remote
// bundle build across every provider plus the local worktree builder,
// behind (ctx, Req) → (Resp, error) with the exec seam. The CLI adapter
// parses, calls, renders, and maps exits; nothing here touches argv,
// stdio, or exit codes.
package fetchcore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/retry"
)

// CodeFetchFailed is the typed refusal for every fetch-internal failure
// that carries no narrower code. The adapter maps unknown errors to it as
// well.
const CodeFetchFailed = "fetch-failed"

const msgReadFailed = "could not read %s: %v"

const codeCanceled = "canceled"

const msgCanceledFetch = "canceled before fetch completed"

// Commander is the exec seam every fetch spawn goes through: gh, glab,
// git, curl, and the az/cafe probes. The production implementation is
// [exec.Runner] (separate stdout/stderr capture, missing binaries
// read [core.MissingToolError]); tests inject a scripted commander and
// assert the exact argv. No service body spawns directly.
type Commander interface {
	Run(ctx context.Context, cmd *core.Command) (core.Result, error)
	LookPath(tool string) error
}

// Run executes `fetch <owner/repo> <pr>`: the remote bundle build across
// every provider, sharing the budget/cap/chunk/prompt planes. It never
// writes stdout/stderr or exits; human lines stream to the request's Human
// writer, warnings accumulate for the envelope and stream through the
// runtime progress observer, and the envelope inputs come back in the
// response for the adapter to render.
func Run(ctx context.Context, req *Request) (*Response, error) {
	st := newState(req)
	if err := ctx.Err(); err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch})
	}
	s, ref := st.session()
	if ref != nil {
		return nil, ref
	}
	return st.dispatch(ctx, s, req)
}

func (st *state) dispatch(ctx context.Context, s *session, req *Request) (*Response, error) {
	provider, source, ref := core.ResolveProvider(ctx, s.commander, req.RepoRootPath(), req.Flags.Provider, s.env)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	req.Flags.Provider = provider
	s.providerSource = source
	f, ref := st.provider(&req.Flags)
	if ref != nil {
		return nil, ref
	}
	ctx2 := &fetchRunCtx{
		runner: s, env: s.env, repo: req.Repo, pr: req.Pr, root: req.RootPath(),
		ignore: req.Flags.Ignore, noDefaultExcludes: req.Flags.NoDefaultExcludes,
		preview: req.Flags.Preview,
	}
	ctx2.open = func() *core.RefusalError { return ctx2.openRound(ctx) }
	defer ctx2.cleanScratch()
	defer ctx2.abandonRound()
	resp, err := st.build(ctx, ctx2, s, req, f)
	if err != nil {
		return nil, st.discardRefused(ctx2, err)
	}
	return resp, nil
}

func (st *state) build(ctx context.Context, ctx2 *fetchRunCtx, s *session, req *Request, f *Flags) (*Response, error) {
	files, err := collectContextInputs(f.Context, f.Spec)
	if err != nil {
		return nil, st.fail(ctx, err, s)
	}
	files, err = appendExplicitIssues(ctx, ctx2, f, files)
	if err != nil {
		return nil, st.fail(ctx, err, s)
	}
	ctx2.contextFiles, ctx2.contextLoaded = files, true
	if err := prepareExtensions(ctx, ctx2, &extensionRequest{
		names: f.Evidence, settingsPath: req.SettingsPath, root: req.RepoRootPath(), runner: req.ExtensionRunner,
		environ: req.ExtensionEnviron,
	}); err != nil {
		return nil, st.fail(ctx, err, s)
	}
	budget, _, err := fetchPrepare(ctx2, req, f)
	if err != nil {
		return nil, st.fail(ctx, err, s)
	}
	data, next, err := st.backend(ctx, ctx2, req, f, budget)
	if err != nil {
		return nil, st.fail(ctx, err, s)
	}
	if ctx2.previewData != nil {
		return st.previewed(ctx, ctx2, s, &req.ReadRequest)
	}
	return st.response(ctx2, req, data, next)
}

func (st *state) previewed(
	ctx context.Context, ctx2 *fetchRunCtx, s *session, req *core.ReadRequest,
) (*Response, error) {
	if err := previewEstimate(ctx2); err != nil {
		return nil, st.fail(ctx, err, s)
	}
	return previewResponse(ctx2, st.warnings, req.Repo, req.Pr, req.TimeUTC()), nil
}

func appendExplicitIssues(ctx context.Context, ctx2 *fetchRunCtx, f *Flags, files []contextFile) ([]contextFile, error) {
	issueFiles, err := collectExplicitIssues(ctx, ctx2, f)
	if err != nil {
		return nil, err
	}
	if len(issueFiles) == 0 {
		return files, nil
	}
	files = dedupeContextFiles(append(files, issueFiles...))
	if err := checkIssueCaps(files); err != nil {
		return nil, err
	}
	if err := checkSpecItemCap(files); err != nil {
		return nil, err
	}
	return files, nil
}

func (st *state) provider(f *Flags) (*Flags, *core.RefusalError) {
	if f.Provider == "" {
		f.Provider = providerGitHub
	}
	switch f.Provider {
	case providerGitHub, providerGitLab, providerGitCafe, providerForgejo, providerBitbucket, providerAzure:
		return f, nil
	default:
		return f, st.withWarnings(&core.RefusalError{Code: codeBadProvider, Message: core.Msgf(
			"unknown --provider '%s' (want github|gitlab|gitcafe|forgejo|bitbucket|azure)", f.Provider)})
	}
}

func (st *state) backend(
	ctx context.Context, ctx2 *fetchRunCtx, req *Request, f *Flags, budget *budgetState,
) (*core.FetchData, string, error) {
	if f.Provider != providerGitHub {
		return runProvider(ctx, ctx2, req, f, budget)
	}
	if f.PublicRead {
		return runProvider(ctx, ctx2, req, f, budget)
	}
	return runGitHub(ctx, ctx2, req, f, budget)
}

// RunLocal executes `fetch-local <owner/repo> <name>`: the local worktree
// bundle build. Same transport contract as Run.
func RunLocal(ctx context.Context, req *LocalRequest) (*Response, error) {
	st := newLocalState(req)
	if err := ctx.Err(); err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch})
	}
	s, ref := st.session()
	if ref != nil {
		return nil, ref
	}
	ctx2 := &fetchRunCtx{
		runner: s, env: s.env, repo: req.Repo, pr: req.Pr, root: req.RootPath(),
		ignore: req.Flags.Ignore, noDefaultExcludes: req.Flags.NoDefaultExcludes,
		preview: req.Flags.Preview,
	}
	ctx2.open = func() *core.RefusalError { return ctx2.openRound(ctx) }
	defer ctx2.cleanScratch()
	defer ctx2.abandonRound()
	resp, err := st.buildLocal(ctx, ctx2, s, req)
	if err != nil {
		return nil, st.discardRefused(ctx2, err)
	}
	return resp, nil
}

func (st *state) buildLocal(ctx context.Context, ctx2 *fetchRunCtx, s *session, req *LocalRequest) (*Response, error) {
	files, err := collectContextInputs(req.Flags.Context, req.Flags.Spec)
	if err != nil {
		return nil, st.fail(ctx, err, s)
	}
	ctx2.contextFiles, ctx2.contextLoaded = files, true
	if err := prepareLocalExtensions(ctx, ctx2, req); err != nil {
		return nil, st.fail(ctx, err, s)
	}
	data, next, err := runLocalTail(ctx, ctx2, req)
	if err != nil {
		return nil, st.fail(ctx, err, s)
	}
	if ctx2.previewData != nil {
		return st.previewed(ctx, ctx2, s, &req.ReadRequest)
	}
	if err := finishTruncation(data); err != nil {
		return nil, err
	}
	writeProvenanceReceipt(ctx2, data)
	ctx2.closeRound()
	resp := &Response{
		Repo:     req.Repo,
		Pr:       req.Pr,
		At:       req.TimeUTC(),
		Data:     data,
		Warnings: st.warnings,
		Next:     next,
	}
	return resp, nil
}

type state struct {
	req      *Request
	warnings []string
}

func newState(req *Request) *state {
	return &state{req: req, warnings: append([]string{}, req.Warnings...)}
}

func newLocalState(req *LocalRequest) *state {
	return &state{req: &Request{
		ReadRequest: req.ReadRequest,
		Effective:   req.Effective,
		JSONMode:    req.JSONMode,
		Warnings:    req.Warnings,
		Human:       req.Human,
		Diag:        req.Diag,
	}, warnings: append([]string{}, req.Warnings...)}
}

func (st *state) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

func (st *state) fail(ctx context.Context, err error, s *session) error {
	if mt, ok := errors.AsType[*core.MissingToolError](err); ok {
		return mt
	}
	if ctx.Err() != nil {
		return st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: msgCanceledFetch})
	}
	return st.finalizeErr(err, s)
}

func (st *state) finalizeErr(err error, s *session) error {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		attachRetryAt(ref, s)
		return st.withWarnings(ref)
	}
	if mt, ok := errors.AsType[*core.MissingToolError](err); ok {
		return mt
	}
	ref := &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("fetch failed: %v", err)}
	attachRetryAt(ref, s)
	return st.withWarnings(ref)
}

func attachRetryAt(ref *core.RefusalError, s *session) {
	if s != nil && ref.RetryAt == "" {
		ref.RetryAt = s.retryAt
	}
}

func (st *state) response(ctx2 *fetchRunCtx, req *Request, data *core.FetchData, next string) (*Response, error) {
	if err := finishTruncation(data); err != nil {
		return nil, err
	}
	writeProvenanceReceipt(ctx2, data)
	ctx2.closeRound()
	return &Response{
		Repo:     req.Repo,
		Pr:       req.Pr,
		At:       req.TimeUTC(),
		Data:     data,
		Warnings: st.warnings,
		Next:     next,
	}, nil
}

func (st *state) session() (*session, *core.RefusalError) {
	cmdr, ref := st.commander()
	if ref != nil {
		return nil, ref
	}
	return &session{
		Human:     discardNil(st.req.Human),
		Diag:      discardNil(st.req.Diag),
		JSONMode:  st.req.JSONMode,
		Effective: st.req.Effective,
		Now:       st.clock(),
		env:       st.environ(),
		progress:  st.progress(),
		warnings:  &st.warnings,
		commander: cmdr,
		repoRoot:  st.req.RepoRootPath(),
		packFS:    st.runtimePackFS(),
	}, nil
}

func (st *state) runtimePackFS() fs.FS {
	if st.req.Runtime == nil {
		return nil
	}
	return st.req.PackFS
}

func (st *state) commander() (Commander, *core.RefusalError) {
	raw := st.runtimeCommander()
	cmdr, ok := raw.(Commander)
	if !ok || cmdr == nil {
		return nil, st.withWarnings(&core.RefusalError{
			Code: CodeFetchFailed, Message: "fetch failed: no commander in runtime",
		})
	}
	return cmdr, nil
}

func (st *state) runtimeCommander() core.Commander {
	rt := st.req.Runtime
	if rt == nil {
		return nil
	}
	return rt.Commander
}

func (st *state) clock() func() time.Time {
	if rt := st.req.Runtime; rt != nil && rt.Now != nil {
		return rt.Now
	}
	return time.Now
}

func (st *state) environ() map[string]string {
	if rt := st.req.Runtime; rt != nil && rt.Env != nil {
		return rt.Env
	}
	return map[string]string{}
}

func (st *state) progress() core.Progress {
	if rt := st.req.Runtime; rt != nil {
		return rt.Progress
	}
	return nil
}

func discardNil(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

type session struct {
	receipt        *core.Truncation
	providerSource string
	Human          io.Writer
	Diag           io.Writer
	progress       core.Progress
	commander      Commander
	warnings       *[]string
	env            map[string]string
	Now            func() time.Time
	iso            *isolation
	controls       *controls.Snapshot
	Effective      core.Effective
	repoRoot       string
	packFS         fs.FS
	retryAt        string
	privacy        config.PrivacyView
	untracked      []string // the files the bundle leaves out
	JSONMode       bool
	// throwaway marks a bundle outside the checkout it reviews, as demo makes
	// one. No VERIFIED claim ever lands there, so its content needs no name.
	throwaway bool
}

func (s *session) display(dir string) string {
	return readcommon.DisplayPath(s.repoRoot, dir)
}

func (s *session) nowUTC() string {
	if s.Now == nil {
		return core.NowUTC(time.Now())
	}
	return core.NowUTC(s.Now())
}

func (s *session) retryTime(wait time.Duration) string {
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	return retry.At(now, wait)
}

func (s *session) Warn(msg string) {
	*s.warnings = append(*s.warnings, msg)
	if s.progress != nil {
		s.progress.Warn(msg)
	}
}

func (s *session) needTool(tool string) error {
	//nolint:wrapcheck // the seam error passes through by design; the adapter maps its kinds
	return s.commander.LookPath(tool)
}

func (s *session) run(ctx context.Context, args ...string) (core.Result, error) {
	return s.runIn(ctx, "", args...)
}

func (s *session) runIn(ctx context.Context, root string, args ...string) (core.Result, error) {
	return s.spawn(ctx, &core.Command{Argv: gitcmd.Argv(root, args...), Env: gitcmd.ReviewEnv()})
}

func (s *session) runWith(ctx context.Context, env []string, args ...string) (core.Result, error) {
	return s.spawn(ctx, &core.Command{Argv: gitcmd.Argv("", args...), Env: slices.Concat(gitcmd.ReviewEnv(), env)})
}

func (s *session) runStdin(ctx context.Context, bin, stdin string, args ...string) (core.Result, error) {
	cmd := &core.Command{Argv: append([]string{bin}, args...)}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	return s.spawn(ctx, cmd)
}

func (s *session) spawn(ctx context.Context, cmd *core.Command) (core.Result, error) {
	bin := cmd.Argv[0]
	res, err := s.commander.Run(ctx, cmd)
	if err != nil {
		return res, err //nolint:wrapcheck // the seam error passes through by design; callers map it per site
	}
	if res.ExitCode != 0 {
		return res, res.ExitFailure(bin) //nolint:wrapcheck // locally constructed exit-status error, not an external error
	}
	return res, nil
}

func (s *session) ghFetch(ctx context.Context, args ...string) (core.Result, error) {
	return s.fetchWithRetry(ctx, "gh", args, "")
}

func (s *session) curlFetch(ctx context.Context, auth curlauth.Credential, flags ...string) (core.Result, error) {
	argv, stdin := auth.StdinArgv(flags...)
	return s.fetchWithRetry(ctx, binCurl, argv, stdin)
}

func (s *session) curlPublic(ctx context.Context, flags ...string) (core.Result, error) {
	argv := append([]string{flagCurlDisable}, flags...)
	return s.fetchWithRetry(ctx, binCurl, argv, "")
}

//nolint:revive // the bounded retry loop branches are the retry contract
func (s *session) fetchWithRetry(ctx context.Context, bin string, args []string, stdin string) (core.Result, error) {
	var res core.Result
	var err error
	s.retryAt = ""
	for attempt := range retry.MaxAttempts {
		res, err = s.runStdin(ctx, bin, stdin, args...)
		if err == nil || s.missing(err) {
			return res, err
		}
		wait, ok := retry.Delay(res.Stderr, attempt)
		if !ok {
			return res, err
		}
		exhausted, waitErr := s.awaitRetry(ctx, wait, attempt)
		if waitErr != nil {
			return res, waitErr
		}
		if exhausted {
			return res, err
		}
	}
	return res, err
}

func (s *session) awaitRetry(ctx context.Context, wait time.Duration, attempt int) (bool, error) {
	if attempt >= retry.MaxAttempts-1 {
		s.retryAt = s.retryTime(wait)
		return true, nil
	}
	s.Warn(fmt.Sprintf("transient GitHub error — retry %d/2, bundle untouched", attempt+1))
	if !retry.Sleep(ctx, wait) {
		return false, ctx.Err()
	}
	return false, nil
}

func (s *session) missing(err error) bool {
	_, ok := errors.AsType[*core.MissingToolError](err)
	return ok
}
