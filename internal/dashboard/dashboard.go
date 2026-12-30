// Package dashboard is the `dashboard` verb: a zero-dependency terminal view
// over the same query layer `serve` renders as HTTP. It reads review stores
// and draws them; it never writes a store, posts, or runs anything a bundle
// names. The live view needs a terminal on both stdin and stdout; --once
// draws one plain-text frame to stdout for everyone else.
package dashboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	verb = "dashboard"

	codeNoTTY   = "dashboard-no-tty"
	codeNoVT    = "dashboard-no-vt"
	codeBadRoot = "bad-root"
	msgErrText  = "%v"

	keyEsc = 0x1b
	keyBuf = 64
)

// Request carries what the CLI front door resolved for the verb.
type Request struct {
	In      *os.File
	Term    string
	Version string
}

// Run executes `dashboard [flags]`: 0 after q or a --once frame, 1 for a
// refusal, 2 for argv shape, and 3 when Ctrl-C or SIGTERM cancels it.
func Run(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	opts, code, done := parseFlags(r, args)
	if done {
		return code
	}
	out := stdoutFile(r)
	if code, refused := preflight(r, &opts, isTerminal(req.In), isTerminal(out)); refused {
		return code
	}
	src, ref := openLayer(ctx, r, &opts, req)
	if ref != nil {
		return r.Refuse(ref)
	}
	if opts.once {
		return runOnce(ctx, r, src, &opts, req.Term, out)
	}
	return runLive(ctx, r, src, &opts, req, out)
}

func preflight(r *cli.Runner, opts *options, inTTY, outTTY bool) (int, bool) {
	if !opts.once && (!inTTY || !outTTY) {
		return r.Refuse(&cli.RefusalError{Code: codeNoTTY, Message: core.Msgf(msgErrText, errNoTTY)}), true
	}
	if r.JSONMode {
		return usage(r, "dashboard: draws a terminal frame and has no --json form; "+
			"read the same views as JSON through `verdict serve` or the MCP query tools"), true
	}
	return 0, false
}

func stdoutFile(r *cli.Runner) *os.File {
	return fileOf(untrusted.Raw(r.Out))
}

func fileOf(w io.Writer) *os.File {
	if f, ok := w.(*os.File); ok {
		return f
	}
	return nil
}

func isTerminal(f *os.File) bool {
	return f != nil && cli.IsTerminal(f)
}

func runOnce(ctx context.Context, r *cli.Runner, src source, opts *options, term string, out *os.File) int {
	st := &frameState{tab: opts.tab, repo: opts.repo, check: opts.check}
	res := runJob(ctx, src, pickTarget(st))
	if code, done := r.Canceled(ctx, verb); done {
		return code
	}
	if res.snap == nil {
		return r.Refuse(res.err)
	}
	st.snap = filterRepo(res.snap, opts.repo)
	installView(st, &res.want, res.view, res.err)
	for _, w := range res.snap.warnings {
		r.Warn(w)
	}
	w, h := onceSize(opts, out)
	lk := pickLook(core.ColorNever, term)
	fmt.Fprint(r.Out, compose(st, w, h, lk).lines())
	return cli.ExitOK
}

func onceSize(opts *options, out *os.File) (cols, rows int) {
	cols, rows = minCols, minRows
	if out != nil {
		if c, r, ok := termSize(out); ok {
			cols, rows = max(c, minCols), max(r, minRows)
		}
	}
	if opts.width > 0 {
		cols = opts.width
	}
	if opts.height > 0 {
		rows = opts.height
	}
	return cols, rows
}

func runLive(ctx context.Context, r *cli.Runner, src source, opts *options, req Request, out *os.File) int {
	t, err := openTTY(req.In, out)
	if errors.Is(err, errNoVT) {
		return r.Refuse(&cli.RefusalError{Code: codeNoVT, Message: core.Msgf(msgErrText, err)})
	}
	if err != nil {
		return r.Refuse(&cli.RefusalError{Code: codeNoTTY, Message: core.Msgf(msgErrText, err)})
	}
	lk := pickLook(r.Effective.Color, req.Term)
	err = live(ctx, t, out, lk, opts, src)
	if code, done := r.Canceled(ctx, verb); done {
		return code
	}
	if err != nil {
		return r.Refuse(err)
	}
	return cli.ExitOK
}

func frameSize(t tty, opts *options) (cols, rows int, err error) {
	cols, rows, err = t.size()
	if err != nil {
		return 0, 0, err
	}
	if opts.width > 0 {
		cols = min(cols, opts.width)
	}
	if opts.height > 0 {
		rows = min(rows, opts.height)
	}
	return cols, rows, nil
}

func openLayer(ctx context.Context, r *cli.Runner, opts *options, req Request) (source, *cli.RefusalError) {
	layerOpts := query.Options{
		NoWatch: opts.noWatch || opts.once, Interval: opts.interval, Sweep: opts.sweep,
		Check: opts.check, MaxBundles: query.DefaultMaxBundles, Clock: r.Now, Verb: verb,
	}
	runtime := &core.Runtime{Now: r.Now}
	if opts.root == "" {
		root, ref := probeRoot(ctx)
		if ref != nil {
			return nil, ref
		}
		return query.New(query.Snapshot{Version: req.Version, Roots: []query.Root{{Path: root}}, Runtime: runtime}, layerOpts), nil
	}
	root, ref := givenRoot(opts.root)
	if ref != nil {
		return nil, ref
	}
	discovery, err := discover(root, r.Now)
	if err != nil {
		return nil, &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf("dashboard: discover repositories: %s", err.Error())}
	}
	return query.New(query.Snapshot{
		Version: req.Version, Roots: discovery.Roots, Runtime: runtime, Discovery: discovery,
	}, layerOpts), nil
}

func discover(root string, now func() time.Time) (query.Discovery, error) {
	opts := query.DiscoveryOptions{
		Depth: query.DefaultDiscoveryDepth, MaxVisits: query.DefaultMaxVisits, MaxRepos: query.DefaultMaxRepos, Now: now(), Verb: verb,
	}
	home, _ := os.UserHomeDir() //nolint:errcheck // no home leaves no registry path, handled below
	path := config.RegistryPath(home, os.Getenv("XDG_CONFIG_HOME"))
	if path == "" {
		d, derr := query.Discover(root, opts)
		if derr == nil {
			d.Warnings = append(d.Warnings, "dashboard: home directory unavailable; discovery registry disabled")
		}
		return d, derr //nolint:wrapcheck // openLayer adds the dashboard context
	}
	return query.DiscoverCached(root, opts, path, false, false) //nolint:wrapcheck // openLayer adds the dashboard context
}

func probeRoot(ctx context.Context) (string, *cli.RefusalError) {
	root, err := readcommon.RepoRoot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", &cli.RefusalError{Code: cli.CodeCanceled, Message: "canceled before dashboard completed"}
		}
		return "", &cli.RefusalError{Code: "not-a-repo", Message: core.Msgf(msgErrText, err)}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", &cli.RefusalError{
			Code: codeBadRoot, Message: core.Msgf("dashboard: repository root %s is not addressable: %s", root, err.Error()),
		}
	}
	return abs, nil
}

func givenRoot(given string) (string, *cli.RefusalError) {
	abs, err := filepath.Abs(given)
	if err != nil {
		return "", &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf(
			"dashboard: --root %s is not addressable: %s", given, err.Error())}
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return "", &cli.RefusalError{Code: codeBadRoot, Message: core.Msgf("dashboard: --root %s is not an existing directory", abs)}
	}
	return abs, nil
}
