package fetchcore

import (
	"context"
	"io"

	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/core/threads"
)

// LiveThreadRead is one live-thread read for a gate's live dimension: the
// host's own stderr when the read failed (the caller stages it beside the
// bundle), the open and malformed tallies, and whether every page was read.
type LiveThreadRead struct {
	Stderr    string
	Open      int
	Malformed int
	Truncated bool
}

// ReadLiveThreads reads the provider's live review-thread surface for a gate:
// the open tally the gate compares against the local store, and whether the
// read covered every page. warn receives the adapter's own diagnostics (a host
// that caps a page walk, an unreadable inline list); a nil warn drops them.
//
// A host verdict posts to is read and counted exactly as every other gate does
// it. A fetch-only host has no such read, so it reuses the threads refresh's
// adapter instead of skipping the dimension.
func ReadLiveThreads(
	ctx context.Context, req core.ReadRequest, provider, head string, warn func(string),
) (LiveThreadRead, error) {
	switch host := threadsProvider(provider); {
	case host == "":
		// threadsProvider answers "" only for a host the refresh cannot read,
		// so the probe fails closed exactly as an unreachable read does.
		return LiveThreadRead{}, internalErrorf("unknown provider %q", provider)
	case core.CapabilitiesFor(host).Post:
		return hostLiveThreads(ctx, req, host)
	default:
		return adapterLiveThreads(ctx, req, provider, head, warn)
	}
}

// hostLiveThreads counts through the shared thread read.
func hostLiveThreads(ctx context.Context, req core.ReadRequest, provider string) (LiveThreadRead, error) {
	var cmdr core.Commander
	env := map[string]string{}
	if req.Runtime != nil {
		cmdr, env = req.Commander, req.Env
	}
	live, stderr, err := postcore.HostThreads(ctx, cmdr, env, provider, req.Repo, req.Pr)
	read := LiveThreadRead{Stderr: stderr}
	if err != nil {
		return read, err //nolint:wrapcheck // the probe maps this to its warn-or-fail-closed posture
	}
	read.Open, read.Malformed = threadscore.OpenCount(live)
	return read, nil
}

// adapterLiveThreads reads one host's thread surface through the threads
// refresh's per-host adapter and tallies the feed. The commander is wrapped so
// the host's own stderr — the diagnosis the GitHub read returns directly —
// reaches the caller for every provider.
func adapterLiveThreads(
	ctx context.Context, req core.ReadRequest, provider, head string, warn func(string),
) (LiveThreadRead, error) {
	var adapterWarnings []string
	s, ref := threadSession(req, nil, &adapterWarnings)
	if ref != nil {
		return LiveThreadRead{}, ref
	}
	recorder := &stderrRecorder{Commander: s.commander}
	s.commander = recorder
	feed, truncated, err := readThreadsSource(ctx, s, &ThreadsRequest{ReadRequest: req}, provider, head)
	drainWarnings(adapterWarnings, warn)
	if err != nil {
		return LiveThreadRead{Truncated: true, Stderr: recorder.stderr}, err
	}
	return LiveThreadRead{Truncated: truncated, Open: openThreads(feed)}, nil
}

// drainWarnings forwards the adapter's diagnostics to the caller's sink.
func drainWarnings(warnings []string, warn func(string)) {
	if warn == nil {
		return
	}
	for _, w := range warnings {
		warn(w)
	}
}

// openThreads counts a fetch-only host's unresolved feed threads. Only an
// exactly-resolved thread counts resolved, as the feed's adapters apply.
func openThreads(feed []threadscore.Thread) int {
	open := 0
	for i := range feed {
		if !feed[i].Resolved {
			open++
		}
	}
	return open
}

// stderrRecorder keeps the last non-empty stderr a read produced.
type stderrRecorder struct {
	Commander
	stderr string
}

func (r *stderrRecorder) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := r.Commander.Run(ctx, cmd)
	if res.Stderr != "" {
		r.stderr = res.Stderr
	}
	return res, err //nolint:wrapcheck // the seam error passes through by design; callers map it per site
}

// threadSession builds the read session the threads verb and the live probe
// share: the injected commander, clock, and environment, with no human stream
// and the caller's warning sink.
func threadSession(
	req core.ReadRequest, progress core.Progress, warnings *[]string,
) (*session, *core.RefusalError) {
	cmdr := fetchCommander(req)
	if cmdr == nil {
		return nil, &core.RefusalError{
			Code:    codeThreadsFailed,
			Message: "threads failed: no commander in runtime",
		}
	}
	env := map[string]string{}
	if req.Runtime != nil && req.Env != nil {
		env = req.Env
	}
	return &session{
		Human:     io.Discard,
		Diag:      io.Discard,
		progress:  progress,
		commander: cmdr,
		Now:       req.Now,
		env:       env,
		warnings:  warnings,
	}, nil
}

// fetchCommander adapts the request's commander to the fetch session, which
// pre-checks the tool on PATH. A commander without that probe (the SDK's
// default runner) reports every tool as present, so a genuinely missing binary
// surfaces as the run error and a live read fails the same way it does
// otherwise.
func fetchCommander(req core.ReadRequest) Commander {
	if req.Runtime == nil || req.Commander == nil {
		return nil
	}
	if cmdr, ok := req.Commander.(Commander); ok {
		return cmdr
	}
	return runOnly{req.Commander}
}

// runOnly is a core commander with no PATH probe.
type runOnly struct{ core.Commander }

func (runOnly) LookPath(string) error { return nil }
