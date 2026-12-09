package calibratecore

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// liveHost is one provider's live-join surface: the PR-state and changed-file
// reads the join adds to the shared thread read. Provider selection stays one
// table lookup so a new host adds a row, never a host-name branch at a call
// site.
type liveHost struct {
	pr      func(context.Context, *state) (map[string]any, *core.RefusalError)
	changed func(context.Context, *state, string, string) []any
}

const providerGitHub = "github"

// msgThreadsFailed is the shared threads-failed refusal message: every
// host's thread read maps its failure onto it.
const msgThreadsFailed = "could not read live review threads"

var liveHosts = map[string]liveHost{
	providerGitHub:    {pr: githubLivePR, changed: githubLiveChanged},
	providerGitLab:    {pr: gitlabLivePR, changed: gitlabLiveChanged},
	providerBitbucket: {pr: bitbucketLivePR, changed: bitbucketLiveChanged},
	providerForgejo:   {pr: forgejoLivePR, changed: forgejoLiveChanged},
	providerAzure:     {pr: azureLivePR, changed: azureLiveChanged},
}

// liveHostFor resolves the join surface for one provider: false names a
// host verdict cannot settle yet.
func liveHostFor(prov string) (liveHost, bool) {
	host, ok := liveHosts[prov]
	return host, ok
}

// liveHost gates the join on the bundle kind: local bundles have no live
// threads, and a host outside the table refuses typed naming the host.
func (st *state) liveHost(dir string) (liveHost, *core.RefusalError) {
	if isLocalDir(dir) {
		return liveHost{}, st.withWarnings(&core.RefusalError{
			Code: codeNoThreads,
			Message: "calibrate joins live threads — nothing to settle on a local bundle " +
				"(adopt + post first, then calibrate the PR)",
		})
	}
	prov, present := readcommon.OpenBundle(dir).ProviderMarker()
	if !present {
		prov = providerGitHub
	}
	if host, ok := liveHostFor(prov); ok {
		st.provider = prov
		return host, nil
	}
	return liveHost{}, st.withWarnings(&core.RefusalError{Code: codeProviderUnimplemented, Message: core.Msgf(
		"calibrate on %s is not implemented yet (no live thread join for it)", prov)})
}

// liveThreads reads the threads through the read every gate shares, stamped
// with the ones the signed-in account opened.
func (st *state) liveThreads(ctx context.Context) ([]threadscore.Live, *core.RefusalError) {
	threads, _, err := postcore.HostThreads(ctx, st.commander(), st.env(), st.provider, st.req.Repo, st.req.Pr)
	if err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeThreadsFailed, Message: msgThreadsFailed})
	}
	if err := postcore.MarkOwn(ctx, st.commander(), st.env(), st.provider, threads); err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeThreadsFailed, Message: "could not read the signed-in account"})
	}
	return threads, nil
}

func (st *state) env() map[string]string {
	if st.req.Runtime != nil {
		return st.req.Env
	}
	return nil
}

func githubLivePR(ctx context.Context, st *state) (map[string]any, *core.RefusalError) {
	stdout, _, ok := coreexec.Gh(ctx, st.commander(),
		"pr", "view", st.req.Pr, "--repo", st.req.Repo, "--json", "headRefOid,state,mergedAt")
	if !ok {
		return nil, st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: msgLivePRUnreadable})
	}
	if m, ok := decodeLivePR(stdout); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

func githubLiveChanged(ctx context.Context, st *state, head0, liveHead string) []any {
	if head0 == liveHead {
		return []any{}
	}
	stdout, _, ok := coreexec.Gh(ctx, st.commander(),
		cmdAPI, "repos/"+st.req.Repo+"/compare/"+head0+"..."+liveHead, "--jq", "[.files[].filename]")
	if !ok {
		st.warn("compare unavailable (rewritten history?) — changed-file evidence off, resolved reads as resolved-unfixed")
		return []any{}
	}
	doc, derr := jq.Decode([]byte(stdout))
	if derr != nil {
		st.warn("compare unavailable (rewritten history?) — resolved reads as resolved-unfixed")
		st.warn("compare unavailable (rewritten history?) — changed-file evidence off, resolved reads as resolved-unfixed")
		return []any{}
	}
	list, ok := doc.([]any)
	if !ok {
		st.warn("compare unavailable (rewritten history?) — resolved reads as resolved-unfixed")
		return []any{}
	}
	return list
}
